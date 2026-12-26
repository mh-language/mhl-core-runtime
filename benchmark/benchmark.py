#!/usr/bin/env python3
"""MHL against other agent orchestrators: what each one costs, how it recovers and what it answers.

Suites (see README.md):
  overhead  sim     the fixed cost of a run and whether parallel branches really overlap
  scaling   sim     the marginal cost of one more step, with and without a model call
  resume    sim     the model calls repeated when a failed or killed run is resumed in a new process
  concurrency sim   each orchestrator's MCP server under N concurrent clients, and N concurrent
                    cold runs of each (serve.py)
  quality   live    accuracy on MASSIVE with the real model: Claude Haiku 5.5 on Amazon Bedrock
                    (AWS credentials) or Gemini (GEMINI_API_KEY); costs tokens
  live      live    the MCP servers of the concurrency suite under N concurrent clients, with the
                    real model behind them (--model claude-fable-5-2 calls the Anthropic API);
                    costs tokens, and only runs when named

The engines are in engines.py; --engines picks them (MHL × LangGraph by default, MHL always runs).

Every run is a fresh process in a fresh directory (the concurrency suite's server excepted),
talking to a local gateway that stands in for the model's API and timestamps every model call.
The run directory gets manifest.json, results.jsonl, report.html and report-en.html.
"""
import argparse
from dataclasses import dataclass, field
from datetime import datetime
from hashlib import sha256
import importlib.metadata
import json
import os
from pathlib import Path
import platform
import random
import shutil
import signal
import subprocess
import sys
from tempfile import TemporaryDirectory, gettempdir
from threading import Thread, Timer
from time import perf_counter, sleep
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from cgroups import CgroupError, Meter, parse_cpus
import bedrock
import claude_api
from engines import DEFAULT_ENGINES, ENGINES, REFERENCE, VARIANTS, Variant, parse_engines
from gateway import BedrockUpstream, Exchange, Gateway, GeminiUpstream
import massive
import report
import serve
from stats import quantile, union_length

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parent
WORKFLOWS = ROOT / "workflows"
DEFAULT_MHL = REPO / "src" / "mhl-runtime" / "dist" / "mhl"
OFFICIAL_LIST = REPO / "src" / "mhl-runtime" / "internal" / "extension" / "official" / "extensions.json"
# --model: the name the workflows ask the gateway for → (provider, the provider's model id).
MODELS = {
    "claude-haiku-5-5": ("bedrock", "global.anthropic.claude-haiku-5-5"),  # global profile: any source region
    "claude-haiku-4-5": ("bedrock", "global.anthropic.claude-haiku-4-5-20251001-v1:0"),
    "claude-fable-5-2": ("anthropic", "claude-fable-5-2"),
    "claude-opus-5-6": ("anthropic", "claude-opus-5-6"),
    "claude-sonnet-5-6": ("anthropic", "claude-sonnet-5-6"),
    "gemini-3.5-flash-lite": ("gemini", "gemini-3.5-flash-lite"),
    "gemini-3.1-flash-lite": ("gemini", "gemini-3.1-flash-lite"),
}
PRIME_TIMEOUT_S = 150  # Bedrock compiles a new schema's grammar on its first use: up to ~90 s
SUITES = ("overhead", "scaling", "resume", "concurrency", "quality", "live")
OFFLINE = ("overhead", "scaling", "resume", "concurrency")
EVERY = ("overhead", "scaling", "resume", "concurrency", "quality")  # --suites all: live only when named
LEVELS = ("concurrency", "live")  # a job is one whole concurrency level (serve.run_level)
LIVE = ("quality", "live")  # the suites that call the real model
LIVE_REQUEST_S = 1.0  # live: the request time the default call budget assumes (a faster model ends the suite early)
FAULTS = ("intent", "done", "kill")
PROCESS_TIMEOUT_S = 90
INJECTED = "injected benchmark failure"


@dataclass
class Job:
    suite: str
    variant: Variant
    workload: str  # "classify" | "chain"
    backend: str = "sim"
    latency_ms: float = 0
    case: dict | None = None
    fault: str = "none"
    steps: int | None = None
    kind: str | None = None
    rep: int = 0
    concurrency: int | None = None  # the concurrency suite: clients at once


@dataclass
class Process:
    t0: float
    t1: float
    exit_code: int
    stdout: str
    stderr: str
    cpu_ms: float
    max_rss_mb: float | None  # the largest process (macOS only; see run_process)
    output: dict = field(default_factory=dict)
    mem_peak_mb: float | None = None  # the whole tree, from its cgroup (Linux)
    cpu_tree_ms: float | None = None


class RunError(Exception):
    pass


# --- processes ---------------------------------------------------------------------------

def kill_group(pid: int) -> None:
    try:
        os.killpg(pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass


@dataclass
class Launch:
    """How workflow processes start: each in a cgroup of its own (Linux, when a delegated
    cgroup is given) and on the workload CPUs (taskset), so the harness and the gateway it runs
    keep their own CPUs."""
    meter: Meter | None = None
    cpus: str | None = None

    def prefix(self, cgroup: Path | None) -> list[str]:
        prefix = Meter.launcher(cgroup) if cgroup else []
        if self.cpus:
            prefix += ["taskset", "-c", self.cpus]
        return prefix


def run_process(command: list[str], cwd: str, env: dict, launch: Launch, on_start=None) -> Process:
    """Runs one workflow process to completion: wall time, CPU and memory.

    os.wait4 reports the CPU time of the process plus every descendant it waited for and, on
    macOS, the peak RSS of the largest process in that tree. Linux keeps a process's RSS
    high-water mark across exec, and every workflow here is forked from the harness, so there
    ru_maxrss is the harness's own peak and is not recorded. With a cgroup, mem_peak_mb and
    cpu_tree_ms cover every process of the tree instead (the MHL extension process included). on_start, if
    given, receives a function that kills the whole tree (the injected `kill` fault).
    """
    cgroup = launch.meter.new() if launch.meter else None
    t0 = perf_counter()
    proc = subprocess.Popen(launch.prefix(cgroup) + command, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)

    def kill_tree():
        if cgroup:
            Meter.kill(cgroup)
        kill_group(proc.pid)

    if on_start:
        on_start(kill_tree)
    streams = {}

    def drain(name, pipe):
        streams[name] = pipe.read()
        pipe.close()

    readers = [Thread(target=drain, args=("out", proc.stdout)),
               Thread(target=drain, args=("err", proc.stderr))]
    for reader in readers:
        reader.start()
    expired = []
    timer = Timer(PROCESS_TIMEOUT_S, lambda: (expired.append(True), kill_tree()))
    timer.start()
    try:
        _, status, usage = os.wait4(proc.pid, 0)
    except BaseException:  # Ctrl-C: the workflow runs in its own session and would outlive us
        kill_tree()
        proc.wait()
        if cgroup:
            Meter.remove(cgroup)
        raise
    finally:
        timer.cancel()
    t1 = perf_counter()
    proc.returncode = os.waitstatus_to_exitcode(status)
    mem_peak = cpu_tree = None
    if cgroup:
        mem_peak, cpu_tree = Meter.read(cgroup)
        Meter.remove(cgroup)  # and anything the workflow left running
    kill_group(proc.pid)
    for reader in readers:
        reader.join()
    if expired:
        raise TimeoutError(f"process exceeded {PROCESS_TIMEOUT_S}s")
    stdout = streams["out"].decode(errors="replace")
    try:
        output = json.loads(stdout)
    except ValueError:
        output = {}
    rss_mb = usage.ru_maxrss / 1e6 if sys.platform == "darwin" else None  # bytes; see the docstring
    return Process(t0, t1, proc.returncode, stdout, streams["err"].decode(errors="replace"),
                   (usage.ru_utime + usage.ru_stime) * 1000, rss_mb, output, mem_peak, cpu_tree)


def detail(process: Process) -> str:
    text = process.output.get("error") or process.stderr.strip() or process.stdout.strip()
    return text.splitlines()[-1][:400] if text else "no output"


def process_record(phase: str, process: Process, calls: list[dict]) -> dict:
    """One process of an execution, its wall time split around the model calls it made."""
    mine = [c for c in calls if c["phase"] == phase]
    spans = [((c["t_start"] - process.t0) * 1000, (c["t_end"] - process.t0) * 1000) for c in mine]
    wall = (process.t1 - process.t0) * 1000
    model = union_length(spans)
    record = {"phase": phase, "exit_code": process.exit_code, "wall_ms": round(wall, 2),
              "cpu_ms": round(process.cpu_ms, 2),
              "max_rss_mb": None if process.max_rss_mb is None else round(process.max_rss_mb, 1),
              "mem_peak_mb": None if process.mem_peak_mb is None else round(process.mem_peak_mb, 1),
              "cpu_tree_ms": None if process.cpu_tree_ms is None else round(process.cpu_tree_ms, 2),
              "model_calls": len(mine), "model_ms": round(model, 2),
              "orchestration_ms": round(wall - model, 2),
              "startup_ms": round(min(s for s, _ in spans), 2) if spans else None,
              "tail_ms": round(wall - max(e for _, e in spans), 2) if spans else None,
              "executed": process.output.get("executed")}
    by_task = {c["task"]: c for c in mine}
    if "scenario" in by_task and "intent" in by_task:
        a, b = by_task["scenario"], by_task["intent"]
        shortest = min(a["t_end"] - a["t_start"], b["t_end"] - b["t_start"])
        shared = min(a["t_end"], b["t_end"]) - max(a["t_start"], b["t_start"])
        record["parallel_overlap"] = round(max(0.0, shared) / shortest, 3) if shortest > 0 else None
    return record


# --- workloads ---------------------------------------------------------------------------

class Context:
    def __init__(self, args, gateway: Gateway, run_dir: Path, schemas: dict, launch: Launch):
        self.args = args
        self.mhl = args.mhl
        self.gateway = gateway
        self.run_dir = run_dir
        self.launch = launch
        self.cases = []  # the MASSIVE sample, which the concurrency suite cycles through
        # The orchestrators get no credential: the Gemini key stays in the gateway, and no
        # AWS variable reaches a workflow.
        self.env = {k: v for k, v in os.environ.items()
                    if k not in ("GEMINI_API_KEY", "GOOGLE_API_KEY", "MHL_TELEMETRY", "TRACEPARENT")
                    and not k.startswith(("AWS_", "ANTHROPIC_"))}
        self.env.setdefault("HOME", str(Path.home()))
        self.env.update(BENCH_GATEWAY=gateway.url, BENCH_MODEL=gateway.model,
                        BENCH_SQLITE_SYNC=args.langgraph_sync.upper(),
                        MHL_BUNDLED_EXTENSIONS=str(args.extensions_dir), NO_PROXY="127.0.0.1,localhost",
                        no_proxy="127.0.0.1,localhost", LANGSMITH_TRACING="false",
                        LANGCHAIN_TRACING_V2="false")
        self.env.update({f"BENCH_{task.upper()}_SCHEMA": json.dumps(schema)
                         for task, schema in schemas.items()})

    def command(self, job: Job, inputs: dict) -> list[str]:
        return ENGINES[job.variant.engine].command(self, job, inputs)


def execute(ctx: Context, job: Job) -> dict:
    """One execution: a single process, or the failing process plus the one that resumes it (a
    concurrency job is one whole level instead: serve.run_level)."""
    if job.suite in LEVELS:
        return serve.run_level(ctx, job, ctx.cases)
    if job.workload == "classify":
        prompts = {task: massive.prompt(task, job.case["utt"]) for task in massive.TASKS}
        answers = {text: (task, job.case[task]) for task, text in prompts.items()}
        inputs = {f"{task}_prompt": text for task, text in prompts.items()}
    else:
        answers, inputs = {}, {"topic": "benchmark"}
    exchange = ctx.gateway.begin(Exchange(job.backend, job.latency_ms / 1000, answers,
                                          accept_any=job.workload == "chain"))
    exchange.fault = job.fault
    command = ctx.command(job, inputs)
    env = {**ctx.env, **ENGINES[job.variant.engine].environment(),
           "BENCH_NODE_CACHE": "1" if job.variant.agent_cache else "0"}
    row = {"suite": job.suite, "variant": job.variant.key, "engine": job.variant.engine,
           "workload": job.workload, "backend": job.backend, "latency_ms": job.latency_ms,
           "case_id": job.case["id"] if job.case else None, "fault": job.fault,
           "steps": job.steps, "kind": job.kind, "rep": job.rep}
    processes, starts = [], {}
    try:
        with TemporaryDirectory(prefix="mhl-bench-", dir=ctx.args.work_dir) as cwd:
            if job.fault != "none":
                first = run_process(command, cwd, {**env, "BENCH_FAULT": job.fault}, ctx.launch,
                                    on_start=lambda kill: setattr(exchange, "kill", kill))
                starts["initial"] = first.t0
                processes.append(process_record("initial", first, exchange.calls))
                if job.fault == "kill":
                    # The gateway killed the whole process tree once Domain had answered.
                    if first.exit_code != -signal.SIGKILL:
                        raise RunError(f"the injected kill did not happen (exit {first.exit_code}): {detail(first)}")
                elif first.exit_code == 0 or INJECTED not in detail(first) + first.stdout:
                    raise RunError(f"the injected failure did not happen: {detail(first)}")
                expected = ["intent", "scenario"] if job.fault == "done" else ["scenario"]
                if sorted(c["task"] for c in exchange.calls if c["status"] == 200) != expected:
                    raise RunError("the failing process did not make the expected model calls")
                exchange.phase = "resume"
                command = command + ["--resume"]
            final = run_process(command, cwd, {**env, "BENCH_FAULT": "none"}, ctx.launch)
            starts[exchange.phase] = final.t0
            processes.append(process_record(exchange.phase, final, exchange.calls))
            if final.exit_code != 0 or not final.output.get("ok"):
                raise RunError(f"workflow failed (exit {final.exit_code}): {detail(final)}")
            values = final.output.get("vars") or {}
            if job.workload == "classify":
                row["output"] = {task: values.get(task) for task in massive.TASKS}
                row["expected"] = {task: job.case[task] for task in massive.TASKS}
                row["correct"] = {task: values.get(task) == job.case[task] for task in massive.TASKS}
            else:
                row["correct"] = {"trail": len(values.get("trail") or []) == job.steps}
            row["status"] = "ok"
    except (RunError, TimeoutError, OSError) as error:
        row["status"] = "error"
        row["error"] = str(error)
    row["processes"] = processes
    row["calls"] = [call_record(call, starts) for call in exchange.calls]
    return row


def call_record(call: dict, starts: dict) -> dict:
    record = {k: v for k, v in call.items() if k not in ("t_start", "t_end")}
    t0 = starts.get(call["phase"])
    if t0 is not None:
        record["start_ms"] = round((call["t_start"] - t0) * 1000, 2)
        record["end_ms"] = round((call["t_end"] - t0) * 1000, 2)
    return record


# --- plan --------------------------------------------------------------------------------

def rotated(variants, index):
    shift = index % len(variants)
    return variants[shift:] + variants[:shift]


def arrange(blocks: list[list[Job]], order: str, rng: random.Random) -> list[Job]:
    """A suite's jobs in run order. Each block holds every variant of one case or cell and one
    repetition. `shuffle` (randomized blocks) shuffles the variants inside each block and then
    the blocks, so neither the order of the variants nor a drift of the machine over time
    lines up with one orchestrator; `rotate` keeps the declared order (the blocks already
    alternate which variant goes first), as runs before schema 3 did."""
    if order == "shuffle":
        for block in blocks:
            rng.shuffle(block)
        rng.shuffle(blocks)
    return [job for block in blocks for job in block]


def plan(args, cases) -> list[Job]:
    """Every job, suite by suite (suites are never interleaved: the simulated suites must not
    share time with live Gemini calls)."""
    rng = random.Random(args.order_seed)
    engines = [ENGINES[key] for key in args.engines]
    cold = [engine.cold for engine in engines]
    resumed = [variant for engine in engines for variant in (engine.cold, engine.cached) if variant]
    latency = args.sim_latency_ms
    suites = {}
    if "overhead" in args.suites:
        suites["overhead"] = [
            [Job("overhead", variant, "classify", latency_ms=latency, case=case, rep=index)
             for variant in rotated(cold, index)]
            for index, case in enumerate(cases[:args.runs])]
    if "scaling" in args.suites:
        cells = [(kind, steps) for kind in ("plain", "agent") for steps in args.steps]
        suites["scaling"] = [
            [Job("scaling", variant, "chain", steps=steps, kind=kind, rep=rep)
             for variant in rotated(cold, rep + index)]
            for rep in range(args.scaling_reps) for index, (kind, steps) in enumerate(cells)]
    if "resume" in args.suites:
        suites["resume"] = [
            [Job("resume", variant, "classify", latency_ms=latency, case=cases[rep % len(cases)],
                 fault=fault, rep=rep)
             for variant in rotated(resumed, rep)]
            for rep in range(args.resume_reps) for fault in FAULTS]
    if "concurrency" in args.suites:
        suites["concurrency"] = [
            [Job("concurrency", variant, "classify", latency_ms=latency, concurrency=clients, rep=rep)
             for variant in rotated([engine.served for engine in engines] + cold, rep + index)]
            for rep in range(args.concurrency_reps) for index, clients in enumerate(args.concurrency)]
    if "live" in args.suites:  # the servers alone, in front of the real model
        suites["live"] = [
            [Job("live", variant, "classify", backend=args.provider, concurrency=clients, rep=rep)
             for variant in rotated([engine.served for engine in engines], rep + index)]
            for rep in range(args.live_reps) for index, clients in enumerate(args.live_concurrency)]
    if "quality" in args.suites:
        suites["quality"] = [
            [Job("quality", variant, "classify", backend=args.provider, case=case, rep=index)
             for variant in rotated(cold, index)]
            for index, case in enumerate(cases[:args.quality_cases])]
    return [job for suite in SUITES if suite in suites for job in arrange(suites[suite], args.order, rng)]


# --- setup -------------------------------------------------------------------------------

def check_setup(args) -> None:
    if args.cpus_workload and not shutil.which("taskset"):
        sys.exit("--cpus-workload precisa do taskset (util-linux)")
    for key in args.engines:
        ENGINES[key].prepare(args)
    massive.ensure_archive(args.archive)


def setup_launch(args) -> Launch:
    """Pins the harness (and the gateway threads it starts later) to its CPUs, and sets up the
    per-process cgroups when asked; `auto` falls back to os.wait4 accounting."""
    if args.cpus_harness:
        if not hasattr(os, "sched_setaffinity"):
            sys.exit("--cpus-harness só funciona no Linux")
        os.sched_setaffinity(0, parse_cpus(args.cpus_harness))
    launch = Launch(cpus=args.cpus_workload)
    if args.memory != "rusage" and args.cgroup_root:
        meter = Meter(args.cgroup_root)
        try:
            meter.setup()
            launch.meter = meter
        except (CgroupError, OSError) as error:
            if args.memory == "cgroup":
                sys.exit(f"cgroup indisponível em {args.cgroup_root}: {error}")
            print(f"aviso: cgroup indisponível ({error})", file=sys.stderr)
    elif args.memory == "cgroup":
        sys.exit("--memory cgroup precisa de --cgroup-root")
    if launch.meter:
        args.memory_method = "cgroup"
    elif sys.platform == "darwin":
        args.memory_method = "rusage"
    else:  # see run_process: ru_maxrss means nothing here
        args.memory_method = "none"
        print("aviso: sem cgroup, a memória não é medida no Linux (passe --cgroup-root)", file=sys.stderr)
    return launch


# Above this, the launcher's own delay would show in every wall time of the run.
MAX_LAUNCHER_MS = 3.0


def calibrate(launch: Launch, work_dir: Path | None, samples: int = 30, gap_s: float = 0.3) -> dict | None:
    """What the cgroup launcher adds to a process start, measured on /bin/true.

    The starts are gap_s apart, like the workflows'. Moving a process to a cgroup waits for an RCU
    grace period, tens of milliseconds on an idle machine, unless another one was moved just
    before: starts back to back would hide the delay every workflow pays."""
    if not launch.meter:
        return None
    true = shutil.which("true") or "/bin/true"
    plain, wrapped = [], []
    with TemporaryDirectory(prefix="mhl-bench-", dir=work_dir) as cwd:
        for _ in range(samples):
            for times, how in ((plain, Launch(cpus=launch.cpus)), (wrapped, launch)):
                sleep(gap_s)
                process = run_process([true], cwd, {"PATH": os.environ.get("PATH", "")}, how)
                times.append((process.t1 - process.t0) * 1000)
    median = lambda values: quantile(values, 0.5)
    return {"launcher_ms": round(median(wrapped) - median(plain), 3),
            "plain_start_ms": round(median(plain), 3), "samples": samples, "gap_ms": round(gap_s * 1000)}


def check_calibration(calibration: dict | None) -> None:
    """Stops before anything is measured when the launcher would distort the wall times."""
    if calibration and calibration["launcher_ms"] > MAX_LAUNCHER_MS:
        sys.exit(f"o lançador do cgroup acrescenta {calibration['launcher_ms']:.1f} ms a cada partida (máximo "
                 f"{MAX_LAUNCHER_MS:.0f} ms), e isso entraria no tempo de todos os motores. No Linux 6.0 ou mais novo: "
                 "mount -o remount,favordynmods /sys/fs/cgroup")


def command_output(command: list[str]) -> str | None:
    try:
        return subprocess.run(command, capture_output=True, text=True, timeout=10).stdout.strip() or None
    except (OSError, subprocess.SubprocessError):
        return None


def read_text(path: str) -> str | None:
    try:
        return Path(path).read_text().strip() or None
    except OSError:
        return None


def file_sha256(path: Path | None) -> str | None:
    try:
        return sha256(Path(path).read_bytes()).hexdigest() if path else None
    except OSError:
        return None


def lscpu() -> dict:
    fields = {}
    for line in (command_output(["lscpu"]) or "").splitlines():
        key, _, value = line.partition(":")
        if key.strip() in ("Model name", "BIOS Model name", "Vendor ID", "Thread(s) per core",
                           "Core(s) per socket", "Socket(s)", "CPU max MHz", "L2 cache", "L3 cache"):
            fields[key.strip()] = value.strip()
    return fields


# Arm's part numbers (implementer 0x41) for the cores of the Graviton generations.
ARM_CORES = {"0xd0c": "Neoverse-N1", "0xd40": "Neoverse-V1", "0xd49": "Neoverse-N2", "0xd4f": "Neoverse-V2",
             "0xd84": "Neoverse-V3"}


def arm_core(cpuinfo: str) -> str | None:
    """The core of an arm64 /proc/cpuinfo, which has no "model name" line (Graviton)."""
    fields = {}
    for line in cpuinfo.splitlines():
        key, _, value = line.partition(":")
        fields.setdefault(key.strip(), value.strip())
    if fields.get("CPU implementer") == "0x41":
        return ARM_CORES.get(fields.get("CPU part", "").lower())
    return None


def cpu_name() -> str:
    if sys.platform == "darwin":
        return command_output(["sysctl", "-n", "machdep.cpu.brand_string"]) or platform.machine()
    details = lscpu()
    if details.get("Model name") not in (None, "", "-"):
        return details["Model name"]
    cpuinfo = read_text("/proc/cpuinfo") or ""
    for line in cpuinfo.splitlines():
        if line.startswith("model name"):
            return line.split(":", 1)[1].strip()
    return arm_core(cpuinfo) or details.get("BIOS Model name") or platform.processor() or platform.machine()


def os_release() -> str | None:
    for line in (read_text("/etc/os-release") or "").splitlines():
        if line.startswith("PRETTY_NAME="):
            return line.split("=", 1)[1].strip('"')
    return platform.mac_ver()[0] and f"macOS {platform.mac_ver()[0]}" or None


def meminfo() -> dict:
    values = {}
    for line in (read_text("/proc/meminfo") or "").splitlines():
        key, _, value = line.partition(":")
        if key in ("MemTotal", "SwapTotal"):
            values[key] = value.strip()
    return values


def filesystem(path: Path) -> str | None:
    """The filesystem type the executions' working directories live on (tmpfs vs. disk)."""
    if sys.platform == "darwin":
        lines = (command_output(["/bin/df", "-Y", str(path)]) or "").splitlines()
        fields = lines[-1].split() if len(lines) > 1 else []
        return fields[1] if len(fields) > 1 else None
    return (command_output(["findmnt", "-no", "FSTYPE", "-T", str(path)])
            or command_output(["stat", "-f", "-c", "%T", str(path)]))


def ec2_metadata() -> dict | None:
    """Instance type, AMI and placement from IMDSv2 — never the instance id, account or IPs."""
    if read_text("/sys/devices/virtual/dmi/id/sys_vendor") != "Amazon EC2":
        return None
    base = "http://169.254.169.254/latest"
    try:
        with urlopen(Request(base + "/api/token", method="PUT",
                             headers={"X-aws-ec2-metadata-token-ttl-seconds": "60"}), timeout=0.5) as response:
            token = response.read().decode()
        found = {}
        for key, path in (("instance_type", "instance-type"), ("ami_id", "ami-id"),
                          ("region", "placement/region"), ("availability_zone", "placement/availability-zone")):
            with urlopen(Request(f"{base}/meta-data/{path}", headers={"X-aws-ec2-metadata-token": token}),
                         timeout=0.5) as response:
                found[key] = response.read().decode()
        return found
    except OSError:
        return None


def packages() -> list[str]:
    return sorted(f"{dist.metadata['Name'].lower()}=={dist.version}"
                  for dist in importlib.metadata.distributions() if dist.metadata["Name"])


def environment(args) -> dict:
    def version(package):
        try:
            return importlib.metadata.version(package)
        except importlib.metadata.PackageNotFoundError:
            return None

    try:
        lock = json.loads((args.extensions_dir / "extensions.lock").read_text())
        google = lock["extensions"]["mhl.model.google"]["version"]
    except (OSError, KeyError, ValueError):
        lock, google = None, None
    commit = command_output(["git", "-C", str(REPO), "rev-parse", "--short", "HEAD"])
    dirty = command_output(["git", "-C", str(REPO), "status", "--porcelain", "--untracked-files=no"])
    installed = packages()
    found = {"mhl": command_output([str(args.mhl), "version"]), "mhl_sha256": file_sha256(args.mhl),
             "mhl_model_google": google, "extensions_lock": lock,
             "official_list_sha256": file_sha256(args.official_list),
             "python": platform.python_version(), "python_build": sys.version,
             "engines": {key: ENGINES[key].versions(args) for key in args.engines},
             "langgraph": version("langgraph"), "langgraph_checkpoint_sqlite": version("langgraph-checkpoint-sqlite"),
             "packages": installed, "packages_sha256": sha256("\n".join(installed).encode()).hexdigest(),
             "os": f"{platform.system()} {platform.release()}", "os_release": os_release(),
             "machine": platform.machine(), "cpu": cpu_name(), "cpu_details": lscpu() or None,
             "cores": os.cpu_count(), "memory": meminfo() or None,
             "affinity": {"harness": args.cpus_harness, "workload": args.cpus_workload},
             "clocksource": read_text("/sys/devices/system/clocksource/clocksource0/current_clocksource"),
             "transparent_hugepage": read_text("/sys/kernel/mm/transparent_hugepage/enabled"),
             "work_dir_fs": filesystem(args.work_dir or Path(gettempdir())),
             "ec2": ec2_metadata(),
             "repo_commit": args.source_commit or (f"{commit}{'-dirty' if dirty else ''}" if commit else None)}
    if args.provenance:
        found["provenance"] = json.loads(args.provenance.read_text())
    return found


def warm_up(ctx: Context, cases, count: int) -> None:
    """Untimed runs that load binaries, Python packages and the extension into the OS cache.

    They double as a preflight: a broken setup fails here, before anything is measured.
    """
    cold = [ENGINES[key].cold for key in ctx.args.engines]
    jobs = [Job("warmup", variant, "classify", case=cases[index % len(cases)])
            for index in range(count) for variant in cold]
    if "scaling" in ctx.args.suites:
        jobs += [Job("warmup", variant, "chain", steps=min(ctx.args.steps), kind=kind)
                 for _ in range(count) for kind in ("plain", "agent") for variant in cold]
    for job in jobs:
        row = execute(ctx, job)
        if row["status"] != "ok":
            sys.exit(f"aquecimento falhou para {job.variant.label}: {row.get('error')}")


# --- main --------------------------------------------------------------------------------

EQUIVALENCE_MARGIN_PP = 3  # quality: declared before the run (README.md), never tuned after it


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description="MHL contra outros orquestradores: overhead, escala, retomada, "
                                                 "concorrência e qualidade.",
                                     formatter_class=argparse.ArgumentDefaultsHelpFormatter)
    parser.add_argument("--mhl", type=Path, default=DEFAULT_MHL, help="binário mhl")
    parser.add_argument("--expect-mhl-version", help="aborta se `mhl version` não for esta (ex.: 3.5.1)")
    parser.add_argument("--official-list", type=Path, default=OFFICIAL_LIST,
                        help="lista oficial de extensões do mhl medido (a da tag da release)")
    parser.add_argument("--extensions-dir", type=Path,
                        help="bundle da extensão (padrão: .mhl/extensions-<versão>-<so>-<arq>)")
    parser.add_argument("--suites", default="offline",
                        help="lista separada por vírgulas de overhead,scaling,resume,concurrency,quality; "
                             "'offline' = as quatro primeiras (sem custo), 'all' = as cinco; live (os "
                             "servidores MCP sob concorrência com o modelo real) só roda quando nomeada")
    parser.add_argument("--engines", default=",".join(DEFAULT_ENGINES),
                        help=f"motores comparados, separados por vírgulas, ou 'all': {', '.join(ENGINES)} "
                             f"({REFERENCE} sempre roda)")
    parser.add_argument("--runs", type=int, default=20, help="overhead: execuções por orquestrador")
    parser.add_argument("--reps", type=int, default=5,
                        help="padrão de --scaling-reps e --resume-reps")
    parser.add_argument("--scaling-reps", type=int, help="scaling: repetições por célula")
    parser.add_argument("--resume-reps", type=int, help="resume: repetições por falha")
    parser.add_argument("--steps", default="1,8,32", help="scaling: tamanhos da cadeia")
    parser.add_argument("--sim-latency-ms", type=float, default=300,
                        help="overhead, resume e concurrency: latência do modelo simulado")
    parser.add_argument("--concurrency", default="1,4,16",
                        help="concurrency: clientes simultâneos de cada nível")
    parser.add_argument("--concurrency-reps", type=int, default=2, help="concurrency: repetições por nível")
    parser.add_argument("--concurrency-window", type=float, default=10,
                        help="concurrency: segundos medidos por nível")
    parser.add_argument("--concurrency-warmup", type=float, default=3,
                        help="concurrency: segundos descartados no início de cada nível")
    parser.add_argument("--langgraph-workers", type=int,
                        help="concurrency: processos do uvicorn nos servidores MCP em Python, os do LangGraph, do "
                             "CrewAI e do Python puro (padrão: as CPUs dos orquestradores, as que o mhl serve usa)")
    parser.add_argument("--live-concurrency", default="1,4,16", help="live: clientes simultâneos de cada nível")
    parser.add_argument("--live-reps", type=int, default=2, help="live: repetições por nível")
    parser.add_argument("--live-window", type=float, default=20, help="live: segundos medidos por nível")
    parser.add_argument("--live-warmup", type=float, default=3,
                        help="live: segundos descartados no início de cada nível")
    parser.add_argument("--quality-cases", type=int, default=40, help="quality: frases do MASSIVE")
    parser.add_argument("--max-calls", type=int, default=0,
                        help="quality e live: teto de chamadas à API do modelo (0 = 2 por execução de quality, "
                             f"mais as que os níveis de live fariam a {LIVE_REQUEST_S:.0f} s por requisição)")
    parser.add_argument("--model", choices=list(MODELS), default="claude-haiku-5-5",
                        help="quality e live: o modelo real (claude-haiku-5-5 pelo Amazon Bedrock, os outros "
                             "claude-* pela API da Anthropic, gemini-* pela API do Gemini)")
    parser.add_argument("--provider", choices=("bedrock", "anthropic", "gemini"),
                        help="de onde vem o modelo, quando não é o padrão dele (ex.: --model claude-haiku-5-5 "
                             "--provider anthropic)")
    parser.add_argument("--model-price", help="USD por milhão de tokens, entrada,saída (ex.: 0.10,0.50), para a "
                                              "linha de custo do relatório quando o preço da sua região é outro")
    parser.add_argument("--bedrock-region",
                        help="quality: região do Bedrock (padrão: AWS_REGION, AWS_DEFAULT_REGION, a da "
                             "instância, a do AWS CLI, us-east-1)")
    parser.add_argument("--seed", type=int, default=42, help="amostra do MASSIVE")
    parser.add_argument("--order", choices=("shuffle", "rotate"), default="shuffle",
                        help="ordem das execuções: blocos aleatórios ou alternância fixa")
    parser.add_argument("--order-seed", type=int, help="semente da ordem (padrão: --seed)")
    parser.add_argument("--locale", default="pt-PT")
    parser.add_argument("--warmup", type=int, default=2, help="execuções descartadas por orquestrador")
    parser.add_argument("--memory", choices=("auto", "cgroup", "rusage"), default="auto",
                        help="memória e CPU da árvore pelo cgroup v2 (Linux) ou do maior processo (os.wait4)")
    parser.add_argument("--cgroup-root", type=Path, default=os.environ.get("BENCH_CGROUP_ROOT"),
                        help="cgroup v2 delegado a este processo (ex.: o de uma unit com Delegate=yes)")
    parser.add_argument("--cpus-harness", help="CPUs do harness e do gateway (ex.: 0)")
    parser.add_argument("--cpus-workload", help="CPUs dos orquestradores, via taskset (ex.: 1-3)")
    parser.add_argument("--work-dir", type=Path, help="onde ficam os diretórios de cada execução")
    parser.add_argument("--langgraph-sync", choices=("normal", "full"), default="normal",
                        help="PRAGMA synchronous do SQLite do LangGraph: normal = a garantia do MHL "
                             "(sobrevive à queda do processo), full = fsync a cada checkpoint")
    parser.add_argument("--source-commit", default=os.environ.get("BENCH_SOURCE_COMMIT"),
                        help="commit do código do benchmark, quando ele chega sem .git")
    parser.add_argument("--provenance", type=Path,
                        help="JSON com a origem do binário (release, sha256 do checksums.txt), gravado no manifest")
    parser.add_argument("--archive", type=Path, default=ROOT / "massive-1.1.tar.gz")
    parser.add_argument("--output-dir", type=Path, help="padrão: runs/<data-hora>")
    parser.add_argument("--open", action="store_true", help="abre o relatório no navegador ao final")
    args = parser.parse_args(argv)
    names = {"offline": list(OFFLINE), "all": list(EVERY)}.get(args.suites, args.suites.split(","))
    unknown = [name for name in names if name not in SUITES]
    if unknown:
        parser.error(f"suíte desconhecida: {', '.join(unknown)}")
    args.suites = [name for name in SUITES if name in names]
    try:
        args.engines = parse_engines(args.engines)
    except ValueError as error:
        parser.error(str(error))
    args.steps = sorted({int(value) for value in args.steps.split(",")})
    if min(args.steps) < 1 or len(args.steps) < 2:
        parser.error("--steps precisa de ao menos dois tamanhos ≥ 1")
    args.concurrency = sorted({int(value) for value in args.concurrency.split(",")})
    if min(args.concurrency) < 1:
        parser.error("--concurrency precisa de níveis ≥ 1")
    if args.concurrency_reps < 1 or args.concurrency_window <= 0 or args.concurrency_warmup < 0:
        parser.error("--concurrency-reps ≥ 1, --concurrency-window > 0 e --concurrency-warmup ≥ 0")
    args.live_concurrency = sorted({int(value) for value in args.live_concurrency.split(",")})
    if min(args.live_concurrency) < 1 or args.live_reps < 1 or args.live_window <= 0 or args.live_warmup < 0:
        parser.error("--live-concurrency e --live-reps ≥ 1, --live-window > 0 e --live-warmup ≥ 0")
    if args.model_price:
        try:
            args.model_price = [float(value) for value in args.model_price.split(",")]
        except ValueError:
            args.model_price = []
        if len(args.model_price) != 2 or min(args.model_price) < 0:
            parser.error("--model-price precisa de dois preços, entrada,saída (ex.: 0.10,0.50)")
    default_provider, args.model_id = MODELS[args.model]
    args.provider = args.provider or default_provider
    if args.provider != default_provider:
        if args.provider == "gemini" or default_provider == "gemini":
            parser.error(f"--provider {args.provider} não serve o modelo {args.model}")
        args.model_id = (args.model if args.provider == "anthropic" else f"global.anthropic.{args.model}"
                         if default_provider == "anthropic" else None)
        if args.model_id is None:
            parser.error(f"--provider {args.provider} não serve o modelo {args.model}")
    if args.langgraph_workers is None:
        cpus = parse_cpus(args.cpus_workload)
        args.langgraph_workers = len(cpus) if cpus else os.cpu_count() or 1
    if args.langgraph_workers < 1:
        parser.error("--langgraph-workers precisa ser ≥ 1")
    args.scaling_reps = args.scaling_reps or args.reps
    args.resume_reps = args.resume_reps or args.reps
    if min(args.runs, args.scaling_reps, args.resume_reps, args.quality_cases) < 1:
        parser.error("--runs, --reps, --scaling-reps, --resume-reps e --quality-cases precisam ser ≥ 1")
    args.order_seed = args.seed if args.order_seed is None else args.order_seed
    args.max_calls = args.max_calls or default_max_calls(args)
    args.mhl = args.mhl.resolve()
    args.official_list = args.official_list.resolve()
    if args.work_dir:
        args.work_dir = args.work_dir.resolve()
        args.work_dir.mkdir(parents=True, exist_ok=True)
    return args


def loadavg() -> list[float] | None:
    try:
        return [round(value, 2) for value in os.getloadavg()]
    except OSError:
        return None


def default_max_calls(args) -> int:
    """--max-calls 0: two calls per quality execution, plus what the live levels would make if a
    request took LIVE_REQUEST_S (two calls each and the N requests still open at the end, plus a
    quarter of slack)."""
    calls = 0
    if "quality" in args.suites:
        calls += 2 * len(args.engines) * args.quality_cases
    if "live" in args.suites:
        per_client = (args.live_warmup + args.live_window) / LIVE_REQUEST_S + 1
        calls += round(2.5 * per_client * sum(args.live_concurrency) * args.live_reps * len(args.engines))
    return calls or 2 * len(args.engines) * args.quality_cases


def live_model(args, gemini_key: str | None, aws_secrets: dict, anthropic_secrets: dict):
    """The live suites' upstream (None without them) and what the manifest records about the model."""
    provider, model_id = args.provider, args.model_id
    info = {"model_provider": provider, "model_id": model_id}
    suites = ", ".join(name for name in LIVE if name in args.suites)
    if not suites:
        return None, info
    if provider == "gemini":
        if not gemini_key:
            sys.exit(f"{suites} com {args.model} chama a API do Gemini: defina GEMINI_API_KEY no ambiente")
        return GeminiUpstream(gemini_key, model_id), info
    if provider == "anthropic":
        try:
            upstream = claude_api.Claude(model_id, anthropic_secrets)
        except ImportError:
            sys.exit(f"{suites} com {args.model} usa o pacote anthropic: instale o requirements.lock (README.md)")
        except claude_api.ApiError as error:
            sys.exit(f"{suites} com {args.model} chama a API da Anthropic: {error}")
        print(f"Anthropic: {model_id} (credenciais: {upstream.source})", file=sys.stderr)
        return upstream, {**info, "model_price_usd_mtok": args.model_price or claude_api.PRICES.get(model_id),
                          "model_request": {"max_tokens": claude_api.MAX_TOKENS, "effort": claude_api.EFFORT}}
    region = args.bedrock_region or bedrock.default_region(os.environ)
    credentials = bedrock.CredentialProvider(aws_secrets)
    try:
        source = credentials.get().source
    except bedrock.CredentialError as error:
        sys.exit(f"{suites} com {args.model} chama o Amazon Bedrock: {error}")
    print(f"Bedrock: {model_id} em {region} (credenciais: {source})", file=sys.stderr)
    return BedrockUpstream(bedrock.Bedrock(model_id, region, credentials)), {
        **info, "model_region": region, "model_price_usd_mtok": args.model_price or bedrock.PRICES.get(model_id),
        "model_request": {"max_tokens": bedrock.MAX_TOKENS, "thinking": "disabled"}}


def budget_line(name: str, results: list[dict], price, max_calls: int) -> str:
    """What --max-calls calls like the priming ones would cost, said before the first one is spent."""
    usage = [result["usageMetadata"] for result in results]
    tokens_in = sum(u["promptTokenCount"] for u in usage) / len(usage)
    tokens_out = sum(u["candidatesTokenCount"] for u in usage) / len(usage)
    line = (f"{name}: {tokens_in:.0f} tokens de entrada e {tokens_out:.0f} de saída por chamada; teto de "
            f"{max_calls} chamadas")
    if price:
        line += f" ≈ US$ {(tokens_in * price[0] + tokens_out * price[1]) / 1e6 * max_calls:.2f} no máximo (--max-calls)"
    return line


def prime_claude(upstream, schemas: dict, max_calls: int, price) -> dict:
    """The Anthropic API also compiles a new schema on its first call: one untimed call per schema.
    They double as the check of the credentials and the model, and their tokens price the run."""
    took, results = {}, []
    for task, schema in schemas.items():
        started = perf_counter()
        try:
            result, _ = upstream.generate(massive.prompt(task, "acorda-me às sete"), schema,
                                          attempt_s=PRIME_TIMEOUT_S)
        except claude_api.ApiError as error:
            hint = ("\ncredenciais: rode `ant auth login` ou defina ANTHROPIC_API_KEY"
                    if str(error).startswith(("HTTP 401", "HTTP 403")) or "HTTP" not in str(error) else "")
            sys.exit(f"a API da Anthropic recusou a chamada de preparo ({task}): {error}{hint}")
        took[task] = round((perf_counter() - started) * 1000)
        results.append(result)
    print(budget_line("Anthropic", results, price, max_calls), file=sys.stderr, flush=True)
    return took


def prime(upstream, schemas: dict, max_calls: int = 0, price=None) -> dict | None:
    """Bedrock compiles each new schema into a grammar on its first call, which can take ~90 s:
    one untimed call per schema, before anything is measured, keeps that out of the results."""
    if isinstance(upstream, claude_api.Claude):
        return prime_claude(upstream, schemas, max_calls, price)
    if not isinstance(upstream, BedrockUpstream):
        return None
    print("Bedrock: compilando os schemas (até ~90 s cada na primeira vez) …", file=sys.stderr, flush=True)
    took, results = {}, []
    for task, schema in schemas.items():
        started = perf_counter()
        try:
            results.append(upstream.generate(massive.prompt(task, "acorda-me às sete"), schema,
                                             budget_s=2 * PRIME_TIMEOUT_S, attempt_s=PRIME_TIMEOUT_S)[0])
        except HTTPError as error:
            detail = error.read().decode(errors="replace")[:300]
            sys.exit(f"Bedrock recusou a chamada de preparo ({task}): HTTP {error.code} {detail}")
        except (OSError, ValueError, bedrock.CredentialError) as error:
            sys.exit(f"Bedrock recusou a chamada de preparo ({task}): {error}")
        took[task] = round((perf_counter() - started) * 1000)
    print(budget_line("Bedrock", results, price, max_calls), file=sys.stderr, flush=True)
    return took


def main(argv=None) -> int:
    args = parse_args(argv)
    # The model's credentials go to the gateway and nowhere else: out of the environment before
    # any child process (mhl extension bundle, git, lscpu, the workflows) starts.
    gemini_key = os.environ.pop("GEMINI_API_KEY", None)
    os.environ.pop("GOOGLE_API_KEY", None)
    aws_secrets = {name: os.environ.pop(name) for name in bedrock.SECRETS if name in os.environ}
    anthropic_secrets = {name: os.environ.pop(name) for name in claude_api.SECRETS if name in os.environ}
    check_setup(args)
    upstream, model_info = live_model(args, gemini_key, aws_secrets, anthropic_secrets)
    launch = setup_launch(args)
    # The live levels cycle through the sample: 120 utterances cover every intent twice.
    count = max(args.runs, args.resume_reps, args.quality_cases if "quality" in args.suites else 0,
                120 if "live" in args.suites else 0, args.warmup, 2)
    cases, labels, digest = massive.load(args.archive, args.locale, args.seed, count)
    schemas = {task: massive.schema(labels[task]) for task in massive.TASKS}
    if launch.meter:
        print("calibrando o lançador …", file=sys.stderr, flush=True)
    calibration = calibrate(launch, args.work_dir)
    check_calibration(calibration)
    started = datetime.now().astimezone()
    run_dir = (args.output_dir or ROOT / "runs" / started.strftime("%Y%m%d-%H%M%S")).resolve()
    (run_dir / "workflows").mkdir(parents=True, exist_ok=True)
    copy_workflows(run_dir / "workflows")
    jobs = plan(args, cases)
    manifest = {
        "schema": 3, "started_at": started.isoformat(timespec="seconds"), "suites": args.suites,
        "config": {"engines": args.engines, "seed": args.seed, "runs": args.runs, "reps": args.reps,
                   "scaling_reps": args.scaling_reps, "resume_reps": args.resume_reps,
                   "steps": args.steps, "faults": list(FAULTS),
                   "sim_latency_ms": args.sim_latency_ms, "quality_cases": args.quality_cases,
                   "concurrency": args.concurrency, "concurrency_reps": args.concurrency_reps,
                   "concurrency_window_s": args.concurrency_window,
                   "concurrency_warmup_s": args.concurrency_warmup,
                   "live_concurrency": args.live_concurrency, "live_reps": args.live_reps,
                   "live_window_s": args.live_window, "live_warmup_s": args.live_warmup,
                   "langgraph_workers": args.langgraph_workers,
                   "max_calls": args.max_calls, "model": args.model, **model_info, "warmup": args.warmup,
                   "order": args.order, "order_seed": args.order_seed,
                   "langgraph_sqlite_synchronous": args.langgraph_sync.upper(),
                   "memory_method": args.memory_method,
                   "cpus": {"harness": args.cpus_harness, "workload": args.cpus_workload},
                   "calibration": calibration, "equivalence_margin_pp": EQUIVALENCE_MARGIN_PP,
                   "process_timeout_s": PROCESS_TIMEOUT_S, "planned_executions": len(jobs)},
        "dataset": {"name": "MASSIVE 1.1", "locale": args.locale, "partition": "test",
                    "archive_sha256": massive.ARCHIVE_SHA256,
                    "locale_sha256": digest, "labels": {t: len(v) for t, v in labels.items()},
                    "cases": cases},
        "environment": environment(args),
        "variants": {v.key: {"engine": v.engine, "label": v.label, "agent_cache": v.agent_cache}
                     for v in VARIANTS.values() if v.engine in args.engines},
        "load": {},
    }
    write_json(run_dir / "manifest.json", manifest)
    print(f"{len(jobs)} execuções planejadas em {run_dir}", file=sys.stderr)
    if not set(LIVE) & set(args.suites):
        print("dica: --suites all inclui a suíte quality (modelo real, consome tokens)", file=sys.stderr)
    primed = prime(upstream, schemas, args.max_calls, model_info.get("model_price_usd_mtok"))
    if primed:
        manifest["config"]["model_prime_ms"] = primed
        write_json(run_dir / "manifest.json", manifest)

    gateway = Gateway(args.model, upstream, args.max_calls, schemas)
    interrupted = False
    with gateway, (run_dir / "results.jsonl").open("w", encoding="utf-8") as results:
        ctx = Context(args, gateway, run_dir, schemas, launch)
        ctx.cases = cases
        try:
            if args.warmup:
                print(f"aquecendo ({args.warmup}× por orquestrador) …", file=sys.stderr, flush=True)
                warm_up(ctx, cases, args.warmup)
            origin = perf_counter()
            for index, job in enumerate(jobs, 1):
                if job.suite not in manifest["load"]:
                    manifest["load"][job.suite] = {"start": loadavg()}
                if job.suite in LIVE and gateway.budget_exhausted:
                    print(f"orçamento de chamadas ao modelo esgotado: {job.suite} interrompida", file=sys.stderr)
                    break
                started_s = perf_counter() - origin
                row = {"seq": index, "started_s": round(started_s, 3), **execute(ctx, job)}
                results.write(json.dumps(row, ensure_ascii=False) + "\n")
                results.flush()
                progress(index, len(jobs), job, row)
        except KeyboardInterrupt:
            interrupted = True
            print("\ninterrompido: o relatório usa as execuções concluídas", file=sys.stderr)

    finished = datetime.now().astimezone()
    manifest.update(finished_at=finished.isoformat(timespec="seconds"),
                    duration_s=round((finished - started).total_seconds(), 1), interrupted=interrupted,
                    model_api_calls=gateway.api_calls)
    manifest["load"]["end"] = loadavg()
    write_json(run_dir / "manifest.json", manifest)
    page = report.write(run_dir)
    report.write(run_dir, lang="en")
    link_latest(run_dir)
    print("\n" + report.console_summary(run_dir))
    print(f"\nrelatório: {page}")
    if args.open:
        subprocess.run(["open" if sys.platform == "darwin" else "xdg-open", str(page)], check=False)
    return 130 if interrupted else 0


def copy_workflows(target: Path) -> None:
    """The exact sources that ran, next to the results (build output left out)."""
    for source in sorted(WORKFLOWS.rglob("*")):
        relative = source.relative_to(WORKFLOWS)
        if source.suffix in (".mh", ".py", ".cs", ".csproj", ".props") and not {"bin", "obj"} & set(relative.parts):
            (target / relative).parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source, target / relative)


def progress(index: int, total: int, job: Job, row: dict) -> None:
    if job.suite in LEVELS:
        where = f"{job.concurrency} cliente(s)"
        if row["status"] == "ok":
            latency = sorted(row["latency_ms"])
            status = (f"ok · {row['throughput_rps']:.1f} req/s · p50 {report.fmt_ms(quantile(latency, 0.5))} · "
                      f"p95 {report.fmt_ms(quantile(latency, 0.95))} · {row['failed']} falha(s)")
            if job.suite == "live":
                status += (f" · orquestração {report.fmt_ms(quantile(sorted(row['orchestration_ms']), 0.5))} · "
                           f"{row['model_calls_total']} chamadas")
        else:
            status = f"ERRO · {row.get('error', '')[:120]}"
        print(f"[{job.suite} {index}/{total}] {job.variant.label} · {where} · {status}", file=sys.stderr, flush=True)
        return
    where = {"classify": f"caso {row['case_id']}", "chain": f"{job.kind} × {job.steps}"}[job.workload]
    if job.fault != "none":
        where += f" · falha em {job.fault}"
    if row["status"] == "ok":
        walls = [p["wall_ms"] for p in row["processes"]]
        status = "ok · " + " + ".join(report.fmt_ms(w) for w in walls)
    else:
        status = f"ERRO · {row.get('error', '')[:120]}"
    print(f"[{job.suite} {index}/{total}] {job.variant.label} · {where} · {status}", file=sys.stderr, flush=True)


def write_json(path: Path, data: dict) -> None:
    path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def link_latest(run_dir: Path) -> None:
    latest = ROOT / "runs" / "latest"
    if run_dir.parent != latest.parent:
        return
    if latest.is_symlink() or latest.exists():
        latest.unlink()
    latest.symlink_to(run_dir.name)


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
"""MHL × LangGraph: what each orchestrator costs, how it recovers and what it answers.

Suites (see README.md):
  overhead  sim     the fixed cost of a run and whether parallel branches really overlap
  scaling   sim     the marginal cost of one more step, with and without a model call
  resume    sim     the model calls repeated when a failed run is resumed in a new process
  quality   gemini  accuracy on MASSIVE with the real model (needs GEMINI_API_KEY; costs tokens)

Every run is a fresh process in a fresh directory, talking to a local gateway that stands in
for the Gemini API and timestamps every model call. The run directory gets manifest.json,
results.jsonl and report.html.
"""
import argparse
from dataclasses import dataclass, field
from datetime import datetime
import importlib.metadata
import importlib.util
import json
import os
from pathlib import Path
import platform
import shutil
import signal
import subprocess
import sys
from tempfile import TemporaryDirectory
from threading import Thread, Timer
from time import perf_counter

from gateway import Exchange, Gateway
import massive
import report
from stats import union_length

ROOT = Path(__file__).resolve().parent
REPO = ROOT.parent
WORKFLOWS = ROOT / "workflows"
DEFAULT_MHL = REPO / "src" / "mhl-runtime" / "dist" / "mhl"
OFFICIAL_LIST = REPO / "src" / "mhl-runtime" / "internal" / "extension" / "official" / "extensions.json"
EXTENSIONS = ROOT / ".mhl" / "benchmark-extensions"
MODELS = ("gemini-3.5-flash-lite", "gemini-3.1-flash-lite")
SUITES = ("overhead", "scaling", "resume", "quality")
OFFLINE = ("overhead", "scaling", "resume")
FAULTS = ("intent", "done")
PROCESS_TIMEOUT_S = 90
INJECTED = "injected benchmark failure"

MODEL_DECLARATION = """extension model Gemini from "mhl.model.google" {
    api_key: "local-benchmark-gateway"
    model: env("BENCH_MODEL", sensitive: false)
    base_url: env("BENCH_GATEWAY", sensitive: false)
    effort: "minimal"
    max_tokens: 128
    max_turns: 1
}"""


@dataclass(frozen=True)
class Variant:
    key: str
    engine: str  # "mhl" | "langgraph"
    label: str
    agent_cache: bool = False


MHL = Variant("mhl", "mhl", "MHL")
MHL_CACHE = Variant("mhl-cache", "mhl", "MHL + cache de agente", agent_cache=True)
LANGGRAPH = Variant("langgraph", "langgraph", "LangGraph")
VARIANTS = {v.key: v for v in (MHL, MHL_CACHE, LANGGRAPH)}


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


@dataclass
class Process:
    t0: float
    t1: float
    exit_code: int
    stdout: str
    stderr: str
    cpu_ms: float
    max_rss_mb: float
    output: dict = field(default_factory=dict)


class RunError(Exception):
    pass


# --- processes ---------------------------------------------------------------------------

def kill_group(pid: int) -> None:
    try:
        os.killpg(pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass


def run_process(command: list[str], cwd: str, env: dict) -> Process:
    """Runs one workflow process to completion: wall time, CPU of the whole tree, peak RSS.

    os.wait4 reports the CPU time of the process plus every descendant it waited for (the MHL
    extension process included) and the peak RSS of the largest process in that tree.
    """
    t0 = perf_counter()
    proc = subprocess.Popen(command, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
    streams = {}

    def drain(name, pipe):
        streams[name] = pipe.read()
        pipe.close()

    readers = [Thread(target=drain, args=("out", proc.stdout)),
               Thread(target=drain, args=("err", proc.stderr))]
    for reader in readers:
        reader.start()
    expired = []
    timer = Timer(PROCESS_TIMEOUT_S, lambda: (expired.append(True), kill_group(proc.pid)))
    timer.start()
    try:
        _, status, usage = os.wait4(proc.pid, 0)
    except BaseException:  # Ctrl-C: the workflow runs in its own session and would outlive us
        kill_group(proc.pid)
        proc.wait()
        raise
    finally:
        timer.cancel()
    t1 = perf_counter()
    proc.returncode = os.waitstatus_to_exitcode(status)
    kill_group(proc.pid)  # anything the workflow left running
    for reader in readers:
        reader.join()
    if expired:
        raise TimeoutError(f"process exceeded {PROCESS_TIMEOUT_S}s")
    stdout = streams["out"].decode(errors="replace")
    try:
        output = json.loads(stdout)
    except ValueError:
        output = {}
    rss_unit = 1e6 if sys.platform == "darwin" else 1e3  # bytes on macOS, KiB on Linux
    return Process(t0, t1, proc.returncode, stdout, streams["err"].decode(errors="replace"),
                   (usage.ru_utime + usage.ru_stime) * 1000, usage.ru_maxrss / rss_unit, output)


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
              "cpu_ms": round(process.cpu_ms, 2), "max_rss_mb": round(process.max_rss_mb, 1),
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

def chain_source(steps: int, kind: str) -> str:
    lines = [f"// Cadeia de {steps} passo(s) sequencial(is), gerada pelo benchmark (kind: {kind}).", ""]
    if kind == "agent":
        lines += [MODEL_DECLARATION, "", "agent Worker {", "    engine: Gemini", "    timeout: 60s", "}", ""]
    lines += ["workflow Chain {", "    input topic: string", "    var trail = []"]
    for index in range(1, steps + 1):
        value = f'Worker.run(prompt: "passo {index}: " + topic)' if kind == "agent" else f'"{index}"'
        lines.append(f"    step S{index} {{ trail.append({value}) }}")
    lines += ["}", ""]
    return "\n".join(lines)


class Context:
    def __init__(self, args, gateway: Gateway, run_dir: Path, schemas: dict):
        self.args = args
        self.mhl = args.mhl
        self.gateway = gateway
        self.run_dir = run_dir
        self.env = {k: v for k, v in os.environ.items()
                    if k not in ("GEMINI_API_KEY", "GOOGLE_API_KEY", "MHL_TELEMETRY", "TRACEPARENT")}
        self.env.update(BENCH_GATEWAY=gateway.url, BENCH_MODEL=gateway.model,
                        MHL_BUNDLED_EXTENSIONS=str(EXTENSIONS), NO_PROXY="127.0.0.1,localhost",
                        no_proxy="127.0.0.1,localhost", LANGSMITH_TRACING="false",
                        LANGCHAIN_TRACING_V2="false")
        self.env.update({f"BENCH_{task.upper()}_SCHEMA": json.dumps(schema)
                         for task, schema in schemas.items()})

    def chain_file(self, steps: int, kind: str) -> Path:
        path = self.run_dir / "workflows" / f"chain-{kind}-{steps}.mh"
        if not path.exists():
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(chain_source(steps, kind), encoding="utf-8")
        return path

    def command(self, job: Job, inputs: dict) -> list[str]:
        if job.variant.engine == "mhl":
            source = WORKFLOWS / "classify.mh" if job.workload == "classify" else self.chain_file(job.steps, job.kind)
            command = [str(self.mhl), "run", str(source), "--format", "json",
                       "--state-dir", "state", "--session", "bench"]
            if not job.variant.agent_cache:
                command.append("--no-cache")
            for name, value in inputs.items():
                command += ["--input", f"{name}={value}"]
            return command
        if job.workload == "classify":
            return [sys.executable, str(WORKFLOWS / "classify_langgraph.py"), json.dumps(inputs)]
        return [sys.executable, str(WORKFLOWS / "chain_langgraph.py"), str(job.steps), job.kind,
                json.dumps(inputs)]


def execute(ctx: Context, job: Job) -> dict:
    """One execution: a single process, or the failing process plus the one that resumes it."""
    if job.workload == "classify":
        prompts = {task: massive.prompt(task, job.case["utt"]) for task in massive.TASKS}
        answers = {text: (task, job.case[task]) for task, text in prompts.items()}
        inputs = {f"{task}_prompt": text for task, text in prompts.items()}
    else:
        answers, inputs = {}, {"topic": "benchmark"}
    exchange = ctx.gateway.begin(Exchange(job.backend, job.latency_ms / 1000, answers,
                                          accept_any=job.workload == "chain"))
    command = ctx.command(job, inputs)
    row = {"suite": job.suite, "variant": job.variant.key, "engine": job.variant.engine,
           "workload": job.workload, "backend": job.backend, "latency_ms": job.latency_ms,
           "case_id": job.case["id"] if job.case else None, "fault": job.fault,
           "steps": job.steps, "kind": job.kind, "rep": job.rep}
    processes, starts = [], {}
    try:
        with TemporaryDirectory(prefix="mhl-bench-") as cwd:
            if job.fault != "none":
                first = run_process(command, cwd, {**ctx.env, "BENCH_FAULT": job.fault})
                starts["initial"] = first.t0
                processes.append(process_record("initial", first, exchange.calls))
                if first.exit_code == 0 or INJECTED not in detail(first) + first.stdout:
                    raise RunError(f"the injected failure did not happen: {detail(first)}")
                expected = ["scenario"] if job.fault == "intent" else ["intent", "scenario"]
                if sorted(c["task"] for c in exchange.calls if c["status"] == 200) != expected:
                    raise RunError("the failing process did not make the expected model calls")
                exchange.phase = "resume"
                command = command + ["--resume"]
            final = run_process(command, cwd, {**ctx.env, "BENCH_FAULT": "none"})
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


def plan(args, cases) -> list[Job]:
    jobs = []
    latency = args.sim_latency_ms
    if "overhead" in args.suites:
        for index, case in enumerate(cases[:args.runs]):
            for variant in rotated([MHL, LANGGRAPH], index):
                jobs.append(Job("overhead", variant, "classify", latency_ms=latency, case=case, rep=index))
    if "scaling" in args.suites:
        cells = [(kind, steps) for kind in ("plain", "agent") for steps in args.steps]
        for rep in range(args.reps):
            for index, (kind, steps) in enumerate(cells):
                for variant in rotated([MHL, LANGGRAPH], rep + index):
                    jobs.append(Job("scaling", variant, "chain", steps=steps, kind=kind, rep=rep))
    if "resume" in args.suites:
        for rep in range(args.reps):
            for fault in FAULTS:
                for variant in rotated([MHL, MHL_CACHE, LANGGRAPH], rep):
                    jobs.append(Job("resume", variant, "classify", latency_ms=latency,
                                    case=cases[rep % len(cases)], fault=fault, rep=rep))
    if "quality" in args.suites:
        for index, case in enumerate(cases[:args.quality_cases]):
            for variant in rotated([MHL, LANGGRAPH], index):
                jobs.append(Job("quality", variant, "classify", backend="gemini", case=case, rep=index))
    return jobs


# --- setup -------------------------------------------------------------------------------

def check_setup(args) -> None:
    if not (args.mhl.is_file() and os.access(args.mhl, os.X_OK)):
        sys.exit(f"mhl não encontrado em {args.mhl}: rode (cd src/mhl-runtime && make build) "
                 "ou passe --mhl <caminho>")
    if importlib.util.find_spec("langgraph") is None:
        sys.exit("LangGraph não está instalado neste Python: rode com .venv/bin/python (veja README.md)")
    if "quality" in args.suites and not os.environ.get("GEMINI_API_KEY"):
        sys.exit("a suíte quality chama a API do Gemini: defina GEMINI_API_KEY no ambiente")
    lock = EXTENSIONS / "extensions.lock"
    if not lock.exists() or "mhl.model.google" not in lock.read_text():
        print("empacotando mhl.model.google em .mhl/benchmark-extensions …", file=sys.stderr, flush=True)
        subprocess.run([str(args.mhl), "extension", "bundle", str(OFFICIAL_LIST), "--out", str(EXTENSIONS),
                        "--only", "mhl.model.google"], check=True)
    massive.ensure_archive(args.archive)


def command_output(command: list[str]) -> str | None:
    try:
        return subprocess.run(command, capture_output=True, text=True, timeout=10).stdout.strip() or None
    except (OSError, subprocess.SubprocessError):
        return None


def cpu_name() -> str:
    if sys.platform == "darwin":
        return command_output(["sysctl", "-n", "machdep.cpu.brand_string"]) or platform.machine()
    try:
        for line in Path("/proc/cpuinfo").read_text().splitlines():
            if line.startswith("model name"):
                return line.split(":", 1)[1].strip()
    except OSError:
        pass
    return platform.processor() or platform.machine()


def environment(args) -> dict:
    def version(package):
        try:
            return importlib.metadata.version(package)
        except importlib.metadata.PackageNotFoundError:
            return None

    try:
        lock = json.loads((EXTENSIONS / "extensions.lock").read_text())
        google = lock["extensions"]["mhl.model.google"]["version"]
    except (OSError, KeyError, ValueError):
        google = None
    commit = command_output(["git", "-C", str(REPO), "rev-parse", "--short", "HEAD"])
    dirty = command_output(["git", "-C", str(REPO), "status", "--porcelain", "--untracked-files=no"])
    return {"mhl": command_output([str(args.mhl), "version"]), "mhl_path": str(args.mhl),
            "mhl_model_google": google, "python": platform.python_version(),
            "langgraph": version("langgraph"), "langgraph_checkpoint_sqlite": version("langgraph-checkpoint-sqlite"),
            "os": f"{platform.system()} {platform.release()}", "machine": platform.machine(),
            "cpu": cpu_name(), "cores": os.cpu_count(),
            "repo_commit": f"{commit}{'-dirty' if dirty else ''}" if commit else None}


def warm_up(ctx: Context, cases, count: int) -> None:
    """Untimed runs that load binaries, Python packages and the extension into the OS cache.

    They double as a preflight: a broken setup fails here, before anything is measured.
    """
    for index in range(count):
        for variant in (MHL, LANGGRAPH):
            row = execute(ctx, Job("warmup", variant, "classify", case=cases[index % len(cases)]))
            if row["status"] != "ok":
                sys.exit(f"aquecimento falhou para {variant.label}: {row.get('error')}")


# --- main --------------------------------------------------------------------------------

def parse_args(argv=None):
    parser = argparse.ArgumentParser(description="MHL × LangGraph: overhead, escala, retomada e qualidade.",
                                     formatter_class=argparse.ArgumentDefaultsHelpFormatter)
    parser.add_argument("--mhl", type=Path, default=DEFAULT_MHL, help="binário mhl")
    parser.add_argument("--suites", default="offline",
                        help="lista separada por vírgulas de overhead,scaling,resume,quality; "
                             "'offline' = as três primeiras (sem custo), 'all' = as quatro")
    parser.add_argument("--runs", type=int, default=20, help="overhead: execuções por orquestrador")
    parser.add_argument("--reps", type=int, default=5, help="scaling e resume: repetições por célula")
    parser.add_argument("--steps", default="1,8,32", help="scaling: tamanhos da cadeia")
    parser.add_argument("--sim-latency-ms", type=float, default=300,
                        help="overhead e resume: latência do modelo simulado")
    parser.add_argument("--quality-cases", type=int, default=40, help="quality: frases do MASSIVE")
    parser.add_argument("--max-calls", type=int, default=0,
                        help="quality: teto de chamadas à API do Gemini (0 = 4 × quality-cases)")
    parser.add_argument("--model", choices=MODELS, default=MODELS[0])
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--locale", default="pt-PT")
    parser.add_argument("--warmup", type=int, default=2, help="execuções descartadas por orquestrador")
    parser.add_argument("--archive", type=Path, default=ROOT / "massive-1.1.tar.gz")
    parser.add_argument("--output-dir", type=Path, help="padrão: runs/<data-hora>")
    parser.add_argument("--open", action="store_true", help="abre o relatório no navegador ao final")
    args = parser.parse_args(argv)
    names = {"offline": list(OFFLINE), "all": list(SUITES)}.get(args.suites, args.suites.split(","))
    unknown = [name for name in names if name not in SUITES]
    if unknown:
        parser.error(f"suíte desconhecida: {', '.join(unknown)}")
    args.suites = [name for name in SUITES if name in names]
    args.steps = sorted({int(value) for value in args.steps.split(",")})
    if min(args.steps) < 1 or len(args.steps) < 2:
        parser.error("--steps precisa de ao menos dois tamanhos ≥ 1")
    if min(args.runs, args.reps, args.quality_cases) < 1:
        parser.error("--runs, --reps e --quality-cases precisam ser ≥ 1")
    args.max_calls = args.max_calls or 4 * args.quality_cases
    args.mhl = args.mhl.resolve()
    return args


def main(argv=None) -> int:
    args = parse_args(argv)
    check_setup(args)
    count = max(args.runs, args.reps, args.quality_cases if "quality" in args.suites else 0, args.warmup, 2)
    cases, labels, digest = massive.load(args.archive, args.locale, args.seed, count)
    schemas = {task: massive.schema(labels[task]) for task in massive.TASKS}
    started = datetime.now().astimezone()
    run_dir = (args.output_dir or ROOT / "runs" / started.strftime("%Y%m%d-%H%M%S")).resolve()
    (run_dir / "workflows").mkdir(parents=True, exist_ok=True)
    for source in WORKFLOWS.iterdir():
        if source.suffix in (".mh", ".py"):
            shutil.copyfile(source, run_dir / "workflows" / source.name)
    jobs = plan(args, cases)
    manifest = {
        "schema": 2, "started_at": started.isoformat(timespec="seconds"), "suites": args.suites,
        "config": {"seed": args.seed, "runs": args.runs, "reps": args.reps, "steps": args.steps,
                   "sim_latency_ms": args.sim_latency_ms, "quality_cases": args.quality_cases,
                   "max_calls": args.max_calls, "model": args.model, "warmup": args.warmup,
                   "process_timeout_s": PROCESS_TIMEOUT_S, "planned_executions": len(jobs)},
        "dataset": {"name": "MASSIVE 1.1", "locale": args.locale, "partition": "test",
                    "locale_sha256": digest, "labels": {t: len(v) for t, v in labels.items()},
                    "cases": cases},
        "environment": environment(args),
        "variants": {v.key: {"engine": v.engine, "label": v.label, "agent_cache": v.agent_cache}
                     for v in VARIANTS.values()},
    }
    write_json(run_dir / "manifest.json", manifest)
    print(f"{len(jobs)} execuções planejadas em {run_dir}", file=sys.stderr)
    if "quality" not in args.suites and os.environ.get("GEMINI_API_KEY"):
        print("dica: --suites all inclui a suíte quality (Gemini real, consome tokens)", file=sys.stderr)

    gateway = Gateway(args.model, os.environ.get("GEMINI_API_KEY"), args.max_calls, schemas)
    interrupted = False
    with gateway, (run_dir / "results.jsonl").open("w", encoding="utf-8") as results:
        ctx = Context(args, gateway, run_dir, schemas)
        if args.warmup:
            print(f"aquecendo ({args.warmup}× por orquestrador) …", file=sys.stderr, flush=True)
            warm_up(ctx, cases, args.warmup)
        try:
            for index, job in enumerate(jobs, 1):
                if job.suite == "quality" and gateway.budget_exhausted:
                    print("orçamento de chamadas ao Gemini esgotado: quality interrompida", file=sys.stderr)
                    break
                row = execute(ctx, job)
                results.write(json.dumps(row, ensure_ascii=False) + "\n")
                results.flush()
                progress(index, len(jobs), job, row)
        except KeyboardInterrupt:
            interrupted = True
            print("\ninterrompido: o relatório usa as execuções concluídas", file=sys.stderr)

    finished = datetime.now().astimezone()
    manifest.update(finished_at=finished.isoformat(timespec="seconds"),
                    duration_s=round((finished - started).total_seconds(), 1), interrupted=interrupted,
                    gemini_api_calls=gateway.api_calls)
    write_json(run_dir / "manifest.json", manifest)
    page = report.write(run_dir)
    link_latest(run_dir)
    print("\n" + report.console_summary(run_dir))
    print(f"\nrelatório: {page}")
    if args.open:
        subprocess.run(["open" if sys.platform == "darwin" else "xdg-open", str(page)], check=False)
    return 130 if interrupted else 0


def progress(index: int, total: int, job: Job, row: dict) -> None:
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

"""The concurrency suite: each orchestrator's MCP server under N concurrent clients, and N
concurrent cold runs of each.

One job is one concurrency level N, one variant and one repetition:

- mhl-serve: a fresh `mhl serve mcp --http`, in a cgroup of its own and on the workload CPUs. N
  client threads each open an MCP session (`initialize`) on a keep-alive connection and call the
  Classify tool over and over: a closed loop, where a client sends its next request as soon as the
  last one answers. The server starts the model extension once and every run shares it.
- langgraph-serve: the same, against workflows/classify_langgraph_mcp.py, the LangGraph graph
  behind the official MCP SDK (stateless, JSON responses) under uvicorn with one worker process per
  workload CPU (--langgraph-workers). LangGraph ships no MCP server: this is the benchmark's own.
- the other engines' servers: the same, each as engines.py starts it (the pure-Python one like
  LangGraph's, without the graph; Agent Framework's on the official MCP SDK for C#, in one process).
- mhl, langgraph and the other cold variants: N client threads each start the workflow's process over
  and over (`mhl run classify.mh`, `python classify_langgraph.py`), each run a fresh process in a
  fresh directory, as in the other suites. Every process of the level runs in one shared cgroup, so
  its memory peak is what the N concurrent runs hold together.

A level has a warm-up of W seconds that is not measured, then a window of D seconds. Where the runs
are slow both stretch, by one rule for every variant: the window opens once every client has finished
its first request, and lasts at least WAVES times the median latency of those. The clients start
together, so a saturated CPU finishes their runs in waves, and a window shorter than a wave would
count none of it or all of it. Each row records the warm-up and the window it had. Throughput
counts the requests that finished inside the window. The latency sample is every request that
started inside it, each one waited for. Every request sends prompts of its own, tagged with its
number, so the gateway knows which request each model call belongs to: a request's orchestration
time is its latency minus the time its model calls took (their union: the two branches overlap).

The harness (the client threads and the gateway) runs on its own CPU. The share of that CPU it
used is recorded, because a saturated client would show up as latency.

The `live` suite runs the servers' levels again with the real model behind the gateway (never the
cold variants). What a simulated model cannot show is recorded there: each request's model time
(it varies, and the API may throttle), the tokens the level spent, and whether each answer is the
one the model gave to that very request (`faithful`: under load, a server must not hand a client
another request's labels). A level also ends when the run's budget of model calls does.
"""
from collections import Counter, defaultdict
from dataclasses import dataclass
import http.client
from itertools import count
import json
import os
from pathlib import Path
import signal
import socket
import subprocess
from tempfile import TemporaryDirectory
from threading import Event, Semaphore, Thread, Timer
from time import perf_counter, process_time, sleep

from cgroups import Meter
from engines import ENGINES
from gateway import Exchange
import massive
from stats import median, union_length

WORKFLOWS = Path(__file__).resolve().parent / "workflows"
TOOL = "Classify"
PROTOCOL = "2025-06-18"
REQUEST_TIMEOUT_S = 180  # 64 cold runs of a slow engine on 3 CPUs take about a minute each
READY_TIMEOUT_S = 30
STOP_TIMEOUT_S = 10
SAMPLE_EVERY_S = 0.2
WAVES = 3


class RequestError(Exception):
    pass


def kill_group(pid: int) -> None:
    try:
        os.killpg(pid, signal.SIGKILL)
    except (ProcessLookupError, PermissionError):
        pass


# --- the MCP client ------------------------------------------------------------------------

def event_data(body: bytes) -> bytes:
    """The data of the last event of an SSE body: the JSON-RPC response of a POST's stream."""
    events = [event for event in body.replace(b"\r\n", b"\n").split(b"\n\n") if b"data:" in event]
    lines = events[-1].split(b"\n") if events else []
    return b"\n".join(line[5:].removeprefix(b" ") for line in lines if line.startswith(b"data:"))


class McpClient:
    """A minimal MCP client over Streamable HTTP: one session on one keep-alive connection, reopened
    after a transport error. A server may answer a POST with JSON or with an event stream that ends
    after the response (the C# SDK does); the client reads both, as the protocol requires."""

    def __init__(self, port: int):
        self.port = port
        self.conn = None
        self.session = None
        self.ids = count(1)

    def close(self) -> None:
        if self.conn is not None:
            self.conn.close()
            self.conn = None

    def post(self, method: str, params=None, notify: bool = False):
        message = {"jsonrpc": "2.0", "method": method}
        if params is not None:
            message["params"] = params
        if not notify:
            message["id"] = next(self.ids)
        headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
        if method != "initialize":
            headers["MCP-Protocol-Version"] = PROTOCOL
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        try:
            if self.conn is None:
                self.conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=REQUEST_TIMEOUT_S)
            self.conn.request("POST", "/mcp", json.dumps(message).encode(), headers)
            response = self.conn.getresponse()
            body = response.read()
        except (OSError, http.client.HTTPException) as error:
            self.close()
            raise RequestError(f"{type(error).__name__}: {error}") from None
        if method == "initialize":  # a stateless server (all but MHL's) answers without a session
            self.session = response.getheader("Mcp-Session-Id")
        if notify:
            return None
        if response.status != 200:
            raise RequestError(f"HTTP {response.status}: {body[:200].decode(errors='replace')}")
        try:
            reply = json.loads(event_data(body) if response.getheader("Content-Type", "").startswith(
                "text/event-stream") else body)
        except ValueError:
            raise RequestError(f"not JSON: {body[:200].decode(errors='replace')}") from None
        if reply.get("error"):
            raise RequestError(f"JSON-RPC {reply['error'].get('code')}: {reply['error'].get('message')}")
        return reply.get("result") or {}

    def initialize(self) -> None:
        self.post("initialize", {"protocolVersion": PROTOCOL, "capabilities": {},
                                 "clientInfo": {"name": "mhl-bench", "version": "1"}})
        self.post("notifications/initialized", notify=True)

    def tools(self) -> list[str]:
        return [tool.get("name") for tool in self.post("tools/list", {}).get("tools", [])]

    def classify(self, arguments: dict) -> dict:
        result = self.post("tools/call", {"name": TOOL, "arguments": arguments})
        if result.get("isError"):
            text = "".join(part.get("text", "") for part in result.get("content", []))
            raise RequestError(f"tool error: {text[:300]}")
        return result.get("structuredContent") or {}


# --- the server ----------------------------------------------------------------------------

def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


class Server:
    """One engine's MCP server, started fresh for a level and stopped at its end."""

    def __init__(self, ctx, base: Path, engine: str):
        self.port = free_port()
        tmp = base / "tmp"
        tmp.mkdir()
        self.cgroup = ctx.launch.meter.new() if ctx.launch.meter else None
        command = ENGINES[engine].server(ctx, base, self.port)
        command = ctx.launch.prefix(self.cgroup) + command
        # mhl's tools/call runs each workflow in a temporary directory of its own: TMPDIR keeps it
        # on the work dir, where the cold runs keep their state (Agent Framework's server does the
        # same). The Python servers keep their SQLite checkpoints in their working directory, on
        # the same disk.
        env = {**ctx.env, **ENGINES[engine].environment(), "BENCH_FAULT": "none", "BENCH_NODE_CACHE": "0", "TMPDIR": str(tmp),
               "PYTHONPATH": str(WORKFLOWS)}
        self.log_path = base / "server.log"
        self.log = self.log_path.open("wb")
        self.started = perf_counter()
        try:
            self.proc = subprocess.Popen(command, cwd=base, env=env, stdin=subprocess.DEVNULL, stdout=self.log,
                                         stderr=subprocess.STDOUT, start_new_session=True)
        except OSError as error:
            self.log.close()
            if self.cgroup:
                Meter.remove(self.cgroup)
            raise RequestError(f"the {engine} server did not start: {error}") from None
        self.ready_ms = None

    def wait_ready(self) -> None:
        deadline = perf_counter() + READY_TIMEOUT_S
        while perf_counter() < deadline:
            if self.proc.poll() is not None:
                raise RequestError(f"the server exited ({self.proc.returncode}): {self.tail()}")
            try:
                conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=1)
                conn.request("GET", "/readyz")
                status = conn.getresponse().status
                conn.close()
                if status == 200:
                    self.ready_ms = (perf_counter() - self.started) * 1000
                    return
            except OSError:
                pass
            sleep(0.02)
        raise RequestError(f"the server was not ready after {READY_TIMEOUT_S}s: {self.tail()}")

    def tail(self) -> str:
        self.log.flush()
        try:
            lines = self.log_path.read_text(errors="replace").strip().splitlines()
        except OSError:
            return ""
        return " | ".join(lines[-3:])[:400]

    def stop(self) -> None:
        if self.proc.poll() is None:
            self.proc.send_signal(signal.SIGTERM)
            try:
                self.proc.wait(timeout=STOP_TIMEOUT_S)
            except subprocess.TimeoutExpired:
                pass
        if self.cgroup:
            Meter.remove(self.cgroup)
        kill_group(self.proc.pid)
        self.proc.wait()
        self.log.close()


# --- memory and CPU ------------------------------------------------------------------------

class CgroupUsage:
    """The level's cgroup: the server and its extension, or every cold run of the level."""
    method = "cgroup"

    def __init__(self, path: Path):
        self.path = path

    def memory(self):
        current, anon, _ = Meter.sample(self.path)
        return current, anon

    def cpu_ms(self):
        return Meter.sample(self.path)[2]

    def peak_mb(self):
        return Meter.read(self.path)[0]


def cputime(text: str) -> float:
    """ps's TIME column ("1:02.35" on macOS, "00:01:02" on Linux) in seconds."""
    days, _, clock = text.rpartition("-")
    seconds = 0.0
    for part in clock.split(":"):
        seconds = seconds * 60 + float(part)
    return seconds + (int(days) * 86400 if days else 0)


def ps_tree(root: int, include_root: bool) -> tuple[float, float]:
    """(RSS in MB, CPU in ms) of root's descendants (and root, if asked), from ps: where there
    is no cgroup (macOS). The ps process itself is left out."""
    proc = subprocess.Popen(["ps", "-A", "-o", "pid=,ppid=,rss=,time="], stdout=subprocess.PIPE, text=True)
    out, _ = proc.communicate()
    info, children = {}, defaultdict(list)
    for line in out.splitlines():
        parts = line.split()
        if len(parts) < 4 or int(parts[0]) == proc.pid:
            continue
        pid, ppid = int(parts[0]), int(parts[1])
        info[pid] = (int(parts[2]), cputime(parts[3]))
        children[ppid].append(pid)
    found, stack = [], [root]
    while stack:
        pid = stack.pop()
        if pid != root or include_root:
            found.append(pid)
        stack.extend(children.get(pid, []))
    rss = sum(info[pid][0] for pid in found if pid in info) * 1024 / 1e6
    cpu = sum(info[pid][1] for pid in found if pid in info) * 1000
    return rss, cpu


class PsUsage:
    """No cgroup: the process tree under root, sampled with ps. Its peak is the largest sample."""
    method = "ps"

    def __init__(self, root: int, include_root: bool):
        self.root, self.include_root = root, include_root

    def memory(self):
        return ps_tree(self.root, self.include_root)[0], None

    def cpu_ms(self):
        return ps_tree(self.root, self.include_root)[1]

    def peak_mb(self):
        return None


class Sampler(Thread):
    """Reads the level's memory every SAMPLE_EVERY_S: (time, MB, anonymous MB or None)."""

    def __init__(self, usage):
        super().__init__(daemon=True)
        self.usage = usage
        self.samples = []
        self.done = Event()

    def run(self) -> None:
        while not self.done.is_set():
            try:
                memory, anon = self.usage.memory()
                self.samples.append((perf_counter(), memory, anon))
            except (OSError, ValueError, IndexError):
                pass
            self.done.wait(SAMPLE_EVERY_S)

    def stop(self) -> None:
        self.done.set()
        self.join()


# --- one request ---------------------------------------------------------------------------

def cold_request(ctx, engine: str, command: list[str], cgroup: Path | None, work_dir) -> tuple[dict, float]:
    """One `mhl run` in a fresh directory: (the workflow's variables, its CPU time by wait4)."""
    with TemporaryDirectory(prefix="mhl-bench-", dir=work_dir) as cwd:
        log = Path(cwd) / "stderr.log"
        with log.open("wb") as stderr:
            proc = subprocess.Popen(ctx.launch.prefix(cgroup) + command, cwd=cwd,
                                    env={**ctx.env, **ENGINES[engine].environment(), "BENCH_FAULT": "none",
                                         "BENCH_NODE_CACHE": "0"},
                                    stdin=subprocess.DEVNULL,
                                    stdout=subprocess.PIPE, stderr=stderr, start_new_session=True)
            timer = Timer(REQUEST_TIMEOUT_S, kill_group, (proc.pid,))
            timer.start()
            try:
                stdout = proc.stdout.read()
                _, status, usage = os.wait4(proc.pid, 0)
            finally:
                timer.cancel()
                proc.stdout.close()
            proc.returncode = os.waitstatus_to_exitcode(status)
            kill_group(proc.pid)  # anything the run left behind
        try:
            output = json.loads(stdout)
        except ValueError:
            output = {}
        if proc.returncode != 0 or not output.get("ok"):
            text = output.get("error") or log.read_text(errors="replace").strip() or "no output"
            raise RequestError(f"exit {proc.returncode}: {text.splitlines()[-1][:300]}")
    return output.get("vars") or {}, (usage.ru_utime + usage.ru_stime) * 1000


@dataclass
class Record:
    number: int
    start: float
    end: float
    error: str | None
    correct: bool
    cpu_ms: float | None = None
    values: dict | None = None  # what the request answered, to compare with what the model said


def wait_until(moment: float) -> None:
    while (left := moment - perf_counter()) > 0:
        sleep(min(left, 0.1))  # short steps: Ctrl-C stays responsive


def faithful(values: dict, calls: list[dict]) -> bool:
    """Whether a request answered, for every task, the label the model gave to its own call."""
    said = {call["task"]: call.get("label") for call in calls if call["status"] == 200}
    return all(task in said and values.get(task) == said[task] for task in massive.TASKS)


def window_for(window: float, first_latencies: list[float]) -> float:
    """The level's window: the one asked for, or WAVES times the first requests' median latency."""
    return max(window, WAVES * median(first_latencies)) if first_latencies else window


# --- one level -----------------------------------------------------------------------------

def run_level(ctx, job, cases: list[dict]) -> dict:
    """One concurrency level of one variant: a row of results.jsonl."""
    n, args = job.concurrency, ctx.args
    serving = job.variant.key.endswith("-serve")
    live = job.suite == "live"
    warmup_s, window_s = ((args.live_warmup, args.live_window) if live
                          else (args.concurrency_warmup, args.concurrency_window))
    row = {"suite": job.suite, "variant": job.variant.key, "engine": job.variant.engine,
           "workload": job.workload, "backend": job.backend, "latency_ms": job.latency_ms,
           "mode": "serve" if serving else "cold", "concurrency": n, "rep": job.rep,
           "warmup_s": warmup_s, "window_s": window_s}
    exchange = ctx.gateway.begin(Exchange(job.backend, job.latency_ms / 1000, {}))
    tag = f"{job.variant.key}-{n}-{job.rep}"
    records, numbers, stop = [], count(), Event()
    firsts, settled = [], Semaphore(0)  # each client's first latency, and a release when it has finished
    server = cgroup = sampler = None
    with TemporaryDirectory(prefix="mhl-bench-conc-", dir=args.work_dir) as base:
        base = Path(base)
        try:
            if serving:
                server = Server(ctx, base, job.variant.engine)
                server.wait_ready()
                probe = McpClient(server.port)
                probe.initialize()
                tools = probe.tools()
                probe.close()
                if TOOL not in tools:
                    raise RequestError(f"the server lists no {TOOL} tool: {tools}")
                usage = CgroupUsage(server.cgroup) if server.cgroup else PsUsage(server.proc.pid, True)
                row["server_ready_ms"] = round(server.ready_ms, 1)
            else:
                cgroup = ctx.launch.meter.new() if ctx.launch.meter else None
                usage = CgroupUsage(cgroup) if cgroup else PsUsage(os.getpid(), False)

            started = perf_counter()
            t1 = float("inf")  # until the window's end is known

            def worker() -> None:
                first = True
                client = McpClient(server.port) if serving else None
                if client:
                    try:
                        client.initialize()
                    except RequestError as error:
                        records.append(Record(-1, perf_counter(), perf_counter(), str(error), False))
                        settled.release()
                        return
                while not stop.is_set() and perf_counter() < t1 and not ctx.gateway.budget_exhausted:
                    number = next(numbers)
                    case = cases[number % len(cases)]
                    prompts = {task: f"{massive.prompt(task, case['utt'])} [{tag}-{number}]" for task in massive.TASKS}
                    for task, text in prompts.items():
                        exchange.answers[text] = (task, case[task])
                        exchange.owners[text] = number
                    arguments = {f"{task}_prompt": text for task, text in prompts.items()}
                    error, values, cpu = None, {}, None
                    start = perf_counter()
                    try:
                        if client:
                            values = client.classify(arguments)
                        else:
                            values, cpu = cold_request(ctx, job.variant.engine, ctx.command(job, arguments),
                                                       cgroup, args.work_dir)
                    except RequestError as failure:
                        error = str(failure)
                    end = perf_counter()
                    for text in prompts.values():
                        exchange.answers.pop(text, None)
                    correct = error is None and all(values.get(t) == case[t] for t in massive.TASKS)
                    records.append(Record(number, start, end, error, correct, cpu, values))
                    if first:
                        first = False
                        firsts.append(end - start)
                        settled.release()
                if client:
                    client.close()

            sampler = Sampler(usage)
            sampler.start()
            threads = [Thread(target=worker, daemon=True) for _ in range(n)]
            for thread in threads:
                thread.start()
            for _ in threads:
                settled.acquire(timeout=REQUEST_TIMEOUT_S + 30)
            wait_until(started + warmup_s)
            t0 = perf_counter()
            window = window_for(window_s, firsts)
            t1 = t0 + window
            row.update(warmup_s=round(t0 - started, 2), window_s=round(window, 2))
            cpu0, harness0 = usage.cpu_ms(), process_time()
            wait_until(t1)
            cpu1, harness1 = usage.cpu_ms(), process_time()
            for thread in threads:
                thread.join(REQUEST_TIMEOUT_S + 30)
            sampler.stop()
            peak = usage.peak_mb()
        except RequestError as error:
            stop.set()
            row.update(status="error", error=str(error))
            return row
        except BaseException:  # Ctrl-C: the workers stop at their next request
            stop.set()
            raise
        finally:
            if sampler and sampler.is_alive():
                sampler.stop()
            if server:
                server.stop()
            if cgroup:
                Meter.remove(cgroup)

    measured = [r for r in records if t0 <= r.start < t1]
    ok = [r for r in measured if r.error is None]
    completed = [r for r in records if r.error is None and t0 <= r.end <= t1]
    calls = defaultdict(list)
    for call in exchange.calls:
        if call.get("req") is not None:
            calls[call["req"]].append(call)
    latency, orchestration, model, per_request, kept = [], [], [], [], 0
    for r in ok:
        mine = calls.get(r.number, [])
        wall = (r.end - r.start) * 1000
        spent = union_length([(c["t_start"], c["t_end"]) for c in mine]) * 1000
        latency.append(round(wall, 1))
        orchestration.append(round(wall - spent, 1))
        model.append(spent)
        per_request.append(len(mine))
        kept += faithful(r.values or {}, mine)
    if usage.method == "cgroup" or serving:
        cpu = cpu1 - cpu0 if cpu0 is not None and cpu1 is not None else None
    else:  # cold runs without a cgroup: wait4 of each run that ended in the window
        cpu = sum(r.cpu_ms for r in completed if r.cpu_ms is not None)
    in_window = [s for s in sampler.samples if t0 <= s[0] <= t1]
    memories = [s[1] for s in sampler.samples]
    anon = [s[2] for s in in_window if s[2] is not None]
    errors = Counter(r.error for r in records if r.error)
    row.update(status="ok" if ok else "error",
               requests=len(measured), failed=len(measured) - len(ok), correct=sum(r.correct for r in ok),
               completed=len(completed), throughput_rps=round(len(completed) / window, 3),
               latency_ms=latency, orchestration_ms=orchestration,
               model_ms=round(median(model), 1) if model else None,
               model_calls=round(median(per_request), 1) if per_request else None,
               gateway_errors=sum(1 for c in exchange.calls if c["status"] != 200),
               mem_method=usage.method,
               mem_peak_mb=round(peak if peak is not None else max(memories), 1) if (peak or memories) else None,
               mem_window_mb=round(median([s[1] for s in in_window]), 1) if in_window else None,
               anon_window_mb=round(median(anon), 1) if anon else None,
               cpu_ms=None if cpu is None else round(cpu, 1),
               cpu_per_request_ms=round(cpu / len(completed), 2) if cpu is not None and completed else None,
               harness_cpu=round((harness1 - harness0) / window, 3),
               errors=[[text[:300], k] for text, k in errors.most_common(3)])
    if live:
        # The whole level's spend, warm-up included: it is what the level cost.
        answered = [c for c in exchange.calls if c["status"] == 200]
        refused = Counter(c.get("error") for c in exchange.calls if c["status"] != 200)
        row.update(model_request_ms=[round(v, 1) for v in model], faithful=kept,
                   model_calls_total=len(exchange.calls),
                   input_tokens=sum(c.get("input_tokens", 0) for c in answered),
                   output_tokens=sum(c.get("output_tokens", 0) for c in answered),
                   model_retries=sum(c.get("retries", 0) for c in answered),
                   model_errors=[[text, k] for text, k in refused.most_common(3)],
                   budget_exhausted=ctx.gateway.budget_exhausted)
    if not ok:
        row["error"] = next(iter(errors), "no request finished in the window")
    return row

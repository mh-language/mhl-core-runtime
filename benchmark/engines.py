"""The engines the benchmark compares: how each one runs the shared workflows.

An engine is one Engine subclass here plus its programs under workflows/. It says which variants it
has, how to start each workload as a process (command), how to start its MCP server (server), what it
needs before a run (prepare) and which versions the manifest records (versions). Every program does the
same work: the classification (two model calls in parallel, a join, a final step), a chain of K steps
and the classification behind MCP. The contract of a command:

- it runs in a fresh directory, keeps its checkpoints there and calls the model at BENCH_GATEWAY;
- it prints {"ok", "executed", "vars"} (or {"ok": false, "error"}) and exits 0, or 1 on a failure;
- BENCH_FAULT injects the failures (intent, kill, done) and a final --resume continues the run.

MHL is the reference: it always runs, and the report compares every other engine with it.
"""
from dataclasses import dataclass
from hashlib import sha256
import importlib.metadata
import importlib.util
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parent
WORKFLOWS = ROOT / "workflows"
BUILD = ROOT / ".build"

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
    engine: str  # an Engine's key
    label: str
    agent_cache: bool = False


class Engine:
    key = label = ""
    label_en = None  # when the label differs in English
    color = ""  # the report's, as a CSS color
    source = ""  # the classification workflow under workflows/, shown in the report
    cold: Variant  # a fresh process per run: every suite
    cached: Variant | None = None  # the same with the engine's answer cache: the resume suite
    served: Variant  # the MCP server: the concurrency suite

    @property
    def variants(self) -> list[Variant]:
        return [v for v in (self.cold, self.cached, self.served) if v]

    def prepare(self, args) -> None:
        """Checks (and builds) what the engine needs, or exits saying what is missing."""

    def command(self, ctx, job, inputs: dict) -> list[str]:
        """The process that runs job's workload once."""
        raise NotImplementedError

    def server(self, ctx, base: Path, port: int) -> list[str]:
        """The MCP server on 127.0.0.1:port, started in base: POST /mcp, the Classify tool, GET /readyz."""
        raise NotImplementedError

    def environment(self) -> dict[str, str]:
        """Variables only this engine's processes get, on top of the harness's own."""
        return {}

    def versions(self, args) -> dict[str, str | None]:
        """What the manifest records under environment.engines."""
        return {}


def output_of(command: list[str], cwd: Path | None = None) -> str | None:
    try:
        done = subprocess.run(command, capture_output=True, text=True, timeout=30, cwd=cwd)
    except (OSError, subprocess.SubprocessError):
        return None
    return done.stdout.strip() or None


def package_version(package: str) -> str | None:
    try:
        return importlib.metadata.version(package)
    except importlib.metadata.PackageNotFoundError:
        return None


# --- MHL -----------------------------------------------------------------------------------

def mhl_version(mhl: Path) -> str | None:
    """`mhl version` prints "mhl v3.5.1": the version without its "v"."""
    output = output_of([str(mhl), "version"])
    return output.split()[-1].lstrip("v") if output else None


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


class Mhl(Engine):
    key, label, color, source = "mhl", "MHL", "var(--series-1)", "classify.mh"
    cold = Variant("mhl", "mhl", "MHL")
    cached = Variant("mhl-cache", "mhl", "MHL + cache de agente", agent_cache=True)
    served = Variant("mhl-serve", "mhl", "MHL servidor MCP")

    def prepare(self, args) -> None:
        if not (args.mhl.is_file() and os.access(args.mhl, os.X_OK)):
            sys.exit(f"mhl não encontrado em {args.mhl}: rode (cd src/mhl-runtime && make build) "
                     "ou passe --mhl <caminho>")
        version = mhl_version(args.mhl)
        if args.expect_mhl_version and version != args.expect_mhl_version.lstrip("v"):
            sys.exit(f"o mhl em {args.mhl} é a versão {version}, não {args.expect_mhl_version}")
        if not args.official_list.is_file():
            sys.exit(f"lista oficial de extensões não encontrada: {args.official_list}")
        if args.extensions_dir is None:
            # One bundle per binary and platform: a bundle built for another one is never reused.
            target = f"{version}-{platform.system().lower()}-{platform.machine().lower()}"
            args.extensions_dir = ROOT / ".mhl" / f"extensions-{target}"
        args.extensions_dir = args.extensions_dir.resolve()
        # `mhl extension bundle` checks each package against the list's sha256 pin and reports
        # "up to date" when there is nothing to do, so it always runs.
        subprocess.run([str(args.mhl), "extension", "bundle", str(args.official_list), "--out",
                        str(args.extensions_dir), "--only", "mhl.model.google"], check=True, stdout=sys.stderr)
        doctor = subprocess.run([str(args.mhl), "extension", "doctor"], capture_output=True, text=True,
                                env={**os.environ, "MHL_BUNDLED_EXTENSIONS": str(args.extensions_dir)})
        if doctor.returncode != 0:
            sys.exit(f"mhl extension doctor falhou:\n{doctor.stdout}{doctor.stderr}")

    def chain_file(self, run_dir: Path, steps: int, kind: str) -> Path:
        path = run_dir / "workflows" / f"chain-{kind}-{steps}.mh"
        if not path.exists():
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(chain_source(steps, kind), encoding="utf-8")
        return path

    def command(self, ctx, job, inputs):
        source = (WORKFLOWS / "classify.mh" if job.workload == "classify"
                  else self.chain_file(ctx.run_dir, job.steps, job.kind))
        command = [str(ctx.mhl), "run", str(source), "--format", "json", "--state-dir", "state", "--session", "bench"]
        if not job.variant.agent_cache:
            command.append("--no-cache")
        for name, value in inputs.items():
            command += ["--input", f"{name}={value}"]
        return command

    def server(self, ctx, base, port):
        workflows = base / "workflows"  # the server loads every .mh in it: only the one measured
        workflows.mkdir()
        shutil.copyfile(WORKFLOWS / "classify.mh", workflows / "classify.mh")
        return [str(ctx.mhl), "serve", "mcp", "--http", "--addr", f"127.0.0.1:{port}", str(workflows)]

    def versions(self, args):
        return {"mhl": mhl_version(args.mhl)}


# --- Python: LangGraph, CrewAI and no framework at all ------------------------------------------------

class PythonEngine(Engine):
    """Scripts run by the harness's own interpreter (unless python names another), served over MCP by the
    official SDK under uvicorn."""
    python = sys.executable
    suffix = ""  # workflows/classify_<suffix>.py, chain_<suffix>.py and classify_<suffix>_mcp.py
    requires: tuple[str, ...] = ()

    def prepare(self, args) -> None:
        missing = [name for name in self.requires if importlib.util.find_spec(name) is None]
        if missing:
            sys.exit(f"{self.label}: {', '.join(missing)} não está instalado neste Python: rode com "
                     ".venv/bin/python (veja README.md)")

    def command(self, ctx, job, inputs):
        if job.workload == "classify":
            return [self.python, str(WORKFLOWS / f"classify_{self.suffix}.py"), json.dumps(inputs)]
        return [self.python, str(WORKFLOWS / f"chain_{self.suffix}.py"), str(job.steps), job.kind,
                json.dumps(inputs)]

    def server(self, ctx, base, port):
        return [self.python, "-m", "uvicorn", f"classify_{self.suffix}_mcp:app", "--app-dir", str(WORKFLOWS),
                "--host", "127.0.0.1", "--port", str(port), "--workers", str(ctx.args.langgraph_workers),
                "--no-access-log", "--log-level", "warning"]


class LangGraph(PythonEngine):
    key, label, color, source = "langgraph", "LangGraph", "var(--series-2)", "classify_langgraph.py"
    suffix, requires = "langgraph", ("langgraph", "mcp", "uvicorn")
    cold = Variant("langgraph", "langgraph", "LangGraph")
    cached = Variant("langgraph-cache", "langgraph", "LangGraph + cache de nó", agent_cache=True)
    served = Variant("langgraph-serve", "langgraph", "LangGraph servidor MCP")

    def versions(self, args):
        return {name: package_version(name) for name in ("langgraph", "langgraph-checkpoint-sqlite", "mcp", "uvicorn")}


class PurePython(PythonEngine):
    """The floor: the same workflow by hand, on the standard library and SQLite."""
    key, label, label_en = "python", "Python puro", "Plain Python"
    color, source = "var(--series-5, #4e5d04)", "classify_python.py"
    suffix, requires = "python", ("mcp", "uvicorn")
    cold = Variant("python", "python", "Python puro")
    served = Variant("python-serve", "python", "Python puro servidor MCP")

    def versions(self, args):
        return {"python": platform.python_version(), **{name: package_version(name) for name in ("mcp", "uvicorn")}}


class CrewAI(PythonEngine):
    """CrewAI Flows, its workflow API (a Flow, not a Crew of agents). It has an environment of its own,
    .venv-crewai: it requires mcp<2, and the other Python servers use 2."""
    key, label, color, source = "crewai", "CrewAI", "var(--series-8, #00a3a3)", "classify_crewai.py"
    suffix, requires = "crewai", ("crewai", "mcp", "uvicorn")
    cold = Variant("crewai", "crewai", "CrewAI")
    served = Variant("crewai-serve", "crewai", "CrewAI servidor MCP")
    python = str(ROOT / ".venv-crewai" / "bin" / "python")
    home = BUILD / "crewai-home"

    def prepare(self, args) -> None:
        if not all(self.versions(args).values()):
            sys.exit(f"{self.label}: o ambiente .venv-crewai não existe ou está incompleto (veja README.md)")
        # The same CPython as the other Python engines, or the comparison would include the interpreter.
        version = output_of([self.python, "-c", "import sys; print(sys.version)"])
        if version != sys.version:
            sys.exit(f"{self.label}: .venv-crewai usa outro Python ({version}); o harness roda em {sys.version}")
        self.home.mkdir(parents=True, exist_ok=True)

    def environment(self):
        # Nothing leaves the machine: CrewAI sends telemetry by default. It also writes a key and folders
        # named after the working directory under the user's home: it gets a home of its own, kept between
        # runs like a real user's, and one storage folder, since every run has a fresh working directory.
        return {"CREWAI_DISABLE_TELEMETRY": "true", "OTEL_SDK_DISABLED": "true", "CREWAI_TRACING_ENABLED": "false",
                "CREWAI_DISABLE_VERSION_CHECK": "true", "CREWAI_STORAGE_DIR": str(self.home / "storage"), "HOME": str(self.home)}

    def versions(self, args):
        code = ("import importlib.metadata as m, json\n"
                "have = {d.metadata['Name']: d.version for d in m.distributions()}\n"
                f"print(json.dumps({{name: have.get(name) for name in {self.requires!r}}}))")
        return json.loads(output_of([self.python, "-c", code]) or "null") or dict.fromkeys(self.requires)


# --- Microsoft Agent Framework (.NET) -----------------------------------------------------------

class AgentFramework(Engine):
    """Two .NET programs, published once per source digest into .build/ before anything is measured.
    This one uses ReadyToRun, an opt-in: the JIT stays, with precompiled code for the startup."""
    key, label, color = "agent-framework", "Agent Framework", "var(--series-6, #a13b85)"
    source = "agent_framework/Classify.cs"
    cold = Variant("agent-framework", "agent-framework", "Agent Framework")
    served = Variant("agent-framework-serve", "agent-framework", "Agent Framework servidor MCP")
    project = WORKFLOWS / "agent_framework"
    programs = {"cold": "bench-agent-framework", "server": "bench-agent-framework-mcp"}
    mode, lock, options = "ReadyToRun", "packages.lock.json", ()

    @staticmethod
    def rid() -> str:
        system = {"Darwin": "osx", "Linux": "linux"}.get(platform.system(), platform.system().lower())
        machine = {"x86_64": "x64", "amd64": "x64", "aarch64": "arm64"}.get(platform.machine().lower(),
                                                                          platform.machine().lower())
        return f"{system}-{machine}"

    def sources(self) -> list[Path]:
        return sorted(p for p in self.project.rglob("*") if p.suffix in (".cs", ".csproj", ".props", ".json")
                      and not {"bin", "obj"} & set(p.relative_to(self.project).parts))

    def build_dir(self) -> Path:
        digest = sha256()
        for path in self.sources():
            digest.update(str(path.relative_to(self.project)).encode() + b"\0" + path.read_bytes() + b"\0")
        return BUILD / f"{self.key}-{self.rid()}-{digest.hexdigest()[:12]}"

    def binary(self, program: str) -> Path:
        return self.build_dir() / "publish" / program / f"release_{self.rid()}" / self.programs[program]

    def prepare(self, args) -> None:
        self.paths = {program: self.binary(program) for program in self.programs}
        if all(path.is_file() for path in self.paths.values()):
            return
        if not shutil.which("dotnet"):
            sys.exit("Agent Framework: o SDK do .NET (10 ou mais novo) não está instalado: https://dot.net/download")
        print(f"compilando o {self.label} ({self.mode}, {self.rid()}) …", file=sys.stderr, flush=True)
        env = {**os.environ, "DOTNET_CLI_TELEMETRY_OPTOUT": "1", "DOTNET_NOLOGO": "1",
               "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT": "1"}  # the SDK runs without ICU (a bare Linux has none)
        for program in self.programs:
            # Locked mode: exactly the versions and hashes of packages.lock.json. No build server
            # stays behind to share the machine with the measurements.
            done = subprocess.run(["dotnet", "publish", str(self.project / program), "-c", "Release", "-r", self.rid(),
                                   "--artifacts-path", str(self.build_dir()), "--disable-build-servers",
                                   "-p:RestoreLockedMode=true", *self.options], capture_output=True, text=True, env=env)
            if done.returncode != 0:
                sys.exit(f"dotnet publish falhou ({program}):\n{done.stdout[-3000:]}{done.stderr[-1000:]}")
        for intermediate in ("bin", "obj"):  # hundreds of MB that only a rebuild would read
            shutil.rmtree(self.build_dir() / intermediate, ignore_errors=True)

    def command(self, ctx, job, inputs):
        workload = ["classify"] if job.workload == "classify" else ["chain", str(job.steps), job.kind]
        return [str(self.paths["cold"]), *workload, json.dumps(inputs)]

    def server(self, ctx, base, port):
        return [str(self.paths["server"]), "--port", str(port)]

    def versions(self, args):
        try:
            packages = json.loads((self.project / "server" / self.lock).read_text())["dependencies"]
            locked = {name: entry.get("resolved") for target in packages.values() for name, entry in target.items()}
        except (OSError, KeyError, ValueError):
            locked = {}
        return {"Microsoft.Agents.AI.Workflows": locked.get("Microsoft.Agents.AI.Workflows"),
                "ModelContextProtocol.AspNetCore": locked.get("ModelContextProtocol.AspNetCore"),
                ".NET": self.runtime(locked), "build": f"{self.mode} {self.rid()}"}

    def runtime(self, locked: dict) -> str | None:
        """The runtime published with the programs."""
        config = self.paths["cold"].with_name(self.programs["cold"] + ".runtimeconfig.json")
        try:
            included = json.loads(config.read_text())["runtimeOptions"]["includedFrameworks"]
        except (OSError, KeyError, ValueError):
            return None
        return {f["name"]: f["version"] for f in included}.get("Microsoft.NETCore.App")


class AgentFrameworkAot(AgentFramework):
    """The same programs compiled ahead of time to native code (NativeAOT): no JIT, no reflection."""
    key, label, color = "agent-framework-aot", "Agent Framework AOT", "var(--series-7, #ef93bc)"
    cold = Variant("agent-framework-aot", "agent-framework-aot", "Agent Framework AOT")
    served = Variant("agent-framework-aot-serve", "agent-framework-aot", "Agent Framework AOT servidor MCP")
    mode, lock, options = "NativeAOT", "packages.aot.lock.json", ("-p:BenchAot=true",)

    def runtime(self, locked):
        return locked.get("Microsoft.DotNet.ILCompiler")  # the runtime is linked in, at its compiler's version


# --- the registry -------------------------------------------------------------------------------

REFERENCE = "mhl"
ENGINES: dict[str, Engine] = {engine.key: engine for engine in (Mhl(), LangGraph(), CrewAI(), PurePython(),
                                                          AgentFramework(), AgentFrameworkAot())}
DEFAULT_ENGINES = ("mhl", "langgraph")
VARIANTS = {variant.key: variant for engine in ENGINES.values() for variant in engine.variants}


def parse_engines(text: str) -> list[str]:
    """--engines: a comma-separated list, or "all", in the registry's order and always with the reference."""
    names = set(ENGINES) if text == "all" else {name.strip() for name in text.split(",") if name.strip()}
    unknown = sorted(names - set(ENGINES))
    if unknown:
        raise ValueError(f"motor desconhecido: {', '.join(unknown)} (existem: {', '.join(ENGINES)})")
    return [key for key in ENGINES if key in names or key == REFERENCE]

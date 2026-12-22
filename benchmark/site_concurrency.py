"""The concurrency report of the site: docs/site/benchmark-concurrency.html (pt-BR) and
benchmark-concurrency-en.html, from the published runs of the concurrency suite.

It reads the runs as published, from docs/site/benchmarks/<run id>/ (manifest.json and
results.jsonl), so the pages can be rebuilt from the public data alone. The header and footer come
from benchmark.html / benchmark-en.html: only the head's metadata, the link to the other edition and
the <main> are this script's.

Usage, from benchmark/: .venv/bin/python site_concurrency.py [--site ../docs/site] [run id ...]
"""
import argparse
import itertools
from math import ceil, floor, log10
from pathlib import Path
import re
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import report  # noqa: E402
import stats  # noqa: E402
from report import chart_box, esc, nice_ticks, svg, table_box, text  # noqa: E402

SITE = HERE.parent / "docs" / "site"
RUN_IDS = ("aws-x86_64-20261222-173955", "aws-arm64-20261222-173955")
PREVIOUS_RUN_IDS = ("aws-x86_64-20261220-122129", "aws-arm64-20261220-122129")  # what this page showed before: MHL 3.9.0, the same six engines
FIVE_RUN_IDS = ("aws-x86_64-20261219-200816", "aws-arm64-20261219-200816")  # and before that, without CrewAI
OLD_RUN_IDS = ("aws-x86_64-20261209-110306", "aws-arm64-20261209-110306")  # and before that, MHL and LangGraph only
PAGE = {"pt": "benchmark-concurrency.html", "en": "benchmark-concurrency-en.html"}
CHROME = {"pt": "benchmark.html", "en": "benchmark-en.html"}
HTML_LANG = {"pt": "pt-BR", "en": "en"}
SITE_URL = "https://mh-language.github.io/mhl-core-runtime/"
REPO = "https://github.com/mh-language/mhl-core-runtime"
# The engines the page's prose is about, like site_benchmark.ENGINES: one variant each for a new process per
# request and for a server. An engine added to the registry enters here together with its text.
COLD = ("mhl", "langgraph", "crewai", "python", "agent-framework", "agent-framework-aot")
SERVERS = tuple(f"{key}-serve" for key in COLD)
KEYS = (*SERVERS, *COLD)
ENGINE = dict(zip(KEYS, (*COLD, *COLD)))  # a variant's engine, which is also its cold variant's key
COLOR = report.COLOR
ARCH = {"x86_64": "x86", "arm64": "Graviton"}
MONTHS = {"pt": ("janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro",
                 "outubro", "novembro", "dezembro"),
          "en": ("January", "February", "March", "April", "May", "June", "July", "August", "September",
                 "October", "November", "December")}
SECTIONS = (("resumo", "Resumo", "Summary"), ("rodadas", "Rodadas", "Runs"),
            ("metodologia", "Metodologia", "Methodology"), ("vazao", "Vazão", "Throughput"),
            ("latencia", "Latência", "Latency"), ("orquestracao", "Orquestração", "Orchestration"),
            ("memoria", "Memória", "Memory"), ("cpu", "CPU", "CPU"), ("tabelas", "Tabelas", "Tables"),
            ("limites", "Limites", "Limits"), ("fontes", "Fontes", "Sources"))
LANGGRAPH_THREADS = 256  # BENCH_LANGGRAPH_THREADS' default in workflows/classify_langgraph_mcp.py
WAVES = 3  # serve.WAVES when the published runs were made: the window lasts at least this many first-request medians


def need(condition, claim: str) -> None:
    """The prose says what the numbers show: stop when a new run no longer supports a sentence."""
    if not condition:
        raise SystemExit(f"the published runs no longer support this sentence; rewrite it: {claim}")


class Run:
    """One published run of the concurrency suite, on one machine."""

    def __init__(self, path: Path):
        self.a = report.Analysis(path)
        self.id = self.a.run_id
        found = re.match(r"aws-(x86_64|arm64)-(\d{8}-\d{6})$", self.id)
        if not found:
            raise SystemExit(f"{self.id}: not an AWS run id")
        self.arch = found.group(1)
        self.machine = ARCH[self.arch]
        self.m, self.cfg, self.env = self.a.manifest, self.a.config, self.a.manifest["environment"]
        self.cc = self.a.concurrency or {}
        self.rows = self.a.suite("concurrency")
        self.levels = sorted(self.cfg["concurrency"])
        for key in KEYS:
            for n in self.levels:
                level = self.cc.get(key, {}).get(n)
                if not level or level["ok"] != level["reps"]:
                    raise SystemExit(f"{self.id}: {key} at N = {n} did not complete every repetition")
        self.instance = self.env["ec2"]["instance_type"]

    def cpu_name(self) -> str:
        if self.arch == "x86_64":
            return self.env["cpu"].replace("(R)", "")
        return f'{self.env["cpu_details"]["BIOS Model name"]} ({self.env["cpu"]})'

    def get(self, key: str, n: int, metric: str):
        level = self.cc[key][n]
        return {"rps": level["throughput"]["median"], "rps_min": level["throughput"]["min"],
                "rps_max": level["throughput"]["max"], "p50": level["latency"]["median"],
                "p95": level["latency"]["p95"], "p99": level["p99"], "orch": level["orchestration"]["median"],
                "orch95": level["orchestration"]["p95"], "mem": level["memory"]["median"],
                "anon": level["anon"]["median"], "cpu": level["cpu"]["median"], "requests": level["requests"],
                "failed": level["failed"], "correct": level["correct"]}[metric]

    def cpus_used(self, key: str, n: int) -> float:
        """The cgroup's CPU over the window, in CPUs (median of the repetitions)."""
        return stats.median([row["cpu_ms"] / row["window_s"] / 1000 for row in self.rows
                             if row["variant"] == key and row["concurrency"] == n])

    def windows(self, key: str, n: int) -> list[float]:
        """The measured window of each repetition, in seconds: longer than the configured one when the
        first requests took long (serve.py's window rule)."""
        return [row["window_s"] for row in self.rows if row["variant"] == key and row["concurrency"] == n]

    def ready_ms(self, key: str) -> float:
        return stats.median([row["server_ready_ms"] for row in self.rows if row["variant"] == key])

    def starts(self, key: str) -> int:
        return sum(1 for row in self.rows if row["variant"] == key and "server_ready_ms" in row)

    def workload_cpus(self) -> int:
        """How many CPUs the measured variant had (config cpus.workload, e.g. "1-3")."""
        count = 0
        for part in self.cfg["cpus"]["workload"].split(","):
            low, _, high = part.partition("-")
            count += int(high or low) - int(low) + 1
        return count

    def ceiling(self, n: int) -> float:
        return n * 1000 / self.cfg["sim_latency_ms"]

    def total(self, field: str) -> int:
        return sum(row.get(field, 0) for row in self.rows)

    def package(self, name: str) -> str:
        return next(p.split("==", 1)[1] for p in self.env["packages"] if p.startswith(name + "=="))


# --- charts ---------------------------------------------------------------------------------------

def snap(value: float, up: bool) -> float:
    """The nearest 1-2-5 step at or below (or above) a positive value."""
    base = 10 ** floor(log10(value))
    steps = [base * m for m in (1, 2, 5, 10)]
    return min(s for s in steps if s >= value * (1 - 1e-9)) if up else max(s for s in steps if s <= value * (1 + 1e-9))


def log_ticks(low: float, high: float) -> list[float]:
    """Every power of ten in [low, high], and each end when it is far enough from them."""
    decades = [10 ** k for k in range(ceil(log10(low) - 1e-9), floor(log10(high) + 1e-9) + 1)]
    ticks = list(decades)
    for end in (low, high):
        if all(abs(log10(end) - log10(d)) >= 0.35 for d in decades):
            ticks.append(end)
    return sorted(ticks)


def place_labels(ends, top, bottom, gap=14):
    """Direct labels at the end of each line, moved apart just enough not to overlap."""
    ends = sorted(ends)
    ys = [y for y, _ in ends]
    for i in range(1, len(ys)):
        ys[i] = max(ys[i], ys[i - 1] + gap)
    if ys and ys[-1] > bottom:
        # Pull back from the bottom only the labels that would collide: one far above the pile keeps its
        # place beside its own line.
        ys[-1] = bottom
        for i in range(len(ys) - 2, -1, -1):
            ys[i] = min(ys[i], ys[i + 1] - gap)
    ys = [max(y, top) for y in ys]
    return [(y, name) for y, (_, name) in zip(ys, ends)]


class Chart:
    """One panel: a metric against the concurrency level, one line per variant, colored by engine. A
    panel holds one mode, the servers or the new processes."""
    width, height, left, right, top, pad = 450, 270, 64, 146, 30, 36

    def __init__(self, page, title: str, log: bool, unit: str, label: str):
        self.p, self.title, self.log, self.unit, self.label = page, title, log, unit, label
        self.series, self.ref_line, self.ref_points = [], None, None

    def add(self, key: str, points: dict, tip):
        self.series.append((key, points, tip))
        return self

    def reference(self, value=None, points=None, label=""):
        self.ref_line, self.ref_points, self.ref_label = value, points, label
        return self

    def render(self) -> str:
        p, w, h = self.p, self.width, self.height
        bottom, plot_h = h - self.pad, h - self.pad - self.top
        levels = sorted({n for _, points, _ in self.series for n in points})
        values = [v for _, points, _ in self.series for v in points.values()]
        values += list((self.ref_points or {}).values()) + ([self.ref_line] if self.ref_line else [])
        if self.log:
            low, high = snap(min(values), up=False), snap(max(values), up=True)
            ticks = log_ticks(low, high)
            sy = lambda v: bottom - (log10(v) - log10(low)) / (log10(high) - log10(low)) * plot_h  # noqa: E731
        else:
            ticks = nice_ticks(max(values) * 1.05)
            sy = lambda v: bottom - v / ticks[-1] * plot_h  # noqa: E731
        sx = lambda n: self.left + (levels.index(n) + 0.5) / len(levels) * (w - self.left - self.right)  # noqa: E731
        body = [text(0, 14, self.title, "t strong")]
        for tick in ticks:
            body.append(f'<line x1="{self.left}" x2="{w - self.right}" y1="{sy(tick):.1f}" y2="{sy(tick):.1f}" class="grid"/>')
            body.append(text(self.left - 6, sy(tick) + 4, p.axis(tick, self.unit), "axis", "end"))
        for n in levels:
            body.append(text(sx(n), bottom + 16, p.n(n), "axis", "middle"))
        body.append(text((self.left + w - self.right) / 2, h - 4, p.t("clientes simultâneos (N)", "concurrent clients (N)"),
                         "axis", "middle"))
        base = ticks[0] if self.log else 0
        body.append(f'<line x1="{self.left}" x2="{w - self.right}" y1="{sy(base):.1f}" y2="{sy(base):.1f}" class="baseline"/>')
        if self.ref_line:
            y = sy(self.ref_line)
            body.append(f'<line x1="{self.left}" x2="{w - self.right}" y1="{y:.1f}" y2="{y:.1f}" class="refline" '
                        'stroke-dasharray="2 3"/>')
            body.append(text(self.left + 4, y + 13, self.ref_label, "t muted small"))
        if self.ref_points:
            path = " ".join(f"{sx(n):.1f},{sy(v):.1f}" for n, v in sorted(self.ref_points.items()))
            body.append(f'<polyline points="{path}" fill="none" class="refline" stroke-width="1.5" stroke-dasharray="2 3"/>')
        ends = []
        for key, points, tip in self.series:
            color = COLOR[key]
            known = sorted(points.items())
            path = " ".join(f"{sx(n):.1f},{sy(v):.1f}" for n, v in known)
            body.append(f'<polyline points="{path}" fill="none" stroke="{color}" stroke-width="2" '
                        'stroke-linejoin="round" stroke-linecap="round"/>')
            for n, v in known:
                body.append(f'<circle cx="{sx(n):.1f}" cy="{sy(v):.1f}" r="3.5" fill="{color}"/>')
                body.append(f'<circle cx="{sx(n):.1f}" cy="{sy(v):.1f}" r="12" class="hit" tabindex="0" '
                            f'data-tip="{esc(tip(n))}"/>')
            ends.append((sy(known[-1][1]) + 4, p.engine(key)))
        x_end = sx(levels[-1]) + 12
        for y, name in place_labels(ends, self.top + 4, bottom):
            body.append(text(x_end, y, name, "t small"))
        return chart_box(svg(w, h, self.label, body), self.label)


def legend(page, extra="") -> str:
    items = "".join(f'<span class="key"><i style="background:{COLOR[k]}"></i>{esc(page.engine(k))}</span>' for k in COLD)
    return f'<div class="legend">{items}{extra}</div>'


def ref_key(label: str) -> str:
    mark = ('<svg width="22" height="10" aria-hidden="true"><line x1="1" y1="5" x2="21" y2="5" '
            'stroke="var(--muted)" stroke-width="1.5" stroke-dasharray="2 3"/></svg>')
    return f'<span class="key">{mark}{esc(label)}</span>'


# --- diagram --------------------------------------------------------------------------------------

def box(x, y, w, h, lines, dashed=False):
    dash = ' stroke-dasharray="5 4"' if dashed else ""
    out = [f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="8" class="dbox"{dash}/>']
    for index, line in enumerate(lines):
        out.append(f'<text x="{x + w / 2}" y="{y + 20 + 16 * index}" text-anchor="middle" '
                   f'class="{"dt" if index == 0 else "ds"}">{esc(line)}</text>')
    return "".join(out)


def arrow(points, label=None, at=None, anchor="middle"):
    path = " ".join(f"{x},{y}" for x, y in points)
    out = [f'<polyline points="{path}" class="dline" marker-end="url(#ah)"/>']
    if label:
        out.append(f'<text x="{at[0]}" y="{at[1]}" text-anchor="{anchor}" class="dl">{esc(label)}</text>')
    return "".join(out)


# The arrowhead every diagram draws with; unique_markers gives each diagram its own id.
MARKERS = ('<defs><marker id="ah" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" '
           'orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="currentColor"/></marker></defs>')


def unique_markers(html: str) -> str:
    """Numbers the arrowhead of each diagram: an id may appear only once in a page."""
    numbers = itertools.count(1)

    def number(m):
        n = next(numbers)
        return m.group(0).replace('id="ah"', f'id="ah{n}"').replace("url(#ah)", f"url(#ah{n})")
    return re.sub(r'<svg class="diagram".*?</svg>', number, html, flags=re.S)


# --- the page -------------------------------------------------------------------------------------

class Page:
    def __init__(self, runs, lang: str, previous=()):
        self.runs, self.lang = runs, lang
        self.previous = list(previous)  # report.Analysis of the runs this page showed before
        self.c = report.Ctx(None, lang, labels={})
        self.x86 = next(r for r in runs if r.arch == "x86_64")
        self.arm = next(r for r in runs if r.arch == "arm64")
        self.top = self.x86.levels[-1]

    # text and numbers
    def t(self, pt: str, en: str) -> str:
        return pt if self.lang == "pt" else en

    def n(self, value, digits=0) -> str:
        return self.c.num(value, digits)

    def ms(self, value) -> str:
        size = abs(value)
        if size >= 10_000:
            return self.n(value / 1000, 1) + " s"
        if size >= 1000:
            return self.n(value / 1000, 2) + " s"
        if size >= 100:
            return self.n(value) + " ms"
        return self.n(value, 1) + " ms"

    def mb(self, value) -> str:
        return self.c.mb(value)

    def rps(self, value) -> str:
        return self.n(value, 1) + " req/s"

    def x(self, value) -> str:
        return self.c.ratio(value)

    def pct(self, value) -> str:
        return self.c.pct(value)

    def between(self, values, fmt) -> str:
        """One value, or 'entre A e B' when the machines differ once formatted."""
        texts = list(dict.fromkeys(fmt(v) for v in sorted(values)))
        if len(texts) == 1:
            return texts[0]
        return self.t(f"entre {texts[0]} e {texts[-1]}", f"between {texts[0]} and {texts[-1]}")

    def axis(self, value, unit: str) -> str:
        if unit == "rps":
            return self.n(value) if value else "0"
        if unit == "mb":
            return self.n(value) + " MB"
        if value >= 1000:
            return self.n(value / 1000) + " s"
        return self.n(value, 0 if value >= 1 else 1) + " ms"

    def date(self, run: Run) -> str:
        year, month, day = (int(v) for v in run.m["started_at"][:10].split("-"))
        name = MONTHS[self.lang][month - 1]
        return f"{day} de {name} de {year}" if self.lang == "pt" else f"{name} {day}, {year}"

    def commit_link(self, run: Run) -> str:
        sha = run.env["repo_commit"]
        return f'<a href="{REPO}/tree/{sha}/benchmark"><code>{sha[:7]}</code></a>'

    def order(self) -> str:
        seeds = list(dict.fromkeys(str(run.cfg["order_seed"]) for run in self.runs))
        return self.t("embaralhada em blocos, semente ", "shuffled in blocks, seed ") + self.c.join(seeds)

    def engine(self, key: str) -> str:
        return self.c.label(ENGINE[key])

    def name(self, key: str) -> str:
        return f"{self.engine(key)} · " + (self.t("servidor MCP", "MCP server") if key in SERVERS
                                            else self.t("processos novos", "new processes"))

    # pieces
    def tile(self, title, entries, note) -> str:
        rows = "".join(f'<div class="kv"><i style="background:{color}"></i><span>{esc(label)}</span><b>{esc(value)}</b></div>'
                       for label, color, value in entries)
        return f'<div class="tile"><div class="tile-label">{esc(title)}</div>{rows}<div class="tile-note">{esc(note)}</div></div>'

    def tile_all(self, title, keys, metric, fmt, note="") -> str:
        arm = " · ".join(f"{self.engine(k)} {fmt(self.arm.get(k, self.top, metric))}" for k in keys)
        return self.tile(title, [(self.engine(k), COLOR[k], fmt(self.x86.get(k, self.top, metric))) for k in keys],
                         f"Graviton: {arm}.{' ' + note if note else ''}")

    def listed(self, run, keys, metric, fmt) -> str:
        """'MHL 1,5 ms, Python puro 2,1 ms e …', smallest first."""
        ordered = sorted(keys, key=lambda k: run.get(k, self.top, metric))
        return self.c.join(f"{self.engine(k)} {fmt(run.get(k, self.top, metric))}" for k in ordered)

    def stretched(self) -> str:
        """Which levels measured a window longer than the configured one, with its range on both machines."""
        base = self.x86.cfg["concurrency_window_s"]
        cells = {}
        for run in self.runs:
            for key in KEYS:
                for n in run.levels:
                    long = [w for w in run.windows(key, n) if w > base + 0.5]
                    if long:
                        cells.setdefault((key, n), []).extend(long)
        need(cells and all(key in COLD for key, _ in cells), "only some new-process levels needed a longer window")
        span = lambda ws: f"{self.n(min(ws))}–{self.n(max(ws))} s"  # noqa: E731
        listed = self.c.join(f"{self.name(key)}, {self.n(n)} {self.t('clientes', 'clients')} ({span(ws)})"
                             for (key, n), ws in sorted(cells.items(), key=lambda item: (KEYS.index(item[0][0]), item[0][1])))
        return self.t(f"Foi mais longa em: {listed}.", f"It was longer for: {listed}.")

    def figure(self, charts, caption, extra="") -> str:
        panels = "".join(f'<div class="panel">{chart.render()}</div>' for chart in charts)
        return (f'<figure>{legend(self, extra)}<div class="panels">{panels}</div>'
                f'<figcaption>{esc(caption)}</figcaption></figure>')

    def charts(self, metric, log, unit, what, tip, finish=lambda chart, run: chart) -> list:
        """Four panels: the servers and then the new processes, on each machine."""
        out = []
        for keys, mode in ((SERVERS, self.t("Servidores MCP", "MCP servers")), (COLD, self.t("Um processo novo por requisição", "A new process per request"))):
            for run in self.runs:
                title = f"{mode} · {run.machine}"
                chart = Chart(self, title, log, unit, f"{what}: {title}")
                for key in keys:
                    chart.add(key, {n: run.get(key, n, metric) for n in run.levels},
                              lambda n, key=key, run=run: f"{self.name(key)} · {run.machine}\nN = {self.n(n)} · {tip(run, key, n)}")
                out.append(finish(chart, run))
        return out

    # sections
    def intro(self) -> str:
        x86, arm, env, t = self.x86, self.arm, self.x86.env, self.t
        levels = self.c.join(self.n(n) for n in x86.levels)
        h1 = t("MHL e outros cinco motores sob concorrência", "MHL and five other engines under concurrency")
        cpu_x86 = x86.cpu_name().replace("Platinum ", "")
        cpu_arm = arm.env["cpu_details"]["BIOS Model name"].replace("AWS ", "")
        types = (x86.instance.split(".")[0], arm.instance.split(".")[0])
        dotnet = env["engines"]["agent-framework"]
        lead = t(f"O mesmo workflow como servidor MCP e como processo novo por requisição, com {levels} clientes simultâneos. Duas rodadas em "
                 f"{env['ec2']['region']}, {self.date(x86)}: x86 ({types[0]}, {cpu_x86}) e Graviton ({types[1]}, {cpu_arm}).",
                 f"The same workflow as an MCP server and as a new process per request, with {levels} concurrent clients. Two runs in "
                 f"{env['ec2']['region']} on {self.date(x86)}: x86 ({types[0]}, {cpu_x86}) and Graviton ({types[1]}, {cpu_arm}).")
        versions = (f" MHL {env['mhl'].split()[-1]} · LangGraph {env['langgraph']} · CrewAI {env['engines']['crewai']['crewai']} · Microsoft Agent "
                    f"Framework {dotnet['Microsoft.Agents.AI.Workflows']} (.NET {dotnet['.NET']}) · Python {env['python']}.")
        other = t('Complementa o <a href="benchmark.html">relatório por execução</a>, que mede uma execução por vez: sobrecarga, escala, retomada '
                  'e qualidade.',
                  'It complements the <a href="benchmark-en.html">per-run report</a>, which measures one run at a time: overhead, scaling, recovery '
                  'and accuracy.')
        nav = "".join(f'<a href="#{sid}">{esc(t(pt, en))}</a>' for sid, pt, en in SECTIONS)
        label = t("Seções do relatório de concorrência", "Concurrency report sections")
        return (f'<header class="page-intro benchmark-intro"><h1>{esc(h1)}</h1>\n'
                f'<p class="hero-description">{esc(lead + versions)} {other}</p></header>\n\n'
                f'<nav class="benchmark-sections" aria-label="{esc(label)}">{nav}</nav>\n')

    def summary(self) -> str:
        t, x86, arm, top, runs = self.t, self.x86, self.arm, self.top, self.runs
        near = lambda r, k: r.get(k, top, "rps") / r.ceiling(top)  # noqa: E731
        below = ("langgraph-serve", "crewai-serve")
        others = [k for k in SERVERS if k not in below]
        need(all(near(r, k) > 0.96 for r in runs for k in others) and all(near(r, k) < 0.96 for r in runs for k in below),
             "every server but LangGraph's and CrewAI's stays above 96% of the ceiling")
        order = ("mhl", "agent-framework-aot", "python", "agent-framework", "langgraph", "crewai")
        need(all(r.get(a, top, "rps_min") > r.get(b, top, "rps_max") for r in runs for a, b in zip(order, order[1:])),
             "new processes: MHL > AOT > plain Python > Agent Framework > LangGraph > CrewAI, ranges apart")
        need(all(near(r, k) > 0.9 for r in runs for k in ("mhl", "agent-framework-aot"))
             and all(r.get("mhl", top, "rps") / r.get("agent-framework-aot", top, "rps") < 1.03 for r in runs),
             "MHL's and AOT's new processes both stay above 90% of the ceiling, within 3% of each other")
        cold = lambda r, k: r.get("mhl", top, "rps") / r.get(k, top, "rps")  # noqa: E731
        pair = lambda k: t(f"{self.n(x86.get(k, top, 'rps'), 1)} e {self.rps(arm.get(k, top, 'rps'))}",  # noqa: E731
                           f"{self.n(x86.get(k, top, 'rps'), 1)} and {self.rps(arm.get(k, top, 'rps'))}")
        lede = t(f"Como servidor MCP, quatro dos seis motores ficam no teto: com {top} clientes, o MHL atende {self.rps(x86.get('mhl-serve', top, 'rps'))} no x86 e "
                 f"{self.rps(arm.get('mhl-serve', top, 'rps'))} no Graviton, {self.between([near(r, 'mhl-serve') for r in runs], self.pct)} do teto que um modelo de "
                 f"{self.n(x86.cfg['sim_latency_ms'])} ms permite. O LangGraph ({pair('langgraph-serve')}) e o CrewAI ({pair('crewai-serve')}) ficam abaixo. Com um processo "
                 f"novo por requisição, a partida decide: o MHL atende {pair('mhl')} e o Agent Framework AOT {pair('agent-framework-aot')}, os dois perto do teto; o MHL "
                 f"atende {self.between([cold(r, 'langgraph') for r in runs], self.x)} o LangGraph e {self.between([cold(r, 'crewai') for r in runs], self.x)} o CrewAI.",
                 f"As an MCP server, four of the six engines stay on the ceiling: with {top} clients, MHL serves {self.rps(x86.get('mhl-serve', top, 'rps'))} on x86 and "
                 f"{self.rps(arm.get('mhl-serve', top, 'rps'))} on Graviton, {self.between([near(r, 'mhl-serve') for r in runs], self.pct)} of the ceiling a "
                 f"{self.n(x86.cfg['sim_latency_ms'])} ms model allows. LangGraph ({pair('langgraph-serve')}) and CrewAI ({pair('crewai-serve')}) fall below it. With a new "
                 f"process per request, start-up decides: MHL serves {pair('mhl')} and Agent Framework AOT {pair('agent-framework-aot')}, both close to the ceiling; MHL "
                 f"serves {self.between([cold(r, 'langgraph') for r in runs], self.x)} LangGraph's and {self.between([cold(r, 'crewai') for r in runs], self.x)} CrewAI's.")
        servers, clients = t("servidores", "servers"), t(f"{top} clientes (x86)", f"{top} clients (x86)")
        ceiling = self.rps(x86.ceiling(top))
        tiles = [
            self.tile_all(t(f"Vazão dos {servers}, {clients}", f"Server throughput, {clients}"), SERVERS, "rps", self.rps,
                          t(f"Teto: {ceiling}.", f"Ceiling: {ceiling}.")),
            self.tile_all(t(f"Vazão com processos novos, {clients}", f"New-process throughput, {clients}"), COLD, "rps", self.rps),
            self.tile_all(t(f"Latência p95 dos {servers}, {clients}", f"Server p95 latency, {clients}"), SERVERS, "p95", self.ms),
            self.tile_all(t(f"Orquestração por requisição, {servers}, {clients}", f"Orchestration per request, {servers}, {clients}"), SERVERS, "orch", self.ms),
            self.tile_all(t(f"Pico de memória dos {servers}, {clients}", f"Server peak memory, {clients}"), SERVERS, "mem", self.mb),
            self.tile_all(t(f"CPU por requisição, {servers}, {clients}", f"CPU per request, {servers}, {clients}"), SERVERS, "cpu", self.ms),
        ]
        need(all(r.get("mhl-serve", top, "orch") < r.get(k, top, "orch") for r in runs for k in SERVERS[1:]), "MHL's server has the lowest median orchestration")
        need(all(abs(r.get("mhl-serve", top, "cpu") / r.get("python-serve", top, "cpu") - 1) < 0.05 and r.get("mhl-serve", top, "cpu") < 0.75 * r.get(k, top, "cpu")
                 for r in runs for k in ("langgraph-serve", "crewai-serve", "agent-framework-serve", "agent-framework-aot-serve")),
             "MHL and plain Python spend the same CPU per request, less than the others")
        need(all(r.get("agent-framework-aot-serve", top, "mem") < r.get("agent-framework-serve", top, "mem") < r.get("mhl-serve", top, "mem")
                 < r.get("python-serve", top, "mem") < r.get("langgraph-serve", top, "mem") < r.get("crewai-serve", top, "mem") for r in runs),
             "server peak memory: AOT < Agent Framework < MHL < plain Python < LangGraph < CrewAI")
        need(all(r.get("mhl-serve", top, "anon") < r.get(k, top, "anon") for r in runs for k in SERVERS[1:]), "MHL's server has the least anonymous memory")
        need(all(max(r.get("langgraph", n, "rps") for n in r.levels[1:]) < 4.6 for r in runs), "LangGraph's new processes stall from 4 clients on")
        need(all(max(r.get("crewai", n, "rps") for n in r.levels[1:]) < 1.7 for r in runs), "CrewAI's new processes stall from 4 clients on")
        total, failed = sum(r.total("requests") for r in runs), sum(r.total("failed") for r in runs)
        correct, gateway = sum(r.total("correct") for r in runs), sum(r.total("gateway_errors") for r in runs)
        need(failed == 0 and correct == total and gateway == 0, "no request failed")
        harness = max(row.get("harness_cpu") or 0 for r in runs for row in r.rows)
        workers, cpus = x86.cfg["langgraph_workers"], x86.workload_cpus()
        limit = lambda k: cpus * 1000 / x86.get(k, top, "cpu")  # noqa: E731
        need(all(limit(k) > x86.ceiling(top) and r.cpus_used(k, top) < cpus - 0.1 for r in runs for k in ("mhl", "agent-framework-aot")),
             "MHL's and AOT's new processes would fit more than the ceiling in the CPUs, and leave some idle")
        span = lambda r, k: f"{self.n(r.get(k, top, 'rps_min'), 1)}–{self.n(r.get(k, top, 'rps_max'), 1)}"  # noqa: E731
        latency = x86.cfg["sim_latency_ms"]
        heavy = [(r.arch, k) for r in runs for k in SERVERS if r.get(k, top, "orch") >= latency / 10]
        need(heavy == [("x86_64", "crewai-serve"), ("arm64", "crewai-serve")], "every server orchestrates in under a tenth of the model's time, but CrewAI's")
        need(all(r.cpus_used(k, top) < cpus - 1 and r.get(k, top, "cpu") > 2 * r.get("python-serve", top, "cpu") for r in runs for k in below),
             "LangGraph's and CrewAI's servers leave CPUs idle and spend over twice plain Python's CPU per request")
        findings = [
            (t("Num servidor, quase toda a latência é o modelo.", "In a server, nearly all of the latency is the model."),
             t(f"A mediana de orquestração por requisição com {top} clientes (x86) foi: {self.listed(x86, SERVERS, 'orch', self.ms)}. O modelo leva "
               f"{self.n(latency)} ms; um modelo real, bem mais. A exceção é o CrewAI: com {top} clientes, {self.ms(x86.get('crewai-serve', top, 'orch'))} no x86 e "
               f"{self.ms(arm.get('crewai-serve', top, 'orch'))} no Graviton, com p95 de {self.ms(arm.get('crewai-serve', top, 'orch95'))} no Graviton.",
               f"Median orchestration per request with {top} clients (x86) was: {self.listed(x86, SERVERS, 'orch', self.ms)}. The model takes "
               f"{self.n(latency)} ms; a live one, much longer. The exception is CrewAI: with {top} clients, {self.ms(x86.get('crewai-serve', top, 'orch'))} on x86 and "
               f"{self.ms(arm.get('crewai-serve', top, 'orch'))} on Graviton, with a p95 of {self.ms(arm.get('crewai-serve', top, 'orch95'))} on Graviton.")),
            (t("Os servidores do LangGraph e do CrewAI se afastam do teto.", "LangGraph's and CrewAI's servers leave the ceiling."),
             t(f"Com {top} clientes, o p95 vai a {self.ms(x86.get('langgraph-serve', top, 'p95'))} no LangGraph e a {self.ms(x86.get('crewai-serve', top, 'p95'))} no CrewAI (x86), "
               f"e a vazão varia entre as repetições: {span(x86, 'langgraph-serve')} req/s no x86 e {span(arm, 'langgraph-serve')} no Graviton para o LangGraph; "
               f"{span(x86, 'crewai-serve')} e {span(arm, 'crewai-serve')} para o CrewAI. No x86, eles usaram {self.n(x86.cpus_used('langgraph-serve', top), 1)} e "
               f"{self.n(x86.cpus_used('crewai-serve', top), 1)} das {cpus} CPUs, então não faltou CPU na máquina. Uma hipótese, não verificada: cada conexão fica no worker do "
               f"uvicorn que a aceitou, a carga se divide mal entre os {workers}, e o worker mais carregado esbarra no limite de um interpretador Python, que executa um thread "
               f"por vez. Os dois gastam por requisição mais que o dobro da CPU do Python puro ({self.ms(x86.get('langgraph-serve', top, 'cpu'))} e "
               f"{self.ms(x86.get('crewai-serve', top, 'cpu'))}, contra {self.ms(x86.get('python-serve', top, 'cpu'))}), que usa o mesmo servidor e fica no teto.",
               f"With {top} clients the p95 goes to {self.ms(x86.get('langgraph-serve', top, 'p95'))} for LangGraph and {self.ms(x86.get('crewai-serve', top, 'p95'))} for CrewAI "
               f"(x86), and throughput varies across repetitions: {span(x86, 'langgraph-serve')} req/s on x86 and {span(arm, 'langgraph-serve')} on Graviton for LangGraph; "
               f"{span(x86, 'crewai-serve')} and {span(arm, 'crewai-serve')} for CrewAI. On x86 they used {self.n(x86.cpus_used('langgraph-serve', top), 1)} and "
               f"{self.n(x86.cpus_used('crewai-serve', top), 1)} of the {cpus} CPUs, so the machine had CPU to spare. A hypothesis, not verified: each connection stays on the "
               f"uvicorn worker that accepted it, the load splits unevenly across the {workers}, and the busiest worker hits the limit of a Python interpreter, which runs one "
               f"thread at a time. Both spend over twice plain Python's CPU per request ({self.ms(x86.get('langgraph-serve', top, 'cpu'))} and "
               f"{self.ms(x86.get('crewai-serve', top, 'cpu'))}, against {self.ms(x86.get('python-serve', top, 'cpu'))}), and plain Python uses the same server and stays on the ceiling.")),
            (t("Sem servidor, a CPU da partida decide.", "Without a server, start-up CPU decides."),
             t(f"Um processo novo do MHL gasta {self.ms(x86.get('mhl', top, 'cpu'))} de CPU (x86) e um do AOT, {self.ms(x86.get('agent-framework-aot', top, 'cpu'))}: com {cpus} "
               f"CPUs, caberiam perto de {self.rps(limit('mhl'))} e {self.rps(limit('agent-framework-aot'))}, acima do teto de {self.rps(x86.ceiling(top))}. Com {top} clientes, "
               f"eles usam {self.n(x86.cpus_used('mhl', top), 1)} e {self.n(x86.cpus_used('agent-framework-aot', top), 1)} das {cpus} CPUs. O LangGraph gasta {self.ms(x86.get('langgraph', top, 'cpu'))} e para em torno de {self.n(x86.get('langgraph', top, 'rps'), 1)} req/s já com "
               f"{x86.levels[1]} clientes; o resto é fila ({self.ms(x86.get('langgraph', top, 'p95'))} de p95 com {top}). O CrewAI gasta {self.ms(x86.get('crewai', top, 'cpu'))} e "
               f"fica em {self.n(x86.get('crewai', top, 'rps'), 1)} req/s também desde {x86.levels[1]} clientes; com {top}, cada requisição leva {self.ms(x86.get('crewai', top, 'p50'))} "
               "(mediana).",
               f"A new MHL process spends {self.ms(x86.get('mhl', top, 'cpu'))} of CPU (x86) and an AOT one {self.ms(x86.get('agent-framework-aot', top, 'cpu'))}: with {cpus} CPUs, "
               f"about {self.rps(limit('mhl'))} and {self.rps(limit('agent-framework-aot'))} would fit, above the {self.rps(x86.ceiling(top))} ceiling. At {top} clients they use "
               f"{self.n(x86.cpus_used('mhl', top), 1)} and {self.n(x86.cpus_used('agent-framework-aot', top), 1)} of the {cpus} CPUs. LangGraph spends {self.ms(x86.get('langgraph', top, 'cpu'))} and stops around {self.n(x86.get('langgraph', top, 'rps'), 1)} req/s from {x86.levels[1]} "
               f"clients on; the rest is queueing ({self.ms(x86.get('langgraph', top, 'p95'))} p95 at {top}). CrewAI spends {self.ms(x86.get('crewai', top, 'cpu'))} and stays at "
               f"{self.n(x86.get('crewai', top, 'rps'), 1)} req/s, also from {x86.levels[1]} clients on; at {top}, each request takes {self.ms(x86.get('crewai', top, 'p50'))} (median).")),
            (t("Na memória do servidor, depende do que se conta.", "Server memory depends on what is counted."),
             t(f"No pico do cgroup, os dois Agent Framework usam menos que o MHL: {self.listed(x86, SERVERS, 'mem', self.mb)} (x86). Boa parte do pico do MHL é cache de página "
               f"dos checkpoints que cada execução grava. Só a memória anônima, o que os processos alocam, o MHL é o menor: {self.listed(x86, SERVERS, 'anon', self.mb)}.",
               f"At the cgroup's peak, both Agent Frameworks use less than MHL: {self.listed(x86, SERVERS, 'mem', self.mb)} (x86). Much of MHL's peak is page cache from the "
               f"checkpoints each run writes. In anonymous memory alone, what the processes allocate, MHL is the smallest: {self.listed(x86, SERVERS, 'anon', self.mb)}.")),
            (t("Nenhuma requisição falhou.", "No request failed."),
             t(f"{self.c.count(total)} requisições nas duas máquinas, todas com os dois rótulos certos. O harness usou no máximo {self.pct(harness)} da sua CPU, longe de saturar.",
               f"{self.c.count(total)} requests on the two machines, every one with both labels right. The harness used at most {self.pct(harness)} of its CPU, far from "
               "saturation.")),
        ]
        items = "".join(f"<li><strong>{esc(head)}</strong> {esc(body)}</li>" for head, body in findings)
        return (f'<section id="resumo"><h2>{esc(t("Resumo", "Summary"))}</h2><p class="lede">{esc(lede)}</p>'
                f'<div class="tiles">{"".join(tiles)}</div><ul class="findings">{items}</ul><p class="note">{self.changed()}</p></section>\n')

    def changed(self) -> str:
        """What moved since the version of this page built from PREVIOUS_RUN_IDS: the same six engines and
        method, with another MHL release."""
        t, top = self.t, self.top
        before = {a.manifest["environment"]["machine"]: a for a in self.previous}
        version = self.x86.env["mhl"].split()[-1]
        earlier = {a.manifest["environment"]["mhl"].split()[-1] for a in before.values()}
        need(len(before) == 2 and len(earlier) == 1 and version not in earlier
             and all(a.config["concurrency"] == r.cfg["concurrency"] and set(a.concurrency) == set(KEYS) for a in before.values() for r in self.runs),
             "the previous runs are the six-engine ones, at the same levels, with another MHL release")
        (old_version,) = earlier
        level = lambda r, k: before[r.env["machine"]].concurrency[k][top]  # noqa: E731
        then = lambda r, k, m="throughput", f="median": level(r, k)[m][f]  # noqa: E731
        ceiling = [k for k in SERVERS if k not in ("mhl-serve", "langgraph-serve", "crewai-serve")]
        steady = max(abs(r.get(k, top, "rps") / then(r, k) - 1) for r in self.runs for k in ceiling)
        need(steady < 0.02 and all(abs(r.get("mhl-serve", top, "rps") / then(r, "mhl-serve") - 1) < 0.02 for r in self.runs),
             "the servers on the ceiling, MHL's included, repeat the previous run within 2%")
        need(all(r.get(k, top, "rps_min") <= then(r, k) <= r.get(k, top, "rps_max") for r in self.runs for k in ("langgraph-serve", "crewai-serve")),
             "LangGraph's and CrewAI's servers: the previous median lies within this run's repetitions")
        others = [k for k in COLD if k != "mhl"]
        slower = max(1 - r.get(k, top, "rps") / then(r, k) for r in self.runs for k in others)
        need(all(-0.05 < 1 - r.get(k, top, "rps") / then(r, k) < 0.15 for r in self.runs for k in others),
             "the other engines' new processes serve at most 15% less than in the previous run")
        need(all(r.get("mhl", top, "rps") > 2 * then(r, "mhl") for r in self.runs), "MHL's new processes serve more than twice as much")
        both = lambda pick, fmt: self.t(f"{fmt(pick(self.x86))} e {fmt(pick(self.arm))}", f"{fmt(pick(self.x86))} and {fmt(pick(self.arm))}")  # noqa: E731
        rps = lambda v: self.n(v, 1)  # noqa: E731
        was = both(lambda r: then(r, "mhl"), rps)
        now = both(lambda r: r.get("mhl", top, "rps"), rps)
        cpu_was = both(lambda r: then(r, "mhl", "cpu"), self.ms)
        cpu_now = both(lambda r: r.get("mhl", top, "cpu"), self.ms)
        p95_was = both(lambda r: then(r, "mhl", "latency", "p95"), self.ms)
        p95_now = both(lambda r: r.get("mhl", top, "p95"), self.ms)
        return t(f"<strong>O MHL passou da {old_version} para a {version}</strong>, nas mesmas máquinas, com o mesmo método e os mesmos seis motores. Com {top} clientes e um "
                 f"processo novo por requisição, ele atendia {was} req/s (x86 e Graviton) e agora atende {now}: cada processo gasta {cpu_now} de CPU, em vez de {cpu_was}, e o "
                 f"p95 caiu de {p95_was} para {p95_now}. O servidor MCP dele já estava no teto e continua lá. Os outros cinco, com o mesmo código, foram medidos de novo: os "
                 f"servidores no teto mudaram no máximo {self.pct(steady)}; os do LangGraph e do CrewAI variam muito entre repetições, e a mediana anterior de cada um fica dentro "
                 f"das repetições desta rodada; os processos novos atenderam até {self.pct(slower)} menos. A versão de 19 de dezembro ainda não tinha o CrewAI, e a de 9 de "
                 f"dezembro comparava só MHL 3.5.1 e LangGraph, com um atraso de medição já corrigido e descrito no <a href=\"benchmark.html#resumo\">relatório por execução</a>.",
                 f"<strong>MHL went from {old_version} to {version}</strong>, on the same machines, with the same method and the same six engines. At {top} clients with a new "
                 f"process per request, it served {was} req/s (x86 and Graviton) and now serves {now}: each process spends {cpu_now} of CPU instead of {cpu_was}, and the p95 "
                 f"fell from {p95_was} to {p95_now}. Its MCP server was already on the ceiling and stays there. The other five, with the same code, were measured again: the "
                 f"servers on the ceiling moved by at most {self.pct(steady)}; LangGraph's and CrewAI's vary a lot across repetitions, and each one's previous median lies within "
                 f"this run's repetitions; the new processes served up to {self.pct(slower)} less. The December 19 version did not have CrewAI yet, and the December 9 one "
                 f"compared only MHL 3.5.1 and LangGraph, with a measurement delay since fixed and described in the <a href=\"benchmark-en.html#resumo\">per-run report</a>.")

    def runs_section(self) -> str:
        t, x86, cfg, env = self.t, self.x86, self.x86.cfg, self.x86.env
        heads = [t("Rodada", "Run"), t("Instância e CPU", "Instance and CPU"), t("Medições", "Measurements"), t("Requisições", "Requests"),
                 t("Falhas", "Failures"), "Commit"]
        body = ""
        for run in self.runs:
            body += (f'<tr><th scope="row">{esc(run.machine)}<span class="sub">{esc(run.id)}</span></th><td>{esc(run.instance)}<span class="sub">{esc(run.cpu_name())}</span></td>'
                     f'<td class="num">{self.c.count(len(run.rows))}</td><td class="num">{self.c.count(run.total("requests"))}</td><td class="num">{self.c.count(run.total("failed"))}</td>'
                     f'<td>{self.commit_link(run)}</td></tr>')
        head = "".join(f"<th>{esc(h)}</th>" for h in heads)
        runs_table = table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>", t("Rodadas de concorrência na AWS", "Concurrency runs on AWS"))
        levels, engines = self.c.join(self.n(n) for n in x86.levels), env["engines"]
        net = lambda key: (f"Microsoft.Agents.AI.Workflows {engines[key]['Microsoft.Agents.AI.Workflows']} · ModelContextProtocol.AspNetCore "  # noqa: E731
                           f"{engines[key]['ModelContextProtocol.AspNetCore']} · .NET {engines[key]['.NET']} · {engines[key]['build'].split()[0]}")
        crew = engines["crewai"]
        rows = [
            (t("Níveis", "Levels"), t(f"{levels} clientes simultâneos", f"{levels} concurrent clients")),
            (t("Janela", "Window"), t(f"pelo menos {self.n(cfg['concurrency_warmup_s'])} s de aquecimento descartados, até todos os clientes terminarem a primeira requisição; "
                                      f"depois, {self.n(cfg['concurrency_window_s'])} s medidos, ou {self.n(WAVES)} vezes a mediana dessas primeiras requisições, se for mais. "
                                      f"{self.stretched()}",
                                      f"at least {self.n(cfg['concurrency_warmup_s'])} s of warm-up discarded, until every client has finished its first request; then "
                                      f"{self.n(cfg['concurrency_window_s'])} s measured, or {self.n(WAVES)} times the median of those first requests, if longer. "
                                      f"{self.stretched()}")),
            (t("Repetições", "Repetitions"), t(f"{cfg['concurrency_reps']} por nível e variante", f"{cfg['concurrency_reps']} per level and variant")),
            (t("Ordem", "Order"), self.order()),
            (t("Modelo", "Model"), t(f"simulado no gateway: {self.n(cfg['sim_latency_ms'])} ms por chamada, 2 chamadas por requisição (Domain e Intent em paralelo)",
                                     f"simulated by the gateway: {self.n(cfg['sim_latency_ms'])} ms per call, 2 calls per request (Domain and Intent in parallel)")),
            ("CPUs", t(f"harness e gateway na CPU {cfg['cpus']['harness']}; a variante medida, nas CPUs {cfg['cpus']['workload']}",
                       f"harness and gateway on CPU {cfg['cpus']['harness']}; the measured variant on CPUs {cfg['cpus']['workload']}")),
            ("MHL", t(f"{env['mhl'].split()[-1]} (binário da release, sha256 conferido)", f"{env['mhl'].split()[-1]} (release binary, SHA-256 verified)")),
            (t("LangGraph e Python puro", "LangGraph and plain Python"),
             t(f"LangGraph {env['langgraph']} · Python {env['python']} · uvicorn {x86.package('uvicorn')} com {cfg['langgraph_workers']} workers · SDK MCP {x86.package('mcp')}",
               f"LangGraph {env['langgraph']} · Python {env['python']} · uvicorn {x86.package('uvicorn')} with {cfg['langgraph_workers']} workers · MCP SDK {x86.package('mcp')}")),
            ("CrewAI", t(f"CrewAI {crew['crewai']} (um Flow, com kickoff_async) · o mesmo Python, num ambiente próprio · uvicorn {crew['uvicorn']} com "
                         f"{cfg['langgraph_workers']} workers · SDK MCP {crew['mcp']}, porque o CrewAI exige mcp<2",
                         f"CrewAI {crew['crewai']} (a Flow, with kickoff_async) · the same Python, in an environment of its own · uvicorn {crew['uvicorn']} with "
                         f"{cfg['langgraph_workers']} workers · MCP SDK {crew['mcp']}, because CrewAI requires mcp<2")),
            ("Agent Framework", net("agent-framework")), ("Agent Framework AOT", net("agent-framework-aot")),
            (t("Sistema", "System"), t(f"{env['os_release']}; diretório de trabalho e checkpoints em EBS gp3 ({env['work_dir_fs']})",
                                       f"{env['os_release']}; working directory and checkpoints on EBS gp3 ({env['work_dir_fs']})")),
        ]
        config = table_box('<table class="two-col"><tbody>' + "".join(f'<tr><th scope="row">{esc(k)}</th><td>{esc(v)}</td></tr>' for k, v in rows) + "</tbody></table>",
                           t("Configuração das rodadas", "Run configuration"))
        lede = t("Duas máquinas novas, uma por arquitetura, criadas para a rodada e destruídas ao fim. São as mesmas rodadas do relatório por execução: a concorrência é "
                 "uma das quatro suítes.",
                 "Two fresh machines, one per architecture, created for the run and destroyed at its end. They are the same runs as the per-run report's: concurrency is "
                 "one of the four suites.")
        return (f'<section id="rodadas"><h2>{esc(t("Rodadas", "Runs"))}</h2><p class="lede">{esc(lede)}</p>{runs_table}'
                f'<h3>{esc(t("Configuração", "Configuration"))}</h3>{config}</section>\n')

    def diagram(self) -> str:
        t, x86 = self.t, self.x86
        workers, latency = x86.cfg["langgraph_workers"], self.n(x86.cfg["sim_latency_ms"])
        region = lambda x, w: f'<rect x="{x}" y="30" width="{w}" height="262" rx="10" class="dregion" stroke-dasharray="5 4"/>'  # noqa: E731
        label = lambda x, y, content, cls: f'<text x="{x}" y="{y}" class="{cls}">{esc(content)}</text>'  # noqa: E731
        body = [
            region(10, 220), label(20, 22, "CPU 0", "dt"),
            box(22, 50, 196, 90, ["harness (benchmark.py)", t("N clientes em laço fechado:", "N clients in a closed loop:"),
                                  t("cada um espera a resposta", "each waits for the answer"), t("antes da próxima", "before the next one")]),
            box(22, 186, 196, 90, [t("gateway HTTP local", "local HTTP gateway"), t("responde como o modelo", "answers like the model"),
                                   t(f"depois de {latency} ms e anota", f"after {latency} ms and records"), t("cada chamada", "each call")]),
            region(310, 440), label(320, 22, t("CPUs 1–3 · uma variante por vez, num cgroup próprio", "CPUs 1–3 · one variant at a time, in a cgroup of its own"), "dt"),
            label(322, 50, t("servidores MCP: um por nível, atendendo todos os clientes", "MCP servers: one per level, serving every client"), "ds"),
            box(322, 58, 132, 84, ["MHL", "mhl serve mcp", t("1 processo Go", "1 Go process"), t("+ extensão do modelo", "+ model extension")]),
            box(464, 58, 132, 84, ["LangGraph, CrewAI", t("e Python puro", "and plain Python"), t("SDK MCP oficial", "official MCP SDK"),
                                   f"uvicorn · {workers} workers"]),
            box(606, 58, 132, 84, ["Agent Framework", t("SDK MCP oficial", "official MCP SDK"), "Kestrel", t("1 processo", "1 process")]),
            label(322, 176, t("processos novos: um por requisição, num diretório novo", "new processes: one per request, in a fresh directory"), "ds"),
            box(322, 184, 132, 84, ["MHL", "mhl run", t("+ extensão do modelo", "+ model extension")]),
            box(464, 184, 132, 84, ["LangGraph, CrewAI", t("e Python puro", "and plain Python"), "python classify_….py", t("SQLite ou JSON", "SQLite or JSON")]),
            box(606, 184, 132, 84, ["Agent Framework", t("ReadyToRun ou", "ReadyToRun or"), "NativeAOT"]),
            arrow([(218, 95), (308, 95)], "tools/call", (263, 88)),
            arrow([(218, 125), (250, 125), (250, 222), (308, 222)], "exec", (282, 215)),
            arrow([(310, 268), (220, 268)], t("modelo", "model"), (265, 284)),
        ]
        need(len(KEYS) == 12, "the diagram counts twelve variants")
        name = t("Montagem da suíte: na CPU 0, o harness com N clientes em laço fechado e o gateway que simula o modelo; nas CPUs 1 a 3, uma das doze variantes por vez, num "
                 "cgroup próprio: o servidor MCP de um motor ou os processos novos dele",
                 "Suite set-up: on CPU 0, the harness with N closed-loop clients and the gateway that simulates the model; on CPUs 1 to 3, one of the twelve variants at a time, in "
                 "a cgroup of its own: one engine's MCP server or its new processes")
        caption = t(f"Um nível por vez: N clientes contra uma das doze variantes. Cada requisição faz duas chamadas ao gateway (Domain e Intent em paralelo), que responde depois de "
                    f"{latency} ms. O workflow é o do relatório por execução.",
                    f"One level at a time: N clients against one of the twelve variants. Each request makes two calls to the gateway (Domain and Intent in parallel), which answers after "
                    f"{latency} ms. The workflow is the per-run report's.")
        drawing = (f'<svg class="diagram" viewBox="0 0 760 300" role="img" aria-label="{esc(name)}" style="font-variant-ligatures:none">{MARKERS}{"".join(body)}</svg>')
        return f"<figure>{chart_box(drawing, name)}<figcaption>{esc(caption)}</figcaption></figure>"

    def method(self) -> str:
        t, x86, cfg = self.t, self.x86, self.x86.cfg
        latency, workers = self.n(cfg["sim_latency_ms"]), cfg["langgraph_workers"]
        items = [
            (t("Laço fechado.", "Closed loop."),
             t(f"N clientes (threads do harness) mandam uma requisição MCP <code>tools/call</code> cada e só mandam a próxima quando a resposta chega. Com modelo de {latency} ms e "
               f"orquestração zero, o teto é N ÷ {latency} ms: {self.rps(x86.ceiling(1))} com 1 cliente, {self.rps(x86.ceiling(self.top))} com {self.top}.",
               f"N clients (harness threads) each send an MCP <code>tools/call</code> request and send the next one only when the answer arrives. With a {latency} ms model and zero "
               f"orchestration, the ceiling is N ÷ {latency} ms: {self.rps(x86.ceiling(1))} with 1 client, {self.rps(x86.ceiling(self.top))} with {self.top}.")),
            (t("Seis servidores.", "Six servers."),
             t("O do MHL é o <code>mhl serve mcp --http</code>: um processo, que sobe a extensão do modelo uma vez e a compartilha entre as execuções. Os outros motores não trazem um "
               f"servidor MCP; os deste benchmark usam o SDK oficial do MCP de cada linguagem. LangGraph, CrewAI e Python puro: o SDK de Python, sem estado, sob o uvicorn com {workers} "
               f"workers, um por CPU da carga, cada um com até {LANGGRAPH_THREADS} threads; o CrewAI usa a versão 1 do SDK, a que ele aceita, e roda o Flow com "
               "<code>kickoff_async</code>. Agent Framework e AOT: o SDK de C# no Kestrel, num processo só.",
               "MHL's is <code>mhl serve mcp --http</code>: one process, which starts the model extension once and shares it across runs. The other engines ship no MCP server; this "
               f"benchmark's use each language's official MCP SDK. LangGraph, CrewAI and plain Python: the Python SDK, stateless, under uvicorn with {workers} workers, one per workload "
               f"CPU, each with up to {LANGGRAPH_THREADS} threads; CrewAI uses version 1 of the SDK, the one it accepts, and runs the Flow with <code>kickoff_async</code>. Agent "
               "Framework and AOT: the C# SDK on Kestrel, in a single process.")),
            (t("Processos novos.", "New processes."),
             t("O outro modo de atender a mesma carga: cada requisição inicia um processo, como em <code>mhl run</code>, e paga a partida inteira. São os mesmos programas do relatório por "
               "execução.",
               "The other way to serve the same load: each request starts a process, as in <code>mhl run</code>, and pays for the whole start-up. They are the per-run report's programs.")),
            (t("Mesmo workflow.", "Same workflow."),
             t(f"Domain e Intent em paralelo, depois Done, com os mesmos prompts (frases do MASSIVE). Cada resposta é conferida contra os rótulos esperados. O gateway responde como o modelo "
               f"depois de {latency} ms; nenhuma chamada foi a um modelo real.",
               f"Domain and Intent in parallel, then Done, with the same prompts (MASSIVE utterances). Every answer is checked against the expected labels. The gateway answers like the model "
               f"after {latency} ms; no call went to a live model.")),
            (t("Medição.", "Measurement."),
             t(f"Cada nível sobe um servidor novo (ou um cgroup novo, para os processos) e descarta o aquecimento: pelo menos {self.n(cfg['concurrency_warmup_s'])} s, e até "
               f"todos os clientes terminarem a primeira requisição. A janela medida dura {self.n(cfg['concurrency_window_s'])} s, ou {self.n(WAVES)} vezes a mediana dessas primeiras "
               "requisições quando isso é mais, para que a janela pegue várias levas de requisições mesmo quando cada uma leva dezenas de segundos. Vazão: requisições concluídas na "
               f"janela, mediana das {cfg['concurrency_reps']} repetições. Latência: cada requisição iniciada na janela, as repetições juntas. Orquestração: a latência menos a união "
               "dos intervalos das duas chamadas ao modelo daquela requisição, medidos no gateway.",
               f"Each level starts a fresh server (or a fresh cgroup, for the processes) and discards the warm-up: at least {self.n(cfg['concurrency_warmup_s'])} s, and until every "
               f"client has finished its first request. The measured window lasts {self.n(cfg['concurrency_window_s'])} s, or {self.n(WAVES)} times the median of those first requests "
               "when that is longer, so the window catches several waves of requests even when each one takes tens of seconds. Throughput: requests completed in the window, median "
               f"of the {cfg['concurrency_reps']} repetitions. Latency: every request started in the window, repetitions pooled. Orchestration: the latency minus the union of the "
               "intervals of that request's two model calls, measured at the gateway.")),
            (t("Memória e CPU.", "Memory and CPU."),
             t("Um cgroup v2 por nível: o servidor com seus filhos, ou todos os processos do nível juntos. Memória: <code>memory.peak</code> do cgroup (inclui cache de página) e a mediana da "
               "memória anônima na janela (<code>memory.stat</code>). CPU por requisição: <code>cpu.stat usage_usec</code> na janela ÷ requisições concluídas.",
               "One cgroup v2 per level: the server with its children, or every process of the level together. Memory: the cgroup's <code>memory.peak</code> (page cache included) and the "
               "median anonymous memory in the window (<code>memory.stat</code>). CPU per request: <code>cpu.stat usage_usec</code> in the window ÷ completed requests.")),
            (t("Isolamento.", "Isolation."),
             t("Harness e gateway na CPU 0, a variante nas CPUs 1–3 (<code>taskset</code>). A c7i roda sem SMT, com 4 núcleos físicos; a c7g tem 8 núcleos, e só 4 foram usados.",
               "Harness and gateway on CPU 0, the variant on CPUs 1–3 (<code>taskset</code>). The c7i runs without SMT, on 4 physical cores; the c7g has 8 cores, of which 4 were used.")),
        ]
        lis = "".join(f"<li><strong>{esc(head)}</strong> {body}</li>" for head, body in items)
        return (f'<section id="metodologia"><h2>{esc(t("Metodologia", "Methodology"))}</h2><ul class="plain">{lis}</ul>'
                f'<h3>{esc(t("Arquitetura", "Architecture"))}</h3>{self.diagram()}</section>\n')

    def throughput(self) -> str:
        t, x86, top = self.t, self.x86, self.top
        what, latency = t("Vazão", "Throughput"), self.n(x86.cfg["sim_latency_ms"])

        def tip(run, key, n):
            g = lambda m: run.get(key, n, m)  # noqa: E731
            return t(f"{self.rps(g('rps'))} (mediana; repetições de {self.n(g('rps_min'), 1)} a {self.n(g('rps_max'), 1)})\n{self.pct(g('rps') / run.ceiling(n))} do teto",
                     f"{self.rps(g('rps'))} (median; repetitions from {self.n(g('rps_min'), 1)} to {self.n(g('rps_max'), 1)})\n{self.pct(g('rps') / run.ceiling(n))} of the ceiling")

        charts = self.charts("rps", False, "rps", what, tip, lambda chart, run: chart.reference(points={n: run.ceiling(n) for n in run.levels}))
        figure = self.figure(charts, t("Requisições concluídas por segundo, mediana das repetições. Os níveis ficam a distâncias iguais no eixo horizontal (cada um 4× o anterior).",
                                       "Requests completed per second, median of the repetitions. The levels sit at equal distances on the horizontal axis (each 4× the previous one)."),
                             ref_key(t(f"teto do laço fechado (N ÷ {latency} ms)", f"closed-loop ceiling (N ÷ {latency} ms)")))
        heads = [t("Variante", "Variant")] + [t(f"{n} {'cliente' if n == 1 else 'clientes'}", f"{n} {'client' if n == 1 else 'clients'}") for n in x86.levels]
        heads += [t(f"% do teto com {top}", f"% of ceiling at {top}")]
        body = ""
        for run in self.runs:
            body += f'<tr class="group"><th colspan="{len(heads)}">{esc(run.machine)} · {esc(run.instance)}</th></tr>'
            for key in KEYS:
                cells = "".join(f'<td class="num">{self.n(run.get(key, n, "rps"), 1)}</td>' for n in run.levels)
                body += f'<tr><th scope="row">{esc(self.name(key))}</th>{cells}<td class="num">{self.pct(run.get(key, top, "rps") / run.ceiling(top))}</td></tr>'
            cells = "".join(f'<td class="num">{self.n(run.ceiling(n), 1)}</td>' for n in run.levels)
            body += f'<tr><th scope="row">{esc(t("Teto do laço fechado", "Closed-loop ceiling"))}</th>{cells}<td class="num">100%</td></tr>'
        head = "".join(f"<th>{esc(h)}</th>" for h in heads)
        table = table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>", t("Vazão por nível, em req/s", "Throughput by level, in req/s"))
        share = lambda r, k, n: r.get(k, n, "rps") / r.ceiling(n)  # noqa: E731
        need(all(share(r, k, n) > 0.965 for r in self.runs for k in SERVERS if k != "crewai-serve" for n in r.levels[:-1])
             and all(0.93 < share(r, "crewai-serve", n) < 0.975 and share(r, "crewai-serve", n) < min(share(r, k, n) for k in SERVERS if k != "crewai-serve")
                     for r in self.runs for n in r.levels[:-1]),
             "every server but CrewAI's is on the ceiling up to 16 clients; CrewAI's sits below all of them, 3% to 7% under the ceiling")
        crew = self.between([r.get("crewai-serve", r.levels[0], "orch") for r in self.runs], self.ms)
        gap = self.between([1 - share(r, "crewai-serve", n) for r in self.runs for n in r.levels[:-1]], self.pct)
        lede = t(f"Com servidor, MHL, Python puro e os dois Agent Framework ficam no teto em todos os níveis; o LangGraph, até {x86.levels[-2]} clientes. O CrewAI fica {gap} "
                 f"abaixo do teto desde 1 cliente, o peso da orquestração dele ({crew} por requisição), e com {top} os dois se afastam mais. Com um processo novo por requisição, a partida "
                 f"consome a CPU e a vazão encosta no limite das {x86.workload_cpus()} CPUs: o LangGraph e o CrewAI já com {x86.levels[1]} clientes, o Agent Framework com "
                 f"{x86.levels[2]}, o Python puro com {top}. O MHL e o Agent Framework AOT gastam pouca CPU na partida e acompanham o teto de perto até {top} clientes.",
                 f"With a server, MHL, plain Python and both Agent Frameworks stay on the ceiling at every level; LangGraph, up to {x86.levels[-2]} clients. CrewAI sits {gap} "
                 f"below it from 1 client on, the weight of its orchestration ({crew} per request), and at {top} both leave it further. With a new process per request, start-up "
                 f"eats the CPU and throughput hits the limit of the {x86.workload_cpus()} CPUs: LangGraph and CrewAI already at {x86.levels[1]} clients, Agent Framework at "
                 f"{x86.levels[2]}, plain Python at {top}. MHL and Agent Framework AOT spend little CPU starting up and stay close to the ceiling up to {top} clients.")
        need(all(share(r, k, top) > 0.96 for r in self.runs for k in SERVERS if k not in ("langgraph-serve", "crewai-serve")),
             "four servers stay on the ceiling at every level")
        need(all(r.get(k, top, "rps") / r.ceiling(top) > 0.9 for r in self.runs for k in ("mhl", "agent-framework-aot")),
             "MHL's and AOT's new processes stay close to the ceiling")
        need(all(r.cpus_used("agent-framework", r.levels[2]) > 2.9 and r.cpus_used("mhl", top) < 2.9
                 and r.cpus_used("python", r.levels[2]) < 2.8 and r.cpus_used("python", top) > 2.9
                 and r.cpus_used("langgraph", r.levels[1]) > 2.4 and r.cpus_used("crewai", r.levels[1]) > 2.9 for r in self.runs), "where each engine saturates the CPUs")
        return (f'<section id="vazao"><h2>{esc(what)}</h2><p class="lede">{esc(lede)}</p>{figure}'
                f'<h3>{esc(t("Vazão por nível (req/s, mediana)", "Throughput by level (req/s, median)"))}</h3>{table}</section>\n')

    def latency(self) -> str:
        t, x86, top = self.t, self.x86, self.top
        model = t(f"modelo: {self.n(x86.cfg['sim_latency_ms'])} ms", f"model: {self.n(x86.cfg['sim_latency_ms'])} ms")

        def tip(run, key, n):
            g = lambda m: self.ms(run.get(key, n, m))  # noqa: E731
            count = self.c.count(run.get(key, n, "requests"))
            return f"p50 {g('p50')} · p95 {g('p95')} · p99 {g('p99')}\n" + t(f"{count} requisições", f"{count} requests")

        charts = self.charts("p95", True, "ms", t("Latência p95", "p95 latency"), tip, lambda chart, run: chart.reference(value=run.cfg["sim_latency_ms"], label=model))
        figure = self.figure(charts, t("p95 da latência de cada requisição iniciada na janela, as três repetições juntas. Escala logarítmica, diferente nos dois pares de painéis.",
                                       "p95 of the latency of every request started in the window, the three repetitions pooled. Logarithmic scale, different in the two pairs of panels."))
        below = x86.levels[-2]
        near = max(r.get(k, n, "p95") for r in self.runs for k in SERVERS for n in r.levels[:-1])
        lede = t(f"Até {below} clientes, todos os servidores ficam perto dos {self.n(x86.cfg['sim_latency_ms'])} ms do modelo (p95 de no máximo {self.ms(near)} nas duas máquinas). Com {top}, no "
                 f"x86: {self.listed(x86, SERVERS, 'p95', self.ms)}. Com processos novos, quem satura a CPU forma fila: {self.listed(x86, COLD, 'p95', self.ms)}.",
                 f"Up to {below} clients, every server stays close to the model's {self.n(x86.cfg['sim_latency_ms'])} ms (a p95 of at most {self.ms(near)} on both machines). At {top}, on x86: "
                 f"{self.listed(x86, SERVERS, 'p95', self.ms)}. With new processes, whoever saturates the CPU builds a queue: {self.listed(x86, COLD, 'p95', self.ms)}.")
        return f'<section id="latencia"><h2>{esc(t("Latência", "Latency"))}</h2><p class="lede">{esc(lede)}</p>{figure}</section>\n'

    def orchestration(self) -> str:
        t, x86, arm, top = self.t, self.x86, self.arm, self.top
        what = t("Orquestração por requisição", "Orchestration per request")

        def tip(run, key, n):
            return f"{t('mediana', 'median')} {self.ms(run.get(key, n, 'orch'))} · p95 {self.ms(run.get(key, n, 'orch95'))}"

        figure = self.figure(self.charts("orch", True, "ms", what, tip),
                             t("Mediana por requisição do tempo fora do modelo: a latência menos a união das duas chamadas ao modelo. Escala logarítmica, diferente nos dois pares de painéis.",
                               "Median per request of the time outside the model: the latency minus the union of the two model calls. Logarithmic scale, different in the two pairs of panels."))
        first = x86.levels[0]
        lede = t(f"Tudo o que não é o modelo: receber a requisição, rodar o workflow, gravar os checkpoints e responder; nos processos novos, também partir e terminar. O servidor do MHL gasta "
                 f"{self.ms(x86.get('mhl-serve', first, 'orch'))} com {first} cliente e {self.ms(x86.get('mhl-serve', top, 'orch'))} com {top} (x86), o menor dos seis; no Graviton, "
                 f"{self.ms(arm.get('mhl-serve', top, 'orch'))} com {top}. Com um processo novo e {first} cliente, {self.ms(x86.get('mhl', first, 'orch'))}.",
                 f"Everything that is not the model: receiving the request, running the workflow, writing checkpoints and answering; for new processes, also starting and exiting. MHL's server spends "
                 f"{self.ms(x86.get('mhl-serve', first, 'orch'))} with {first} client and {self.ms(x86.get('mhl-serve', top, 'orch'))} with {top} (x86), the lowest of the six; on Graviton, "
                 f"{self.ms(arm.get('mhl-serve', top, 'orch'))} with {top}. With a new process and {first} client, {self.ms(x86.get('mhl', first, 'orch'))}.")
        return f'<section id="orquestracao"><h2>{esc(what)}</h2><p class="lede">{esc(lede)}</p>{figure}</section>\n'

    def memory(self) -> str:
        t, x86, top = self.t, self.x86, self.top
        workers = x86.cfg["langgraph_workers"]

        def tip(run, key, n):
            return t(f"pico {self.mb(run.get(key, n, 'mem'))} · anônima {self.mb(run.get(key, n, 'anon'))}",
                     f"peak {self.mb(run.get(key, n, 'mem'))} · anonymous {self.mb(run.get(key, n, 'anon'))}")

        figure = self.figure(self.charts("mem", True, "mb", t("Pico de memória", "Peak memory"), tip),
                             t("Pico do cgroup do nível (memory.peak, com cache de página), mediana das repetições. A memória anônima está na dica de cada ponto e nas tabelas. Escala logarítmica, "
                               "diferente nos dois pares de painéis.",
                               "Peak of the level's cgroup (memory.peak, page cache included), median of the repetitions. Anonymous memory is in each point's tooltip and in the tables. Logarithmic "
                               "scale, different in the two pairs of panels."))
        lede = t(f"Um servidor é um processo só (o MHL, mais a extensão do modelo; o Agent Framework) ou {workers} (os workers de Python, cada um com o seu interpretador). Os processos novos somam "
                 f"um por cliente: com {top}, {self.listed(x86, COLD, 'mem', self.mb)} (x86).",
                 f"A server is a single process (MHL, plus the model extension; Agent Framework) or {workers} (the Python workers, each with its own interpreter). New processes add one per client: "
                 f"with {top}, {self.listed(x86, COLD, 'mem', self.mb)} (x86).")
        note = t(f"O pico do servidor MHL cresce com a carga ({self.mb(x86.get('mhl-serve', 1, 'mem'))} com 1 cliente, {self.mb(x86.get('mhl-serve', top, 'mem'))} com {top}) mais do que a memória "
                 f"anônima ({self.mb(x86.get('mhl-serve', 1, 'anon'))} e {self.mb(x86.get('mhl-serve', top, 'anon'))}): a diferença é cache de página, que inclui os checkpoints que cada execução "
                 "grava. As páginas dos executáveis, já em cache, não entram em nenhum dos motores.",
                 f"The MHL server's peak grows with the load ({self.mb(x86.get('mhl-serve', 1, 'mem'))} with 1 client, {self.mb(x86.get('mhl-serve', top, 'mem'))} with {top}) faster than its anonymous "
                 f"memory ({self.mb(x86.get('mhl-serve', 1, 'anon'))} and {self.mb(x86.get('mhl-serve', top, 'anon'))}): the difference is page cache, which includes the checkpoints each run writes. "
                 "The executables' pages, already cached, count for none of the engines.")
        return (f'<section id="memoria"><h2>{esc(t("Memória", "Memory"))}</h2><p class="lede">{esc(lede)}</p>{figure}<p class="note">{esc(note)}</p></section>\n')

    def cpu(self) -> str:
        t, x86, top = self.t, self.x86, self.top

        def tip(run, key, n):
            used = self.n(run.cpus_used(key, n), 2)
            return t(f"{self.ms(run.get(key, n, 'cpu'))} por requisição\n{used} CPU em uso na janela", f"{self.ms(run.get(key, n, 'cpu'))} per request\n{used} CPU in use over the window")

        figure = self.figure(self.charts("cpu", True, "ms", t("CPU por requisição", "CPU per request"), tip),
                             t("CPU do cgroup na janela ÷ requisições concluídas, mediana das repetições. Escala logarítmica, diferente nos dois pares de painéis.",
                               "The cgroup's CPU over the window ÷ completed requests, median of the repetitions. Logarithmic scale, different in the two pairs of panels."))
        cost = lambda k: x86.get(k, top, "cpu") / x86.get(k + "-serve", top, "cpu")  # noqa: E731
        lede = t(f"Com {top} clientes (x86), por requisição, nos servidores: {self.listed(x86, SERVERS, 'cpu', self.ms)}. Um processo novo custa muito mais: {self.x(cost('mhl'))} o servidor no MHL, "
                 f"{self.x(cost('langgraph'))} no LangGraph, {self.x(cost('crewai'))} no CrewAI, {self.x(cost('agent-framework-aot'))} no Agent Framework AOT.",
                 f"With {top} clients (x86), per request, in the servers: {self.listed(x86, SERVERS, 'cpu', self.ms)}. A new process costs much more: {self.x(cost('mhl'))} the server for MHL, "
                 f"{self.x(cost('langgraph'))} for LangGraph, {self.x(cost('crewai'))} for CrewAI, {self.x(cost('agent-framework-aot'))} for Agent Framework AOT.")
        used = self.c.join(f"{self.engine(k)} {self.n(x86.cpus_used(k, top), 2)}" for k in SERVERS)
        note = t(f"CPUs em uso pelos servidores com {top} clientes (x86), de {x86.workload_cpus()} disponíveis: {used}. O JIT do .NET ainda otimiza código durante a medida: com 1 cliente, a CPU por "
                 "requisição do Agent Framework inclui esse trabalho.",
                 f"CPUs in use by the servers with {top} clients (x86), out of {x86.workload_cpus()}: {used}. .NET's JIT still optimizes code during the measurement: with 1 client, Agent Framework's CPU "
                 "per request includes that work.")
        return (f'<section id="cpu"><h2>CPU</h2><p class="lede">{esc(lede)}</p>{figure}<p class="note">{esc(note)}</p></section>\n')

    def tables(self) -> str:
        t = self.t
        heads = [t("Variante", "Variant"), t("Vazão", "Throughput"), t("Latência p50 · p95 · p99", "Latency p50 · p95 · p99"),
                 t("Orquestração (mediana)", "Orchestration (median)"), t("Memória (pico)", "Memory (peak)"),
                 t("CPU por requisição", "CPU per request"), t("Requisições", "Requests")]
        out = ""
        for run in self.runs:
            body = ""
            for n in run.levels:
                level = t("1 cliente", "1 client") if n == 1 else t(f"{n} clientes simultâneos", f"{n} concurrent clients")
                body += f'<tr class="group"><th colspan="{len(heads)}">{esc(level)}</th></tr>'
                for key in KEYS:
                    g = lambda m: run.get(key, n, m)  # noqa: E731
                    body += (f'<tr><th scope="row">{esc(self.name(key))}</th>'
                             f'<td class="num"><strong>{esc(self.rps(g("rps")))}</strong><span class="sub">{self.n(g("rps_min"), 1)}–{self.n(g("rps_max"), 1)}</span></td>'
                             f'<td class="num"><strong>{self.ms(g("p50"))} · {self.ms(g("p95"))} · {self.ms(g("p99"))}</strong></td>'
                             f'<td class="num"><strong>{self.ms(g("orch"))}</strong><span class="sub">p95 {self.ms(g("orch95"))}</span></td>'
                             f'<td class="num"><strong>{self.mb(g("mem"))}</strong><span class="sub">{esc(t("anônima", "anonymous"))} {self.mb(g("anon"))}</span></td>'
                             f'<td class="num"><strong>{self.ms(g("cpu"))}</strong></td><td class="num"><strong>{self.c.count(g("requests"))}</strong></td></tr>')
            head = "".join(f"<th>{esc(h)}</th>" for h in heads)
            label = t(f"Medições por nível · {run.machine}", f"Measurements by level · {run.machine}")
            out += (f'<h3>{esc(run.machine)} · {esc(run.instance)}</h3>' + table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>", label))
        lede = t("Cada nível de cada variante, nas duas máquinas. Vazão: mediana e intervalo das repetições. Latência e orquestração: todas as requisições das repetições juntas. Memória e CPU: "
                 "mediana das repetições.",
                 "Every level of every variant, on both machines. Throughput: median and range of the repetitions. Latency and orchestration: every request of the repetitions pooled. Memory and CPU: "
                 "median of the repetitions.")
        return f'<section id="tabelas"><h2>{esc(t("Tabelas", "Tables"))}</h2><p class="lede">{esc(lede)}</p>{out}</section>\n'

    def limits(self) -> str:
        t, x86 = self.t, self.x86
        cfg = x86.cfg
        items = [
            t(f"Só o MHL traz um servidor MCP pronto. Os outros foram escritos para este benchmark, com o SDK oficial do MCP: um jeito razoável de servir cada motor, não o único. O uvicorn roda com "
              f"{cfg['langgraph_workers']} workers; o LangGraph Platform e outros servidores não foram medidos.",
              f"Only MHL ships an MCP server. The others were written for this benchmark with the official MCP SDK: a reasonable way to serve each engine, not the only one. uvicorn runs with "
              f"{cfg['langgraph_workers']} workers; LangGraph Platform and other servers were not measured."),
            t(f"A carga não satura os servidores: com {self.top} clientes, o modelo é o limite. O teste mostra que eles acompanham essa carga e a que custo, não a vazão máxima de cada um.",
              f"The load does not saturate the servers: with {self.top} clients, the model is the limit. The test shows that they keep up with this load and at what cost, not each one's maximum throughput."),
            t("Laço fechado: os clientes esperam cada resposta, então a carga se ajusta ao servidor. Um teste com taxa de chegada fixa (laço aberto) mostraria as filas de outro jeito.",
              "Closed loop: clients wait for each answer, so the load adapts to the server. A test with a fixed arrival rate (open loop) would show queueing differently."),
            t(f"Modelo simulado com {self.n(cfg['sim_latency_ms'])} ms fixos. Com um modelo real, a latência varia muito mais e a orquestração pesa menos no total; na CPU e na memória, pesa o mesmo.",
              f"A simulated model with a fixed {self.n(cfg['sim_latency_ms'])} ms. With a live model, latency varies much more and orchestration weighs less in the total; in CPU and memory it weighs the same."),
            t(f"Janelas de pelo menos {self.n(cfg['concurrency_window_s'])} s, {cfg['concurrency_reps']} repetições, uma instância por tipo, uma zona, um dia.",
              f"Windows of at least {self.n(cfg['concurrency_window_s'])} s, {cfg['concurrency_reps']} repetitions, one instance per type, one zone, one day."),
            t("O pico de memória do cgroup inclui cache de página; a memória anônima é a medida mais próxima do que os processos alocam.",
              "The cgroup's memory peak includes page cache; anonymous memory is the closer measure of what the processes allocate."),
            t(f"Todos gravam checkpoints a cada passo, no mesmo disco e sem fsync: o MHL, o CrewAI e o Agent Framework em arquivos, o LangGraph e o Python puro em SQLite (WAL, "
              f"synchronous={cfg['langgraph_sqlite_synchronous']}).",
              f"All of them write checkpoints at every step, on the same disk and without fsync: MHL, CrewAI and Agent Framework to files, LangGraph and plain Python to SQLite "
              f"(WAL, synchronous={cfg['langgraph_sqlite_synchronous']})."),
            t("Conflito de interesse: o benchmark, inclusive o código e os servidores dos outros motores, foi escrito e rodado pelo autor do MHL. Correções são bem-vindas via issue.",
              "Conflict of interest: the benchmark, including the other engines' code and servers, was written and run by MHL's author. Corrections are welcome as issues."),
        ]
        lis = "".join(f"<li>{esc(item)}</li>" for item in items)
        return f'<section id="limites"><h2>{esc(t("Limites", "Limits"))}</h2><ul class="plain">{lis}</ul></section>\n'

    def sources(self) -> str:
        t, commit = self.t, self.commit_link(self.x86)
        data = lambda run_id: (f'<a href="benchmarks/{run_id}/manifest.json"><code>manifest.json</code></a> · '  # noqa: E731
                               f'<a href="benchmarks/{run_id}/results.jsonl"><code>results.jsonl</code></a>')
        items = [f"{esc(run.machine)} · <code>{esc(run.id)}</code> · {data(run.id)}" for run in self.runs]
        items += [t(f"Rodada anterior (20 de dezembro, MHL 3.9.0, os mesmos seis motores): <code>{run_id}</code> · {data(run_id)}",
                    f"Earlier run (December 20, MHL 3.9.0, the same six engines): <code>{run_id}</code> · {data(run_id)}") for run_id in PREVIOUS_RUN_IDS]
        items += [t(f"Rodada anterior (19 de dezembro, MHL 3.9.0, cinco motores, sem o CrewAI): <code>{run_id}</code> · {data(run_id)}",
                    f"Earlier run (December 19, MHL 3.9.0, five engines, without CrewAI): <code>{run_id}</code> · {data(run_id)}") for run_id in FIVE_RUN_IDS]
        items += [t(f"Rodada anterior (9 de dezembro, MHL 3.5.1, só MHL e LangGraph): <code>{run_id}</code> · {data(run_id)}",
                    f"Earlier run (December 9, MHL 3.5.1, only MHL and LangGraph): <code>{run_id}</code> · {data(run_id)}") for run_id in OLD_RUN_IDS]
        items += [
            t("Gerador desta página: <code>benchmark/site_concurrency.py</code>, que lê só os dados publicados acima. Para refazer: <code>cd benchmark &amp;&amp; .venv/bin/python "
              "site_concurrency.py</code>.",
              "Generator of this page: <code>benchmark/site_concurrency.py</code>, which reads only the data published above. To rebuild: <code>cd benchmark &amp;&amp; .venv/bin/python "
              "site_concurrency.py</code>."),
            t(f"Harness no commit {commit}: <code>benchmark/serve.py</code> (a suíte), <code>benchmark/workflows/</code> (os servidores MCP) e <code>benchmark/aws/</code>. Para rodar de novo: "
              "<code>benchmark/aws/run.sh --engines all --suites concurrency</code>.",
              f"Harness at commit {commit}: <code>benchmark/serve.py</code> (the suite), <code>benchmark/workflows/</code> (the MCP servers) and <code>benchmark/aws/</code>. To run it again: "
              "<code>benchmark/aws/run.sh --engines all --suites concurrency</code>."),
            t('Relatório por execução (sobrecarga, escala, retomada, qualidade, custo): <a href="benchmark.html">MHL, LangGraph, CrewAI, Agent Framework e Python puro na AWS</a>.',
              'Per-run report (overhead, scaling, recovery, accuracy, cost): <a href="benchmark-en.html">MHL, LangGraph, CrewAI, Agent Framework and plain Python on AWS</a>.'),
            t('Dados: <a href="https://github.com/alexa/massive">MASSIVE 1.1</a> (<a href="benchmarks/20261208-135435/MASSIVE-LICENSE.txt">CC BY 4.0</a>), frases da partição de teste pt-PT '
              'embrulhadas em prompts de classificação. MASSIVE © Amazon.com Inc. ou suas afiliadas.',
              'Data: <a href="https://github.com/alexa/massive">MASSIVE 1.1</a> (<a href="benchmarks/20261208-135435/MASSIVE-LICENSE.txt">CC BY 4.0</a>), utterances of the pt-PT test split '
              'wrapped in classification prompts. MASSIVE © Amazon.com Inc. or its affiliates.'),
        ]
        lis = "".join(f"<li>{item}</li>" for item in items)
        return f'<section id="fontes"><h2>{esc(t("Fontes e reprodução", "Sources and reproduction"))}</h2><ul class="plain">{lis}</ul></section>\n'

    def main(self) -> str:
        parts = [self.intro(), self.summary(), self.runs_section(), self.method(), self.throughput(), self.latency(),
                 self.orchestration(), self.memory(), self.cpu(), self.tables(), self.limits(), self.sources()]
        return "\n".join(parts)

    def head_meta(self) -> dict:
        t = self.t
        title = t("MHL e outros motores sob concorrência — Meta-Harness Language", "MHL and other engines under concurrency — Meta-Harness Language")
        description = t("MHL, LangGraph, CrewAI, Microsoft Agent Framework e Python puro como servidores MCP e como processos novos, com 1 a 64 clientes simultâneos, em x86 e Graviton na AWS: vazão, "
                        "latência, orquestração, memória e CPU.",
                        "MHL, LangGraph, CrewAI, Microsoft Agent Framework and plain Python as MCP servers and as new processes, with 1 to 64 concurrent clients, on x86 and Graviton on AWS: throughput, "
                        "latency, orchestration, memory and CPU.")
        return {"title": title, "description": description}


def replace_once(source: str, pattern: str, replacement, what: str) -> str:
    result, count = re.subn(pattern, replacement, source, count=1)
    if count != 1:
        raise SystemExit(f"the chrome page has no {what}")
    return result


def render(page: Page, chrome: str, pages: dict = PAGE) -> str:
    """The chrome page (benchmark.html or benchmark-en.html) with this page's metadata and <main>;
    pages: the file of each edition."""
    lang, meta = page.lang, page.head_meta()
    start, end = chrome.index("  <main"), chrome.index("  </main>")
    head, tail = chrome[:start], chrome[end:]
    own, other = pages[lang], pages["en" if lang == "pt" else "pt"]
    title, description = esc(meta["title"]), esc(meta["description"])
    head = replace_once(head, r"<title>[^<]*</title>", lambda _: f"<title>{title}</title>", "title")
    for attr in ('name="description"', 'property="og:description"', 'name="twitter:description"'):
        head = replace_once(head, rf'<meta {attr} content="[^"]*">', lambda _, a=attr: f'<meta {a} content="{description}">', attr)
    for attr in ('property="og:title"', 'name="twitter:title"'):
        head = replace_once(head, rf'<meta {attr} content="[^"]*">', lambda _, a=attr: f'<meta {a} content="{title}">', attr)
    head = replace_once(head, r'<meta property="og:url" content="[^"]*">',
                        lambda _: f'<meta property="og:url" content="{SITE_URL}{own}">', "og:url")
    head = replace_once(head, r'<link rel="canonical" href="[^"]*">',
                        lambda _: f'<link rel="canonical" href="{SITE_URL}{own}">', "canonical link")
    head = replace_once(head, r'<link rel="alternate" hreflang="en" href="[^"]*">',
                        lambda _: f'<link rel="alternate" hreflang="en" href="{pages["en"]}">', "English alternate")
    head = replace_once(head, r'<link rel="alternate" hreflang="pt-BR" href="[^"]*">',
                        lambda _: f'<link rel="alternate" hreflang="pt-BR" href="{pages["pt"]}">', "Portuguese alternate")
    head = replace_once(head, r'(<a id="lang-toggle" [^>]*?href=")[^"]*(")', lambda m: f"{m.group(1)}{other}{m.group(2)}",
                        "edition link")
    main = f'  <main id="main" class="wrap benchmark-report" lang="{HTML_LANG[lang]}">\n{unique_markers(page.main())}'
    return head + main + tail


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Builds the site's concurrency report from the published runs.")
    parser.add_argument("runs", nargs="*", default=list(RUN_IDS), help="run ids under <site>/benchmarks/")
    parser.add_argument("--site", type=Path, default=SITE, help="the site directory (default: docs/site)")
    args = parser.parse_args(argv)
    runs = [Run(args.site / "benchmarks" / run_id) for run_id in args.runs]
    if sorted(r.arch for r in runs) != ["arm64", "x86_64"]:
        raise SystemExit("expected one x86_64 run and one arm64 run")
    previous = [report.Analysis(args.site / "benchmarks" / run_id) for run_id in PREVIOUS_RUN_IDS]
    for lang in ("pt", "en"):
        chrome = (args.site / CHROME[lang]).read_text(encoding="utf-8")
        path = args.site / PAGE[lang]
        path.write_text(render(Page(runs, lang, previous), chrome), encoding="utf-8")
        print(path)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

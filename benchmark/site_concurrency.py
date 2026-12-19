"""The concurrency report of the site: docs/site/benchmark-concurrency.html (pt-BR) and
benchmark-concurrency-en.html, from the published runs of the concurrency suite.

It reads the runs as published, from docs/site/benchmarks/<run id>/ (manifest.json and
results.jsonl), so the pages can be rebuilt from the public data alone. The header and footer come
from benchmark.html / benchmark-en.html: only the head's metadata, the link to the other edition and
the <main> are this script's.

Usage, from benchmark/: .venv/bin/python site_concurrency.py [--site ../docs/site] [run id ...]
"""
import argparse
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
RUN_IDS = ("aws-x86_64-20261209-110306", "aws-arm64-20261209-110306")
PAGE = {"pt": "benchmark-concurrency.html", "en": "benchmark-concurrency-en.html"}
CHROME = {"pt": "benchmark.html", "en": "benchmark-en.html"}
HTML_LANG = {"pt": "pt-BR", "en": "en"}
SITE_URL = "https://mh-language.github.io/mhl-core-runtime/"
REPO = "https://github.com/mh-language/mhl-core-runtime"
KEYS = ("mhl-serve", "langgraph-serve", "mhl", "langgraph")
SERVERS = ("mhl-serve", "langgraph-serve")  # the published page compares these two, whatever else a run has
COLOR = report.COLOR
ARCH = {"x86_64": "x86", "arm64": "Graviton"}
MONTHS = {"pt": ("janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro",
                 "outubro", "novembro", "dezembro"),
          "en": ("January", "February", "March", "April", "May", "June", "July", "August", "September",
                 "October", "November", "December")}
NAMES = {"pt": {"mhl-serve": "MHL · servidor MCP", "langgraph-serve": "LangGraph · servidor MCP",
                "mhl": "MHL · processos frios", "langgraph": "LangGraph · processos frios"},
         "en": {"mhl-serve": "MHL · MCP server", "langgraph-serve": "LangGraph · MCP server",
                "mhl": "MHL · cold processes", "langgraph": "LangGraph · cold processes"}}
SHORT = {"pt": {"mhl-serve": "MHL servidor", "langgraph-serve": "LangGraph servidor", "mhl": "MHL frio",
                "langgraph": "LangGraph frio"},
         "en": {"mhl-serve": "MHL server", "langgraph-serve": "LangGraph server", "mhl": "MHL cold",
                "langgraph": "LangGraph cold"}}
SECTIONS = (("resumo", "Resumo", "Summary"), ("rodadas", "Rodadas", "Runs"),
            ("metodologia", "Metodologia", "Methodology"), ("vazao", "Vazão", "Throughput"),
            ("latencia", "Latência", "Latency"), ("orquestracao", "Orquestração", "Orchestration"),
            ("memoria", "Memória", "Memory"), ("cpu", "CPU", "CPU"), ("tabelas", "Tabelas", "Tables"),
            ("limites", "Limites", "Limits"), ("fontes", "Fontes", "Sources"))
LANGGRAPH_THREADS = 256  # BENCH_LANGGRAPH_THREADS' default in workflows/classify_langgraph_mcp.py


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
    overflow = ys[-1] - bottom if ys else 0
    if overflow > 0:
        ys = [y - overflow for y in ys]
        for i in range(len(ys) - 2, -1, -1):
            ys[i] = min(ys[i], ys[i + 1] - gap)
    ys = [max(y, top) for y in ys]
    return [(y, name) for y, (_, name) in zip(ys, ends)]


class Chart:
    """One panel: a metric against the concurrency level, one line per variant, colored by engine and
    drawn by mode (solid with filled markers: server; dashed with hollow ones: cold processes)."""
    width, height, left, right, top, pad = 450, 270, 64, 132, 30, 36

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
        for key, points, tip in sorted(self.series, key=lambda s: s[0] in SERVERS):
            color, served = COLOR[key], key in SERVERS
            known = sorted(points.items())
            path = " ".join(f"{sx(n):.1f},{sy(v):.1f}" for n, v in known)
            dash = "" if served else ' stroke-dasharray="5 4"'
            body.append(f'<polyline points="{path}" fill="none" stroke="{color}" stroke-width="2"{dash} '
                        'stroke-linejoin="round" stroke-linecap="round"/>')
            for n, v in known:
                fill = color if served else "var(--surface)"
                body.append(f'<circle cx="{sx(n):.1f}" cy="{sy(v):.1f}" r="4" fill="{fill}" stroke="{color}" stroke-width="2"/>')
                body.append(f'<circle cx="{sx(n):.1f}" cy="{sy(v):.1f}" r="12" class="hit" tabindex="0" '
                            f'data-tip="{esc(tip(n))}"/>')
            ends.append((sy(known[-1][1]) + 4, SHORT[p.lang][key]))
        x_end = sx(levels[-1]) + 12
        for y, name in place_labels(ends, self.top + 4, bottom):
            body.append(text(x_end, y, name, "t small"))
        return chart_box(svg(w, h, self.label, body), self.label)


def swatch(key: str) -> str:
    return report.line_swatch(key)


def legend(page, keys, extra="") -> str:
    items = "".join(f'<span class="key">{swatch(k)}{esc(NAMES[page.lang][k])}</span>' for k in keys)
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


MARKERS = ('<defs><marker id="ah" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" '
           'orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="currentColor"/></marker></defs>')


# --- the page -------------------------------------------------------------------------------------

class Page:
    def __init__(self, runs, lang: str):
        self.runs, self.lang = runs, lang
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

    def name(self, key: str) -> str:
        return NAMES[self.lang][key]

    # pieces
    def tile(self, title, entries, note) -> str:
        rows = "".join(f'<div class="kv"><i style="background:{color}"></i><span>{esc(label)}</span><b>{esc(value)}</b></div>'
                       for label, color, value in entries)
        return f'<div class="tile"><div class="tile-label">{esc(title)}</div>{rows}<div class="tile-note">{esc(note)}</div></div>'

    def pair(self, run, metric, fmt, a="mhl-serve", b="langgraph-serve", n=None):
        n = n or self.top
        return [("MHL", COLOR[a], fmt(run.get(a, n, metric))), ("LangGraph", COLOR[b], fmt(run.get(b, n, metric)))]

    def ratio(self, run, metric, a="mhl-serve", b="langgraph-serve", n=None):
        n = n or self.top
        return run.get(b, n, metric) / run.get(a, n, metric)

    def growth(self, run, key):
        return run.get(key, self.top, "rps") / run.get(key, run.levels[0], "rps")

    def figure(self, charts, caption, keys_html) -> str:
        panels = "".join(f'<div class="panel">{chart.render()}</div>' for chart in charts)
        return f'<figure>{keys_html}<div class="panels">{panels}</div><figcaption>{caption}</figcaption></figure>'

    def panel_title(self, run, what=None) -> str:
        head = f"{run.machine} · {run.instance}"
        return f"{what} · {head}" if what else head

    def chart(self, run, metric, log, unit, what, tip, title=None, keys=KEYS):
        title = title or self.panel_title(run)
        chart = Chart(self, title, log, unit, f"{what}: {title}")
        for key in keys:
            chart.add(key, {n: run.get(key, n, metric) for n in run.levels},
                      lambda n, key=key: f"{self.name(key)} · {run.machine}\nN = {self.n(n)} · {tip(run, key, n)}")
        return chart

    # sections
    def intro(self) -> str:
        x86, arm, env = self.x86, self.arm, self.x86.env
        levels = self.c.join(self.n(n) for n in x86.levels)
        h1 = self.t("MHL × LangGraph sob concorrência: servidores MCP e processos frios",
                    "MHL × LangGraph under concurrency: MCP servers and cold processes")
        region = x86.env["ec2"]["region"]
        cpu_x86 = x86.cpu_name().replace("Platinum ", "")
        lead = self.t(
            f"Duas rodadas em {region}, {self.date(x86)}: x86 ({x86.instance.split('.')[0]}, {cpu_x86}) e Graviton "
            f"({arm.instance.split('.')[0]}, {arm.env['cpu_details']['BIOS Model name'].replace('AWS ', '')}), com "
            f"{levels} clientes simultâneos.",
            f"Two runs in {region}, {self.date(x86)}: x86 ({x86.instance.split('.')[0]}, {cpu_x86}) and Graviton "
            f"({arm.instance.split('.')[0]}, {arm.env['cpu_details']['BIOS Model name'].replace('AWS ', '')}), with "
            f"{levels} concurrent clients.")
        versions = (f" MHL {env['mhl'].split()[-1]} · LangGraph {env['langgraph']} · "
                    f"{self.t('SDK MCP', 'MCP SDK')} {x86.package('mcp')} · Python {env['python']}.")
        other = self.t(
            'Complementa o <a href="benchmark.html">relatório por execução</a>, que mede uma execução por vez: '
            'sobrecarga, escala, retomada e qualidade.',
            'It complements the <a href="benchmark-en.html">per-run report</a>, which measures one run at a time: '
            'overhead, scaling, resumption and quality.')
        nav = "".join(f'<a href="#{sid}">{esc(self.t(pt, en))}</a>' for sid, pt, en in SECTIONS)
        label = self.t("Seções do relatório de concorrência", "Concurrency report sections")
        return (f'<header class="page-intro benchmark-intro"><h1>{esc(h1)}</h1>\n'
                f'<p class="hero-description">{esc(lead + versions)} {other}</p></header>\n\n'
                f'<nav class="benchmark-sections" aria-label="{esc(label)}">{nav}</nav>\n')

    def summary(self) -> str:
        x86, arm, top = self.x86, self.arm, self.top
        runs = (x86, arm)
        ceiling = x86.ceiling(top)
        lede = self.t(
            f"Com {top} clientes simultâneos, o servidor MCP do MHL atendeu {self.rps(x86.get('mhl-serve', top, 'rps'))} "
            f"no x86 e {self.rps(arm.get('mhl-serve', top, 'rps'))} no Graviton, "
            f"{self.between([r.get('mhl-serve', top, 'rps') / r.ceiling(top) for r in runs], self.pct)} do teto de um laço "
            f"fechado com modelo de {self.n(x86.cfg['sim_latency_ms'])} ms; o servidor MCP do LangGraph, "
            f"{self.rps(x86.get('langgraph-serve', top, 'rps'))} e {self.rps(arm.get('langgraph-serve', top, 'rps'))}. "
            f"Nessa carga, o LangGraph gastou {self.between([self.ratio(r, 'orch') for r in runs], self.x)} o tempo de "
            f"orquestração do MHL por requisição, {self.between([self.ratio(r, 'cpu') for r in runs], self.x)} a CPU e "
            f"{self.between([self.ratio(r, 'mem') for r in runs], self.x)} a memória de pico. Sem servidor, com um "
            f"processo novo por requisição, a vazão do MHL foi {self.between([1 / self.ratio(r, 'rps', 'mhl', 'langgraph') for r in runs], self.x)} "
            "a do LangGraph.",
            f"With {top} concurrent clients, MHL's MCP server served {self.rps(x86.get('mhl-serve', top, 'rps'))} on x86 "
            f"and {self.rps(arm.get('mhl-serve', top, 'rps'))} on Graviton, "
            f"{self.between([r.get('mhl-serve', top, 'rps') / r.ceiling(top) for r in runs], self.pct)} of the ceiling of a "
            f"closed loop with a {self.n(x86.cfg['sim_latency_ms'])} ms model; LangGraph's MCP server, "
            f"{self.rps(x86.get('langgraph-serve', top, 'rps'))} and {self.rps(arm.get('langgraph-serve', top, 'rps'))}. "
            f"Under that load, LangGraph spent {self.between([self.ratio(r, 'orch') for r in runs], self.x)} MHL's "
            f"orchestration time per request, {self.between([self.ratio(r, 'cpu') for r in runs], self.x)} its CPU and "
            f"{self.between([self.ratio(r, 'mem') for r in runs], self.x)} its peak memory. Without a server, with a new "
            f"process per request, MHL's throughput was {self.between([1 / self.ratio(r, 'rps', 'mhl', 'langgraph') for r in runs], self.x)} "
            "LangGraph's.")
        g = lambda r, k, m: r.get(k, top, m)  # noqa: E731
        tiles = [
            self.tile(self.t(f"Vazão dos servidores, {top} clientes (x86)", f"Server throughput, {top} clients (x86)"),
                      self.pair(x86, "rps", self.rps),
                      self.t(f"Teto do laço fechado: {self.rps(ceiling)} ({top} ÷ {self.n(x86.cfg['sim_latency_ms'])} ms). "
                             f"Graviton: {self.n(g(arm, 'mhl-serve', 'rps'), 1)} contra {self.rps(g(arm, 'langgraph-serve', 'rps'))}.",
                             f"Closed-loop ceiling: {self.rps(ceiling)} ({top} ÷ {self.n(x86.cfg['sim_latency_ms'])} ms). "
                             f"Graviton: {self.n(g(arm, 'mhl-serve', 'rps'), 1)} vs {self.rps(g(arm, 'langgraph-serve', 'rps'))}.")),
            self.tile(self.t(f"Latência p95 dos servidores, {top} clientes (x86)", f"Server p95 latency, {top} clients (x86)"),
                      self.pair(x86, "p95", self.ms),
                      self.t(f"O modelo simulado leva {self.n(x86.cfg['sim_latency_ms'])} ms. Graviton: "
                             f"{self.ms(g(arm, 'mhl-serve', 'p95'))} contra {self.ms(g(arm, 'langgraph-serve', 'p95'))}.",
                             f"The simulated model takes {self.n(x86.cfg['sim_latency_ms'])} ms. Graviton: "
                             f"{self.ms(g(arm, 'mhl-serve', 'p95'))} vs {self.ms(g(arm, 'langgraph-serve', 'p95'))}.")),
            self.tile(self.t(f"Orquestração por requisição, servidores, {top} clientes (x86, mediana)",
                             f"Orchestration per request, servers, {top} clients (x86, median)"),
                      self.pair(x86, "orch", self.ms),
                      self.t(f"LangGraph ÷ MHL = {self.x(self.ratio(x86, 'orch'))}. Com 1 cliente: "
                             f"{self.ms(x86.get('mhl-serve', 1, 'orch'))} contra {self.ms(x86.get('langgraph-serve', 1, 'orch'))}. "
                             f"Graviton com {top}: {self.ms(g(arm, 'mhl-serve', 'orch'))} contra {self.ms(g(arm, 'langgraph-serve', 'orch'))}.",
                             f"LangGraph ÷ MHL = {self.x(self.ratio(x86, 'orch'))}. With 1 client: "
                             f"{self.ms(x86.get('mhl-serve', 1, 'orch'))} vs {self.ms(x86.get('langgraph-serve', 1, 'orch'))}. "
                             f"Graviton at {top}: {self.ms(g(arm, 'mhl-serve', 'orch'))} vs {self.ms(g(arm, 'langgraph-serve', 'orch'))}.")),
            self.tile(self.t(f"Pico de memória dos servidores, {top} clientes (x86)", f"Server peak memory, {top} clients (x86)"),
                      self.pair(x86, "mem", self.mb),
                      self.t(f"Pico do cgroup, com cache de página. Só a memória anônima: {self.mb(g(x86, 'mhl-serve', 'anon'))} "
                             f"contra {self.mb(g(x86, 'langgraph-serve', 'anon'))}.",
                             f"The cgroup's peak, page cache included. Anonymous memory alone: {self.mb(g(x86, 'mhl-serve', 'anon'))} "
                             f"vs {self.mb(g(x86, 'langgraph-serve', 'anon'))}.")),
            self.tile(self.t(f"CPU por requisição, servidores, {top} clientes (x86)", f"CPU per request, servers, {top} clients (x86)"),
                      self.pair(x86, "cpu", self.ms),
                      self.t(f"LangGraph ÷ MHL = {self.x(self.ratio(x86, 'cpu'))}. Graviton: {self.ms(g(arm, 'mhl-serve', 'cpu'))} "
                             f"contra {self.ms(g(arm, 'langgraph-serve', 'cpu'))}.",
                             f"LangGraph ÷ MHL = {self.x(self.ratio(x86, 'cpu'))}. Graviton: {self.ms(g(arm, 'mhl-serve', 'cpu'))} "
                             f"vs {self.ms(g(arm, 'langgraph-serve', 'cpu'))}.")),
            self.tile(self.t(f"Processos frios, {top} clientes (x86)", f"Cold processes, {top} clients (x86)"),
                      self.pair(x86, "rps", self.rps, "mhl", "langgraph"),
                      self.t(f"p95 de {self.ms(g(x86, 'mhl', 'p95'))} contra {self.ms(g(x86, 'langgraph', 'p95'))}. Graviton: "
                             f"{self.n(g(arm, 'mhl', 'rps'), 1)} contra {self.rps(g(arm, 'langgraph', 'rps'))}.",
                             f"p95 of {self.ms(g(x86, 'mhl', 'p95'))} vs {self.ms(g(x86, 'langgraph', 'p95'))}. Graviton: "
                             f"{self.n(g(arm, 'mhl', 'rps'), 1)} vs {self.rps(g(arm, 'langgraph', 'rps'))}.")),
        ]
        first = x86.levels[0]
        p95s = [x86.get("mhl-serve", n, "p95") for n in x86.levels]
        lg_cpus = x86.cpus_used("langgraph-serve", top)
        lg_cpu = x86.get("langgraph", top, "cpu")
        mhl_cpu = x86.get("mhl", top, "cpu")
        workers = x86.cfg["langgraph_workers"]
        cpus = x86.workload_cpus()
        total = sum(r.total("requests") for r in runs)
        failed = sum(r.total("failed") for r in runs)
        correct = sum(r.total("correct") for r in runs)
        gateway = sum(r.total("gateway_errors") for r in runs)
        harness = max(row.get("harness_cpu") or 0 for r in runs for row in r.rows)
        stall = [x86.get("langgraph", n, "rps") for n in x86.levels[1:]]
        findings = [
            (self.t("O servidor do MHL acompanha o teto do laço fechado.", "MHL's server tracks the closed-loop ceiling."),
             self.t(f"De {first} a {top} clientes, a vazão do servidor MHL cresceu {self.x(self.growth(x86, 'mhl-serve'))} no x86 "
                    f"(de {self.rps(x86.get('mhl-serve', first, 'rps'))} para {self.rps(x86.get('mhl-serve', top, 'rps'))}), e o p95 "
                    f"ficou entre {self.ms(min(p95s))} e {self.ms(max(p95s))}: o modelo mais poucos milissegundos. O servidor do "
                    f"LangGraph cresceu {self.x(self.growth(x86, 'langgraph-serve'))} no x86 e {self.x(self.growth(arm, 'langgraph-serve'))} "
                    f"no Graviton; com {top} clientes, seu p95 subiu para {self.ms(x86.get('langgraph-serve', top, 'p95'))}.",
                    f"From {first} to {top} clients, the MHL server's throughput grew {self.x(self.growth(x86, 'mhl-serve'))} on x86 "
                    f"(from {self.rps(x86.get('mhl-serve', first, 'rps'))} to {self.rps(x86.get('mhl-serve', top, 'rps'))}), and its "
                    f"p95 stayed between {self.ms(min(p95s))} and {self.ms(max(p95s))}: the model plus a few milliseconds. "
                    f"LangGraph's server grew {self.x(self.growth(x86, 'langgraph-serve'))} on x86 and "
                    f"{self.x(self.growth(arm, 'langgraph-serve'))} on Graviton; at {top} clients its p95 rose to "
                    f"{self.ms(x86.get('langgraph-serve', top, 'p95'))}.")),
            (self.t("A orquestração do LangGraph cresce com a carga; a do MHL, não.",
                    "LangGraph's orchestration grows with the load; MHL's does not."),
             self.t(f"Mediana por requisição no x86: MHL {self.ms(x86.get('mhl-serve', first, 'orch'))} com 1 cliente e "
                    f"{self.ms(x86.get('mhl-serve', top, 'orch'))} com {top}; LangGraph {self.ms(x86.get('langgraph-serve', first, 'orch'))} "
                    f"e {self.ms(x86.get('langgraph-serve', top, 'orch'))}. O servidor LangGraph usou {self.n(lg_cpus, 1)} CPU das "
                    f"{cpus} disponíveis com {top} clientes, então o limite não foi a CPU. Uma hipótese, não verificada: cada "
                    f"conexão keep-alive fica no worker do uvicorn que a aceitou, e a carga se divide mal entre os {workers}; a "
                    f"vazão variou de {self.n(x86.get('langgraph-serve', top, 'rps_min'), 1)} a "
                    f"{self.rps(x86.get('langgraph-serve', top, 'rps_max'))} entre as repetições.",
                    f"Median per request on x86: MHL {self.ms(x86.get('mhl-serve', first, 'orch'))} with 1 client and "
                    f"{self.ms(x86.get('mhl-serve', top, 'orch'))} with {top}; LangGraph {self.ms(x86.get('langgraph-serve', first, 'orch'))} "
                    f"and {self.ms(x86.get('langgraph-serve', top, 'orch'))}. The LangGraph server used {self.n(lg_cpus, 1)} of the "
                    f"{cpus} CPUs available at {top} clients, so CPU was not the limit. A hypothesis, not verified: each "
                    f"keep-alive connection stays on the uvicorn worker that accepted it, and the load splits unevenly across "
                    f"the {workers}; throughput ranged from {self.n(x86.get('langgraph-serve', top, 'rps_min'), 1)} to "
                    f"{self.rps(x86.get('langgraph-serve', top, 'rps_max'))} across repetitions.")),
            (self.t("Sem servidor, cada requisição paga a partida.", "Without a server, every request pays for start-up."),
             self.t(f"Um processo frio do LangGraph gasta {self.ms(lg_cpu)} de CPU por requisição no x86: com {cpus} CPUs, "
                    f"o teto fica perto de {self.rps(cpus * 1000 / lg_cpu)}, e a vazão estacionou entre "
                    f"{self.n(min(stall), 1)} e {self.rps(max(stall))} a partir de {x86.levels[1]} clientes; o resto virou "
                    f"fila ({self.ms(x86.get('langgraph', top, 'p95'))} de p95 com {top}). O MHL gasta {self.ms(mhl_cpu)} e só "
                    f"encostou no mesmo limite com {top} clientes ({self.rps(x86.get('mhl', top, 'rps'))}; {cpus} ÷ "
                    f"{self.ms(mhl_cpu)} ≈ {self.rps(cpus * 1000 / mhl_cpu)}).",
                    f"A cold LangGraph process spends {self.ms(lg_cpu)} of CPU per request on x86: with {cpus} CPUs the "
                    f"ceiling is near {self.rps(cpus * 1000 / lg_cpu)}, and throughput stalled between "
                    f"{self.n(min(stall), 1)} and {self.rps(max(stall))} from {x86.levels[1]} clients on; the rest became "
                    f"queueing ({self.ms(x86.get('langgraph', top, 'p95'))} p95 at {top}). MHL spends {self.ms(mhl_cpu)} and only "
                    f"reached the same limit at {top} clients ({self.rps(x86.get('mhl', top, 'rps'))}; {cpus} ÷ "
                    f"{self.ms(mhl_cpu)} ≈ {self.rps(cpus * 1000 / mhl_cpu)}).")),
            (self.t("O servidor do MHL também sobe mais rápido.", "MHL's server also starts faster."),
             self.t(f"Do início do processo ao primeiro <code>/readyz</code> com 200: {self.ms(x86.ready_ms('mhl-serve'))} no MHL e "
                    f"{self.ms(x86.ready_ms('langgraph-serve'))} no LangGraph com {workers} workers (x86, mediana de "
                    f"{x86.starts('mhl-serve')} partidas); no Graviton, {self.ms(arm.ready_ms('mhl-serve'))} e "
                    f"{self.ms(arm.ready_ms('langgraph-serve'))}.",
                    f"From process start to the first <code>/readyz</code> answering 200: {self.ms(x86.ready_ms('mhl-serve'))} for MHL "
                    f"and {self.ms(x86.ready_ms('langgraph-serve'))} for LangGraph with {workers} workers (x86, median of "
                    f"{x86.starts('mhl-serve')} starts); on Graviton, {self.ms(arm.ready_ms('mhl-serve'))} and "
                    f"{self.ms(arm.ready_ms('langgraph-serve'))}.")),
            (self.t("Um processo contra muitos, na memória.", "One process against many, in memory."),
             self.t(f"Com {top} clientes, o servidor MHL chegou a {self.mb(g(x86, 'mhl-serve', 'mem'))} de pico "
                    f"({self.mb(g(x86, 'mhl-serve', 'anon'))} de memória anônima) e o LangGraph, com {workers} workers, a "
                    f"{self.mb(g(x86, 'langgraph-serve', 'mem'))} ({self.mb(g(x86, 'langgraph-serve', 'anon'))}). Os processos "
                    f"frios somam: {self.mb(g(x86, 'mhl', 'mem'))} no MHL e {self.mb(g(x86, 'langgraph', 'mem'))} no LangGraph "
                    f"com {top} execuções ao mesmo tempo.",
                    f"At {top} clients the MHL server peaked at {self.mb(g(x86, 'mhl-serve', 'mem'))} "
                    f"({self.mb(g(x86, 'mhl-serve', 'anon'))} anonymous) and LangGraph, with {workers} workers, at "
                    f"{self.mb(g(x86, 'langgraph-serve', 'mem'))} ({self.mb(g(x86, 'langgraph-serve', 'anon'))}). Cold processes "
                    f"add up: {self.mb(g(x86, 'mhl', 'mem'))} for MHL and {self.mb(g(x86, 'langgraph', 'mem'))} for LangGraph "
                    f"with {top} runs at once.")),
            (self.t("Nenhuma requisição falhou.", "No request failed."),
             self.t(f"{self.c.count(total)} requisições nas duas máquinas, {self.c.count(failed)} falhas, "
                    f"{self.c.count(correct)} com os dois rótulos certos; o gateway registrou {self.c.count(gateway)} erros. O "
                    f"harness usou no máximo {self.pct(harness)} do seu CPU, longe de saturar.",
                    f"{self.c.count(total)} requests on the two machines, {self.c.count(failed)} failures, "
                    f"{self.c.count(correct)} with both labels right; the gateway recorded {self.c.count(gateway)} errors. The "
                    f"harness used at most {self.pct(harness)} of its CPU, far from saturation.")),
        ]
        items = "".join(f"<li><strong>{esc(head)}</strong> {body}</li>" for head, body in findings)
        return (f'<section id="resumo"><h2>{esc(self.t("Resumo", "Summary"))}</h2><p class="lede">{esc(lede)}</p>'
                f'<div class="tiles">{"".join(tiles)}</div><ul class="findings">{items}</ul></section>\n')

    def runs_section(self) -> str:
        x86, t = self.x86, self.t
        heads = [t("Rodada", "Run"), t("Instância e CPU", "Instance and CPU"), t("Medições", "Measurements"),
                 t("Requisições", "Requests"), t("Falhas", "Failures"), t("Duração", "Duration"), "Commit"]
        body = ""
        for run in self.runs:
            used = 1 + run.workload_cpus()
            cores = (t(f"{run.env['cores']} núcleos, sem SMT", f"{run.env['cores']} cores, no SMT")
                     if run.env["cores"] == used else
                     t(f"{run.env['cores']} núcleos, {used} usados", f"{run.env['cores']} cores, {used} used"))
            ok = sum(1 for row in run.rows if row["status"] == "ok")
            body += (f'<tr><th>{esc(run.machine)}<span class="sub">{esc(run.id)}</span></th>'
                     f'<td>{esc(run.instance)}<span class="sub">{esc(run.cpu_name())} · {esc(cores)}</span></td>'
                     f'<td class="num">{self.c.count(ok)}<span class="sub">{esc(t("de", "of"))} {run.cfg["planned_executions"]} '
                     f'{esc(t("planejadas", "planned"))}</span></td>'
                     f'<td class="num">{self.c.count(run.total("requests"))}</td>'
                     f'<td class="num">{self.c.count(run.total("failed"))}</td>'
                     f'<td class="num">{self.n(run.m["duration_s"] / 60, 1)} min</td>'
                     f'<td>{self.commit_link(run)}</td></tr>')
        head = "".join(f"<th>{esc(h)}</th>" for h in heads)
        runs_table = table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>",
                               t("Rodadas de concorrência na AWS", "Concurrency runs on AWS"))
        cfg, env = x86.cfg, x86.env
        levels = self.c.join(self.n(n) for n in x86.levels)
        kernel = env["os"].split()[1].split("-")[0]
        rows = [
            (t("Níveis", "Levels"), t(f"{levels} clientes simultâneos", f"{levels} concurrent clients")),
            (t("Janela", "Window"), t(f"{self.n(cfg['concurrency_warmup_s'])} s de aquecimento descartados, depois "
                                      f"{self.n(cfg['concurrency_window_s'])} s medidos",
                                      f"{self.n(cfg['concurrency_warmup_s'])} s of warm-up discarded, then "
                                      f"{self.n(cfg['concurrency_window_s'])} s measured")),
            (t("Repetições", "Repetitions"), t(f"{cfg['concurrency_reps']} por nível e variante: {cfg['planned_executions']} "
                                               "medições por máquina",
                                               f"{cfg['concurrency_reps']} per level and variant: {cfg['planned_executions']} "
                                               "measurements per machine")),
            (t("Ordem", "Order"), t(f"embaralhada em blocos, semente {cfg['order_seed']}",
                                    f"shuffled in blocks, seed {cfg['order_seed']}")),
            (t("Modelo", "Model"), t(f"simulado no gateway: {self.n(cfg['sim_latency_ms'])} ms por chamada, 2 chamadas por "
                                     "requisição (Domain e Intent em paralelo); nenhuma chamada a um modelo real",
                                     f"simulated by the gateway: {self.n(cfg['sim_latency_ms'])} ms per call, 2 calls per "
                                     "request (Domain and Intent in parallel); no call to a real model")),
            ("CPUs", t(f"harness e gateway no CPU {cfg['cpus']['harness']}; a variante medida nos CPUs "
                       f"{cfg['cpus']['workload'].replace('-', '–')}",
                       f"harness and gateway on CPU {cfg['cpus']['harness']}; the measured variant on CPUs "
                       f"{cfg['cpus']['workload'].replace('-', '–')}")),
            (t("Servidor LangGraph", "LangGraph server"),
             t(f"uvicorn {x86.package('uvicorn')} com {cfg['langgraph_workers']} workers; SDK MCP {x86.package('mcp')} sem "
               f"estado, respostas JSON; até {LANGGRAPH_THREADS} threads por worker",
               f"uvicorn {x86.package('uvicorn')} with {cfg['langgraph_workers']} workers; MCP SDK {x86.package('mcp')}, "
               f"stateless, JSON responses; up to {LANGGRAPH_THREADS} threads per worker")),
            (t("Versões", "Versions"),
             t(f"MHL {env['mhl'].split()[-1]} (binário da release, sha256 conferido) · LangGraph {env['langgraph']} · "
               f"langgraph-checkpoint-sqlite {env['langgraph_checkpoint_sqlite']} · Python {env['python']} (uv)",
               f"MHL {env['mhl'].split()[-1]} (release binary, sha256 checked) · LangGraph {env['langgraph']} · "
               f"langgraph-checkpoint-sqlite {env['langgraph_checkpoint_sqlite']} · Python {env['python']} (uv)")),
            (t("Sistema", "System"),
             t(f"{env['os_release']}, kernel {kernel}; diretório de trabalho e checkpoints em EBS gp3 ({env['work_dir_fs']})",
               f"{env['os_release']}, kernel {kernel}; work directory and checkpoints on EBS gp3 ({env['work_dir_fs']})")),
        ]
        config = table_box('<table class="two-col"><tbody>' + "".join(
            f'<tr><th scope="row">{esc(k)}</th><td>{esc(v)}</td></tr>' for k, v in rows) + "</tbody></table>",
            t("Configuração das rodadas", "Run configuration"))
        lede = t("Duas máquinas novas, uma por arquitetura, criadas para a rodada e destruídas ao fim. As duas mediram a "
                 "mesma grade, com a mesma semente de ordem.",
                 "Two fresh machines, one per architecture, created for the run and destroyed at its end. Both measured "
                 "the same grid, with the same order seed.")
        return (f'<section id="rodadas"><h2>{esc(t("Rodadas", "Runs"))}</h2><p class="lede">{esc(lede)}</p>{runs_table}'
                f'<h3>{esc(t("Configuração", "Configuration"))}</h3>{config}</section>\n')

    def diagram(self) -> str:
        t, x86 = self.t, self.x86
        workers = x86.cfg["langgraph_workers"]
        latency = self.n(x86.cfg["sim_latency_ms"])
        body = [
            '<rect x="10" y="30" width="220" height="250" rx="10" class="dregion" stroke-dasharray="5 4"/>',
            f'<text x="20" y="22" class="dt">{esc(t("CPU 0", "CPU 0"))}</text>',
            box(22, 50, 196, 90, [t("harness (benchmark.py)", "harness (benchmark.py)"),
                                  t("N clientes em laço fechado:", "N clients in a closed loop:"),
                                  t("cada um espera a resposta", "each waits for the answer"),
                                  t("antes da próxima", "before the next one")]),
            box(22, 180, 196, 90, [t("gateway HTTP local", "local HTTP gateway"),
                                   t("responde como o modelo", "answers as the model"),
                                   t(f"depois de {latency} ms e anota", f"after {latency} ms and records"),
                                   t("cada chamada", "each call")]),
            '<rect x="310" y="30" width="440" height="250" rx="10" class="dregion" stroke-dasharray="5 4"/>',
            f'<text x="320" y="22" class="dt">{esc(t("CPUs 1–3 · uma variante por vez, num cgroup próprio", "CPUs 1–3 · one variant at a time, in a cgroup of its own"))}</text>',
            f'<text x="322" y="50" class="ds">{esc(t("servidores MCP: um processo longo por nível", "MCP servers: one long-lived process per level"))}</text>',
            box(322, 58, 202, 82, ["mhl serve mcp --http", t("1 processo Go", "1 Go process"),
                                   t("+ extensão do modelo, 1 vez", "+ model extension, started once")]),
            box(536, 58, 202, 82, [t(f"uvicorn · {workers} workers", f"uvicorn · {workers} workers"),
                                   t("SDK MCP, sem estado", "MCP SDK, stateless"),
                                   t("grafo compilado 1 vez", "graph compiled once"), t("por worker", "per worker")]),
            f'<text x="322" y="170" class="ds">{esc(t("processos frios: um processo novo por requisição", "cold processes: a new process per request"))}</text>',
            box(322, 178, 202, 82, ["mhl run classify.mh", t("diretório novo", "fresh directory"),
                                    t("+ extensão do modelo", "+ model extension")]),
            box(536, 178, 202, 82, ["python classify_langgraph.py", t("diretório novo", "fresh directory"),
                                    "SqliteSaver (WAL)"]),
            arrow([(218, 95), (308, 95)], "tools/call", (263, 88)),
            arrow([(218, 125), (250, 125), (250, 219), (308, 219)], "exec", (280, 212)),
            arrow([(310, 262), (220, 262)], t("modelo", "model"), (265, 278)),
        ]
        label = t("Montagem da suíte: no CPU 0, o harness com N clientes em laço fechado e o gateway que simula o modelo; "
                  "nos CPUs 1 a 3, uma das quatro variantes por vez, num cgroup próprio: os dois servidores MCP ou os "
                  "processos frios de cada um",
                  "Suite set-up: on CPU 0, the harness with N closed-loop clients and the gateway that simulates the "
                  "model; on CPUs 1 to 3, one of the four variants at a time, in a cgroup of its own: the two MCP "
                  "servers or each one's cold processes")
        caption = t(f"Um nível por vez: N clientes contra uma das quatro variantes. Cada requisição faz duas chamadas ao "
                    f"gateway (Domain e Intent em paralelo), que responde depois de {latency} ms. O workflow é o do "
                    "relatório por execução.",
                    f"One level at a time: N clients against one of the four variants. Each request makes two calls to the "
                    f"gateway (Domain and Intent in parallel), which answers after {latency} ms. The workflow is the "
                    "per-run report's.")
        svg_ = (f'<svg class="diagram" viewBox="0 0 760 290" role="img" aria-label="{esc(label)}" '
                f'style="font-variant-ligatures:none">{MARKERS}'
                f'{"".join(body)}</svg>')
        return (f'<figure><div class="chart-scroll" tabindex="0" role="region" aria-label="{esc(label)}">{svg_}</div>'
                f'<figcaption>{esc(caption)}</figcaption></figure>')

    def method(self) -> str:
        t, x86 = self.t, self.x86
        cfg = x86.cfg
        latency = self.n(cfg["sim_latency_ms"])
        workers = cfg["langgraph_workers"]
        items = [
            (t("Laço fechado.", "Closed loop."),
             t(f"N clientes (threads do harness) mandam uma requisição MCP <code>tools/call</code> cada e só mandam a próxima "
               f"quando a resposta chega. Com modelo de {latency} ms e orquestração zero, o teto é N ÷ {latency} ms: "
               f"{self.rps(x86.ceiling(1))} com 1 cliente, {self.rps(x86.ceiling(self.top))} com {self.top}.",
               f"N clients (harness threads) each send an MCP <code>tools/call</code> request and send the next one only "
               f"when the answer arrives. With a {latency} ms model and zero orchestration, the ceiling is N ÷ {latency} ms: "
               f"{self.rps(x86.ceiling(1))} with 1 client, {self.rps(x86.ceiling(self.top))} with {self.top}.")),
            (t("Quatro variantes.", "Four variants."),
             t("Servidor MCP do MHL: <code>mhl serve mcp --http</code>, um processo, que sobe a extensão do modelo uma vez "
               "e a compartilha entre as execuções. Servidor MCP do LangGraph: o LangGraph não traz um; o do benchmark usa "
               f"o SDK oficial do MCP para Python (<code>MCPServer</code>, sem estado, respostas JSON) sob o uvicorn com "
               f"{workers} workers, um por CPU da carga, e cada worker compila o grafo uma vez. Processos frios: "
               "<code>mhl run classify.mh</code> e <code>python classify_langgraph.py</code>, um processo novo por "
               "requisição, como no relatório por execução.",
               "MHL's MCP server: <code>mhl serve mcp --http</code>, one process, which starts the model extension once "
               "and shares it across runs. LangGraph's MCP server: LangGraph ships none; the benchmark's uses the official "
               f"MCP SDK for Python (<code>MCPServer</code>, stateless, JSON responses) under uvicorn with {workers} "
               "workers, one per workload CPU, and each worker compiles the graph once. Cold processes: "
               "<code>mhl run classify.mh</code> and <code>python classify_langgraph.py</code>, a new process per "
               "request, as in the per-run report.")),
            (t("Mesmo workflow.", "Same workflow."),
             t("Domain e Intent em paralelo, depois Done, com os mesmos prompts (frases do MASSIVE). Cada resposta é "
               "conferida contra os rótulos esperados. O gateway responde como o modelo depois de "
               f"{latency} ms; nenhuma chamada foi a um modelo real.",
               "Domain and Intent in parallel, then Done, with the same prompts (MASSIVE utterances). Every answer is "
               f"checked against the expected labels. The gateway answers as the model after {latency} ms; no call went "
               "to a real model.")),
            (t("Medição.", "Measurement."),
             t(f"Cada nível sobe um servidor novo (ou um cgroup novo, para os frios), descarta "
               f"{self.n(cfg['concurrency_warmup_s'])} s de aquecimento e mede {self.n(cfg['concurrency_window_s'])} s. "
               f"Vazão: requisições concluídas na janela ÷ {self.n(cfg['concurrency_window_s'])} s, mediana das "
               f"{cfg['concurrency_reps']} repetições. Latência: cada requisição iniciada na janela, as repetições juntas. "
               "Orquestração: a latência menos a união dos intervalos das duas chamadas ao modelo daquela requisição, "
               "medidos no gateway.",
               f"Each level starts a fresh server (or a fresh cgroup, for the cold runs), discards "
               f"{self.n(cfg['concurrency_warmup_s'])} s of warm-up and measures {self.n(cfg['concurrency_window_s'])} s. "
               f"Throughput: requests completed in the window ÷ {self.n(cfg['concurrency_window_s'])} s, median of the "
               f"{cfg['concurrency_reps']} repetitions. Latency: every request started in the window, repetitions pooled. "
               "Orchestration: the latency minus the union of the intervals of that request's two model calls, "
               "measured at the gateway.")),
            (t("Memória e CPU.", "Memory and CPU."),
             t("Um cgroup v2 por nível: o servidor com seus filhos, ou todos os processos frios do nível juntos. Memória: "
               "<code>memory.peak</code> do cgroup (inclui cache de página) e a mediana da memória anônima na janela "
               "(<code>memory.stat</code>). CPU por requisição: <code>cpu.stat usage_usec</code> na janela ÷ requisições "
               "concluídas.",
               "One cgroup v2 per level: the server with its children, or every cold process of the level together. "
               "Memory: the cgroup's <code>memory.peak</code> (page cache included) and the median anonymous memory in "
               "the window (<code>memory.stat</code>). CPU per request: <code>cpu.stat usage_usec</code> in the window ÷ "
               "completed requests.")),
            (t("Isolamento.", "Isolation."),
             t("Harness e gateway no CPU 0, a variante nos CPUs 1–3 (<code>taskset</code>). A c7i roda sem SMT, com 4 "
               "núcleos físicos; a c7g tem 8 núcleos, e só 4 foram usados. A ordem das medições é embaralhada em blocos, "
               "com a semente registrada no manifest.",
               "Harness and gateway on CPU 0, the variant on CPUs 1–3 (<code>taskset</code>). The c7i runs without SMT, "
               "on 4 physical cores; the c7g has 8 cores, of which 4 were used. Measurements run in an order shuffled "
               "in blocks, with the seed recorded in the manifest.")),
        ]
        lis = "".join(f"<li><strong>{esc(head)}</strong> {body}</li>" for head, body in items)
        return (f'<section id="metodologia"><h2>{esc(t("Metodologia", "Methodology"))}</h2><ul class="plain">{lis}</ul>'
                f'<h3>{esc(t("Arquitetura", "Architecture"))}</h3>{self.diagram()}</section>\n')

    def throughput(self) -> str:
        t = self.t
        what = t("Vazão", "Throughput")
        ceiling = t(f"teto do laço fechado (N ÷ {self.n(self.x86.cfg['sim_latency_ms'])} ms)",
                    f"closed-loop ceiling (N ÷ {self.n(self.x86.cfg['sim_latency_ms'])} ms)")

        def tip(run, key, n):
            return t(f"{self.rps(run.get(key, n, 'rps'))} (mediana; repetições de {self.n(run.get(key, n, 'rps_min'), 1)} a "
                     f"{self.n(run.get(key, n, 'rps_max'), 1)})\n{self.pct(run.get(key, n, 'rps') / run.ceiling(n))} do teto",
                     f"{self.rps(run.get(key, n, 'rps'))} (median; repetitions from {self.n(run.get(key, n, 'rps_min'), 1)} to "
                     f"{self.n(run.get(key, n, 'rps_max'), 1)})\n{self.pct(run.get(key, n, 'rps') / run.ceiling(n))} of the ceiling")

        charts = [self.chart(run, "rps", False, "rps", what, tip).reference(
            points={n: run.ceiling(n) for n in run.levels}) for run in self.runs]
        figure = self.figure(charts, esc(t("Requisições concluídas por segundo, mediana das repetições. Os níveis ficam a "
                                           "distâncias iguais no eixo horizontal (cada um 4× o anterior).",
                                           "Requests completed per second, median of the repetitions. The levels sit at "
                                           "equal distances on the horizontal axis (each 4× the previous one).")),
                             legend(self, KEYS, ref_key(ceiling)))
        heads = [t("Variante", "Variant")] + [t(f"{n} {'cliente' if n == 1 else 'clientes'}", f"{n} {'client' if n == 1 else 'clients'}")
                                              for n in self.x86.levels]
        heads += [t(f"% do teto com {self.top}", f"% of ceiling at {self.top}"),
                  t(f"Crescimento 1 → {self.top}", f"Growth 1 → {self.top}")]
        body = ""
        for run in self.runs:
            body += f'<tr class="group"><th colspan="{len(heads)}">{esc(run.machine)} · {esc(run.instance)}</th></tr>'
            for key in KEYS:
                cells = "".join(f'<td class="num">{self.n(run.get(key, n, "rps"), 1)}</td>' for n in run.levels)
                body += (f'<tr><th scope="row">{esc(self.name(key))}</th>{cells}'
                         f'<td class="num">{self.pct(run.get(key, self.top, "rps") / run.ceiling(self.top))}</td>'
                         f'<td class="num">{self.x(self.growth(run, key))}</td></tr>')
            cells = "".join(f'<td class="num">{self.n(run.ceiling(n), 1)}</td>' for n in run.levels)
            body += (f'<tr><th scope="row">{esc(t("Teto do laço fechado", "Closed-loop ceiling"))}</th>{cells}'
                     f'<td class="num">100%</td><td class="num">{self.x(run.ceiling(self.top) / run.ceiling(1))}</td></tr>')
        head = "".join(f"<th>{esc(h)}</th>" for h in heads)
        table = table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>",
                          t("Vazão por nível, em req/s", "Throughput by level, in req/s"))
        lede = t("Com servidor, os dois orquestradores ficam perto do teto até 16 clientes; com 64, o MHL continua nele e o "
                 "LangGraph se afasta. Com processos frios, a partida de cada processo consome a CPU, e a vazão encosta no "
                 f"limite dos {self.x86.workload_cpus()} CPUs: o LangGraph já com {self.x86.levels[1]} clientes, o MHL só com {self.top}.",
                 "With a server, both orchestrators stay near the ceiling up to 16 clients; at 64, MHL stays on it and "
                 "LangGraph falls away. With cold processes, each process's start-up eats the CPU, and throughput hits "
                 f"the limit of the {self.x86.workload_cpus()} CPUs: LangGraph already at {self.x86.levels[1]} clients, MHL only at {self.top}.")
        return (f'<section id="vazao"><h2>{esc(what)}</h2><p class="lede">{esc(lede)}</p>{figure}'
                f'<h3>{esc(t("Vazão por nível (req/s, mediana)", "Throughput by level (req/s, median)"))}</h3>{table}</section>\n')

    def latency(self) -> str:
        t = self.t
        what = t("Latência p95", "p95 latency")
        model = t(f"modelo: {self.n(self.x86.cfg['sim_latency_ms'])} ms", f"model: {self.n(self.x86.cfg['sim_latency_ms'])} ms")

        def tip(run, key, n):
            return (f"p50 {self.ms(run.get(key, n, 'p50'))} · p95 {self.ms(run.get(key, n, 'p95'))} · "
                    f"p99 {self.ms(run.get(key, n, 'p99'))}\n"
                    + t(f"{self.c.count(run.get(key, n, 'requests'))} requisições", f"{self.c.count(run.get(key, n, 'requests'))} requests"))

        charts = [self.chart(run, "p95", True, "ms", what, tip).reference(value=run.cfg["sim_latency_ms"], label=model)
                  for run in self.runs]
        figure = self.figure(charts, esc(t("p95 da latência de cada requisição iniciada na janela, as três repetições juntas. "
                                           "Escala logarítmica.",
                                           "p95 of the latency of every request started in the window, the three "
                                           "repetitions pooled. Logarithmic scale.")),
                             legend(self, KEYS))
        x86, top = self.x86, self.top
        below = x86.levels[-2]
        near = max(r.get(k, n, "p95") for r in self.runs for k in SERVERS for n in r.levels[:-1])
        lede = t(f"Até {below} clientes, os dois servidores ficam perto dos {self.n(x86.cfg['sim_latency_ms'])} ms do "
                 f"modelo (p95 de no máximo {self.ms(near)} nas duas máquinas). Com {top}, o MHL fica em "
                 f"{self.ms(x86.get('mhl-serve', top, 'p95'))} e o LangGraph sobe para "
                 f"{self.ms(x86.get('langgraph-serve', top, 'p95'))} (x86). Com processos frios, a fila domina: "
                 f"{self.ms(x86.get('mhl', top, 'p95'))} e {self.ms(x86.get('langgraph', top, 'p95'))}.",
                 f"Up to {below} clients, both servers stay close to the model's {self.n(x86.cfg['sim_latency_ms'])} ms "
                 f"(a p95 of at most {self.ms(near)} on both machines). At {top}, MHL stays at "
                 f"{self.ms(x86.get('mhl-serve', top, 'p95'))} and LangGraph rises to "
                 f"{self.ms(x86.get('langgraph-serve', top, 'p95'))} (x86). With cold processes, queueing dominates: "
                 f"{self.ms(x86.get('mhl', top, 'p95'))} and {self.ms(x86.get('langgraph', top, 'p95'))}.")
        return f'<section id="latencia"><h2>{esc(t("Latência", "Latency"))}</h2><p class="lede">{esc(lede)}</p>{figure}</section>\n'

    def orchestration(self) -> str:
        t = self.t
        what = t("Orquestração por requisição", "Orchestration per request")

        def tip(run, key, n):
            return t(f"mediana {self.ms(run.get(key, n, 'orch'))} · p95 {self.ms(run.get(key, n, 'orch95'))}",
                     f"median {self.ms(run.get(key, n, 'orch'))} · p95 {self.ms(run.get(key, n, 'orch95'))}")

        charts = [self.chart(run, "orch", True, "ms", what, tip) for run in self.runs]
        figure = self.figure(charts, esc(t("Mediana por requisição do tempo fora do modelo: a latência menos a união das "
                                           "duas chamadas ao modelo. Escala logarítmica.",
                                           "Median per request of the time outside the model: the latency minus the union "
                                           "of the two model calls. Logarithmic scale.")),
                             legend(self, KEYS))
        x86, arm, top = self.x86, self.arm, self.top
        lede = t(f"Tudo o que não é o modelo: receber a requisição, rodar o workflow, gravar os checkpoints e responder; nos "
                 f"processos frios, também partir e terminar. Com {top} clientes, o servidor MHL gastou "
                 f"{self.ms(x86.get('mhl-serve', top, 'orch'))} no x86 e {self.ms(arm.get('mhl-serve', top, 'orch'))} no "
                 f"Graviton; o LangGraph, {self.ms(x86.get('langgraph-serve', top, 'orch'))} e "
                 f"{self.ms(arm.get('langgraph-serve', top, 'orch'))}.",
                 f"Everything that is not the model: receiving the request, running the workflow, writing checkpoints and "
                 f"answering; for cold processes, also starting and exiting. At {top} clients the MHL server spent "
                 f"{self.ms(x86.get('mhl-serve', top, 'orch'))} on x86 and {self.ms(arm.get('mhl-serve', top, 'orch'))} on "
                 f"Graviton; LangGraph, {self.ms(x86.get('langgraph-serve', top, 'orch'))} and "
                 f"{self.ms(arm.get('langgraph-serve', top, 'orch'))}.")
        return f'<section id="orquestracao"><h2>{esc(what)}</h2><p class="lede">{esc(lede)}</p>{figure}</section>\n'

    def memory(self) -> str:
        t = self.t
        peak = t("Pico do cgroup", "cgroup peak")
        anon = t("Memória anônima", "Anonymous memory")

        def tip_peak(run, key, n):
            return t(f"pico {self.mb(run.get(key, n, 'mem'))} · anônima {self.mb(run.get(key, n, 'anon'))}",
                     f"peak {self.mb(run.get(key, n, 'mem'))} · anonymous {self.mb(run.get(key, n, 'anon'))}")

        charts = [self.chart(run, "mem", True, "mb", peak, tip_peak, self.panel_title(run, peak)) for run in self.runs]
        charts += [self.chart(run, "anon", True, "mb", anon, tip_peak, self.panel_title(run, anon)) for run in self.runs]
        figure = self.figure(charts, esc(t("Mediana das repetições. Pico: memory.peak do cgroup do nível, com cache de "
                                           "página. Anônima: mediana na janela, sem cache de página. Escala logarítmica.",
                                           "Median of the repetitions. Peak: the level cgroup's memory.peak, page cache "
                                           "included. Anonymous: median over the window, no page cache. Logarithmic "
                                           "scale.")),
                             legend(self, KEYS))
        x86, top = self.x86, self.top
        workers = x86.cfg["langgraph_workers"]
        lede = t(f"Um servidor é um processo (o MHL, mais a extensão do modelo) ou {workers} (os workers do LangGraph); os "
                 f"processos frios somam um processo por cliente. Com {top} clientes, a memória anônima do servidor MHL foi "
                 f"{self.mb(x86.get('mhl-serve', top, 'anon'))} e a do LangGraph, {self.mb(x86.get('langgraph-serve', top, 'anon'))} (x86).",
                 f"A server is one process (MHL, plus the model extension) or {workers} (LangGraph's workers); cold "
                 f"processes add one process per client. At {top} clients the MHL server's anonymous memory was "
                 f"{self.mb(x86.get('mhl-serve', top, 'anon'))} and LangGraph's, {self.mb(x86.get('langgraph-serve', top, 'anon'))} (x86).")
        note = t(f"O pico do servidor MHL cresce com a carga ({self.mb(x86.get('mhl-serve', 1, 'mem'))} com 1 cliente, "
                 f"{self.mb(x86.get('mhl-serve', top, 'mem'))} com {top}) mais do que a memória anônima: a diferença é cache "
                 "de página, que inclui os arquivos de checkpoint que cada execução grava.",
                 f"The MHL server's peak grows with the load ({self.mb(x86.get('mhl-serve', 1, 'mem'))} with 1 client, "
                 f"{self.mb(x86.get('mhl-serve', top, 'mem'))} with {top}) faster than its anonymous memory: the difference "
                 "is page cache, which includes the checkpoint files each run writes.")
        return (f'<section id="memoria"><h2>{esc(t("Memória", "Memory"))}</h2><p class="lede">{esc(lede)}</p>{figure}'
                f'<p class="note">{esc(note)}</p></section>\n')

    def cpu(self) -> str:
        t = self.t
        what = t("CPU por requisição", "CPU per request")

        def tip(run, key, n):
            used = run.cpus_used(key, n)
            return t(f"{self.ms(run.get(key, n, 'cpu'))} por requisição\n{self.n(used, 2)} CPU em uso na janela",
                     f"{self.ms(run.get(key, n, 'cpu'))} per request\n{self.n(used, 2)} CPU in use over the window")

        charts = [self.chart(run, "cpu", True, "ms", what, tip) for run in self.runs]
        figure = self.figure(charts, esc(t("CPU do cgroup na janela ÷ requisições concluídas, mediana das repetições. "
                                           "Escala logarítmica.",
                                           "The cgroup's CPU over the window ÷ completed requests, median of the "
                                           "repetitions. Logarithmic scale.")),
                             legend(self, KEYS))
        x86, top = self.x86, self.top
        workers = x86.workload_cpus()
        used = {key: x86.cpus_used(key, top) for key in KEYS}
        saturated = lambda v: v >= workers - 0.05  # noqa: E731
        cold = t(f"saturados os {workers} CPUs" if all(saturated(used[k]) for k in ("mhl", "langgraph")) else
                 f"{self.n(used['mhl'], 1)} e {self.n(used['langgraph'], 1)} CPU",
                 f"all {workers} CPUs saturated" if all(saturated(used[k]) for k in ("mhl", "langgraph")) else
                 f"{self.n(used['mhl'], 1)} and {self.n(used['langgraph'], 1)} CPU")
        lede = t(f"Com {top} clientes, o servidor MHL gastou {self.ms(x86.get('mhl-serve', top, 'cpu'))} de CPU por requisição "
                 f"e o LangGraph, {self.ms(x86.get('langgraph-serve', top, 'cpu'))} (x86). Um processo frio custa muito mais: "
                 f"{self.ms(x86.get('mhl', top, 'cpu'))} no MHL ({self.x(self.ratio(x86, 'cpu', 'mhl-serve', 'mhl'))} o "
                 f"servidor) e {self.ms(x86.get('langgraph', top, 'cpu'))} no LangGraph "
                 f"({self.x(self.ratio(x86, 'cpu', 'langgraph-serve', 'langgraph'))}).",
                 f"At {top} clients the MHL server spent {self.ms(x86.get('mhl-serve', top, 'cpu'))} of CPU per request and "
                 f"LangGraph's, {self.ms(x86.get('langgraph-serve', top, 'cpu'))} (x86). A cold process costs much more: "
                 f"{self.ms(x86.get('mhl', top, 'cpu'))} for MHL ({self.x(self.ratio(x86, 'cpu', 'mhl-serve', 'mhl'))} the "
                 f"server) and {self.ms(x86.get('langgraph', top, 'cpu'))} for LangGraph "
                 f"({self.x(self.ratio(x86, 'cpu', 'langgraph-serve', 'langgraph'))}).")
        note = t(f"CPU em uso com {top} clientes (x86), de {workers} disponíveis: {self.n(used['mhl-serve'], 2)} no servidor "
                 f"MHL, {self.n(used['langgraph-serve'], 2)} no servidor LangGraph; nos processos frios, {cold}.",
                 f"CPU in use at {top} clients (x86), out of {workers}: {self.n(used['mhl-serve'], 2)} for the MHL server, "
                 f"{self.n(used['langgraph-serve'], 2)} for the LangGraph server; for cold processes, {cold}.")
        return (f'<section id="cpu"><h2>CPU</h2><p class="lede">{esc(lede)}</p>{figure}'
                f'<p class="note">{esc(note)}</p></section>\n')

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
                             f'<td class="num"><strong>{esc(self.rps(g("rps")))}</strong><span class="sub">'
                             f'{self.n(g("rps_min"), 1)}–{self.n(g("rps_max"), 1)}</span></td>'
                             f'<td class="num"><strong>{self.ms(g("p50"))} · {self.ms(g("p95"))} · {self.ms(g("p99"))}</strong></td>'
                             f'<td class="num"><strong>{self.ms(g("orch"))}</strong><span class="sub">p95 {self.ms(g("orch95"))}</span></td>'
                             f'<td class="num"><strong>{self.mb(g("mem"))}</strong><span class="sub">'
                             f'{esc(t("anônima", "anonymous"))} {self.mb(g("anon"))}</span></td>'
                             f'<td class="num"><strong>{self.ms(g("cpu"))}</strong></td>'
                             f'<td class="num"><strong>{self.c.count(g("requests"))}</strong><span class="sub">'
                             f'{esc(t("falhas", "failures"))}: {self.c.count(g("failed"))}</span></td></tr>')
            head = "".join(f"<th>{esc(h)}</th>" for h in heads)
            label = t(f"Medições por nível · {run.machine}", f"Measurements by level · {run.machine}")
            out += (f'<h3>{esc(run.machine)} · {esc(run.instance)}</h3>'
                    + table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>", label))
        lede = t("Cada nível de cada variante, nas duas máquinas. Vazão: mediana e intervalo das repetições. Latência e "
                 "orquestração: todas as requisições das repetições juntas. Memória e CPU: mediana das repetições.",
                 "Every level of every variant, on both machines. Throughput: median and range of the repetitions. Latency "
                 "and orchestration: every request of the repetitions pooled. Memory and CPU: median of the repetitions.")
        return f'<section id="tabelas"><h2>{esc(t("Tabelas", "Tables"))}</h2><p class="lede">{esc(lede)}</p>{out}</section>\n'

    def limits(self) -> str:
        t, x86, arm, top = self.t, self.x86, self.arm, self.top
        workers = x86.cfg["langgraph_workers"]
        spread = lambda r: f"{self.n(r.get('langgraph-serve', top, 'rps_min'), 1)}–{self.n(r.get('langgraph-serve', top, 'rps_max'), 1)}"  # noqa: E731
        items = [
            t("O LangGraph não traz servidor MCP. O deste benchmark usa o SDK oficial do MCP, sem estado, sob o uvicorn com "
              f"{workers} workers: um jeito razoável de servir o grafo, não o único. O LangGraph Platform e outros "
              "servidores ASGI não foram medidos.",
              "LangGraph ships no MCP server. This benchmark's uses the official MCP SDK, stateless, under uvicorn with "
              f"{workers} workers: a reasonable way to serve the graph, not the only one. LangGraph Platform and other ASGI "
              "servers were not measured."),
            t(f"Com {top} clientes, o servidor LangGraph variou entre repetições ({spread(x86)} req/s no x86, {spread(arm)} no "
              "Graviton). A causa não foi investigada; a hipótese são conexões keep-alive presas ao worker que as aceitou.",
              f"At {top} clients the LangGraph server varied across repetitions ({spread(x86)} req/s on x86, {spread(arm)} on "
              "Graviton). The cause was not investigated; the hypothesis is keep-alive connections pinned to the worker "
              "that accepted them."),
            t(f"Modelo simulado com {self.n(x86.cfg['sim_latency_ms'])} ms fixos. Com um modelo real, a latência varia muito "
              "mais e a orquestração pesa menos no total; na CPU e na memória, pesa o mesmo.",
              f"A simulated model with a fixed {self.n(x86.cfg['sim_latency_ms'])} ms. With a real model, latency varies much "
              "more and orchestration weighs less in the total; in CPU and memory it weighs the same."),
            t("Laço fechado: os clientes esperam cada resposta, então a carga se ajusta ao servidor. Um teste com taxa de "
              "chegada fixa (laço aberto) mostraria as filas de outro jeito.",
              "Closed loop: clients wait for each answer, so the load adapts to the server. A test with a fixed arrival "
              "rate (open loop) would show queueing differently."),
            t(f"Janelas de {self.n(x86.cfg['concurrency_window_s'])} s, {x86.cfg['concurrency_reps']} repetições, uma "
              "instância por tipo, uma zona, um dia.",
              f"Windows of {self.n(x86.cfg['concurrency_window_s'])} s, {x86.cfg['concurrency_reps']} repetitions, one "
              "instance per type, one zone, one day."),
            t("O pico de memória do cgroup inclui cache de página; a memória anônima é a medida mais próxima do que os "
              "processos alocam.",
              "The cgroup's memory peak includes page cache; anonymous memory is the closer measure of what the processes "
              "allocate."),
            t("Os dois gravam checkpoints a cada passo, no mesmo disco: o MHL em arquivos, o LangGraph em SQLite (WAL, "
              f"synchronous={x86.cfg['langgraph_sqlite_synchronous']}, sem fsync a cada commit). É o ajuste que o relatório "
              "por execução ainda não mediu: lá, o LangGraph pagou um fsync por passo.",
              "Both write checkpoints at every step, on the same disk: MHL to files, LangGraph to SQLite (WAL, "
              f"synchronous={x86.cfg['langgraph_sqlite_synchronous']}, no fsync per commit). The per-run report has not "
              "measured this setting yet: there, LangGraph paid one fsync per step."),
            t("Conflito de interesse: o benchmark, inclusive o código e o servidor do LangGraph, foi escrito e rodado pelo "
              "autor do MHL. Correções são bem-vindas via issue.",
              "Conflict of interest: the benchmark, including the LangGraph code and server, was written and run by "
              "MHL's author. Corrections are welcome as issues."),
        ]
        lis = "".join(f"<li>{esc(item)}</li>" for item in items)
        return f'<section id="limites"><h2>{esc(t("Limites", "Limits"))}</h2><ul class="plain">{lis}</ul></section>\n'

    def sources(self) -> str:
        t = self.t
        items = []
        for run in self.runs:
            base = f"benchmarks/{run.id}"
            items.append(f'<code>benchmark/runs/{esc(run.id)}/</code> · {esc(run.machine)} · '
                         f'<a href="{base}/manifest.json"><code>manifest.json</code></a> · '
                         f'<a href="{base}/results.jsonl"><code>results.jsonl</code></a>')
        commit = self.commit_link(self.x86)
        items += [
            t("Gerador desta página: <code>benchmark/site_concurrency.py</code>, que lê só os dados publicados acima. Para "
              "refazer: <code>cd benchmark &amp;&amp; .venv/bin/python site_concurrency.py</code>.",
              "Generator of this page: <code>benchmark/site_concurrency.py</code>, which reads only the data published above. "
              "To rebuild: <code>cd benchmark &amp;&amp; .venv/bin/python site_concurrency.py</code>."),
            t(f"Harness no commit {commit}: <code>benchmark/serve.py</code> (a suíte de concorrência), "
              "<code>benchmark/workflows/classify_langgraph_mcp.py</code> (o servidor MCP do LangGraph) e "
              "<code>benchmark/aws/</code>. Para rodar de novo: <code>benchmark/aws/run.sh --suites concurrency</code>.",
              f"Harness at commit {commit}: <code>benchmark/serve.py</code> (the concurrency suite), "
              "<code>benchmark/workflows/classify_langgraph_mcp.py</code> (LangGraph's MCP server) and "
              "<code>benchmark/aws/</code>. To run it again: <code>benchmark/aws/run.sh --suites concurrency</code>."),
            t('Relatório por execução (sobrecarga, escala, retomada, qualidade, custo): <a href="benchmark.html">MHL × '
              'LangGraph na AWS</a>.',
              'Per-run report (overhead, scaling, resumption, quality, cost): <a href="benchmark-en.html">MHL × LangGraph '
              'on AWS</a>.'),
            t('Dados: <a href="https://github.com/alexa/massive">MASSIVE 1.1</a> (<a '
              'href="benchmarks/20261208-135435/MASSIVE-LICENSE.txt">CC BY 4.0</a>), frases da partição de teste pt-PT '
              'embrulhadas em prompts de classificação. MASSIVE © Amazon.com Inc. ou suas afiliadas.',
              'Data: <a href="https://github.com/alexa/massive">MASSIVE 1.1</a> (<a '
              'href="benchmarks/20261208-135435/MASSIVE-LICENSE.txt">CC BY 4.0</a>), utterances of the pt-PT test split '
              'wrapped in classification prompts. MASSIVE © Amazon.com Inc. or its affiliates.'),
        ]
        lis = "".join(f"<li>{item}</li>" for item in items)
        return (f'<section id="fontes"><h2>{esc(t("Fontes e reprodução", "Sources and reproduction"))}</h2>'
                f'<ul class="plain">{lis}</ul></section>\n')

    def main(self) -> str:
        parts = [self.intro(), self.summary(), self.runs_section(), self.method(), self.throughput(), self.latency(),
                 self.orchestration(), self.memory(), self.cpu(), self.tables(), self.limits(), self.sources()]
        return "\n".join(parts)

    def head_meta(self) -> dict:
        t = self.t
        title = t("MHL × LangGraph sob concorrência — Meta-Harness Language",
                  "MHL × LangGraph under concurrency — Meta-Harness Language")
        description = t("MHL e LangGraph como servidores MCP e como processos frios, com 1 a 64 clientes simultâneos, em "
                        "x86 e Graviton na AWS: vazão, latência, orquestração, memória e CPU.",
                        "MHL and LangGraph as MCP servers and as cold processes, with 1 to 64 concurrent clients, on x86 "
                        "and Graviton on AWS: throughput, latency, orchestration, memory and CPU.")
        return {"title": title, "description": description}


def replace_once(source: str, pattern: str, replacement, what: str) -> str:
    result, count = re.subn(pattern, replacement, source, count=1)
    if count != 1:
        raise SystemExit(f"the chrome page has no {what}")
    return result


def render(page: Page, chrome: str) -> str:
    """The chrome page (benchmark.html or benchmark-en.html) with this page's metadata and <main>."""
    lang, meta = page.lang, page.head_meta()
    start, end = chrome.index("  <main"), chrome.index("  </main>")
    head, tail = chrome[:start], chrome[end:]
    own, other = PAGE[lang], PAGE["en" if lang == "pt" else "pt"]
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
                        lambda _: f'<link rel="alternate" hreflang="en" href="{PAGE["en"]}">', "English alternate")
    head = replace_once(head, r'<link rel="alternate" hreflang="pt-BR" href="[^"]*">',
                        lambda _: f'<link rel="alternate" hreflang="pt-BR" href="{PAGE["pt"]}">', "Portuguese alternate")
    head = replace_once(head, r'(<a id="lang-toggle" [^>]*?href=")[^"]*(")', lambda m: f"{m.group(1)}{other}{m.group(2)}",
                        "edition link")
    main = f'  <main id="main" class="wrap benchmark-report" lang="{HTML_LANG[lang]}">\n{page.main()}'
    return head + main + tail


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Builds the site's concurrency report from the published runs.")
    parser.add_argument("runs", nargs="*", default=list(RUN_IDS), help="run ids under <site>/benchmarks/")
    parser.add_argument("--site", type=Path, default=SITE, help="the site directory (default: docs/site)")
    args = parser.parse_args(argv)
    runs = [Run(args.site / "benchmarks" / run_id) for run_id in args.runs]
    if sorted(r.arch for r in runs) != ["arm64", "x86_64"]:
        raise SystemExit("expected one x86_64 run and one arm64 run")
    for lang in ("pt", "en"):
        chrome = (args.site / CHROME[lang]).read_text(encoding="utf-8")
        path = args.site / PAGE[lang]
        path.write_text(render(Page(runs, lang), chrome), encoding="utf-8")
        print(path)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

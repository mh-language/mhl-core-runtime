"""The per-run report of the site: docs/site/benchmark.html (pt-BR) and benchmark-en.html, from the
published runs of the offline suites, one per machine.

It reads the runs as published, from docs/site/benchmarks/<run id>/ (manifest.json and
results.jsonl), so the pages can be rebuilt from the public data alone. Only the head's metadata and
the <main> are this script's; the header and footer stay as they are in each page. Two sections are
kept from the page too, the accuracy suite's (#qualidade and #tokens): these runs did not measure it,
and the figures there are those of the December 8, 2026 run (KEPT).

The prose states what the numbers show. Where a sentence depends on an ordering (who is faster, who
repeats a call), need() checks it against the data and stops the build when a new run says otherwise.

Usage, from benchmark/: .venv/bin/python site_benchmark.py [--site ../docs/site] [run id ...]
Run site_concurrency.py afterwards: it copies this page's header and footer.
"""
import argparse
from math import log10
from pathlib import Path
import re

import report
from report import Raw, chart_box, esc, nice_ticks, svg, table_box, text
import site_concurrency as sc
from site_concurrency import arrow, box, need
import stats

RUN_IDS = sc.RUN_IDS
PAGE = {"pt": "benchmark.html", "en": "benchmark-en.html"}
CONCURRENCY = sc.PAGE
QUALITY_RUN = "aws-x86_64-20261208-204730"  # the last run with the accuracy suite
PREVIOUS = sc.PREVIOUS_RUN_IDS  # what this page showed before: MHL 3.9.0, the same six engines
FIVE = sc.FIVE_RUN_IDS  # and before that, five engines
OLD_TIMING = ("aws-x86_64-20261208-204730", "aws-arm64-20261208-204730")  # and before that, with a measurement delay
OLDER_RUNS = ("aws-x86_64-20261208-201650", "aws-arm64-20261208-201650", "20261208-135435")
KEPT = ("qualidade", "tokens")
ENGINES = ("mhl", "langgraph", "crewai", "python", "agent-framework", "agent-framework-aot")
RIVALS = ENGINES[1:]
FAULTS = ("intent", "kill", "done")
COLOR = report.COLOR
SECTIONS = (("resumo", "Resumo", "Summary"), ("rodadas", "Rodadas", "Runs"),
            ("metodologia", "Metodologia", "Methodology"), ("arquitetura", "Arquitetura", "Architecture"),
            ("sobrecarga", "Sobrecarga", "Overhead"), ("escala", "Escala", "Scaling"),
            ("retomada", "Retomada", "Recovery"), ("qualidade", "Qualidade", "Accuracy"),
            ("memoria", "Memória", "Memory"), ("cpu", "CPU", "CPU"), ("tokens", "Tokens", "Tokens"),
            ("custo", "Custo", "Cost"), ("limites", "Limites", "Limitations"), ("fontes", "Fontes", "Sources"))

# When each machine was requested (the run id is run.sh's UTC clock) and when its bootstrap logged the
# final status; it powers off a minute later. From aws/.state/, which is never published.
FINAL_STATUS = {"aws-x86_64-20261222-173955": "19:49:09", "aws-arm64-20261222-173955": "19:52:19"}
SHUTDOWN_S = 75  # "shutdown -h +1" plus the observed stop: an estimate
EBS_GB, HOURS_PER_MONTH = 20, 730
# List prices looked up on 2026-12-08, before taxes and credits.
EC2_HOUR = {"c7i.2xlarge": 0.5502, "c7g.2xlarge": 0.4443}
EBS_MONTH, IPV4_HOUR = 0.152, 0.005


class Run(sc.Run):
    """A published run of every offline suite, on one machine."""

    def __init__(self, path: Path):
        super().__init__(path)
        for key in ENGINES:
            done = self.a.overhead.get(key)
            if not done or done["ok"] != self.cfg["runs"] or done["correct"] != done["ok"]:
                raise SystemExit(f"{self.id}: {key} did not complete every overhead run")

    def o(self, key: str, metric: str, field: str = "median") -> float:
        return self.a.overhead[key]["summary"][metric][field]

    def vs_mhl(self, key: str, metric: str):
        """(ratio of the medians, low, high): key ÷ MHL with a bootstrap 95% CI."""
        o = self.a.overhead
        return stats.median_ratio(o[key]["values"][metric], o["mhl"]["values"][metric])

    def fit(self, chain: str, key: str) -> dict:
        return self.a.scaling[chain][key]["fit"]

    def cpu_fit(self, chain: str, key: str) -> dict:
        return stats.linear_fit_ci([(row["steps"], self.a.cpu_of(row["processes"][0])) for row in self.chain(chain, key)])

    def chain(self, chain: str, key: str) -> list[dict]:
        return [row for row in self.a.suite("scaling")
                if row["kind"] == chain and row["variant"] == key and row["status"] == "ok"]

    def by_steps(self, chain: str, key: str, metric: str) -> dict:
        """{steps: summary} of the scaling suite for wall, cpu or mem."""
        pick = {"wall": lambda p: p["wall_ms"], "cpu": self.a.cpu_of, "mem": self.a.mem_of}[metric]
        cells = {}
        for row in self.chain(chain, key):
            cells.setdefault(row["steps"], []).append(pick(row["processes"][0]))
        return {steps: stats.summary(values) for steps, values in sorted(cells.items())}

    def repeated(self, fault: str, key: str) -> float:
        return self.a.resume[fault][key]["repeated"]

    def executions(self) -> int:
        return len(self.rows_all)

    @property
    def rows_all(self) -> list[dict]:
        return self.a.rows

    def cost(self) -> dict:
        clock = self.id.rsplit("-", 1)[1]
        start = int(clock[:2]) * 3600 + int(clock[2:4]) * 60 + int(clock[4:])
        hours, minutes, seconds = (int(v) for v in FINAL_STATUS[self.id].split(":"))
        alive = (hours * 3600 + minutes * 60 + seconds + SHUTDOWN_S - start) / 3600
        ec2, ebs = alive * EC2_HOUR[self.instance], alive * EBS_GB * EBS_MONTH / HOURS_PER_MONTH
        ipv4 = alive * IPV4_HOUR
        return {"launched": f"{clock[:2]}:{clock[2:4]}:{clock[4:]}", "final": FINAL_STATUS[self.id], "minutes": alive * 60,
                "ec2": ec2, "ebs": ebs, "ipv4": ipv4, "total": ec2 + ebs + ipv4}


def diagram(width, height, label, body) -> str:
    drawing = (f'<svg class="diagram" viewBox="0 0 {width} {height}" role="img" aria-label="{esc(label)}">'
               f'{sc.MARKERS}{"".join(body)}</svg>')
    return chart_box(drawing, label)


def label(x, y, content, cls="ds", anchor="start") -> str:
    return f'<text x="{x}" y="{y}" text-anchor="{anchor}" class="{cls}">{esc(content)}</text>'


def region(x, y, w, h, dashed=True) -> str:
    dash = ' stroke-dasharray="5 4"' if dashed else ""
    return f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="10" class="dregion"{dash}/>'


class Page(sc.Page):
    def __init__(self, runs, lang: str, kept: dict, old: list, quality, previous=()):
        super().__init__(runs, lang, previous)
        self.kept, self.old, self.quality = kept, old, quality
        # The report's own messages (method, engines) read the x86 run.
        self.rc = report.Ctx(self.x86.a, lang, site=True)

    # text and numbers
    def ms(self, value) -> str:
        return self.n(value, 2) + " ms" if abs(value) < 10 else super().ms(value)

    def name(self, key: str) -> str:
        return self.c.label(key)

    def usd(self, value, digits=3) -> str:
        return "US$ " + self.n(value, digits)

    def mb1(self, value) -> str:
        return self.n(value, 1) + " MB"

    def ci(self, low, high, fmt) -> str:
        return f"{fmt(low)}–{fmt(high)}"

    def dot(self, key: str) -> str:
        return f'<td class="nw"><span class="dot" style="background:{COLOR[key]}"></span> {esc(self.name(key))}</td>'

    def both(self, pick, fmt) -> str:
        """The x86 figure and the Graviton one: 'A e B' ('A' when they read the same)."""
        a, b = fmt(pick(self.x86)), fmt(pick(self.arm))
        return a if a == b else self.t(f"{a} e {b}", f"{a} and {b}")

    def ratios(self, key: str, metric: str) -> str:
        return self.between([r.vs_mhl(key, metric)[0] for r in self.runs], self.x)

    def engine_tile(self, title, value, note) -> str:
        return self.tile(title, [(self.name(k), COLOR[k], value(k)) for k in ENGINES], note)

    def table(self, heads, body, name) -> str:
        head = "".join(f"<th>{esc(h)}</th>" for h in heads)
        return table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>", name)

    def group(self, run, columns) -> str:
        return f'<tr class="group"><th colspan="{columns}">{esc(run.machine)} · {esc(run.instance)}</th></tr>'

    def link(self, run_id: str, name: str) -> str:
        return f'<a href="benchmarks/{run_id}/{name}"><code>{name}</code></a>'

    # charts
    def legend(self, *extra) -> str:
        items = "".join(f'<span class="key"><i style="background:{COLOR[k]}"></i>{esc(self.name(k))}</span>' for k in ENGINES)
        return f'<div class="legend">{items}{"".join(extra)}</div>'

    def time_chart(self) -> str:
        """Where one run's time goes (medians): start-up, the simulated model, after the last answer."""
        t, width, left, right, lane, gap, top = self.t, 760, 250, 80, 22, 16, 8
        name = t("Tempo por execução, da partida ao fim do processo", "Time per run, from start-up to process exit")
        cells = {(run.arch, key): (run.o(key, "startup"), run.o(key, "model"), run.o(key, "tail"), run.o(key, "wall"))
                 for run in self.runs for key in ENGINES}
        ticks = nice_ticks(max(max(s + m + e, w) for s, m, e, w in cells.values()) * 1.05)
        scale = lambda v: left + v / ticks[-1] * (width - left - right)  # noqa: E731
        height = top + len(self.runs) * (len(ENGINES) * lane + gap) + 26
        body = []
        report.x_axis(body, ticks, scale, top, height - 26, report.axis_formatter(self.c, ticks, "ms"))
        y = top
        for run in self.runs:
            body.append(text(0, y + lane * 0.5 + 4, run.machine, "t strong"))
            for index, key in enumerate(ENGINES):
                start, model, tail, wall = cells[run.arch, key]
                cy, at = y + index * lane + lane / 2, scale(0)
                body.append(text(left - 10, cy + 4, self.name(key), "t muted small", "end"))
                for value, fill, opacity in ((start, COLOR[key], 1), (model, "var(--call)", 0.45), (tail, COLOR[key], 0.5)):
                    size = scale(value) - scale(0)
                    body.append(f'<rect x="{at:.1f}" y="{cy - 6:.1f}" width="{size:.1f}" height="12" fill="{fill}" '
                                f'opacity="{opacity}" stroke="var(--surface)" stroke-width="1"/>')
                    at += size
                body.append(text(at + 8, cy + 4, self.ms(wall), "t small"))
                tip = t(f"{self.name(key)} · {run.machine}\nPartida até a 1ª chamada: {self.ms(start)}\n"
                        f"Modelo (simulado): {self.ms(model)}\nDepois da última resposta: {self.ms(tail)}\nTotal: {self.ms(wall)}",
                        f"{self.name(key)} · {run.machine}\nStart-up to the first call: {self.ms(start)}\n"
                        f"Model (simulated): {self.ms(model)}\nAfter the last response: {self.ms(tail)}\nTotal: {self.ms(wall)}")
                body.append(f'<rect class="hit" x="{left}" y="{cy - lane / 2:.1f}" width="{width - left}" height="{lane}" '
                            f'tabindex="0" data-tip="{esc(tip)}"/>')
            y += len(ENGINES) * lane + gap
        return chart_box(svg(width, height, name, body), name)

    def ratio_chart(self) -> str:
        """Each rival ÷ MHL on a log axis: x86 filled, Graviton hollow, one lane per rival."""
        t, width, left, right, lane, gap, top = self.t, 760, 250, 110, 22, 16, 8
        name = t("Razão das medianas, cada motor ÷ MHL", "Ratio of medians, each engine ÷ MHL")
        metrics = (("orchestration", t("Orquestração", "Orchestration")), ("cpu", "CPU"), ("rss", t("Memória", "Memory")))
        ticks, low, high = (0.25, 0.5, 1, 2, 5, 10, 20, 50, 100, 200), 0.25, 200
        found = {(run.arch, key, metric): run.vs_mhl(key, metric) for run in self.runs for key in RIVALS for metric, _ in metrics}
        need(all(low <= v <= high for r in found.values() for v in r), "the ratio chart's axis covers every ratio")
        scale = lambda v: left + log10(v / low) / log10(high / low) * (width - left - right)  # noqa: E731
        height = top + len(metrics) * (len(RIVALS) * lane + gap) + 26
        bottom, body = height - 26, []
        for tick in ticks:
            x = scale(tick)
            body.append(f'<line x1="{x:.1f}" x2="{x:.1f}" y1="{top}" y2="{bottom}" class="{"baseline" if tick == 1 else "grid"}"/>')
            body.append(text(x, bottom + 16, self.c.count(tick) + "×" if tick >= 1 else self.n(tick, 2 if tick < 0.5 else 1) + "×",
                             "axis", "middle"))
        y = top
        for metric, title in metrics:
            body.append(text(0, y + lane * 0.5 + 4, title, "t strong"))
            for index, key in enumerate(RIVALS):
                cy, color = y + index * lane + lane / 2, COLOR[key]
                body.append(text(left - 10, cy + 4, self.name(key), "t muted small", "end"))
                tips = []
                for run in reversed(self.runs):
                    middle, lo, hi = found[run.arch, key, metric]
                    fill = color if run is self.x86 else "var(--surface)"
                    body.append(f'<line x1="{scale(lo):.1f}" x2="{scale(hi):.1f}" y1="{cy:.1f}" y2="{cy:.1f}" stroke="{color}" '
                                'stroke-width="2" stroke-linecap="round" opacity="0.55"/>')
                    body.append(f'<circle cx="{scale(middle):.1f}" cy="{cy:.1f}" r="4.5" fill="{fill}" stroke="{color}" stroke-width="2"/>')
                    tips.insert(0, f"{run.machine}: {self.x(middle)} ({t('IC 95%', '95% CI')} {self.ci(lo, hi, self.x)})")
                values = [found[run.arch, key, metric][0] for run in self.runs]
                body.append(text(scale(max(values)) + 11, cy + 4, " · ".join(self.x(v) for v in values), "t small"))
                tip = f"{self.name(key)} ÷ MHL · {title}\n" + "\n".join(tips)
                body.append(f'<rect class="hit" x="{left}" y="{cy - lane / 2:.1f}" width="{width - left}" height="{lane}" '
                            f'tabindex="0" data-tip="{esc(tip)}"/>')
            y += len(RIVALS) * lane + gap
        return chart_box(svg(width, height, name, body), name)

    def steps_panel(self, run, chain, metric, title, log=False) -> str:
        """A metric's median against the chain's length, one line per engine."""
        width, height, left, right, top, pad = 450, 270, 64, 146, 30, 36
        series = {key: run.by_steps(chain, key, metric) for key in ENGINES}
        unit, fmt = ("mb", self.mb1) if metric == "mem" else ("ms", self.ms)
        bottom, plot = height - pad, height - pad - top
        values = [s["median"] for points in series.values() for s in points.values()]
        if log:
            low, high = sc.snap(min(values), up=False), sc.snap(max(values), up=True)
            y_ticks = sc.log_ticks(low, high)
            sy = lambda v: bottom - log10(v / low) / log10(high / low) * plot  # noqa: E731
        else:
            low, y_ticks = 0, nice_ticks(max(values) * 1.05)
            sy = lambda v: bottom - v / y_ticks[-1] * plot  # noqa: E731
        x_ticks = (0, 32, 64, 96, 128)
        sx = lambda v: left + v / x_ticks[-1] * (width - left - right)  # noqa: E731
        body = [text(0, 14, title, "t strong")]
        for tick in y_ticks:
            body.append(f'<line x1="{left}" x2="{width - right}" y1="{sy(tick):.1f}" y2="{sy(tick):.1f}" class="grid"/>')
            body.append(text(left - 6, sy(tick) + 4, self.axis(tick, unit) if tick else "0", "axis", "end"))
        for tick in x_ticks:
            body.append(text(sx(tick), bottom + 16, self.n(tick), "axis", "middle"))
        body.append(text((left + width - right) / 2, height - 4, self.t("passos na cadeia", "steps in the chain"), "axis", "middle"))
        body.append(f'<line x1="{left}" x2="{width - right}" y1="{sy(low) if log else sy(0):.1f}" '
                    f'y2="{sy(low) if log else sy(0):.1f}" class="baseline"/>')
        ends = []
        for key, points in series.items():
            path = " ".join(f"{sx(s):.1f},{sy(v['median']):.1f}" for s, v in points.items())
            body.append(f'<polyline points="{path}" fill="none" stroke="{COLOR[key]}" stroke-width="2" stroke-linejoin="round" '
                        'stroke-linecap="round"/>')
            for steps, v in points.items():
                tip = (f"{self.name(key)} · {run.machine}\n{steps} {self.t('passo' if steps == 1 else 'passos', 'step' if steps == 1 else 'steps')}: "
                       f"{fmt(v['median'])} (p25–p75 {fmt(v['p25'])}–{fmt(v['p75'])}) · n = {v['n']}")
                body.append(f'<circle cx="{sx(steps):.1f}" cy="{sy(v["median"]):.1f}" r="3" fill="{COLOR[key]}"/>')
                body.append(f'<circle cx="{sx(steps):.1f}" cy="{sy(v["median"]):.1f}" r="9" class="hit" tabindex="0" '
                            f'data-tip="{esc(tip)}"/>')
            ends.append((sy(v["median"]) + 4, self.name(key)))
        for y, name in sc.place_labels(ends, top + 4, bottom):
            body.append(text(sx(x_ticks[-1]) + 10, y, name, "t small"))
        return chart_box(svg(width, height, title, body), title)

    def panels(self, charts, caption) -> str:
        inner = "".join(f'<div class="panel">{chart}</div>' for chart in charts)
        return f'<figure>{self.legend()}<div class="panels">{inner}</div><figcaption>{esc(caption)}</figcaption></figure>'

    def dots(self, metric, unit, name, caption) -> str:
        fmt = self.mb1 if unit == "mb" else self.ms
        rows = []
        for run in self.runs:
            cells = {}
            for key in ENGINES:
                s = run.a.overhead[key]["summary"][metric]
                tip = (f"{self.name(key)} · {run.machine}\n{self.t('mediana', 'median')} {fmt(s['median'])}\n"
                       f"p25–p75 {fmt(s['p25'])}–{fmt(s['p75'])} · n = {s['n']}")
                cells[key] = (s["p25"], s["median"], s["p75"], tip)
            rows.append((run.machine, cells))
        chart = report.dot_range_chart(self.c, rows, ENGINES, unit, name)
        return f"<figure>{chart}<figcaption>{esc(caption)}</figcaption></figure>"

    # sections
    def intro(self) -> str:
        t, x86, arm, env = self.t, self.x86, self.arm, self.x86.env
        h1 = t("MHL, LangGraph, CrewAI, Agent Framework e Python puro na AWS", "MHL, LangGraph, CrewAI, Agent Framework and plain Python on AWS")
        cpu = (x86.cpu_name().replace("Platinum ", ""), arm.env["cpu_details"]["BIOS Model name"].replace("AWS ", ""))
        types = tuple(r.instance.split(".")[0] for r in self.runs)
        region_name, dotnet = env["ec2"]["region"], env["engines"]["agent-framework"]
        lead = t(f"O mesmo workflow em seis motores, duas rodadas completas em {region_name}, {self.date(x86)}: x86 ({types[0]}, "
                 f"{cpu[0]}) e Graviton ({types[1]}, {cpu[1]}).",
                 f"The same workflow on six engines, two full runs in {region_name} on {self.date(x86)}: x86 ({types[0]}, {cpu[0]}) "
                 f"and Graviton ({types[1]}, {cpu[1]}).")
        versions = (f" MHL {env['mhl'].split()[-1]} · LangGraph {env['langgraph']} · CrewAI {env['engines']['crewai']['crewai']} · Microsoft Agent "
                    f"Framework {dotnet['Microsoft.Agents.AI.Workflows']} (.NET {dotnet['.NET']}) · Python {env['python']}.")
        other = t(f'Os seis como servidores MCP, com até {self.top} clientes simultâneos, estão no <a href="{CONCURRENCY["pt"]}">'
                  'relatório de concorrência</a>.',
                  f'All six as MCP servers, with up to {self.top} concurrent clients, are in the <a href="{CONCURRENCY["en"]}">'
                  'concurrency report</a>.')
        nav = "".join(f'<a href="#{sid}">{esc(t(pt, en))}</a>' for sid, pt, en in SECTIONS)
        return (f'<header class="page-intro benchmark-intro"><h1>{esc(h1)}</h1>\n'
                f'<p class="hero-description">{esc(lead + versions)} {other}</p></header>\n\n'
                f'<nav class="benchmark-sections" aria-label="{esc(t("Seções do benchmark", "Benchmark sections"))}">{nav}</nav>\n')

    def summary(self) -> str:
        t, x86, arm, top, runs = self.t, self.x86, self.arm, self.top, self.runs
        aot, af, lg, py, crew = "agent-framework-aot", "agent-framework", "langgraph", "python", "crewai"
        for r in runs:
            need(all(r.vs_mhl(k, "orchestration")[1] > 1 for k in (lg, crew, af, py)) and r.vs_mhl(aot, "orchestration")[2] < 1,
                 "MHL's orchestration is below every engine's but AOT's")
            need(all(r.vs_mhl(k, "rss")[1] > 1 for k in (lg, crew, af, py)) and r.vs_mhl(aot, "rss")[2] < 1,
                 "MHL uses less memory than every engine but AOT")
        slower = lambda r: 1 / r.vs_mhl(aot, "orchestration")[0]  # noqa: E731
        need(all(slower(r) < 1.1 for r in runs), "AOT is faster than MHL by less than 10%")
        lede = t(f"Por execução, num processo novo, o MHL gastou {self.both(lambda r: r.o('mhl', 'orchestration'), self.ms)} de "
                 f"orquestração (x86 e Graviton). O LangGraph gastou {self.ratios(lg, 'orchestration')} esse tempo, o CrewAI "
                 f"{self.ratios(crew, 'orchestration')}, o Agent Framework {self.ratios(af, 'orchestration')} e o Python puro "
                 f"{self.ratios(py, 'orchestration')}. O Agent Framework compilado para nativo (AOT) foi um pouco mais rápido que o MHL: "
                 f"{self.both(lambda r: r.o(aot, 'orchestration'), self.ms)}.",
                 f"Per run, in a new process, MHL spent {self.both(lambda r: r.o('mhl', 'orchestration'), self.ms)} on orchestration "
                 f"(x86 and Graviton). LangGraph took {self.ratios(lg, 'orchestration')} that time, CrewAI {self.ratios(crew, 'orchestration')}, "
                 f"Agent Framework {self.ratios(af, 'orchestration')} and plain Python {self.ratios(py, 'orchestration')}. Agent Framework compiled "
                 f"to native code (AOT) was a little faster than MHL: {self.both(lambda r: r.o(aot, 'orchestration'), self.ms)}.")
        each = lambda metric, fmt: " · ".join(f"{self.name(k)} {fmt(arm.o(k, metric))}" for k in ENGINES)  # noqa: E731
        kill = {k: max(r.repeated("kill", k) for r in runs) for k in ENGINES}
        need(all(r.repeated("kill", k) == kill[k] for r in runs for k in ENGINES), "both machines repeat the same calls after SIGKILL")
        tiles = [
            self.engine_tile(t("Orquestração por execução (x86, mediana)", "Orchestration per run (x86, median)"),
                          lambda k: self.ms(x86.o(k, "orchestration")), f"Graviton: {each('orchestration', self.ms)}."),
            self.engine_tile(t("CPU por execução (x86)", "CPU per run (x86)"), lambda k: self.ms(x86.o(k, "cpu")),
                          f"Graviton: {each('cpu', self.ms)}."),
            self.engine_tile(t("Pico de memória por execução (x86)", "Peak memory per run (x86)"), lambda k: self.mb1(x86.o(k, "rss")),
                          f"Graviton: {each('rss', self.mb1)}."),
            self.engine_tile(t("Custo de um passo com agente (x86)", "Cost of one agent step (x86)"),
                          lambda k: self.ms(x86.fit("agent", k)["slope"]),
                          "Graviton: " + " · ".join(f"{self.name(k)} {self.ms(arm.fit('agent', k)['slope'])}" for k in ENGINES) + "."),
            self.engine_tile(t(f"{top} clientes, um processo novo por requisição (x86)", f"{top} clients, a new process per request (x86)"),
                          lambda k: self.rps(x86.get(k, top, "rps")),
                          "Graviton: " + " · ".join(f"{self.name(k)} {self.n(arm.get(k, top, 'rps'), 1)}" for k in ENGINES) + "."),
            self.engine_tile(t("Chamadas repetidas depois de um SIGKILL", "Calls repeated after a SIGKILL"), lambda k: self.c.count(kill[k]),
                          t("Por retomada, nas duas máquinas. Com o cache de agente ligado, o MHL também não repete.",
                            "Per resume, on both machines. With the agent cache on, MHL repeats none either.")),
        ]
        need(all(r.repeated(f, "mhl-cache") == 0 for r in runs for f in FAULTS), "MHL with the agent cache repeats no call")
        share = [r.o("mhl", "startup") / r.o("mhl", "orchestration") for r in runs]
        need(min(share) > 0.8, "most of MHL's orchestration is start-up")
        need(all(r.o("mhl", "startup") < r.o(py, "startup") for r in runs), "MHL starts before plain Python")
        order = (py, "mhl", aot, lg, af, crew)
        need(all(r.fit("agent", a)["slope_high"] < r.fit("agent", b)["slope_low"] for r in runs for a, b in zip(order, order[1:])),
             "agent step cost: plain Python < MHL < AOT < LangGraph < Agent Framework < CrewAI, intervals apart")
        need(all(kill[k] == v for k, v in (("mhl", 1), (lg, 0), (crew, 0), (py, 0), (af, 1), (aot, 1))), "who repeats a call after SIGKILL")
        need(all(r.repeated("intent", k) == v for r in runs for k, v in (("mhl", 0), (lg, 0), (crew, 0), (py, 0), (af, 1), (aot, 1))),
             "who repeats a call after a failed branch")
        need(all(r.o(crew, "orchestration") > 2 * r.o(lg, "orchestration") and r.o(crew, "startup") / r.o(crew, "orchestration") > 0.75 for r in runs),
             "CrewAI is the slowest, by more than twice LangGraph, and most of it is start-up")
        floor = lambda r: r.o(lg, "orchestration") / r.o(py, "orchestration")  # noqa: E731
        heavy = lambda r: r.o(crew, "orchestration") / r.o(lg, "orchestration")  # noqa: E731
        findings = [
            (t("A maior parte da diferença está na partida.", "Most of the difference is start-up."),
             t(f"No x86, o MHL chega à primeira chamada ao modelo em {self.ms(x86.o('mhl', 'startup'))}; o Python puro, em "
               f"{self.ms(x86.o(py, 'startup'))}; o Agent Framework, em {self.ms(x86.o(af, 'startup'))}; o LangGraph, em "
               f"{self.ms(x86.o(lg, 'startup'))}; o CrewAI, em {self.ms(x86.o(crew, 'startup'))}, a maior parte para importar os módulos. Depois da última "
               f"resposta, o LangGraph ainda leva {self.ms(x86.o(lg, 'tail'))} para terminar e o CrewAI {self.ms(x86.o(crew, 'tail'))}, contra "
               f"{self.ms(x86.o('mhl', 'tail'))} do MHL.",
               f"On x86, MHL reaches its first model call in {self.ms(x86.o('mhl', 'startup'))}; plain Python in "
               f"{self.ms(x86.o(py, 'startup'))}; Agent Framework in {self.ms(x86.o(af, 'startup'))}; LangGraph in "
               f"{self.ms(x86.o(lg, 'startup'))}; CrewAI in {self.ms(x86.o(crew, 'startup'))}, most of it importing modules. After the last response "
               f"LangGraph still takes {self.ms(x86.o(lg, 'tail'))} to exit and CrewAI {self.ms(x86.o(crew, 'tail'))}, against "
               f"{self.ms(x86.o('mhl', 'tail'))} for MHL.")),
            (t("O CrewAI é o mais pesado dos seis.", "CrewAI is the heaviest of the six."),
             t(f"Ele gasta {self.between([heavy(r) for r in runs], self.x)} a orquestração do LangGraph e usa {self.both(lambda r: r.o(crew, 'rss'), self.mb1)} "
               "de memória. Quase tudo vem antes da primeira chamada: importar o crewai e montar a memória que todo Flow cria sozinho, com um banco vetorial, "
               "mesmo sem usá-la (veja a metodologia). Por passo, também é o mais caro, e o custo cresce com a cadeia.",
               f"It takes {self.between([heavy(r) for r in runs], self.x)} LangGraph's orchestration and uses {self.both(lambda r: r.o(crew, 'rss'), self.mb1)} "
               "of memory. Nearly all of it comes before the first call: importing crewai and setting up the memory every Flow creates by itself, with a vector "
               "database, even when unused (see the methodology). Per step it is the dearest too, and the cost grows with the chain.")),
            (t("O Agent Framework AOT ainda ganha do MHL, por pouco.", "Agent Framework AOT still beats MHL, narrowly."),
             t(f"Em processo novo, o MHL gasta {self.between([slower(r) - 1 for r in runs], self.pct)} a mais de orquestração. O AOT é um executável nativo que já "
               "traz o workflow compilado; o MHL lê o programa e sobe a extensão do modelo, um processo à parte, a cada execução. O AOT é uma "
               "opção de publicação do .NET, não o padrão, e exige dependências compatíveis.",
               f"In a new process, MHL spends {self.between([slower(r) - 1 for r in runs], self.pct)} more on orchestration. AOT is a native executable with the "
               "workflow compiled in; MHL reads the program and starts the model extension, a separate process, on every run. AOT is a .NET "
               "publishing option, not the default, and needs compatible dependencies.")),
            (t("O Python puro mostra o custo do framework.", "Plain Python shows what the framework costs."),
             t(f"O mesmo workflow escrito à mão, sem framework, no mesmo interpretador, gasta {self.both(lambda r: r.o(py, 'orchestration'), self.ms)}. "
               f"O LangGraph leva {self.between([floor(r) for r in runs], self.x)} isso.",
               f"The same workflow written by hand, with no framework, on the same interpreter, spends "
               f"{self.both(lambda r: r.o(py, 'orchestration'), self.ms)}. LangGraph takes {self.between([floor(r) for r in runs], self.x)} that.")),
            (t("Por passo, só o Python puro custa menos que o MHL.", "Per step, only plain Python costs less than MHL."),
             t(f"Um passo que chama o modelo custa {self.both(lambda r: r.fit('agent', 'mhl')['slope'], self.ms)} no MHL, menos que no AOT "
               f"({self.both(lambda r: r.fit('agent', aot)['slope'], self.ms)}), no LangGraph ({self.both(lambda r: r.fit('agent', lg)['slope'], self.ms)}), "
               f"no Agent Framework e no CrewAI. O Python puro, sem framework, custa {self.both(lambda r: r.fit('agent', py)['slope'], self.ms)}. "
               "É coisa de um milissegundo: pesa pouco ao lado de um modelo.",
               f"A step that calls the model costs {self.both(lambda r: r.fit('agent', 'mhl')['slope'], self.ms)} in MHL: less than in AOT "
               f"({self.both(lambda r: r.fit('agent', aot)['slope'], self.ms)}), LangGraph ({self.both(lambda r: r.fit('agent', lg)['slope'], self.ms)}), "
               f"Agent Framework and CrewAI. Plain Python, with no framework, costs {self.both(lambda r: r.fit('agent', py)['slope'], self.ms)}. "
               "That is about a millisecond: little next to a model.")),
            (t("Retomada.", "Recovery."),
             t(f"As {self.c.count(sum(len(r.a.suite('resume')) for r in runs))} retomadas terminaram certas. Depois de um SIGKILL no meio do "
               "grupo paralelo, o LangGraph, o CrewAI e o Python puro não repetem chamada nenhuma; o MHL sem cache e os dois Agent Framework "
               "repetem uma. Quando só um ramo falha, o MHL guarda o outro; o Agent Framework refaz os dois.",
               f"All {self.c.count(sum(len(r.a.suite('resume')) for r in runs))} resumes ended correctly. After a SIGKILL in the middle of "
               "the parallel group, LangGraph, CrewAI and plain Python repeat no call; MHL without the cache and both Agent Frameworks repeat "
               "one. When only one branch fails, MHL keeps the other; Agent Framework reruns both.")),
        ]
        need(all(e["recovered"] == e["n"] for r in runs for f in r.a.resume.values() for e in f.values()), "every resume ended correctly")
        before = {a.manifest["environment"]["machine"]: a for a in self.previous}
        version = x86.env["mhl"].split()[-1]
        earlier = {a.manifest["environment"]["mhl"].split()[-1] for a in before.values()}
        need(len(before) == 2 and all(set(a.engines) == set(ENGINES) for a in before.values()) and len(earlier) == 1 and version not in earlier,
             "the previous runs are the six-engine ones, with another MHL release")
        then = lambda r, k, m="orchestration": before[r.env["machine"]].overhead[k]["summary"][m]["median"]  # noqa: E731
        kept = [k for k in ENGINES if k != "mhl"]
        moved = max(abs(r.o(k, "orchestration") / then(r, k) - 1) for r in runs for k in kept)
        need(moved < 0.1, "the other five engines repeat the previous run's orchestration within 10%")
        drop = [1 - r.o("mhl", "orchestration") / then(r, "mhl") for r in runs]
        need(min(drop) > 0.5, "MHL's orchestration fell by more than half")
        was = lambda m, fmt: self.both(lambda r: then(r, "mhl", m), fmt)  # noqa: E731
        now = lambda m, fmt: self.both(lambda r: r.o("mhl", m), fmt)  # noqa: E731
        (old_version,) = earlier
        changed = [
            t(f"<strong>O MHL passou da {old_version} para a {version}</strong>, nas mesmas máquinas, com o mesmo método e os mesmos seis motores. A orquestração "
              f"dele caiu de {was('orchestration', self.ms)} para {now('orchestration', self.ms)} (x86 e Graviton), {self.between(drop, self.pct)} a menos, e a "
              f"memória por execução, de {was('rss', self.mb1)} para {now('rss', self.mb1)}. A 3.10 passou a guardar entre processos a verificação das extensões, "
              "em vez de recalcular o hash a cada execução; a 3.11 lê o programa mais depressa e guarda o programa já lido num cache em disco.",
              f"<strong>MHL went from {old_version} to {version}</strong>, on the same machines, with the same method and the same six engines. Its orchestration "
              f"fell from {was('orchestration', self.ms)} to {now('orchestration', self.ms)} (x86 and Graviton), {self.between(drop, self.pct)} less, and its "
              f"memory per run from {was('rss', self.mb1)} to {now('rss', self.mb1)}. Release 3.10 keeps the extensions' verification between processes instead "
              "of hashing them on every run; 3.11 reads the program faster and keeps the program it read in a cache on disk."),
            t("<strong>Os dois caches valem para um programa que não mudou.</strong> Aqui cada motor roda os mesmos arquivos muitas vezes, e o aquecimento já os "
              "preenche; um arquivo novo ou alterado paga a leitura e a verificação uma vez. Os motores em Python também partem de bytecode compilado na instalação (.pyc).",
              "<strong>Both caches apply to a program that has not changed.</strong> Here every engine runs the same files many times, and the warm-up already "
              "fills them; a new or edited file pays for reading and verifying once. The Python engines also start from bytecode compiled at install time (.pyc)."),
            t(f"<strong>Os outros cinco foram medidos de novo</strong>, com o mesmo código da versão anterior desta página, de 20 de dezembro. A mediana de "
              f"orquestração de cada um mudou no máximo {self.pct(moved)}.",
              f"<strong>The other five were measured again</strong>, with the same code as this page's previous version, of December 20. Each one's median "
              f"orchestration moved by at most {self.pct(moved)}."),
        ]
        caveats = [
            t("<strong>A qualidade não foi medida de novo.</strong> As seções de qualidade e tokens são da rodada de 8 de dezembro, com o "
              "MHL 3.5.1 e só MHL e LangGraph. Ela parou em 114 pares e foi inconclusiva na intenção.",
              "<strong>Accuracy was not measured again.</strong> The accuracy and token sections are from the December 8 run, with MHL 3.5.1 "
              "and only MHL and LangGraph. It stopped at 114 pairs and was inconclusive on intent."),
            t("<strong>A memória não conta o executável já em cache.</strong> O kernel cobra cada página de arquivo de quem a leu primeiro, "
              "no aquecimento. O número é o que cada execução acrescenta à máquina, e favorece quem mapeia muito código compilado.",
              "<strong>Memory leaves out the executable already in cache.</strong> The kernel charges each file page to whoever read it "
              "first, in the warm-up. The figure is what each run adds to the machine, and it favors whatever maps a lot of compiled code."),
            t("<strong>Uma instância por tipo</strong>, na mesma zona, num único dia: a variação entre máquinas iguais não foi medida.",
              "<strong>One instance per type</strong>, in one zone, on one day: the variation between identical machines was not measured."),
            t("<strong>Conflito de interesse.</strong> O benchmark, inclusive o código dos outros motores, foi escrito e rodado pelo autor do MHL.",
              "<strong>Conflict of interest.</strong> The benchmark, including the other engines' code, was written and run by MHL's author."),
        ]
        found = "".join(f"<li><strong>{esc(head)}</strong> {esc(body)}</li>" for head, body in findings)
        items = lambda entries: "".join(f"<li>{entry}</li>" for entry in entries)  # noqa: E731
        return (f'<section id="resumo"><h2>{esc(t("Resumo", "Summary"))}</h2><p class="lede">{esc(lede)}</p>'
                f'<div class="tiles">{"".join(tiles)}</div><ul class="findings">{found}</ul>'
                f'<div class="callout"><h3>{esc(t("O que mudou em relação à versão anterior desta página", "What changed since the previous version of this page"))}</h3>'
                f'<ul class="plain">{items(changed)}</ul></div>'
                f'<div class="callout"><h3>{esc(t("Ressalvas que mudam a leitura", "Caveats that change the reading"))}</h3>'
                f'<ul class="plain">{items(caveats)}</ul></div></section>\n')

    def runs_section(self) -> str:
        t, x86, cfg, env = self.t, self.x86, self.x86.cfg, self.x86.env
        need(all(all(row["status"] == "ok" for row in r.a.rows) for r in self.runs), "every execution completed")
        lede = t("Duas máquinas novas, cada uma criada para a rodada e destruída ao fim, com os seis motores na mesma máquina e na mesma "
                 "rodada. A qualidade vem de uma rodada anterior, a última que chamou um modelo real.",
                 "Two new machines, each created for the run and destroyed afterwards, with the six engines on the same machine in the same "
                 "run. Accuracy comes from an earlier run, the last one that called a live model.")
        heads = [t("Rodada", "Run"), t("Instância e CPU", "Instance and CPU"), t("Suítes", "Suites"), t("Execuções", "Executions"),
                 t("Falhas", "Failures"), t("Duração", "Duration"), "MHL", "Commit"]
        body = ""
        for run in self.runs:
            body += (f'<tr><th scope="row">{esc(run.machine)}<span class="sub">{esc(run.id)}</span></th>'
                     f'<td>{esc(run.instance)}<span class="sub">{esc(run.cpu_name())}</span></td><td>{esc(", ".join(run.m["suites"]))}</td>'
                     f'<td class="num">{self.c.count(len(run.a.rows))}<span class="sub">{esc(t("de", "of"))} {self.c.count(run.cfg["planned_executions"])} '
                     f'{esc(t("planejadas", "planned"))}</span></td><td class="num">0</td><td class="num">{self.n(run.m["duration_s"] / 60, 1)} min</td>'
                     f'<td class="num">{esc(run.env["mhl"].split()[-1])}</td><td>{self.commit_link(run)}</td></tr>')
        q = self.quality
        rows, failed = q.suite("quality"), sum(row["status"] != "ok" for row in q.suite("quality"))
        commit = q.manifest["environment"]["repo_commit"]
        body += (f'<tr><th scope="row">{esc(t("Qualidade · x86", "Accuracy · x86"))}<span class="sub">{QUALITY_RUN}</span></th>'
                 f'<td>{esc(q.manifest["environment"]["ec2"]["instance_type"])}<span class="sub">{esc(x86.cpu_name())}</span></td><td>quality</td>'
                 f'<td class="num">{self.c.count(len(rows))}<span class="sub">{esc(t("de", "of"))} 800 {esc(t("planejadas", "planned"))}</span></td>'
                 f'<td class="num">{self.c.count(failed)}<span class="sub">{esc(t("429 do Gemini", "Gemini 429s"))}</span></td>'
                 f'<td class="num">{esc(t("interrompida", "stopped early"))}</td><td class="num">{esc(q.manifest["environment"]["mhl"].split()[-1])}</td>'
                 f'<td><a href="{sc.REPO}/tree/{commit}/benchmark"><code>{commit[:7]}</code></a></td></tr>')
        need(q.config["quality_cases"] == 400, "the accuracy run planned 800 executions")
        runs_table = self.table(heads, body, t("Rodadas", "Runs"))
        steps = ", ".join(map(str, cfg["steps"]))
        variants = len(x86.a.resume["kill"])
        facts = [
            (t("Sobrecarga", "Overhead"), t(f"{cfg['runs']} execuções por motor", f"{cfg['runs']} runs per engine")),
            (t("Escala", "Scaling"), t(f"{cfg['scaling_reps']} repetições × K = {steps}", f"{cfg['scaling_reps']} repetitions × K = {steps}")),
            (t("Retomada", "Recovery"), t(f"{cfg['resume_reps']} repetições × 3 falhas × {variants} variantes",
                                          f"{cfg['resume_reps']} repetitions × 3 faults × {variants} variants")),
            (t("Latência simulada do modelo", "Simulated model latency"), f"{self.n(cfg['sim_latency_ms'])} ms"),
            (t("Aquecimento", "Warm-up"), t(f"{cfg['warmup']} execuções por motor, descartadas", f"{cfg['warmup']} runs per engine, discarded")),
            (t("Ordem", "Order"), self.order()),
            (t("Custo do lançador", "Launcher cost"), self.c.join(f"{self.ms(r.cfg['calibration']['launcher_ms'])} ({r.machine})" for r in self.runs)),
        ]
        engines = env["engines"]
        lock = env["extensions_lock"]["extensions"]["mhl.model.google"]
        net = lambda key: (f"Microsoft.Agents.AI.Workflows {engines[key]['Microsoft.Agents.AI.Workflows']} · .NET {engines[key]['.NET']} · "  # noqa: E731
                           f"{engines[key]['build'].split()[0]}")
        place = [
            (t("Região", "Region"), t(f"{env['ec2']['region']} (São Paulo), uma zona", f"{env['ec2']['region']} (São Paulo), one zone")),
            (t("Sistema", "System"), f"{env['os_release']} · kernel {env['os'].split()[1].split('-')[0]} · {env['work_dir_fs']} {t('no', 'on')} EBS gp3"),
            ("MHL", t(f"{env['mhl'].split()[-1]} (release oficial, sha256 conferido) · mhl.model.google {lock['version']}",
                      f"{env['mhl'].split()[-1]} (official release, SHA-256 verified) · mhl.model.google {lock['version']}")),
            ("LangGraph", f"{env['langgraph']} · langgraph-checkpoint-sqlite {env['langgraph_checkpoint_sqlite']}"),
            ("CrewAI", t(f"{engines['crewai']['crewai']} · Flows com CheckpointConfig · o mesmo Python, num ambiente próprio (mcp {engines['crewai']['mcp']})",
                         f"{engines['crewai']['crewai']} · Flows with CheckpointConfig · the same Python, in an environment of its own (mcp {engines['crewai']['mcp']})")),
            ("Python", t(f"CPython {env['python']} (build do uv {env['provenance']['uv']}, igual nas duas arquiteturas)",
                         f"CPython {env['python']} (uv {env['provenance']['uv']} build, same on both architectures)")),
            (self.name("agent-framework"), net("agent-framework")), (self.name("agent-framework-aot"), net("agent-framework-aot")),
            ("CPUs", t(f"harness e gateway na CPU {cfg['cpus']['harness']}; as execuções, nas CPUs {cfg['cpus']['workload']}",
                       f"harness and gateway on CPU {cfg['cpus']['harness']}; the runs on CPUs {cfg['cpus']['workload']}")),
            (t("Memória", "Memory"), t("16 GiB nominais, sem swap", "16 GiB nominal, no swap")),
        ]
        small = lambda entries: "<table><tbody>" + "".join(f'<tr><th scope="row">{esc(k)}</th><td>{esc(v)}</td></tr>' for k, v in entries) + "</tbody></table>"  # noqa: E731
        return (f'<section id="rodadas"><h2>{esc(t("Rodadas", "Runs"))}</h2><p class="lede">{esc(lede)}</p>{runs_table}'
                f'<h3>{esc(t("Configuração", "Configuration"))}</h3>{small(facts)}<h3>{esc(t("Ambiente", "Environment"))}</h3>{small(place)}</section>\n')

    def diagram_machine(self) -> str:
        t, env = self.t, self.x86.env
        rows = (("mhl run classify.mh", t("binário Go · checkpoints .json", "Go binary · .json checkpoints")),
                ("python classify_langgraph.py", f"LangGraph {env['langgraph']} · SqliteSaver (WAL)"),
                ("python classify_crewai.py", t(f"CrewAI {env['engines']['crewai']['crewai']} · Flow · checkpoints .json",
                                                f"CrewAI {env['engines']['crewai']['crewai']} · Flow · .json checkpoints")),
                ("python classify_python.py", t("sem framework · SQLite (WAL)", "no framework · SQLite (WAL)")),
                ("Agent Framework", t("ReadyToRun ou NativeAOT · checkpoints .json", "ReadyToRun or NativeAOT · .json checkpoints")))
        body = [region(10, 30, 250, 320), label(20, 22, "CPU 0", "dt"),
                box(25, 50, 220, 90, ["benchmark.py (harness)", t("sorteia a ordem, cronometra", "shuffles order and times runs"),
                                      t("cria e lê o cgroup", "creates and reads each"), t("de cada execução", "run's cgroup")]),
                box(25, 220, 220, 74, [t("gateway HTTP local", "local HTTP gateway"), t("responde como o modelo", "answers like the model"),
                                       t("depois de 300 ms", "after 300 ms")]),
                region(300, 30, 450, 320),
                label(310, 22, t("CPUs 1–3 · um cgroup v2 por execução (memory.peak, cpu.stat)", "CPUs 1–3 · one cgroup v2 per run (memory.peak, cpu.stat)"), "dt")]
        for index, lines in enumerate(rows):
            body.append(box(315, 45 + 60 * index, 235 if index == 0 else 420, 48, lines))
        body += [box(590, 45, 145, 48, ["mhl.model.google", t("extensão, outro processo", "extension, own process")]), arrow([(550, 69), (588, 69)]),
                 box(300, 372, 450, 34, [t("EBS gp3 (xfs): diretório de trabalho e checkpoints de todos", "EBS gp3 (XFS): everyone's working directory and checkpoints")]),
                 arrow([(245, 95), (298, 95)], t("inicia", "starts"), (280, 88)), arrow([(300, 257), (247, 257)], "HTTP", (280, 250)),
                 arrow([(525, 350), (525, 370)])]
        return diagram(760, 412, t("Dentro da instância: harness e gateway na CPU 0; cada execução, de qualquer motor, num cgroup próprio nas CPUs 1 a 3, com "
                                   "todos os seus processos; checkpoints no EBS", "Inside the instance: harness and gateway on CPU 0; each run, of any engine, in a "
                                   "cgroup of its own on CPUs 1 to 3 with all its processes; checkpoints on EBS"), body)

    def diagram_workflow(self) -> str:
        t = self.t
        body = [box(10, 80, 130, 50, [t("frase do MASSIVE", "MASSIVE utterance"), "pt-PT"]), region(185, 20, 180, 170),
                label(275, 14, t("grupo paralelo", "parallel group"), "ds", "middle"),
                box(200, 35, 150, 50, ["Domain", t("1 chamada ao modelo", "1 model call")]), box(200, 125, 150, 50, ["Intent", t("1 chamada ao modelo", "1 model call")]),
                box(430, 80, 140, 50, ["Done", t("grava o resultado", "saves the result")]),
                arrow([(140, 105), (165, 105), (165, 60), (198, 60)]), arrow([(165, 105), (165, 150), (198, 150)]),
                arrow([(350, 60), (395, 60), (395, 105), (428, 105)]), arrow([(350, 150), (395, 150), (395, 105)]),
                label(200, 208, t("✕ intent: Intent devolve erro", "✕ intent: Intent returns an error"), "dbad"),
                label(372, 40, t("⚡ kill: SIGKILL logo depois", "⚡ kill: SIGKILL right after"), "dbad"),
                label(384, 54, t("que Domain responde", "Domain answers"), "dbad"), label(430, 150, t("✕ done: Done falha", "✕ done: Done fails"), "dbad"),
                f'<rect x="610" y="20" width="180" height="170" rx="10" class="dbox"/>',
                label(622, 42, t("Retomada depois do kill", "Resume after the kill"), "dt"),
                label(622, 64, t("LangGraph, CrewAI e", "LangGraph, CrewAI and")), label(622, 78, t("Python puro: Domain", "plain Python: Domain")),
                label(622, 92, t("já está salvo", "is already saved")),
                label(622, 116, t("MHL + cache de agente:", "MHL + agent cache:")), label(622, 130, t("Domain sai do cache", "Domain comes from the cache")),
                label(622, 154, t("MHL e Agent Framework:", "MHL, Agent Framework:")), label(622, 168, t("1 chamada repetida", "1 repeated call"), "dbad")]
        return diagram(800, 220, t("O workflow classify: Domain e Intent em paralelo, depois Done; as três falhas injetadas e o que cada motor refaz depois de um SIGKILL",
                                   "The classify workflow: Domain and Intent in parallel, then Done; the three injected faults and what each engine redoes after a SIGKILL"), body)

    def method(self) -> str:
        t, rc, cfg = self.t, self.rc, self.x86.cfg
        # The report's own description of the method, minus what only the concurrency suite needs.
        skip = (rc.h("m.concurrency_h", workers=cfg["langgraph_workers"]),
                rc.h("m.affinity_h", h=cfg["cpus"]["harness"], w=cfg["cpus"]["workload"]))  # in the runs' table
        items = [item for item in report.method_items(rc) if item not in skip]
        items.append(Raw(t("<strong>Estatística.</strong> Medianas com p25–p75; razões de medianas com IC 95% por bootstrap; custo por passo "
                           "por mínimos quadrados, com IC 95% por bootstrap dos pontos. Uma diferença só é afirmada quando os intervalos não se tocam.",
                           "<strong>Statistics.</strong> Medians with p25–p75; ratios of medians with a bootstrap 95% CI; cost per step by least "
                           "squares, with a 95% CI from bootstrapped points. A difference is claimed only when the intervals do not touch.")))
        listed = "".join(f"<li>{item}</li>" for item in items)
        cap1 = t("Dentro da instância. O cgroup de cada execução contém a árvore inteira de processos, por isso memória e CPU somam todos eles, não só o "
                 "maior. Harness e gateway ficam fora das CPUs medidas.",
                 "Inside the instance. Each run's cgroup holds the whole process tree, so memory and CPU add up all of them, not just the largest. "
                 "Harness and gateway stay off the measured CPUs.")
        cap2 = t("O workflow medido e as três falhas injetadas na suíte de retomada. Depois de cada falha, a execução é retomada do checkpoint e o "
                 "harness conta as chamadas ao modelo que se repetem.",
                 "The measured workflow and the three faults injected by the recovery suite. After each fault the run resumes from its checkpoint and the "
                 "harness counts the model calls that are repeated.")
        return (f'<section id="metodologia"><h2 id="metodo">{esc(t("Metodologia", "Methodology"))}</h2><ul class="plain">{listed}</ul>'
                f"<figure>{self.diagram_machine()}<figcaption>{esc(cap1)}</figcaption></figure>"
                f"<figure>{self.diagram_workflow()}<figcaption>{esc(cap2)}</figcaption></figure></section>\n")

    def architecture(self) -> str:
        t, env = self.t, self.x86.env
        release, sdk = env["provenance"]["release"], env["provenance"]["dotnet_sdk"]
        body = [
            box(10, 165, 170, 80, [t("Sua máquina", "Local machine"), t("run.sh: prepara e dispara", "run.sh: prepares and launches"), t("report.py: relatório", "report.py: the report")]),
            box(300, 20, 190, 60, ["Amazon S3", t("bucket privado, só TLS", "private bucket, TLS only"), t("apaga em 90 dias", "expires after 90 days")]),
            box(560, 20, 190, 60, ["GitHub Releases", f"mhl {release[1:]} + checksums.txt"]),
            region(300, 130, 450, 150, dashed=False),
            label(315, 150, t("EC2 · c7i.2xlarge (x86) ou c7g.2xlarge (Graviton) · Amazon Linux 2023", "EC2 · c7i.2xlarge (x86) or c7g.2xlarge (Graviton) · Amazon Linux 2023"), "dt"),
            box(315, 165, 130, 100, ["systemd-run", "mhl-bench.service", "Delegate=yes", t("cgroup v2 delegado", "delegated cgroup v2")]),
            box(460, 165, 140, 100, ["bootstrap.sh", f"uv + Python {env['python']}", f".NET SDK {sdk}", t("mhl e MASSIVE", "mhl and MASSIVE"), t("conferidos por hash", "verified by hash")]),
            box(615, 165, 120, 100, ["benchmark.py", "harness + gateway", t("um cgroup por", "one cgroup"), t("execução", "per run")]),
            arrow([(445, 215), (458, 215)]), arrow([(600, 215), (613, 215)]),
            arrow([(60, 165), (60, 45), (298, 45)], t("① código (git archive) + config", "① code (git archive) + config"), (72, 37), "start"),
            arrow([(300, 65), (120, 65), (120, 163)], "⑦ aws s3 sync", (128, 82), "start"),
            arrow([(180, 190), (298, 190)], "② RunInstances", (186, 183), "start"),
            arrow([(180, 225), (298, 225)], "③ SSM", (186, 242), "start"),
            arrow([(360, 80), (360, 128)], t("④ baixa", "④ fetch"), (366, 110), "start"),
            arrow([(430, 130), (430, 82)], t("⑥ resultados a cada 60 s", "⑥ results every 60 s"), (436, 110), "start"),
            arrow([(655, 80), (655, 128)], t("⑤ binário", "⑤ binary"), (649, 110), "end"),
        ]
        chart = diagram(760, 290, t("Fluxo da rodada na AWS: a máquina local sobe o código ao S3, lança a instância e a dispara pelo SSM; a instância baixa e confere o "
                                    "mhl, roda o harness e devolve os resultados ao S3", "AWS run flow: the local machine uploads the code to S3, launches the instance and starts it through SSM; "
                                    "the instance downloads and verifies mhl, runs the harness and returns the results to S3"), body)
        items = [
            t("<strong>Sem porta de entrada.</strong> Security group só com saída, sem key pair e sem SSH; o comando chega pelo agente do SSM, que "
              "conecta de dentro para fora. IMDSv2 obrigatório.",
              "<strong>Outbound-only networking.</strong> The security group allows outbound traffic only, with no key pair and no SSH; the command "
              "arrives through the SSM agent, which connects from the inside. IMDSv2 is required."),
            t("<strong>A máquina se apaga sozinha.</strong> O user-data só agenda um <code>shutdown</code> de segurança; o bootstrap desliga ao "
              "terminar, e desligar é encerrar (<code>terminate</code>). O volume gp3 de 20 GB, cifrado, some com a instância.",
              "<strong>The machine removes itself.</strong> User data only schedules a fallback <code>shutdown</code>; the bootstrap shuts down when "
              "it finishes, and shutting down terminates the instance. The encrypted 20 GB gp3 volume goes with it."),
            t("<strong>Permissões mínimas.</strong> O papel da instância só lê e grava o prefixo do benchmark no bucket; o agente do SSM tem uma "
              "política mínima, não a AmazonSSMManagedInstanceCore.",
              "<strong>Least privilege.</strong> The instance role can only read and write the benchmark's prefix in the bucket; the SSM agent has a "
              "minimal policy, not AmazonSSMManagedInstanceCore."),
            t(f"<strong>Entradas conferidas.</strong> Só arquivos versionados (git archive do commit), a lista oficial de extensões da tag {release}, o "
              "binário da release conferido contra o checksums.txt fixado, o lock de Python com hashes, e o SDK do .NET e o MASSIVE com hash fixado.",
              f"<strong>Verified inputs.</strong> Only versioned files (git archive of the commit), the official extension list at tag {release}, the "
              "release binary verified against the pinned checksums.txt, the Python lockfile with hashes, and the .NET SDK and MASSIVE with pinned hashes."),
            t("<strong>Acompanhamento e coleta.</strong> A instância sobe log e resultados parciais ao S3 a cada 60 s; ao fim, a máquina local "
              "sincroniza a pasta da rodada e gera os relatórios.",
              "<strong>Monitoring and collection.</strong> The instance uploads its log and partial results to S3 every 60 s; at the end, the local "
              "machine syncs the run's directory and builds the reports."),
        ]
        cap = t("Uma rodada na AWS, do disparo à coleta. Os números seguem a ordem dos passos.", "A run on AWS, from launch to collection. The numbers follow the order of the steps.")
        return (f'<section id="arquitetura"><h2 id="architecture">{esc(t("Arquitetura", "Architecture"))}</h2><figure>{chart}<figcaption>{esc(cap)}</figcaption></figure>'
                f'<ul class="plain">{"".join(f"<li>{i}</li>" for i in items)}</ul></section>\n')

    def overhead(self) -> str:
        t, x86 = self.t, self.x86
        lede = t(f"Uma classificação (duas chamadas em paralelo e um passo final), {x86.cfg['runs']} vezes por motor, com o modelo simulado em "
                 f"{self.n(x86.cfg['sim_latency_ms'])} ms. No x86, o MHL termina em {self.ms(x86.o('mhl', 'wall'))}, quase só o modelo; o Agent "
                 f"Framework AOT, em {self.ms(x86.o('agent-framework-aot', 'wall'))}; o LangGraph, em {self.ms(x86.o('langgraph', 'wall'))}; o CrewAI, em "
                 f"{self.ms(x86.o('crewai', 'wall'))}.",
                 f"One classification (two parallel calls and a final step), {x86.cfg['runs']} times per engine, with the model simulated at "
                 f"{self.n(x86.cfg['sim_latency_ms'])} ms. On x86, MHL finishes in {self.ms(x86.o('mhl', 'wall'))}, nearly all of it the model; Agent "
                 f"Framework AOT in {self.ms(x86.o('agent-framework-aot', 'wall'))}; LangGraph in {self.ms(x86.o('langgraph', 'wall'))}; CrewAI in "
                 f"{self.ms(x86.o('crewai', 'wall'))}.")
        model = f'<span class="key"><i style="background:var(--call);opacity:.45"></i>{esc(t("modelo simulado", "simulated model"))}</span>'
        circle = lambda fill: ('<svg width="12" height="12" aria-hidden="true"><circle cx="6" cy="6" r="4" '  # noqa: E731
                               f'fill="{fill}" stroke="var(--ink-2)" stroke-width="2"/></svg>')
        marks = (f'<span class="key">{circle("var(--ink-2)")}x86</span><span class="key">{circle("var(--surface)")}Graviton</span>')
        cap1 = t("Cada barra, da esquerda para a direita: partida até a 1ª chamada (cor cheia), modelo simulado (cinza, igual para todos) e o que vem depois "
                 "da última resposta (cor clara). Medianas de cada parte; a soma pode diferir um pouco da mediana do total.",
                 "Each bar, left to right: start-up to the first call (solid), the simulated model (gray, the same for all) and what comes after the last "
                 "response (lighter). Medians of each part; their sum may differ slightly from the median total.")
        cap2 = t("Razão das medianas com IC 95% (bootstrap), em escala logarítmica. 1× é empate; à esquerda, o motor gasta menos que o MHL. À direita de "
                 "cada linha: x86 · Graviton.",
                 "Ratio of medians with a 95% CI (bootstrap), on a logarithmic scale. 1× is a tie; to its left, the engine spends less than MHL. To the right "
                 "of each row: x86 · Graviton.")
        heads = [t("Motor", "Engine"), "Total", t("Partida", "Start-up"), t("Orquestração", "Orchestration"), t("Depois da última resposta", "After the last response"),
                 "CPU", t("Memória", "Memory")]
        body = ""
        for run in self.runs:
            body += self.group(run, len(heads))
            for key in ENGINES:
                cells = ""
                for metric in ("wall", "startup", "orchestration", "tail", "cpu", "rss"):
                    s, fmt = run.a.overhead[key]["summary"][metric], self.mb1 if metric == "rss" else self.ms
                    cells += (f'<td class="num"><strong>{fmt(s["median"])}</strong><span class="sub">{fmt(s["p25"])}–{fmt(s["p75"])} · '
                              f'p95 {fmt(s["p95"])}</span></td>')
                body += f"<tr>{self.dot(key)}{cells}</tr>"
        need(all(run.o(k, "overlap") > 0.995 for run in self.runs for k in ENGINES), "every engine ran the two calls in parallel")
        note = t("Células: mediana, p25–p75 e p95. Orquestração: o tempo total menos o tempo com alguma chamada ao modelo em aberto. Os seis motores fazem "
                 "as duas chamadas inteiramente em paralelo.",
                 "Cells: median, p25–p75 and p95. Orchestration: total time minus the time with any model call in flight. All six engines make the two calls "
                 "fully in parallel.")
        return (f'<section id="sobrecarga"><h2 id="overhead">{esc(t("Resultados · sobrecarga por execução", "Results · overhead per run"))}</h2><p class="lede">{esc(lede)}</p>'
                f'<h3>{esc(t("Para onde vai o tempo", "Where the time goes"))}</h3><figure>{self.legend(model)}{self.time_chart()}<figcaption>{esc(cap1)}</figcaption></figure>'
                f'<h3>{esc(t("Cada motor ÷ MHL", "Each engine ÷ MHL"))}</h3><figure><div class="legend">{marks}</div>{self.ratio_chart()}<figcaption>{esc(cap2)}</figcaption></figure>'
                f'<h3>{esc(t("Valores", "Values"))}</h3>{self.table(heads, body, t("Sobrecarga por execução", "Overhead per run"))}<p class="note">{esc(note)}</p></section>\n')

    def scaling(self) -> str:
        t, runs = self.t, self.runs
        chains = (("plain", t("Cadeia simples", "State-only chain")), ("agent", t("Cadeia com agente", "Agent chain")))
        lede = t("Cadeias de 1 a 128 passos em sequência. Na simples, cada passo só transforma o estado; na com agente, cada passo chama o modelo, que aqui "
                 "responde na hora. A reta ajustada separa o custo fixo (o intercepto, quase todo a partida) do custo de cada passo (a inclinação).",
                 "Chains of 1 to 128 sequential steps. In the state-only chain each step just transforms the state; in the agent chain each step calls the model, "
                 "which here answers at once. The fitted line separates the fixed cost (the intercept, nearly all start-up) from the cost of each step (the slope).")
        charts = [self.steps_panel(run, chain, "wall", f"{title} · {run.machine}", log=True) for chain, title in chains for run in runs]
        cap = t("Mediana do tempo total por tamanho da cadeia. Escala logarítmica: a distância vertical entre duas linhas é a razão entre os motores.",
                "Median total time by chain length. Logarithmic scale: the vertical distance between two lines is the ratio between the engines.")
        heads = [t("Motor", "Engine"), t("Custo fixo", "Fixed cost"), t("Custo por passo", "Cost per step"), t("CPU por passo", "CPU per step")]
        tables = ""
        for chain, title in chains:
            body = ""
            for run in runs:
                body += self.group(run, len(heads))
                for key in ENGINES:
                    fit, cpu = run.fit(chain, key), run.cpu_fit(chain, key)
                    ci95 = t("IC 95%", "95% CI")
                    body += (f'<tr>{self.dot(key)}<td class="num"><strong>{self.ms(fit["intercept"])}</strong><span class="sub">{ci95} '
                             f'{self.ci(fit["intercept_low"], fit["intercept_high"], self.ms)}</span></td>'
                             f'<td class="num"><strong>{self.ms(fit["slope"])}</strong><span class="sub">{ci95} {self.ci(fit["slope_low"], fit["slope_high"], self.ms)}</span></td>'
                             f'<td class="num">{self.ms(cpu["slope"])}<span class="sub">{ci95} {self.ci(cpu["slope_low"], cpu["slope_high"], self.ms)}</span></td></tr>')
            tables += f"<h3>{esc(title)}</h3>" + self.table(heads, body, title)
        need(all(run.a.scaling[c][k]["errors"] == 0 for run in runs for c, _ in chains for k in ENGINES), "no scaling run failed")
        order = ("python", "mhl", "agent-framework-aot", "langgraph", "agent-framework", "crewai")
        need(all(run.fit("plain", a)["slope_high"] < run.fit("plain", b)["slope_low"] for run in runs for a, b in zip(order, order[1:])),
             "state-only step cost: plain Python < MHL < AOT < LangGraph < Agent Framework < CrewAI")
        early, late = self.stretch(self.x86, "plain", "crewai")
        longest, meet = max(self.x86.cfg["steps"]), self.crossing(self.x86, "mhl", "python")
        need(meet > longest, "plain Python would catch up with MHL only past the longest chain")
        need(all(self.stretch(run, c, "crewai")[1] > 2 * self.stretch(run, c, "crewai")[0] for run in runs for c, _ in chains),
             "CrewAI's step cost grows with the chain")
        note = t(f"Na cadeia simples o MHL só perde, por passo, para o Python puro. O Python puro é mais barato por passo do que todos, mas parte depois do MHL: "
                 f"na cadeia com agente, no x86, ele só alcançaria o MHL depois de uns {self.n(meet)} passos, além da maior cadeia medida ({longest}). No CrewAI, o custo por "
                 f"passo cresce com a cadeia, porque cada checkpoint grava também o registro de eventos da execução inteira: na cadeia simples, no x86, cada passo "
                 f"custou {self.ms(early)} em média até 64 passos e {self.ms(late)} de 64 a 128. A reta ajustada é uma média. CPU por passo: inclinação da CPU da "
                 "árvore de processos, pelo mesmo método.",
                 f"In the state-only chain only plain Python beats MHL per step. Plain Python is the cheapest of all per step, but it starts after MHL: in the agent "
                 f"chain, on x86, it would catch up with MHL only after about {self.n(meet)} steps, past the longest chain measured ({longest}). In CrewAI the cost per step grows with "
                 f"the chain, because each checkpoint also saves the event record of the whole run: in the state-only chain, on x86, each step cost {self.ms(early)} on "
                 f"average up to 64 steps and {self.ms(late)} from 64 to 128. The fitted line is an average. CPU per step: the slope of the process tree's CPU, by the "
                 "same method.")
        return (f'<section id="escala"><h2 id="scaling">{esc(t("Resultados · escala com o tamanho da cadeia", "Results · scaling with chain length"))}</h2>'
                f'<p class="lede">{esc(lede)}</p>{self.panels(charts, cap)}{tables}<p class="note">{esc(note)}</p></section>\n')

    @staticmethod
    def stretch(run, chain, key) -> tuple[float, float]:
        """Mean cost per step from the median at 1 step to 64, and from 64 to 128."""
        wall = {steps: s["median"] for steps, s in run.by_steps(chain, key, "wall").items()}
        return (wall[64] - wall[1]) / 63, (wall[128] - wall[64]) / 64

    @staticmethod
    def crossing(run, a, b) -> float:
        """The chain length where b's line (cheaper per step, dearer to start) meets a's, agent chain."""
        fa, fb = run.fit("agent", a), run.fit("agent", b)
        need(fb["intercept"] > fa["intercept"] and fb["slope"] < fa["slope"], f"{b} starts after {a} and costs less per step")
        return round((fb["intercept"] - fa["intercept"]) / (fa["slope"] - fb["slope"]), -1)

    def recovery(self) -> str:
        t, runs = self.t, self.runs
        names = {"intent": t("Intent devolve erro", "Intent returns an error"), "kill": t("SIGKILL no meio do grupo", "SIGKILL mid-group"),
                 "done": t("Done falha", "Done fails")}
        variants = [k for k in report.ORDER if k in self.x86.a.resume["kill"]]
        lede = t("Cada falha interrompe a execução; o harness a retoma do checkpoint, num processo novo, e compara as chamadas ao modelo antes e depois. Em "
                 "vermelho, chamadas que se repetiram: com um modelo real, seriam pagas de novo.",
                 "Each fault interrupts the run; the harness resumes it from its checkpoint, in a new process, and compares the model calls before and after. In "
                 "red, the calls that were repeated: with a live model they would be paid for again.")
        heads = [t("Falha", "Fault"), t("Variante", "Variant"), *(run.machine for run in runs)]
        body = ""
        for fault in FAULTS:
            for index, key in enumerate(variants):
                first = f'<th scope="rowgroup" rowspan="{len(variants)}">{esc(names[fault])}</th>' if index == 0 else ""
                cells = ""
                for run in runs:
                    e = run.a.resume[fault][key]
                    bad = " wrong" if e["repeated"] else ""
                    cells += (f'<td class="num{bad}"><strong>{self.n(e["repeated"], 1)}</strong><span class="sub">{self.ms(e["resume_wall"]["median"])} · '
                              f'{e["recovered"]}/{e["n"]} ok</span></td>')
                body += f"<tr>{first}{self.dot(key)}{cells}</tr>"
        note = t("Célula: chamadas repetidas por retomada (média), mediana do tempo da retomada e execuções que terminaram certas. O MHL grava o ramo concluído quando "
                 "o grupo paralelo termina, com sucesso ou com falha tratada, e um SIGKILL não deixa: o grupo inteiro é refeito, a menos que o cache de agente "
                 "responda. O LangGraph e o Python puro gravam cada ramo assim que ele termina, e o CrewAI grava um checkpoint a cada método concluído e, na "
                 "retomada, pula os que já terminaram. O Agent Framework grava por superstep, e os dois ramos são um superstep só: se um falha, os dois são refeitos.",
                 "Cell: calls repeated per resume (mean), median resume time and runs that ended correctly. MHL saves a finished branch when the parallel group ends, "
                 "in success or in a handled failure, and a SIGKILL prevents that: the whole group is rerun, unless the agent cache answers. LangGraph and plain "
                 "Python save each branch as it finishes, and CrewAI writes a checkpoint after each finished method and skips those on resume. Agent Framework saves "
                 "per superstep, and the two branches are one superstep: if one fails, both are rerun.")
        return (f'<section id="retomada"><h2 id="resume">{esc(t("Resultados · retomada depois de falha", "Results · recovery after a failure"))}</h2><p class="lede">{esc(lede)}</p>'
                f'{self.table(heads, body, t("Chamadas repetidas na retomada", "Calls repeated on resume"))}<p class="note">{esc(note)}</p></section>\n')

    def memory(self) -> str:
        t, x86 = self.t, self.x86
        ends = lambda key: (x86.by_steps("agent", key, "mem")[1]["median"], x86.by_steps("agent", key, "mem")[128]["median"])  # noqa: E731
        lede = t(f"Pico de memória do cgroup da execução (memory.peak), que soma todos os processos; no MHL, o binário e a extensão do modelo. O LangGraph usa "
                 f"{self.ratios('langgraph', 'rss')} a memória do MHL; o CrewAI, {self.ratios('crewai', 'rss')}; o Agent Framework AOT, "
                 f"{self.ratios('agent-framework-aot', 'rss')}.",
                 f"Peak memory of the run's cgroup (memory.peak), which adds up every process; for MHL, the binary and the model extension. LangGraph uses "
                 f"{self.ratios('langgraph', 'rss')} MHL's memory; CrewAI, {self.ratios('crewai', 'rss')}; Agent Framework AOT, "
                 f"{self.ratios('agent-framework-aot', 'rss')}.")
        chart = self.dots("rss", "mb", t("Pico de memória por execução", "Peak memory per run"),
                          t("Mediana com p25–p75, sobrecarga (uma classificação).", "Median with p25–p75, overhead (one classification)."))
        charts = [self.steps_panel(run, "agent", "mem", f"{t('Cadeia com agente', 'Agent chain')} · {run.machine}") for run in self.runs]
        grow = {key: ends(key) for key in ("mhl", "langgraph", "crewai")}
        note = t(f"Na cadeia com agente (x86), o MHL vai de {self.mb1(grow['mhl'][0])} com 1 passo a {self.mb1(grow['mhl'][1])} com 128; o LangGraph, de "
                 f"{self.mb1(grow['langgraph'][0])} a {self.mb1(grow['langgraph'][1])}; o CrewAI, de {self.mb1(grow['crewai'][0])} a {self.mb1(grow['crewai'][1])}. O cgroup conta também o cache de página dos arquivos que a execução escreve, "
                 "os checkpoints incluídos, mas não as páginas do executável e das bibliotecas, que já estavam em cache desde o aquecimento.",
                 f"In the agent chain (x86), MHL goes from {self.mb1(grow['mhl'][0])} with 1 step to {self.mb1(grow['mhl'][1])} with 128; LangGraph, from "
                 f"{self.mb1(grow['langgraph'][0])} to {self.mb1(grow['langgraph'][1])}; CrewAI, from {self.mb1(grow['crewai'][0])} to {self.mb1(grow['crewai'][1])}. The cgroup also counts the page cache of the files the run writes, checkpoints "
                 "included, but not the pages of the executable and its libraries, in the cache since the warm-up.")
        return (f'<section id="memoria"><h2>{esc(t("Memória", "Memory"))}</h2><p class="lede">{esc(lede)}</p>{chart}<h3>{esc(t("Com a cadeia crescendo", "As the chain grows"))}</h3>'
                f'{self.panels(charts, t("Mediana do pico de memória por tamanho da cadeia.", "Median peak memory by chain length."))}<p class="note">{esc(note)}</p></section>\n')

    def cpu(self) -> str:
        t, x86 = self.t, self.x86
        lede = t(f"Tempo de CPU do cgroup da execução (cpu.stat), somando usuário e sistema de todos os processos. No x86, uma classificação custa "
                 f"{self.ms(x86.o('mhl', 'cpu'))} de CPU no MHL, {self.ms(x86.o('langgraph', 'cpu'))} no LangGraph, {self.ms(x86.o('crewai', 'cpu'))} no CrewAI e "
                 f"{self.ms(x86.o('agent-framework-aot', 'cpu'))} no Agent Framework AOT.",
                 f"CPU time of the run's cgroup (cpu.stat), user and system of every process. On x86, one classification costs {self.ms(x86.o('mhl', 'cpu'))} of CPU "
                 f"in MHL, {self.ms(x86.o('langgraph', 'cpu'))} in LangGraph, {self.ms(x86.o('crewai', 'cpu'))} in CrewAI and {self.ms(x86.o('agent-framework-aot', 'cpu'))} "
                 "in Agent Framework AOT.")
        chart = self.dots("cpu", "ms", t("CPU por execução", "CPU per run"),
                          t("Mediana com p25–p75, sobrecarga (uma classificação).", "Median with p25–p75, overhead (one classification)."))
        charts = [self.steps_panel(run, "agent", "cpu", f"{t('Cadeia com agente', 'Agent chain')} · {run.machine}", log=True) for run in self.runs]
        need(all(r.o("mhl", "cpu") > r.o("mhl", "orchestration") for r in self.runs), "MHL's CPU exceeds its orchestration time")
        note = t("No MHL, a CPU passa do tempo de orquestração: o runtime e a extensão do modelo são dois processos, que podem usar CPUs ao mesmo tempo, e o trabalho feito enquanto se espera o modelo conta na CPU, mas não na orquestração.",
                 "In MHL, CPU exceeds the orchestration time: the runtime and the model extension are two processes, which can use CPUs at the same time, and work done while waiting for the model counts as CPU but not as orchestration.")
        return (f'<section id="cpu"><h2>CPU</h2><p class="lede">{esc(lede)}</p>{chart}<h3>{esc(t("Com a cadeia crescendo", "As the chain grows"))}</h3>'
                f'{self.panels(charts, t("Mediana da CPU da árvore por tamanho da cadeia. Escala logarítmica.", "Median process-tree CPU by chain length. Logarithmic scale."))}'
                f'<p class="note">{esc(note)}</p></section>\n')

    def cost(self) -> str:
        t = self.t
        costs = {run.id: run.cost() for run in self.runs}
        total = sum(c["total"] for c in costs.values())
        hours = self.between([c["minutes"] / 60 for c in costs.values()], lambda v: self.n(v, 1) + " h")
        lede = t(f"As duas máquinas custaram cerca de {self.usd(total, 2)}, ligadas por {hours}, com os seis motores e as quatro suítes, concorrência incluída. "
                 "O modelo é simulado, então não há custo de tokens.",
                 f"The two machines cost about {self.usd(total, 2)}, running for {hours}, with the six engines and the four suites, concurrency included. The model is "
                 "simulated, so there is no token cost.")
        need(all(60 <= c["minutes"] <= 240 for c in costs.values()), "each machine's uptime is plausible")
        heads = [t("Rodada", "Run"), t("Instância", "Instance"), t("Disparada (UTC)", "Requested (UTC)"), t("Status final (UTC)", "Final status (UTC)"),
                 t("Vida", "Uptime"), "EC2", "EBS", "IPv4", "Total"]
        body = ""
        for run in self.runs:
            c = costs[run.id]
            money = "".join(f'<td class="num nw">{self.usd(c[k], d)}</td>' for k, d in (("ec2", 3), ("ebs", 4), ("ipv4", 4)))
            body += (f'<tr><th scope="row">{esc(run.machine)}</th><td>{esc(run.instance)}</td><td class="num">{c["launched"]}</td><td class="num">{c["final"]}</td>'
                     f'<td class="num">{self.n(c["minutes"], 1)} min</td>{money}<td class="num nw"><strong>{self.usd(c["total"])}</strong></td></tr>')
        note = t("Vida: do disparo do run.sh ao status final no log da máquina, mais 75 s estimados até o desligamento. EBS: 20 GB rateados por 730 h/mês. Fora da "
                 "conta: S3, SSM e tráfego (poucos MB, menos de um centavo) e impostos. A rodada de qualidade, de 8 de dezembro, custou US$ "
                 f"{self.n(0.909, 2)} à parte, com a camada gratuita do Gemini.",
                 "Uptime: from run.sh's launch to the final status in the machine's log, plus an estimated 75 s to power off. EBS: 20 GB prorated over 730 h/month. Not "
                 "included: S3, SSM and traffic (a few MB, under one cent) and taxes. The accuracy run of December 8 cost another US$ "
                 f"{self.n(0.909, 2)}, on Gemini's free tier.")
        hour, source = t("USD/hora", "USD/hour"), "AWS Price List API (aws pricing get-products)"
        prices = [(t(f"EC2 {kind} sob demanda, Linux, sa-east-1", f"EC2 {kind} on demand, Linux, sa-east-1"), f"{self.n(value, 4)} {hour}", source)
                  for kind, value in EC2_HOUR.items()]
        prices += [(t("EBS gp3, armazenamento, sa-east-1", "EBS gp3, storage, sa-east-1"), f"{self.n(EBS_MONTH, 4)} {t('USD/GB-mês', 'USD/GB-month')}", source),
                   (t("IPv4 público por instância", "Public IPv4 per instance"), f"{self.n(IPV4_HOUR, 4)} {hour}",
                    Raw('<a href="https://aws.amazon.com/vpc/pricing/">aws.amazon.com/vpc/pricing</a>'))]
        listed = "".join(f'<tr><th scope="row">{esc(a)}</th><td class="num">{esc(b)}</td><td>{s if isinstance(s, Raw) else esc(s)}</td></tr>' for a, b, s in prices)
        price_table = self.table([t("Item", "Item"), t("Preço", "Price"), t("Fonte", "Source")], listed, t("Preços usados", "Prices used"))
        return (f'<section id="custo"><h2>{esc(t("Custo", "Cost"))}</h2><p class="lede">{esc(lede)}</p>{self.table(heads, body, t("Custo por máquina", "Cost per machine"))}'
                f'<p class="note">{esc(note)}</p><h3>{esc(t("Preços usados (tabela, 8 de dezembro de 2026)", "Prices used (list, December 8, 2026)"))}</h3>{price_table}</section>\n')

    def limits(self) -> str:
        t, rc = self.t, self.rc
        items = [
            t(f'Só processos frios: aqui nenhum motor roda como servidor persistente, e é onde a partida pesa mais. Os seis como servidores MCP estão no <a '
              f'href="{CONCURRENCY["pt"]}">relatório de concorrência</a>, onde a distância entre eles diminui muito.',
              f'Cold processes only: no engine runs as a long-lived server here, and this is where start-up weighs most. All six as MCP servers are in the <a '
              f'href="{CONCURRENCY["en"]}">concurrency report</a>, where the gap between them shrinks a lot.'),
            t("O modelo é simulado com 300 ms fixos. Com um modelo real, que leva segundos, a orquestração pesa bem menos no tempo total; na CPU e na memória, pesa "
              "o mesmo.", "The model is simulated at a fixed 300 ms. With a live model, which takes seconds, orchestration weighs much less in the total time; in CPU "
              "and memory it weighs the same."),
            rc.h("m.limit.urllib_h"), rc.h("m.limit.gateway_h"),
            t("O Agent Framework AOT exige que todas as dependências sejam compatíveis com NativeAOT; o resultado dele não vale para qualquer aplicação .NET.",
              "Agent Framework AOT needs every dependency to be compatible with NativeAOT; its result does not hold for any .NET application."),
            t("O CrewAI rodou como vem, com a memória automática do Flow ligada, mas com a telemetria e o tracing desligados, para não mandar nada à rede. Um Flow, não "
              "um Crew de agentes: é a API dele para orquestrar passos.",
              "CrewAI ran as it ships, with the Flow's automatic memory on, but with telemetry and tracing off, so that nothing went to the network. A Flow, not a Crew "
              "of agents: it is its API for orchestrating steps."),
            t("Uma instância por tipo, uma zona, um dia. Diferenças dentro dos intervalos mostrados não devem ser lidas como reais.",
              "One instance per type, one zone, one day. Differences within the intervals shown should not be read as real."),
            t("Qualidade: rodada de 8 de dezembro, amostra parcial (cota gratuita), modelo único (Gemini 3.5 Flash-Lite), um idioma (pt-PT), só MHL 3.5.1 e LangGraph.",
              "Accuracy: the December 8 run, a partial sample (free tier), a single model (Gemini 3.5 Flash-Lite), one language (pt-PT), only MHL 3.5.1 and LangGraph."),
            t("MASSIVE 1.1 (CC BY 4.0, Amazon): subconjunto estratificado da partição de teste pt-PT, alterado ao ser embrulhado em prompts de classificação.",
              "MASSIVE 1.1 (CC BY 4.0, Amazon): a stratified subset of the pt-PT test split, modified by wrapping it in classification prompts."),
            t("Conflito de interesse: o benchmark, inclusive o código dos outros motores, foi escrito e rodado pelo autor do MHL. Correções são bem-vindas por issue.",
              "Conflict of interest: the benchmark, including the other engines' code, was written and run by MHL's author. Corrections are welcome as issues."),
        ]
        return f'<section id="limites"><h2>{esc(t("Limites", "Limitations"))}</h2><ul class="plain">{"".join(f"<li>{i}</li>" for i in items)}</ul></section>\n'

    def sources(self) -> str:
        t = self.t
        full = report.page_name(self.lang)
        items = [f'{esc(run.machine)} · <code>{esc(run.id)}</code> · {self.link(run.id, "manifest.json")} · {self.link(run.id, "results.jsonl")} · '
                 f'<a href="benchmarks/{run.id}/{full}">{esc(t("relatório completo da rodada", "the run’s full report"))}</a>' for run in self.runs]
        commit = self.commit_link(self.x86)
        items += [
            t(f"Harness no commit {commit}: <code>benchmark/</code> e <code>benchmark/aws/</code>. Para rodar de novo: <code>benchmark/aws/run.sh --arch both "
              f"--engines all --suites offline --release {self.x86.env['provenance']['release']}</code>.",
              f"Harness at commit {commit}: <code>benchmark/</code> and <code>benchmark/aws/</code>. To run it again: <code>benchmark/aws/run.sh --arch both "
              f"--engines all --suites offline --release {self.x86.env['provenance']['release']}</code>."),
            t("Gerador desta página: <code>benchmark/site_benchmark.py</code>, que lê só os dados publicados acima.",
              "Generator of this page: <code>benchmark/site_benchmark.py</code>, which reads only the data published above."),
            t('Preços: AWS Price List API (EC2 e EBS, sa-east-1) e <a href="https://aws.amazon.com/vpc/pricing/">aws.amazon.com/vpc/pricing</a> (IPv4).',
              'Prices: AWS Price List API (EC2 and EBS, sa-east-1) and <a href="https://aws.amazon.com/vpc/pricing/">aws.amazon.com/vpc/pricing</a> (IPv4).'),
            t('Dados: <a href="https://github.com/alexa/massive">MASSIVE 1.1</a> (<a href="benchmarks/20261208-135435/MASSIVE-LICENSE.txt">CC BY 4.0</a>). MASSIVE © '
              "Amazon.com Inc. ou suas afiliadas.",
              'Data: <a href="https://github.com/alexa/massive">MASSIVE 1.1</a> (<a href="benchmarks/20261208-135435/MASSIVE-LICENSE.txt">CC BY 4.0</a>). MASSIVE © '
              "Amazon.com Inc. or its affiliates."),
        ]
        older = [(PREVIOUS[0], t("x86 · 20 de dezembro, MHL 3.9.0, os mesmos seis motores", "x86 · December 20, MHL 3.9.0, the same six engines")),
                 (PREVIOUS[1], t("Graviton · 20 de dezembro, MHL 3.9.0", "Graviton · December 20, MHL 3.9.0")),
                 (FIVE[0], t("x86 · 19 de dezembro, cinco motores, sem o CrewAI", "x86 · December 19, five engines, without CrewAI")),
                 (FIVE[1], t("Graviton · 19 de dezembro, cinco motores", "Graviton · December 19, five engines")),
                 (OLD_TIMING[0], t("x86 · completa, com a suíte de qualidade que esta página ainda usa", "x86 · full, with the accuracy suite this page still uses")),
                 (OLD_TIMING[1], t("Graviton · completa", "Graviton · full")), (OLDER_RUNS[0], t("x86 · smoke", "x86 · smoke")),
                 (OLDER_RUNS[1], t("Graviton · smoke", "Graviton · smoke")), (OLDER_RUNS[2], t("Mac (Apple M4)", "Mac (Apple M4)"))]
        past = "".join(f'<li>{esc(what)} · <code>{run_id}</code> · {self.link(run_id, "manifest.json")} · {self.link(run_id, "results.jsonl")}</li>' for run_id, what in older)
        delay = [run.launch_delay_ms() for run in self.old]
        note = t("As de 20 de dezembro são da versão anterior desta página: os mesmos seis motores e o mesmo método, com o MHL 3.9.0. As de 19 de dezembro "
                 "também usam o MHL 3.9.0, sem o CrewAI. As de 8 de dezembro de 2026 usam o MHL "
                 "3.5.1, e o LangGraph fazia nelas um fsync por passo. Os tempos das quatro da AWS de 8 de dezembro carregam um atraso de medição, já corrigido: pôr cada "
                 f"processo no seu cgroup esperava o kernel, cerca de {self.n(delay[0])} ms no x86 e {self.n(delay[1])} ms no Graviton por execução, em todos os motores. "
                 "Não os use para comparar motores. CPU, memória, chamadas repetidas e qualidade não foram afetadas.",
                 "The December 20 ones are from this page's previous version: the same six engines and the same method, with MHL 3.9.0. The December 19 ones "
                 "also use MHL 3.9.0, without CrewAI. The December 8, 2026 ones use MHL "
                 "3.5.1, and in them LangGraph ran one fsync per step. The times in the four December 8 AWS runs carry a measurement delay, since fixed: placing each "
                 f"process in its cgroup waited on the kernel, about {self.n(delay[0])} ms on x86 and {self.n(delay[1])} ms on Graviton per run, in every engine. Do "
                 "not use them to compare engines. CPU, memory, repeated calls and accuracy were not affected.")
        return (f'<section id="fontes"><h2 id="codigo">{esc(t("Fontes e reprodução", "Sources and reproduction"))}</h2><ul class="plain">{"".join(f"<li>{i}</li>" for i in items)}</ul>'
                f'<h3>{esc(t("Rodadas anteriores", "Earlier runs"))}</h3><p class="note">{esc(note)}</p><ul class="plain">{past}</ul></section>\n')

    def main(self) -> str:
        parts = {"resumo": self.summary, "rodadas": self.runs_section, "metodologia": self.method, "arquitetura": self.architecture, "sobrecarga": self.overhead,
                 "escala": self.scaling, "retomada": self.recovery, "memoria": self.memory, "cpu": self.cpu, "custo": self.cost, "limites": self.limits, "fontes": self.sources}
        return self.intro() + "\n" + "\n".join(self.kept[sid] + "\n" if sid in KEPT else parts[sid]() for sid, _, _ in SECTIONS)

    def head_meta(self) -> dict:
        t = self.t
        return {"title": t("MHL × LangGraph × CrewAI × Agent Framework na AWS — Meta-Harness Language", "MHL × LangGraph × CrewAI × Agent Framework on AWS — Meta-Harness Language"),
                "description": t("O mesmo workflow de agentes em MHL, LangGraph, CrewAI, Microsoft Agent Framework e Python puro, em x86 e Graviton na AWS: partida, orquestração, "
                                 "escala, retomada, memória, CPU e custo.",
                                 "The same agent workflow in MHL, LangGraph, CrewAI, Microsoft Agent Framework and plain Python, on x86 and Graviton on AWS: start-up, "
                                 "orchestration, scaling, recovery, memory, CPU and cost.")}


def kept_sections(page: str, name: str) -> dict:
    found = {}
    for sid in KEPT:
        match = re.search(rf'<section id="{sid}">.*?</section>', page, re.S)
        if not match:
            raise SystemExit(f"{name} has no <section id=\"{sid}\"> to keep")
        found[sid] = match.group(0)
    return found


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Builds the site's per-run report from the published runs.")
    parser.add_argument("runs", nargs="*", default=list(RUN_IDS), help="run ids under <site>/benchmarks/")
    parser.add_argument("--site", type=Path, default=sc.SITE, help="the site directory (default: docs/site)")
    args = parser.parse_args(argv)
    data = args.site / "benchmarks"
    runs = [Run(data / run_id) for run_id in args.runs]
    if [r.arch for r in runs] != ["x86_64", "arm64"]:
        raise SystemExit("expected one x86_64 run and then one arm64 run")
    old = [report.Analysis(data / run_id) for run_id in OLD_TIMING]
    previous = [report.Analysis(data / run_id) for run_id in PREVIOUS]
    for lang, name in PAGE.items():
        path = args.site / name
        current = path.read_text(encoding="utf-8")
        page = Page(runs, lang, kept_sections(current, name), old, old[OLD_TIMING.index(QUALITY_RUN)], previous)
        path.write_text(sc.render(page, current, PAGE), encoding="utf-8")
        print(path)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

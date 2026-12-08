#!/usr/bin/env python3
"""Compares benchmark runs made on different machines: one run directory per machine.

    .venv/bin/python compare.py runs/A runs/B [--lang pt|en] [-o compare.html]
    .venv/bin/python compare.py runs/A runs/B --site [-o machines.html]   # only <section id="machines">

Per machine: startup and orchestration medians per engine, the MHL/LangGraph ratio of the
medians with a bootstrap 95% CI, CPU, memory (marked as not comparable when the run measured the
largest process with rusage), the scaling slopes with their CIs and the calls repeated on resume
per fault and variant. When the runs did not share a configuration (steps, simulated latency,
runs, repetitions, order, memory method, mhl version) the page and the console say so.

Everything is computed by report.Analysis; the page reuses report's charts, CSS and messages.
"""
import argparse
from pathlib import Path
import sys

import report
from report import Ctx, esc
import stats

ENGINES = ("mhl", "langgraph")

CMSG = {
    "cmp.title": ("Comparação entre máquinas", "Across machines"),
    "cmp.page": ("MHL × LangGraph — comparação entre máquinas", "MHL × LangGraph — across machines"),
    "cmp.subtitle": ("{n} rodadas, uma por máquina", "{n} runs, one per machine"),
    "cmp.lede_h": ("Cada linha é uma rodada completa em uma máquina. Os valores são medianas por execução, com "
                   "p25–p75. A razão MHL/LangGraph divide as medianas, com IC 95% por bootstrap: abaixo de 1×, o MHL "
                   "é mais rápido.",
                   "Each row is a complete run on one machine. Values are medians per run, with p25–p75. The "
                   "MHL/LangGraph ratio divides the medians, with a bootstrap 95% CI: below 1×, MHL is faster."),
    "cmp.warn_h": ("<strong>As rodadas não usaram a mesma configuração</strong>; compare os números com cuidado:",
                   "<strong>The runs did not use the same configuration</strong>; compare the numbers with care:"),
    "cmp.warn_console": ("aviso: as rodadas não usaram a mesma configuração:",
                         "warning: the runs did not use the same configuration:"),
    "cmp.warn_item": ("{name}: {values}", "{name}: {values}"),
    "cfg.steps": ("passos do scaling", "scaling steps"),
    "cfg.sim_latency_ms": ("latência simulada (ms)", "simulated latency (ms)"),
    "cfg.runs": ("execuções do overhead", "overhead runs"),
    "cfg.reps": ("repetições scaling/resume", "scaling/resume repetitions"),
    "cfg.order": ("ordem", "order"),
    "cfg.memory_method": ("método de memória", "memory method"),
    "cfg.mhl": ("versão do mhl", "mhl version"),
    "cmp.runs": ("Rodadas", "Runs"),
    "cmp.runs.table": ("Rodadas comparadas", "Runs compared"),
    "cmp.machine": ("Máquina", "Machine"),
    "cmp.run": ("Rodada", "Run"),
    "cmp.started": ("Início", "Started"),
    "cmp.suites": ("Suítes", "Suites"),
    "cmp.memory": ("Memória", "Memory"),
    "cmp.order": ("Ordem", "Order"),
    "cmp.timing": ("Partida e orquestração", "Startup and orchestration"),
    "cmp.timing.table": ("Partida e orquestração por máquina", "Startup and orchestration by machine"),
    "cmp.ratio": ("MHL/LangGraph", "MHL/LangGraph"),
    "cmp.ratio.hint": ("razão das medianas, IC 95%", "ratio of medians, 95% CI"),
    "cmp.chart.startup": ("Partida até a 1ª chamada ao modelo, por máquina",
                          "Startup to the first model call, by machine"),
    "cmp.chart.orch": ("Orquestração por execução, por máquina", "Orchestration per run, by machine"),
    "cmp.chart.caption": ("Pontos são medianas; a barra vai do p25 ao p75.", "Dots are medians; bars span p25 to p75."),
    "cmp.chart.tip": ("{machine} · {label} · {metric}\nmediana {m}\np25–p75 {p25}–{p75} · n = {n}",
                      "{machine} · {label} · {metric}\nmedian {m}\np25–p75 {p25}–{p75} · n = {n}"),
    "cmp.resources": ("CPU e memória", "CPU and memory"),
    "cmp.resources.table": ("CPU e memória por máquina", "CPU and memory by machine"),
    "cmp.cpu.tree": ("cgroup: árvore de processos", "cgroup: whole process tree"),
    "cmp.cpu.wait4": ("wait4: processo e descendentes esperados", "wait4: process and waited descendants"),
    "cmp.mem.cgroup": ("cgroup: árvore de processos", "cgroup: whole process tree"),
    "cmp.mem.rusage": ("maior processo: não comparável", "largest process: not comparable"),
    "cmp.mem.none": ("não medida", "not measured"),
    "cmp.mem.note": ("A memória só se compara entre máquinas medidas com cgroup (o pico da árvore de processos "
                     "inteira). Uma rodada com rusage registra o maior processo, o que favorece o MHL, cujo modelo "
                     "roda num processo de extensão à parte; uma rodada com none não mediu memória.",
                     "Memory is only comparable between machines measured with a cgroup (the peak of the whole "
                     "process tree). A rusage run records the largest process, which favors MHL, whose model runs "
                     "in a separate extension process; a none run did not measure memory."),
    "cmp.steps": ("Custo por passo", "Cost per step"),
    "cmp.steps.table": ("Custo por passo por máquina", "Cost per step by machine"),
    "cmp.steps.hint": ("inclinação da reta, IC 95%", "fitted slope, 95% CI"),
    "cmp.noci": ("sem IC: 1 execução por célula", "no CI: one run per cell"),
    "cmp.repeated": ("Chamadas repetidas na retomada", "Calls repeated on resume"),
    "cmp.repeated.table": ("Chamadas repetidas por falha, variante e máquina",
                           "Repeated calls by fault, variant and machine"),
    "cmp.repeated.note": ("Média de chamadas ao modelo que a retomada refez embora o processo anterior já tivesse a "
                          "resposta; n = retomadas concluídas.",
                          "Mean model calls the resume made again although the previous process already had the "
                          "answer; n = completed resumes."),
    "cmp.none": ("—", "—"),
    "cmp.order.legacy": ("rotate (implícita)", "rotate (implicit)"),
}
MESSAGES = {**report.MSG, **CMSG}


def machine_label(a: report.Analysis) -> str:
    """ec2 instance type + CPU when the run was on EC2, else CPU + operating system."""
    env = a.manifest.get("environment", {})
    ec2 = (env.get("ec2") or {}).get("instance_type")
    system = env.get("os_release") or env.get("os")
    parts = [ec2, env.get("cpu")] if ec2 else [env.get("cpu"), system]
    return " · ".join(str(p) for p in parts if p) or a.run_id


def unique_labels(analyses) -> list[str]:
    labels = [machine_label(a) for a in analyses]
    return [f"{label} ({a.run_id})" if labels.count(label) > 1 else label for label, a in zip(labels, analyses)]


def effective_config(a: report.Analysis) -> dict:
    """The settings that make two runs comparable, with schema 2's implicit values filled in."""
    cfg = a.config
    return {"steps": ", ".join(map(str, cfg.get("steps", []))),
            "sim_latency_ms": cfg.get("sim_latency_ms"),
            "runs": cfg.get("runs"),
            "reps": f"{cfg.get('scaling_reps', cfg.get('reps'))}/{cfg.get('resume_reps', cfg.get('reps'))}",
            "order": cfg.get("order") or "rotate",
            "memory_method": a.memory_method,
            "mhl": a.manifest.get("environment", {}).get("mhl")}


def config_differences(analyses, labels) -> list[tuple[str, list[tuple[str, object]]]]:
    """[(setting, [(machine, value)])] for every setting that is not the same in all runs."""
    configs = [effective_config(a) for a in analyses]
    return [(key, [(label, config[key]) for label, config in zip(labels, configs)])
            for key in configs[0] if len({str(config[key]) for config in configs}) > 1]


def difference_lines(c: Ctx, differences) -> list[str]:
    return [c.t("cmp.warn_item", name=c.t(f"cfg.{key}"),
                values="; ".join(f"{label} = {value}" for label, value in values))
            for key, values in differences]


def fmt_x(c: Ctx, value) -> str:
    """A ratio of medians: 0,12× · 2,4× · 12×."""
    if value is None:
        return "—"
    return c.num(value, 2 if value < 1 else 1 if value < 10 else 0) + "×"


def summary_cell(c: Ctx, summary, fmt, extra: str = "") -> str:
    if not summary:
        return f'<td class="num">—{extra}</td>'
    spread = (f'{fmt(summary["p25"])}–{fmt(summary["p75"])} · n = {summary["n"]}' if summary["n"] > 1
              else f'n = {summary["n"]}')
    return f'<td class="num"><strong>{fmt(summary["median"])}</strong><span class="sub">{spread}</span>{extra}</td>'


def ratio_cell(c: Ctx, a: report.Analysis, metric: str) -> str:
    o = a.overhead or {}
    if not all(k in o for k in ENGINES):
        return '<td class="num">—</td>'
    found = stats.median_ratio(o["mhl"]["values"][metric], o["langgraph"]["values"][metric])
    if not found:
        return '<td class="num">—</td>'
    ratio, low, high = found
    interval = f"{c.t('ci95')}{fmt_x(c, low)}–{fmt_x(c, high)}" if low is not None and high is not None else ""
    return f'<td class="num"><strong>{fmt_x(c, ratio)}</strong><span class="sub">{esc(interval)}</span></td>'


def metric_chart(c: Ctx, analyses, labels, metric: str, name: str, title: str) -> str:
    rows = []
    for a, label in zip(analyses, labels):
        cells = {}
        for key in ENGINES:
            s = ((a.overhead or {}).get(key) or {}).get("summary", {}).get(metric)
            cells[key] = (s["p25"], s["median"], s["p75"],
                          c.t("cmp.chart.tip", machine=label, label=c.label(key), metric=name, m=c.ms(s["median"]),
                              p25=c.ms(s["p25"]), p75=c.ms(s["p75"]), n=s["n"])) if s else None
        rows.append((label, cells))
    return report.dot_range_chart(c, rows, list(ENGINES), "ms", title, stacked=True)


def machine_head(label: str, a: report.Analysis) -> str:
    return f'<th scope="row">{esc(label)}<span class="sub">{esc(a.run_id)}</span></th>'


def runs_table(c: Ctx, analyses, labels) -> str:
    body = ""
    for a, label in zip(analyses, labels):
        cfg = a.config
        order = cfg.get("order") or c.t("cmp.order.legacy")
        body += (f'<tr>{machine_head(label, a)}<td>{esc(a.manifest.get("started_at", "")[:16].replace("T", " "))}</td>'
                 f'<td>{esc(a.manifest.get("environment", {}).get("mhl"))}</td>'
                 f'<td>{esc(", ".join(a.manifest.get("suites", [])))}</td>'
                 f'<td>{esc(a.memory_method)}</td><td>{esc(order)}</td></tr>')
    head = "".join(f"<th>{esc(c.t(k))}</th>" for k in ("cmp.machine", "cmp.started", "cfg.mhl", "cmp.suites",
                                                         "cmp.memory", "cmp.order"))
    return report.table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>",
                            c.t("cmp.runs.table"))


def timing_table(c: Ctx, analyses, labels) -> str:
    groups = (("startup", c.t("o.startup")), ("orchestration", c.t("o.orchestration")))
    head = ""
    for _, name in groups:
        head += "".join(f'<th>{esc(name)}<span class="sub">{esc(c.label(k))}</span></th>' for k in ENGINES)
        head += f'<th>{esc(c.t("cmp.ratio"))}<span class="sub">{esc(c.t("cmp.ratio.hint"))}</span></th>'
    body = ""
    for a, label in zip(analyses, labels):
        o = a.overhead or {}
        body += f"<tr>{machine_head(label, a)}"
        for metric, _ in groups:
            body += "".join(summary_cell(c, (o.get(k) or {}).get("summary", {}).get(metric), c.ms) for k in ENGINES)
            body += ratio_cell(c, a, metric)
        body += "</tr>"
    return report.table_box(f'<table><thead><tr><th>{esc(c.t("cmp.machine"))}</th>{head}</tr></thead>'
                            f'<tbody>{body}</tbody></table>', c.t("cmp.timing.table"))


def resources_table(c: Ctx, analyses, labels) -> str:
    head = "".join(f'<th>{esc(c.t("o.cpu"))}<span class="sub">{esc(c.label(k))}</span></th>' for k in ENGINES)
    head += "".join(f'<th>{esc(c.t("o.memory"))}<span class="sub">{esc(c.label(k))}</span></th>' for k in ENGINES)
    body = ""
    for a, label in zip(analyses, labels):
        o = a.overhead or {}
        cpu_how = c.t("cmp.cpu.tree" if a.cpu_tree else "cmp.cpu.wait4")
        body += f"<tr>{machine_head(label, a)}"
        body += "".join(summary_cell(c, (o.get(k) or {}).get("summary", {}).get("cpu"), c.ms,
                                     f'<span class="sub">{esc(cpu_how)}</span>') for k in ENGINES)
        for k in ENGINES:
            how = f'<span class="sub">{esc(c.t("cmp.mem." + a.memory_method))}</span>'
            summary = (o.get(k) or {}).get("summary", {}).get("rss") if a.mem_field else None
            if summary:
                body += summary_cell(c, summary, c.mb, how)
            else:
                body += f'<td class="num">—{how}</td>'
        body += "</tr>"
    return (report.table_box(f'<table><thead><tr><th>{esc(c.t("cmp.machine"))}</th>{head}</tr></thead>'
                             f'<tbody>{body}</tbody></table>', c.t("cmp.resources.table"))
            + f'<p class="note">{esc(c.t("cmp.mem.note"))}</p>')


def steps_table(c: Ctx, analyses, labels) -> str:
    kinds = [kind for kind in ("agent", "plain") if any(kind in (a.scaling or {}) for a in analyses)]
    if not kinds:
        return ""
    head = "".join(f'<th>{esc(c.t(f"kind.{kind}"))}<span class="sub">{esc(c.label(k))}</span></th>'
                   for kind in kinds for k in ENGINES)
    body = ""
    for a, label in zip(analyses, labels):
        body += f"<tr>{machine_head(label, a)}"
        for kind in kinds:
            for k in ENGINES:
                fit = ((a.scaling or {}).get(kind, {}).get(k) or {}).get("fit")
                if not fit:
                    body += '<td class="num">—</td>'
                    continue
                interval = (report.ci_text(c, fit["slope_low"], fit["slope_high"]) if fit["ci"]
                            else c.t("cmp.noci"))
                body += (f'<td class="num"><strong>{c.ms(fit["slope"])}</strong>'
                         f'<span class="sub">{esc(interval)}</span></td>')
        body += "</tr>"
    return (f'<h3>{esc(c.t("cmp.steps"))}</h3><p class="note">{esc(c.t("cmp.steps.hint"))}</p>'
            + report.table_box(f'<table><thead><tr><th>{esc(c.t("cmp.machine"))}</th>{head}</tr></thead>'
                               f'<tbody>{body}</tbody></table>', c.t("cmp.steps.table")))


def repeated_table(c: Ctx, analyses, labels) -> str:
    present = {fault for a in analyses for fault in (a.resume or {})}
    faults = [f for f in report.FAULTS if f in present] + sorted(present - set(report.FAULTS))
    if not faults:
        return ""
    keys = [k for k in report.ORDER if any(k in (a.resume or {}).get(f, {}) for a in analyses for f in faults)]
    head = "".join(f"<th>{esc(c.label(k))}</th>" for k in keys)
    body = ""
    for fault in faults:
        name = c.t(f"fault_head.{fault}") if f"fault_head.{fault}" in c.messages else fault
        body += f'<tr class="group"><th colspan="{len(keys) + 1}">{esc(name)}</th></tr>'
        for a, label in zip(analyses, labels):
            variants = (a.resume or {}).get(fault, {})
            body += f"<tr>{machine_head(label, a)}"
            for k in keys:
                v = variants.get(k)
                body += ('<td class="num">—</td>' if not v or not v["ok"] else
                         f'<td class="num"><strong>{c.count(v["repeated"])}</strong>'
                         f'<span class="sub">n = {v["ok"]}</span></td>')
            body += "</tr>"
    return (f'<h3>{esc(c.t("cmp.repeated"))}</h3>'
            + report.table_box(f'<table><thead><tr><th>{esc(c.t("cmp.machine"))}</th>{head}</tr></thead>'
                               f'<tbody>{body}</tbody></table>', c.t("cmp.repeated.table"))
            + f'<p class="note">{esc(c.t("cmp.repeated.note"))}</p>')


def section_machines(c: Ctx, analyses, labels) -> str:
    differences = config_differences(analyses, labels)
    warning = (f'<p class="note">{c.h("cmp.warn_h")}</p><ul class="plain note">'
               + "".join(f"<li>{esc(line)}</li>" for line in difference_lines(c, differences)) + "</ul>"
               if differences else "")
    charts = ""
    if any(a.overhead for a in analyses):
        for metric, name, title in (("startup", c.t("o.startup"), c.t("cmp.chart.startup")),
                                    ("orchestration", c.t("o.orchestration"), c.t("cmp.chart.orch"))):
            charts += (f'<figure>{metric_chart(c, analyses, labels, metric, name, title)}'
                       f'<figcaption>{esc(c.t("cmp.chart.caption"))}</figcaption></figure>')
        timing = (f'<h3>{esc(c.t("cmp.timing"))}</h3>{charts}{timing_table(c, analyses, labels)}'
                  f'<h3>{esc(c.t("cmp.resources"))}</h3>{resources_table(c, analyses, labels)}')
    else:
        timing = ""
    return f"""<section id="machines"><h2>{esc(c.t("cmp.title"))}</h2>
<p class="lede">{c.h("cmp.lede_h")}</p>
{warning}
<h3>{esc(c.t("cmp.runs"))}</h3>{runs_table(c, analyses, labels)}
{timing}
{steps_table(c, analyses, labels)}
{repeated_table(c, analyses, labels)}
</section>
"""


def build(run_dirs, lang: str = "pt", site: bool = False) -> tuple[str, list[str]]:
    """(page or fragment, console warnings)."""
    analyses = [report.Analysis(run) for run in run_dirs]
    labels = unique_labels(analyses)
    variant_labels = {}
    for a in analyses:
        variant_labels = {**a.labels, **variant_labels}
    c = Ctx(None, lang, site, labels=variant_labels, messages=MESSAGES)
    differences = config_differences(analyses, labels)
    warnings = ([c.t("cmp.warn_console")] + [f"  {line}" for line in difference_lines(c, differences)]
                if differences else [])
    section = section_machines(c, analyses, labels)
    if site:
        return section, warnings
    header = (f'<header><h1>MHL × LangGraph</h1><p>{esc(c.t("cmp.subtitle", n=len(analyses)))} · '
              f'{esc(" · ".join(labels))}</p></header>')
    nav = f'<a href="#machines">{esc(c.t("cmp.title"))}</a>'
    return report.page(c.t("cmp.page"), lang, header, nav, section), warnings


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Compares benchmark runs across machines (one run per machine).")
    parser.add_argument("runs", nargs="+", help="run directories (or names under runs/)")
    parser.add_argument("--lang", choices=report.LANGS, default="pt")
    parser.add_argument("--site", action="store_true", help='write only <section id="machines"> for docs/site')
    parser.add_argument("-o", "--output", type=Path, help="output file (default: compare[-en].html, or "
                                                          "compare-site-<lang>.html with --site)")
    args = parser.parse_args(argv)
    runs = [report.resolve_run(name) for name in args.runs]
    missing = [str(run) for run in runs if not (run / "manifest.json").exists()]
    if missing:
        parser.error("no manifest.json in: " + ", ".join(missing))
    if len(runs) < 2:
        print("note: only one run given; the page shows a single machine", file=sys.stderr)
    page, warnings = build(runs, args.lang, args.site)
    for warning in warnings:
        print(warning, file=sys.stderr)
    default = (f"compare-site-{args.lang}.html" if args.site else
               "compare.html" if args.lang == "pt" else f"compare-{args.lang}.html")
    output = args.output or Path(default)
    output.write_text(page, encoding="utf-8")
    print(output)
    return 0


if __name__ == "__main__":
    sys.exit(main())

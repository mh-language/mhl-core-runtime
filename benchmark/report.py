#!/usr/bin/env python3
"""Builds report.html and the console summary from a run directory.

    .venv/bin/python report.py runs/latest

benchmark.py calls write() at the end of every run; running this file again regenerates the
page from manifest.json and results.jsonl without running anything.
"""
from collections import Counter, defaultdict
import html
import json
from math import ceil, floor, log10
from pathlib import Path
import sys
import textwrap

import stats

ROOT = Path(__file__).resolve().parent
ORDER = ("mhl", "mhl-cache", "langgraph")
COLOR = {"mhl": "var(--series-1)", "langgraph": "var(--series-2)", "mhl-cache": "var(--series-3)"}
TASK = {"scenario": "domínio", "intent": "intenção", "step": "passo"}
FAULT = {"intent": "no ramo de intenção, após a resposta de domínio",
         "done": "no passo final, após as duas classificações"}
KIND = {"plain": "Passos sem chamada ao modelo", "agent": "Passos com uma chamada ao modelo"}
CAUSE = {"provider": "erro da API do Gemini", "budget": "teto de chamadas atingido",
         "orchestrator": "erro do workflow ou do orquestrador"}


# --- formatting (pt-BR) ------------------------------------------------------------------

def esc(value) -> str:
    return html.escape("" if value is None else str(value), quote=True)


def fmt_num(value: float, digits: int = 0) -> str:
    text = f"{value:,.{digits}f}"
    return text.replace(",", "\0").replace(".", ",").replace("\0", ".")


def fmt_ms(value) -> str:
    if value is None:
        return "—"
    if abs(value) < 0.005:
        value = 0.0
    size = abs(value)
    if size >= 10_000:
        return fmt_num(value / 1000, 1) + " s"
    if size >= 1000:
        return fmt_num(value / 1000, 2) + " s"
    if size >= 100:
        return fmt_num(value) + " ms"
    if size >= 10:
        return fmt_num(value, 1) + " ms"
    return fmt_num(value, 2) + " ms"


def fmt_pct(value, digits: int = 0) -> str:
    return "—" if value is None else fmt_num(100 * value, digits) + "%"


def fmt_ratio(value: float) -> str:
    return fmt_num(value, 1 if value < 10 else 0) + "×"


def fmt_mb(value) -> str:
    return "—" if value is None else fmt_num(value, 0) + " MB"


def fmt_count(value) -> str:
    if value is None:
        return "—"
    return fmt_num(value, 0 if float(value).is_integer() else 1)


# --- analysis ----------------------------------------------------------------------------

class Analysis:
    def __init__(self, run_dir):
        self.run_dir = Path(run_dir).resolve()
        self.manifest = json.loads((self.run_dir / "manifest.json").read_text(encoding="utf-8"))
        results = self.run_dir / "results.jsonl"
        lines = results.read_text(encoding="utf-8").splitlines() if results.exists() else []
        self.rows = [json.loads(line) for line in lines if line.strip()]
        self.config = self.manifest.get("config", {})
        self.labels = {key: value["label"] for key, value in self.manifest.get("variants", {}).items()}
        self.cases = {case["id"]: case for case in self.manifest.get("dataset", {}).get("cases", [])}
        self.overhead = self._overhead()
        self.scaling = self._scaling()
        self.resume = self._resume()
        self.quality = self._quality()

    def label(self, key: str) -> str:
        return self.labels.get(key, key)

    @staticmethod
    def cause(row: dict) -> str:
        """Why a failed execution failed: the model provider, the call budget or the orchestrator."""
        errors = [c.get("error") or "" for c in row.get("calls", []) if c.get("status") != 200]
        if any(e.startswith("Gemini") for e in errors):
            return "provider"
        if any("budget" in e for e in errors):
            return "budget"
        return "orchestrator"

    def suite(self, name: str) -> list[dict]:
        return [row for row in self.rows if row["suite"] == name]

    @staticmethod
    def variants(rows) -> list[str]:
        present = {row["variant"] for row in rows}
        return [key for key in ORDER if key in present]

    def _overhead(self):
        rows = self.suite("overhead")
        if not rows:
            return None
        result = {}
        for key in self.variants(rows):
            mine = [row for row in rows if row["variant"] == key]
            ok = [row for row in mine if row["status"] == "ok"]
            procs = [row["processes"][0] for row in ok]
            metrics = {name: [p[field] for p in procs if p.get(field) is not None]
                       for name, field in (("wall", "wall_ms"), ("startup", "startup_ms"), ("model", "model_ms"),
                                           ("tail", "tail_ms"), ("orchestration", "orchestration_ms"),
                                           ("cpu", "cpu_ms"), ("rss", "max_rss_mb"), ("overlap", "parallel_overlap"))}
            metrics["between"] = [max(0.0, p["orchestration_ms"] - p["startup_ms"] - p["tail_ms"]) for p in procs
                                  if p.get("startup_ms") is not None and p.get("tail_ms") is not None]
            result[key] = {"n": len(mine), "errors": [row.get("error") for row in mine if row["status"] != "ok"],
                           "correct": sum(all(row["correct"].values()) for row in ok), "ok": len(ok),
                           "values": metrics, "summary": {k: stats.summary(v) for k, v in metrics.items()},
                           "runs": [(row["processes"][0]["wall_ms"], row["case_id"]) for row in ok]}
        return result

    def _scaling(self):
        rows = self.suite("scaling")
        if not rows:
            return None
        result = {}
        for kind in ("plain", "agent"):
            of_kind = [row for row in rows if row["kind"] == kind]
            if not of_kind:
                continue
            result[kind] = {}
            for key in self.variants(of_kind):
                mine = [row for row in of_kind if row["variant"] == key]
                ok = [row for row in mine if row["status"] == "ok"]
                points = [(row["steps"], row["processes"][0]["wall_ms"]) for row in ok]
                by_steps = defaultdict(list)
                for steps, wall in points:
                    by_steps[steps].append(wall)
                result[kind][key] = {"points": points, "errors": len(mine) - len(ok),
                                     "by_steps": {s: stats.summary(v) for s, v in sorted(by_steps.items())},
                                     "fit": stats.linear_fit_ci(points) if len(by_steps) >= 2 else None}
        return result or None

    def _resume(self):
        rows = self.suite("resume")
        if not rows:
            return None
        result = {}
        for fault in ("intent", "done"):
            of_fault = [row for row in rows if row["fault"] == fault]
            if not of_fault:
                continue
            result[fault] = {}
            for key in self.variants(of_fault):
                executions = [self._resume_execution(row) for row in of_fault if row["variant"] == key]
                ok = [e for e in executions if e["ok"]]
                executed = Counter(tuple(e["executed"] or ()) for e in ok)
                walls = [e["resume_wall"] for e in ok]
                middle = stats.median(walls) if walls else None
                representative = min(ok, key=lambda e: abs(e["resume_wall"] - middle)) if ok else None
                result[fault][key] = {
                    "n": len(executions), "ok": len(ok), "errors": [e["error"] for e in executions if not e["ok"]],
                    "recovered": sum(e["recovered"] for e in ok),
                    "initial_calls": stats.mean(e["initial_calls"] for e in ok),
                    "resume_calls": stats.mean(e["resume_calls"] for e in ok),
                    "repeated": stats.mean(e["repeated"] for e in ok),
                    "executed": list(executed.most_common(1)[0][0]) if executed else [],
                    "resume_wall": stats.summary(walls),
                    "total_wall": stats.summary([e["total_wall"] for e in ok]),
                    "representative": representative}
        return result or None

    @staticmethod
    def _resume_execution(row):
        procs = {p["phase"]: p for p in row["processes"]}
        answered = {c["task"] for c in row["calls"] if c["phase"] == "initial" and c["status"] == 200}
        resumed = [c for c in row["calls"] if c["phase"] == "resume"]
        ok = row["status"] == "ok" and "resume" in procs
        return {"ok": ok, "error": row.get("error"), "row": row,
                "recovered": ok and all(row["correct"].values()),
                "initial_calls": sum(c["phase"] == "initial" for c in row["calls"]),
                "resume_calls": len(resumed),
                "repeated": sum(c["task"] in answered for c in resumed),
                "executed": procs.get("resume", {}).get("executed"),
                "resume_wall": procs["resume"]["wall_ms"] if ok else None,
                "total_wall": sum(p["wall_ms"] for p in row["processes"]) if ok else None}

    def _quality(self):
        rows = self.suite("quality")
        if not rows:
            return None
        result = {"variants": {}}
        for key in self.variants(rows):
            mine = [row for row in rows if row["variant"] == key]
            ok = [row for row in mine if row["status"] == "ok"]
            calls = [c for row in ok for c in row["calls"] if c["status"] == 200]
            procs = [row["processes"][0] for row in ok]
            result["variants"][key] = {
                "n": len(mine), "ok": len(ok),
                "errors": Counter(row.get("error", "")[:160] for row in mine if row["status"] != "ok"),
                "accuracy": {task: stats.wilson(sum(row["correct"][task] for row in ok), len(ok))
                             for task in ("scenario", "intent")},
                "both": stats.wilson(sum(all(row["correct"].values()) for row in ok), len(ok)),
                "input_tokens": stats.mean(sum(c.get("input_tokens", 0) for c in row["calls"] if c["status"] == 200)
                                           for row in ok),
                "output_tokens": stats.mean(sum(c.get("output_tokens", 0) for c in row["calls"] if c["status"] == 200)
                                            for row in ok),
                "api_ms": stats.summary([c["end_ms"] - c["start_ms"] for c in calls if "start_ms" in c]),
                "retries": sum(c.get("retries", 0) for c in calls),
                "wall": stats.summary([p["wall_ms"] for p in procs]),
                "orchestration": stats.summary([p["orchestration_ms"] for p in procs]),
                "model_share": stats.median([p["model_ms"] / p["wall_ms"] for p in procs if p["wall_ms"]]),
                "model_versions": sorted({c.get("model_version") for c in calls if c.get("model_version")}),
            }
        by_case = defaultdict(dict)
        for row in rows:
            if row["status"] == "ok":
                by_case[row["case_id"]][row["variant"]] = row
        keys = list(result["variants"])
        if len(keys) == 2:
            a, b = keys
            pairs = [(case[a], case[b]) for case in by_case.values() if a in case and b in case]
            only_a = sum(all(x["correct"].values()) and not all(y["correct"].values()) for x, y in pairs)
            only_b = sum(all(y["correct"].values()) and not all(x["correct"].values()) for x, y in pairs)
            result["paired"] = {"a": a, "b": b, "n": len(pairs), "only_a": only_a, "only_b": only_b,
                                "agree": sum(x["output"] == y["output"] for x, y in pairs),
                                "p": stats.mcnemar_exact(only_a, only_b)}
        result["misses"] = [
            {"case": self.cases.get(case_id, {"id": case_id}), "outputs": {k: r["output"] for k, r in runs.items()},
             "wrong": {k for k, r in runs.items() if not all(r["correct"].values())}}
            for case_id, runs in by_case.items() if any(not all(r["correct"].values()) for r in runs.values())]
        return result


# --- findings ----------------------------------------------------------------------------

def ci_text(low, high, fmt=fmt_ms, prefix="IC 95% ") -> str:
    """The interval, or nothing when it collapses to a point (too few runs to estimate it)."""
    if low is None or high is None or fmt(low) == fmt(high):
        return ""
    return f"{prefix}{fmt(low)}–{fmt(high)}"


def faster(a: Analysis, key_a: str, values_a, key_b: str, values_b) -> str:
    """'X é N× mais rápido que Y', or no detectable difference, from medians and a bootstrap CI."""
    found = stats.median_ratio(values_b, values_a)
    if not found:
        return ""
    ratio, low, high = found
    if low is not None and high is not None and low <= 1 <= high:
        return "sem diferença detectável entre os dois"
    if ratio >= 1:
        return f"o {a.label(key_a)} é {fmt_ratio(ratio)} mais rápido"
    return f"o {a.label(key_b)} é {fmt_ratio(1 / ratio)} mais rápido"


def findings(a: Analysis) -> list[tuple[str, str]]:
    out = []
    o = a.overhead
    if o and "mhl" in o and "langgraph" in o:
        m, g = o["mhl"]["summary"], o["langgraph"]["summary"]
        if m["startup"] and g["startup"]:
            out.append(("Custo fixo de partida",
                        f"Do início do processo até a primeira chamada ao modelo: MHL {fmt_ms(m['startup']['median'])}, "
                        f"LangGraph {fmt_ms(g['startup']['median'])} (medianas); "
                        f"{faster(a, 'mhl', o['mhl']['values']['startup'], 'langgraph', o['langgraph']['values']['startup'])}. "
                        "É o preço pago a cada execução em processo novo: carregar o runtime, ler o workflow e "
                        "abrir o caminho até o modelo."))
        if m["orchestration"] and g["orchestration"]:
            out.append(("Orquestração por execução",
                        f"Descontada a espera pelo modelo, uma classificação custa {fmt_ms(m['orchestration']['median'])} "
                        f"no MHL e {fmt_ms(g['orchestration']['median'])} no LangGraph; CPU de "
                        f"{fmt_ms(m['cpu']['median'])} contra {fmt_ms(g['cpu']['median'])} e pico de memória de "
                        f"{fmt_mb(m['rss']['median'])} contra {fmt_mb(g['rss']['median'])}."))
        if a.config.get("sim_latency_ms", 0) >= 50 and m["overlap"] and g["overlap"]:
            def verdict(value):
                return "em paralelo" if value >= 0.8 else "em série" if value <= 0.2 else "com paralelismo parcial"
            vm, vg = m["overlap"]["median"], g["overlap"]["median"]
            if verdict(vm) == verdict(vg):
                text = (f"Os dois executam as chamadas de Domain e Intent {verdict(vm)}: a sobreposição mediana é "
                        f"de {fmt_pct(vm)} no MHL e {fmt_pct(vg)} no LangGraph.")
            else:
                text = (f"O MHL executa as chamadas de Domain e Intent {verdict(vm)} (sobreposição de {fmt_pct(vm)}); "
                        f"o LangGraph, {verdict(vg)} ({fmt_pct(vg)}).")
            out.append(("Paralelismo real", text))
    s = a.scaling
    if s:
        for kind, noun in (("agent", "com chamada ao modelo"), ("plain", "sem chamada ao modelo")):
            fits = {k: v["fit"] for k, v in s.get(kind, {}).items() if v["fit"]}
            if "mhl" in fits and "langgraph" in fits:
                fm, fg = fits["mhl"], fits["langgraph"]
                ci_m, ci_g = ci_text(fm["slope_low"], fm["slope_high"]), ci_text(fg["slope_low"], fg["slope_high"])
                text = (f"Cada passo {noun} acrescenta {fmt_ms(fm['slope'])} no MHL{f' ({ci_m})' if ci_m else ''} e "
                        f"{fmt_ms(fg['slope'])} no LangGraph{f' ({ci_g})' if ci_g else ''}.")
                separated = fm["slope_high"] < fg["slope_low"] or fg["slope_high"] < fm["slope_low"]
                if not separated:
                    text += (" A diferença por passo está dentro do ruído; o que separa os dois é o custo fixo da "
                             f"execução: {fmt_ms(fm['intercept'])} no MHL e {fmt_ms(fg['intercept'])} no LangGraph.")
                else:
                    cross = (fg["intercept"] - fm["intercept"]) / (fm["slope"] - fg["slope"])
                    if 1 < cross < 10_000:
                        cheaper_after = "LangGraph" if fm["slope"] > fg["slope"] else "MHL"
                        text += (f" As retas se cruzam perto de {fmt_num(cross)} passos: acima disso o "
                                 f"{cheaper_after} fica mais barato por execução.")
                out.append((f"Custo marginal por passo ({noun})", text))
    r = a.resume
    if r and "intent" in r:
        parts = []
        for key, v in r["intent"].items():
            if not v["ok"]:
                continue
            repeated = v["repeated"]
            what = ("não repete nenhuma chamada" if repeated == 0 else
                    f"repete {fmt_count(repeated)} chamada(s) ao modelo por retomada")
            parts.append(f"{a.label(key)} {what} (retomada em {fmt_ms(v['resume_wall']['median'])})")
        text = "Quando o ramo de intenção falha depois que o de domínio já respondeu: " + "; ".join(parts) + "."
        mhl = r["intent"].get("mhl")
        if mhl and mhl["ok"] and any(step.lower() == "domain" for step in mhl["executed"]):
            text += (" O MHL retoma o grupo parallel inteiro e executa Domain de novo; sem o cache de agente, "
                     "isso vira uma nova chamada paga.")
        out.append(("Trabalho perdido na retomada", text))
    if r and "done" in r:
        repeats = {key: v["repeated"] for key, v in r["done"].items() if v["ok"]}
        if repeats and all(value == 0 for value in repeats.values()):
            out.append(("Falha depois do grupo paralelo",
                        "Com a falha no passo final, nenhuma variante repete chamadas: todas retomam a partir "
                        "do checkpoint posterior ao grupo paralelo."))
        elif repeats:
            out.append(("Falha depois do grupo paralelo",
                        "Com a falha no passo final: " + "; ".join(
                            f"{a.label(k)} repete {fmt_count(v)} chamada(s)" for k, v in repeats.items()) + "."))
    q = a.quality
    if q and q["variants"]:
        parts = []
        for key, v in q["variants"].items():
            if v["both"]:
                p, low, high = v["both"]
                parts.append(f"{a.label(key)} {fmt_pct(p)} (IC 95% {fmt_pct(low)}–{fmt_pct(high)}, n = {v['ok']})")
        text = "Domínio e intenção corretos: " + "; ".join(parts) + "."
        paired = q.get("paired")
        if paired and paired["n"]:
            significant = paired["p"] < 0.05
            text += (f" Em {paired['n']} pares, os dois deram o mesmo par de rótulos em "
                     f"{fmt_pct(paired['agree'] / paired['n'])} dos casos; a diferença de acerto "
                     f"{'é' if significant else 'não é'} significativa (McNemar exato, p = {fmt_num(paired['p'], 2)}).")
        failed = [row for row in a.suite("quality") if row["status"] != "ok"]
        if failed:
            causes = Counter((row["variant"], a.cause(row)) for row in failed)
            text += " Execuções com erro: " + "; ".join(
                f"{a.label(k)} {n} ({CAUSE[c]})" for (k, c), n in sorted(causes.items())) + "."
            if all(a.cause(row) == "provider" for row in failed):
                text += (" Nenhuma falha foi do orquestrador: a API recusou a chamada mesmo depois das "
                         "retentativas do gateway, e essas frases ficam fora da comparação pareada.")
        out.append(("Qualidade com o Gemini real", text))
        shares = {key: v["model_share"] for key, v in q["variants"].items() if v["model_share"] is not None}
        if shares:
            out.append(("Onde vai o tempo com o modelo real",
                        "O modelo responde por " + " e ".join(
                            f"{fmt_pct(share)} do tempo de parede no {a.label(key)}" for key, share in shares.items())
                        + " (medianas): o restante é orquestração."))
    return out


def console_summary(run_dir) -> str:
    a = Analysis(run_dir)
    lines = ["Conclusões"]
    for title, text in findings(a) or [("Sem dados", "nenhuma execução concluída")]:
        lines.append(f"\n• {title}")
        lines += textwrap.wrap(text, width=96, initial_indent="  ", subsequent_indent="  ")
    causes = Counter(a.cause(row) for row in a.rows if row["status"] != "ok")
    if causes:
        detail = ", ".join(f"{n} por {CAUSE[c]}" for c, n in causes.most_common())
        lines.append(f"\n{sum(causes.values())} execução(ões) com erro ({detail}): veja a seção de cada suíte.")
    return "\n".join(lines)


# --- SVG building blocks -----------------------------------------------------------------

def nice_ticks(maximum: float, count: int = 5) -> list[float]:
    maximum = maximum if maximum and maximum > 0 else 1
    raw = maximum / count
    magnitude = 10 ** floor(log10(raw))
    step = next(m * magnitude for m in (1, 2, 2.5, 5, 10) if m * magnitude >= raw)
    return [i * step for i in range(int(ceil(maximum / step - 1e-9)) + 1)]


def axis_formatter(ticks, unit: str):
    if unit == "pct":
        return lambda v: fmt_num(100 * v) + "%"
    if ticks[-1] >= 2000:
        step = ticks[1] - ticks[0] if len(ticks) > 1 else ticks[-1]
        digits = 0 if step >= 1000 and float(step / 1000).is_integer() else 1
        return lambda v: fmt_num(v / 1000, digits) + " s" if v else "0"
    return lambda v: fmt_num(v) + " ms" if v else "0"


def svg(width: int, height: int, label: str, body: list[str]) -> str:
    return (f'<svg class="chart" viewBox="0 0 {width} {height}" width="{width}" role="img" '
            f'aria-label="{esc(label)}">' + "".join(body) + "</svg>")


def text(x, y, content, cls="t", anchor="start", extra="") -> str:
    return f'<text x="{x:.1f}" y="{y:.1f}" class="{cls}" text-anchor="{anchor}"{extra}>{esc(content)}</text>'


def x_axis(body, ticks, scale, top, bottom, fmt):
    for tick in ticks:
        x = scale(tick)
        body.append(f'<line x1="{x:.1f}" x2="{x:.1f}" y1="{top}" y2="{bottom}" class="grid"/>')
        body.append(text(x, bottom + 16, fmt(tick), "axis", "middle"))
    body.append(f'<line x1="{scale(0):.1f}" x2="{scale(0):.1f}" y1="{top}" y2="{bottom}" class="baseline"/>')


def legend(a: Analysis, keys) -> str:
    items = "".join(f'<span class="key"><i style="background:{COLOR[k]}"></i>{esc(a.label(k))}</span>'
                    for k in keys)
    return f'<div class="legend">{items}</div>'


def dot_range_chart(a: Analysis, rows, keys, unit: str, label: str, maximum=None) -> str:
    """Rows of lanes: a dot at the middle value and a whisker over a range, one lane per variant.

    rows: [(row label, {variant: (low, middle, high, tooltip)})]
    """
    width, left, right, lane, gap, top = 760, 200, 96, 22, 16, 8
    values = [v[2] for _, cells in rows for v in cells.values() if v and v[2] is not None]
    ticks = nice_ticks(maximum if maximum is not None else max(values or [1]) * 1.05)
    scale = lambda v: left + (v / ticks[-1]) * (width - left - right)  # noqa: E731
    fmt = axis_formatter(ticks, unit)
    value_fmt = fmt_pct if unit == "pct" else fmt_ms
    block = len(keys) * lane
    height = top + len(rows) * (block + gap) + 26
    body = []
    bottom = height - 26
    x_axis(body, ticks, scale, top, bottom, fmt)
    y = top
    for row_label, cells in rows:
        body.append(text(0, y + lane * 0.5 + 4, row_label, "t strong"))
        for index, key in enumerate(keys):
            cy = y + index * lane + lane / 2
            body.append(text(left - 10, cy + 4, a.label(key), "t muted small", "end"))
            cell = cells.get(key)
            if not cell or cell[1] is None:
                body.append(text(scale(0) + 6, cy + 4, "sem dados", "t muted small"))
                continue
            low, middle, high, tip = cell
            color = COLOR[key]
            if low is not None and high is not None:
                body.append(f'<line x1="{scale(low):.1f}" x2="{scale(high):.1f}" y1="{cy:.1f}" y2="{cy:.1f}" '
                            f'stroke="{color}" stroke-width="2" stroke-linecap="round" opacity="0.55"/>')
            body.append(f'<circle cx="{scale(middle):.1f}" cy="{cy:.1f}" r="5" fill="{color}" class="ring"/>')
            body.append(text(scale(max(middle, high or middle)) + 9, cy + 4, value_fmt(middle), "t small"))
            body.append(f'<rect class="hit" x="{left}" y="{cy - lane / 2:.1f}" width="{width - left}" '
                        f'height="{lane}" tabindex="0" data-tip="{esc(tip)}"/>')
        y += block + gap
    return legend(a, keys) + svg(width, height, label, body)


def strip_chart(a: Analysis, groups, label: str, reference=None) -> str:
    """One lane per variant, a dot per run and a tick at the median."""
    width, left, right, lane, top = 760, 200, 120, 46, 24
    groups = [(key, runs) for key, runs in groups if runs]
    values = [v for _, runs in groups for v, _ in runs]
    if not values:
        return ""
    ticks = nice_ticks(max(values + [reference or 0]) * 1.05)
    scale = lambda v: left + (v / ticks[-1]) * (width - left - right)  # noqa: E731
    height = top + len(groups) * lane + 30
    bottom = height - 30
    body = []
    x_axis(body, ticks, scale, top, bottom, axis_formatter(ticks, "ms"))
    if reference:
        x = scale(reference)
        body.append(f'<line x1="{x:.1f}" x2="{x:.1f}" y1="{top - 6}" y2="{bottom}" class="refline"/>')
        body.append(text(x + 4, top - 10, f"latência simulada do modelo ({fmt_ms(reference)})", "t muted small"))
    for index, (key, runs) in enumerate(groups):
        cy = top + index * lane + lane / 2
        body.append(text(left - 10, cy + 4, a.label(key), "t strong", "end"))
        for i, (value, case_id) in enumerate(runs):
            jitter = ((i * 0.618034) % 1 - 0.5) * lane * 0.55
            body.append(f'<circle cx="{scale(value):.1f}" cy="{cy + jitter:.1f}" r="4" fill="{COLOR[key]}" '
                        f'opacity="0.6" class="ring" data-tip="{esc(f"{a.label(key)} · caso {case_id}: {fmt_ms(value)}")}"/>')
        middle = stats.median([v for v, _ in runs])
        x = scale(middle)
        body.append(f'<line x1="{x:.1f}" x2="{x:.1f}" y1="{cy - lane * 0.38:.1f}" y2="{cy + lane * 0.38:.1f}" '
                    f'class="median"/>')
        body.append(text(width - right + 12, cy + 4, f"mediana {fmt_ms(middle)}", "t small"))
    return svg(width, height, label, body)


def line_panel(a: Analysis, title: str, series: dict, label: str) -> str:
    """Wall time against chain length: faint dots per run, the median line per variant."""
    width, height, left, right, top, bottom_pad = 370, 250, 58, 84, 30, 34
    series = {key: v for key, v in series.items() if v["points"]}
    if not series:
        return f'<p class="note">{esc(title)}: nenhuma execução concluída.</p>'
    xs = sorted({x for v in series.values() for x, _ in v["points"]})
    ys = [y for v in series.values() for _, y in v["points"]]
    y_ticks = nice_ticks(max(ys) * 1.05)
    x_ticks = nice_ticks(max(xs), 4)
    sx = lambda v: left + v / x_ticks[-1] * (width - left - right)  # noqa: E731
    sy = lambda v: height - bottom_pad - v / y_ticks[-1] * (height - bottom_pad - top)  # noqa: E731
    fmt = axis_formatter(y_ticks, "ms")
    body = [text(0, 14, title, "t strong")]
    for tick in y_ticks:
        y = sy(tick)
        body.append(f'<line x1="{left}" x2="{width - right}" y1="{y:.1f}" y2="{y:.1f}" class="grid"/>')
        body.append(text(left - 6, y + 4, fmt(tick), "axis", "end"))
    for tick in x_ticks:
        body.append(text(sx(tick), height - bottom_pad + 16, fmt_num(tick), "axis", "middle"))
    body.append(text((left + width - right) / 2, height - 4, "passos na cadeia", "axis", "middle"))
    body.append(f'<line x1="{left}" x2="{width - right}" y1="{sy(0):.1f}" y2="{sy(0):.1f}" class="baseline"/>')
    ends = []
    for key, v in series.items():
        color = COLOR[key]
        for x, y in v["points"]:
            body.append(f'<circle cx="{sx(x):.1f}" cy="{sy(y):.1f}" r="2.5" fill="{color}" opacity="0.35"/>')
        medians = [(steps, s["median"]) for steps, s in v["by_steps"].items()]
        path = " ".join(f"{sx(x):.1f},{sy(y):.1f}" for x, y in medians)
        body.append(f'<polyline points="{path}" fill="none" stroke="{color}" stroke-width="2" '
                    'stroke-linejoin="round" stroke-linecap="round"/>')
        for steps, s in v["by_steps"].items():
            tip = (f"{a.label(key)} · {steps} passo(s)\nmediana {fmt_ms(s['median'])} "
                   f"(p25–p75 {fmt_ms(s['p25'])}–{fmt_ms(s['p75'])}, n = {s['n']})")
            body.append(f'<circle cx="{sx(steps):.1f}" cy="{sy(s["median"]):.1f}" r="4" fill="{color}" class="ring"/>')
            body.append(f'<circle cx="{sx(steps):.1f}" cy="{sy(s["median"]):.1f}" r="13" class="hit" '
                        f'tabindex="0" data-tip="{esc(tip)}"/>')
        ends.append((sy(medians[-1][1]), sx(medians[-1][0]), a.label(key)))
    ends.sort()
    if all(b[0] - a_[0] >= 14 for a_, b in zip(ends, ends[1:])):
        for y, x, name in ends:
            body.append(text(x + 8, y + 4, name, "t small"))
    return svg(width, height, label, body)


def timeline_chart(a: Analysis, executions: dict, label: str) -> str:
    """A Gantt of one representative resumed execution per variant: processes and model calls."""
    width, left, right, sub, gap = 760, 210, 110, 15, 10
    rows = []
    for key, execution in executions.items():
        rows.append(("head", key, None))
        for proc in execution["row"]["processes"]:
            rows.append(("proc", key, proc))
    span = max(p["wall_ms"] for e in executions.values() for p in e["row"]["processes"])
    ticks = nice_ticks(span * 1.02)
    scale = lambda v: left + v / ticks[-1] * (width - left - right)  # noqa: E731
    lane = 2 * sub + 8
    height = 8 + sum(22 if kind == "head" else lane + gap for kind, _, _ in rows) + 28
    bottom = height - 28
    body = []
    x_axis(body, ticks, scale, 8, bottom, axis_formatter(ticks, "ms"))
    y = 8
    for kind, key, proc in rows:
        if kind == "head":
            body.append(f'<rect x="0" y="{y + 5}" width="10" height="10" rx="2" fill="{COLOR[key]}"/>')
            body.append(text(16, y + 14, a.label(key), "t strong"))
            y += 22
            continue
        execution = executions[key]
        phase = proc["phase"]
        body.append(text(16, y + sub - 2, "1º processo" if phase == "initial" else "retomada", "t"))
        for index, task in enumerate(("scenario", "intent")):
            body.append(text(left - 8, y + 4 + index * sub + sub / 2 + 3, TASK[task], "t muted small", "end"))
        body.append(f'<rect x="{scale(0):.1f}" y="{y:.1f}" width="{scale(proc["wall_ms"]) - scale(0):.1f}" '
                    f'height="{lane}" rx="4" class="track" tabindex="0" data-tip="'
                    f'{esc(timeline_tip(a, key, proc))}"/>')
        answered = {c["task"] for c in execution["row"]["calls"] if c["phase"] == "initial" and c["status"] == 200}
        calls = [c for c in execution["row"]["calls"] if c["phase"] == phase and "start_ms" in c]
        for call in calls:
            index = 0 if call["task"] == "scenario" else 1
            cy = y + 4 + index * sub
            repeated = phase == "resume" and call["task"] in answered
            x1, x2 = scale(call["start_ms"]), max(scale(call["end_ms"]), scale(call["start_ms"]) + 2)
            tip = (f"{TASK.get(call['task'], call['task'])}: {fmt_ms(call['start_ms'])} → {fmt_ms(call['end_ms'])}"
                   + ("\nrepetida: o processo anterior já tinha esta resposta" if repeated else ""))
            body.append(f'<rect x="{x1:.1f}" y="{cy:.1f}" width="{x2 - x1:.1f}" height="{sub - 3}" rx="2" '
                        f'class="{"call-repeated" if repeated else "call"}" tabindex="0" data-tip="{esc(tip)}"/>')
            if repeated and x2 - x1 >= 64:
                body.append(text(x1 + 5, cy + sub - 6, "↺ repetida", "t tiny on-fill"))
        cached = (phase == "resume" and a.manifest.get("variants", {}).get(key, {}).get("agent_cache")
                  and "scenario" in answered and not any(c["task"] == "scenario" for c in calls)
                  and any(step.lower() == "domain" for step in proc.get("executed") or ()))
        if cached:
            body.append(text(scale(0) + 6, y + 4 + sub - 5, "do cache", "t muted small",
                             extra=' data-tip="Domain foi reexecutado e respondido pelo cache de agente, sem chamada '
                                   'ao modelo"'))
        end = scale(proc["wall_ms"]) + 6
        failed = proc["exit_code"] != 0
        body.append(f'<circle cx="{end + 5:.1f}" cy="{y + lane / 2:.1f}" r="5" '
                    f'fill="{"var(--critical)" if failed else "var(--good)"}"/>')
        body.append(text(end + 14, y + lane / 2 + 4, "falhou" if failed else "concluiu", "t small"))
        y += lane + gap
    return svg(width, height, label, body)


def timeline_tip(a: Analysis, key: str, proc: dict) -> str:
    executed = ", ".join(proc.get("executed") or []) or "—"
    return (f"{a.label(key)} · {'1º processo' if proc['phase'] == 'initial' else 'retomada'}\n"
            f"parede {fmt_ms(proc['wall_ms'])} · {proc['model_calls']} chamada(s) ao modelo\n"
            f"passos executados: {executed}")


# --- HTML sections -----------------------------------------------------------------------

def cell(summary, fmt=fmt_ms) -> str:
    if not summary:
        return '<td class="num">—</td>'
    if summary["n"] < 2:
        return f'<td class="num"><strong>{fmt(summary["median"])}</strong><span class="sub">n = 1</span></td>'
    return (f'<td class="num"><strong>{fmt(summary["median"])}</strong>'
            f'<span class="sub">{fmt(summary["p25"])}–{fmt(summary["p75"])} · p95 {fmt(summary["p95"])}</span></td>')


def kpi_tiles(a: Analysis) -> str:
    tiles = []

    def tile(title, entries, note):
        rows = "".join(f'<div class="kv"><i style="background:{COLOR[k]}"></i><span>{esc(a.label(k))}</span>'
                       f'<b>{esc(v)}</b></div>' for k, v in entries)
        tiles.append(f'<div class="tile"><div class="tile-label">{esc(title)}</div>{rows}'
                     f'<div class="tile-note">{esc(note)}</div></div>')

    if a.overhead:
        tile("Partida até a 1ª chamada ao modelo",
             [(k, fmt_ms(v["summary"]["startup"]["median"])) for k, v in a.overhead.items() if v["summary"]["startup"]],
             "mediana por execução em processo novo")
    if a.scaling and "agent" in a.scaling:
        tile("Custo de cada passo extra",
             [(k, fmt_ms(v["fit"]["slope"])) for k, v in a.scaling["agent"].items() if v["fit"]],
             "inclinação da reta, passo com chamada ao modelo")
    if a.resume and "intent" in a.resume:
        tile("Chamadas repetidas ao retomar",
             [(k, fmt_count(v["repeated"])) for k, v in a.resume["intent"].items() if v["ok"]],
             "média por retomada, falha no ramo de intenção")
    if a.quality and a.quality["variants"]:
        tile("Acurácia (domínio e intenção)",
             [(k, fmt_pct(v["both"][0])) for k, v in a.quality["variants"].items() if v["both"]],
             f"Gemini real, {max(v['ok'] for v in a.quality['variants'].values())} frases")
    return f'<div class="tiles">{"".join(tiles)}</div>' if tiles else ""


def section_summary(a: Analysis) -> str:
    items = "".join(f"<li><strong>{esc(title)}.</strong> {esc(body)}</li>" for title, body in findings(a))
    if not items:
        items = "<li>Nenhuma execução concluída nesta rodada.</li>"
    return (f'<section id="resumo"><h2>Conclusões</h2>{kpi_tiles(a)}'
            f'<ul class="findings">{items}</ul></section>')


def section_overhead(a: Analysis) -> str:
    o = a.overhead
    if not o:
        return ""
    keys = list(o)
    latency = a.config.get("sim_latency_ms")
    names = (("startup", "Partida"), ("between", "Entre chamadas"), ("tail", "Encerramento"),
             ("orchestration", "Orquestração total"), ("cpu", "CPU"))
    rows = []
    for metric, name in names:
        cells = {}
        for key in keys:
            s = o[key]["summary"][metric]
            cells[key] = (s["p25"], s["median"], s["p75"],
                          f"{a.label(key)} · {name}\nmediana {fmt_ms(s['median'])}\n"
                          f"p25–p75 {fmt_ms(s['p25'])}–{fmt_ms(s['p75'])} · p95 {fmt_ms(s['p95'])} · n = {s['n']}"
                          ) if s else None
        rows.append((name, cells))
    breakdown = dot_range_chart(a, rows, keys, "ms", "Custo de orquestração por componente")
    strip = strip_chart(a, [(k, o[k]["runs"]) for k in keys], "Tempo de parede por execução", latency)
    table_rows = [
        ("Tempo de parede", "wall", fmt_ms, "do início do processo ao fim"),
        ("Partida", "startup", fmt_ms, "do início do processo à 1ª requisição ao modelo"),
        ("Espera pelo modelo", "model", fmt_ms, "tempo com ao menos uma chamada em aberto"),
        ("Entre chamadas", "between", fmt_ms, "orquestração entre a 1ª requisição e a última resposta"),
        ("Encerramento", "tail", fmt_ms, "da última resposta ao fim do processo"),
        ("Orquestração total", "orchestration", fmt_ms, "parede − espera pelo modelo"),
        ("CPU", "cpu", fmt_ms, "usuário + sistema, árvore de processos"),
        ("Pico de memória", "rss", fmt_mb, "RSS do maior processo da árvore"),
        ("Sobreposição dos ramos", "overlap", fmt_pct, "interseção das chamadas Domain e Intent ÷ a mais curta"),
    ]
    head = "".join(f"<th>{esc(a.label(k))}</th>" for k in keys)
    body = "".join(f'<tr><th scope="row">{esc(name)}<span class="sub">{esc(hint)}</span></th>'
                   + "".join(cell(o[k]["summary"][metric], fmt) for k in keys) + "</tr>"
                   for name, metric, fmt, hint in table_rows)
    body += ('<tr><th scope="row">Rótulos corretos<span class="sub">o modelo simulado devolve o rótulo esperado: '
             'menos de 100% é defeito de encanamento</span></th>'
             + "".join(f'<td class="num">{o[k]["correct"]}/{o[k]["ok"]}</td>' for k in keys) + "</tr>")
    body += ('<tr><th scope="row">Execuções com erro</th>'
             + "".join(f'<td class="num">{len(o[k]["errors"])}/{o[k]["n"]}</td>' for k in keys) + "</tr>")
    return f"""<section id="overhead"><h2>Overhead de orquestração</h2>
<p class="lede">O workflow de classificação (dois agentes em paralelo e um passo final) roda contra um modelo
simulado com latência fixa de {fmt_ms(latency)} que sempre devolve o rótulo esperado. Com o modelo constante,
toda diferença entre as colunas é do orquestrador: partida do processo, despacho dos passos, checkpoints e
encerramento. Pontos são medianas; a barra vai do p25 ao p75.</p>
<figure>{breakdown}<figcaption>Componentes do tempo gasto fora da espera pelo modelo, por execução.</figcaption></figure>
<figure>{strip}<figcaption>Tempo de parede de cada execução. Nenhuma pode ficar abaixo da latência simulada:
a distância até a linha é o custo do orquestrador.</figcaption></figure>
<table><thead><tr><th>Métrica (mediana, p25–p75 · p95)</th>{head}</tr></thead><tbody>{body}</tbody></table>
{errors_block(a, "overhead")}</section>"""


def section_scaling(a: Analysis) -> str:
    s = a.scaling
    if not s:
        return ""
    panels = "".join(f'<div class="panel">{line_panel(a, KIND[kind], series, KIND[kind])}</div>'
                     for kind, series in s.items())
    keys = [k for k in ORDER if any(k in series for series in s.values())]
    head = "".join(f"<th>{esc(a.label(k))}</th>" for k in keys)
    body = ""
    for kind, series in s.items():
        body += f'<tr class="group"><th colspan="{len(keys) + 1}">{esc(KIND[kind])}</th></tr>'
        steps = sorted({x for v in series.values() for x in v["by_steps"]})
        for count in steps:
            body += (f'<tr><th scope="row">{count} {"passo" if count == 1 else "passos"}</th>'
                     + "".join(cell(series.get(k, {}).get("by_steps", {}).get(count)) for k in keys) + "</tr>")
        for name, field in (("Custo fixo", "intercept"), ("Custo por passo", "slope")):
            cells = ""
            for k in keys:
                fit = series.get(k, {}).get("fit")
                cells += ('<td class="num">—</td>' if not fit else
                          f'<td class="num"><strong>{fmt_ms(fit[field])}</strong><span class="sub">'
                          f'{ci_text(fit[field + "_low"], fit[field + "_high"])}</span></td>')
            hint = "intercepto da reta" if field == "intercept" else "inclinação da reta"
            body += f'<tr class="fit"><th scope="row">{name}<span class="sub">{hint}</span></th>{cells}</tr>'
    steps_text = ", ".join(str(x) for x in a.config.get("steps", []))
    return f"""<section id="scaling"><h2>Custo por passo</h2>
<p class="lede">Uma cadeia de K passos sequenciais roda com K = {esc(steps_text)}, em dois tipos: passos que só
atualizam o estado (o custo do motor e do checkpoint de cada passo) e passos que fazem uma chamada ao modelo
simulado, sem latência (soma o caminho até o modelo). A reta ajustada por mínimos quadrados separa o custo fixo
da execução (intercepto) do custo marginal de cada passo (inclinação), com IC 95% por bootstrap.</p>
{legend(a, keys)}<div class="panels">{panels}</div>
<p class="note">Escalas verticais independentes por painel. Pontos claros são execuções; a linha liga as medianas.</p>
<table><thead><tr><th>Cadeia (mediana, p25–p75 · p95)</th>{head}</tr></thead><tbody>{body}</tbody></table>
{errors_block(a, "scaling")}</section>"""


def section_resume(a: Analysis) -> str:
    r = a.resume
    if not r:
        return ""
    figure = ""
    if "intent" in r:
        executions = {k: v["representative"] for k, v in r["intent"].items() if v["representative"]}
        if executions:
            key_row = ('<div class="legend"><span class="key"><i class="swatch" style="background:var(--call)"></i>'
                       'chamada ao modelo</span><span class="key"><i class="swatch" style="background:var(--critical)">'
                       '</i>chamada repetida na retomada</span><span class="key"><i class="dot" style="background:'
                       'var(--critical)"></i>processo falhou</span><span class="key"><i class="dot" style="background:'
                       'var(--good)"></i>processo concluiu</span></div>')
            figure = (f'<figure>{key_row}{timeline_chart(a, executions, "Linha do tempo de uma retomada por variante")}'
                      '<figcaption>Uma execução representativa por variante (a de retomada mediana), com a falha no '
                      'ramo de intenção. Cada faixa cinza é um processo, medido do seu início; as barras internas '
                      'são as chamadas ao modelo, por tarefa. “do cache”: Domain foi reexecutado e respondido pelo '
                      'cache de agente, sem chamada ao modelo.</figcaption></figure>')
    body = ""
    for fault, variants in r.items():
        body += f'<tr class="group"><th colspan="8">Falha {esc(FAULT[fault])}</th></tr>'
        for key, v in variants.items():
            executed = ", ".join(v["executed"]) or "—"
            body += (f'<tr><th scope="row">{esc(a.label(key))}</th>'
                     f'<td class="num">{fmt_count(v["initial_calls"])}</td><td class="num">{fmt_count(v["resume_calls"])}</td>'
                     f'<td class="num"><strong>{fmt_count(v["repeated"])}</strong></td><td>{esc(executed)}</td>'
                     f'{cell(v["resume_wall"])}{cell(v["total_wall"])}'
                     f'<td class="num">{v["recovered"]}/{v["n"]}</td></tr>')
    return f"""<section id="resume"><h2>Retomada após falha</h2>
<p class="lede">Uma execução falha de propósito e é retomada em um processo novo, a partir do estado persistido.
A falha é injetada em dois pontos: no ramo de intenção, depois que o ramo de domínio já recebeu a resposta do
modelo, e no passo final, depois das duas classificações. Uma chamada repetida é uma chamada que a retomada refaz
embora o processo anterior já tivesse a resposta: em produção, custo e latência pagos duas vezes. O modelo é o
simulado, com {fmt_ms(a.config.get("sim_latency_ms"))} de latência.</p>
{figure}
<table><thead><tr><th>Variante</th><th>Chamadas<span class="sub">1º processo</span></th>
<th>Chamadas<span class="sub">retomada</span></th><th>Repetidas</th><th>Passos executados<span class="sub">na retomada</span></th>
<th>Retomada<span class="sub">mediana, p25–p75</span></th><th>Total<span class="sub">1º processo + retomada</span></th>
<th>Correto</th></tr></thead><tbody>{body}</tbody></table>
<p class="note">Chamadas são médias por execução. O MHL com cache de agente reexecuta os mesmos passos que o MHL sem
cache, mas responde do cache em disco (<code>cache: {{ ttl: 10m, storage: "disk" }}</code>) a chamada que já tinha
sido feita.</p>
{errors_block(a, "resume")}</section>"""


def section_quality(a: Analysis) -> str:
    q = a.quality
    if not q:
        return ""
    keys = list(q["variants"])
    rows = []
    for task, name in (("scenario", "Domínio"), ("intent", "Intenção"), ("both", "Ambos")):
        cells = {}
        for key in keys:
            v = q["variants"][key]
            value = v["both"] if task == "both" else v["accuracy"][task]
            cells[key] = (value[1], value[0], value[2],
                          f"{a.label(key)} · {name}\n{fmt_pct(value[0], 1)} (IC 95% {fmt_pct(value[1])}–"
                          f"{fmt_pct(value[2])}, n = {v['ok']})") if value else None
        rows.append((name, cells))
    chart = dot_range_chart(a, rows, keys, "pct", "Acurácia com IC 95%", maximum=1)
    body = ""
    for key in keys:
        v = q["variants"][key]
        both = v["both"]
        body += (f'<tr><th scope="row">{esc(a.label(key))}</th>'
                 + "".join(f'<td class="num"><strong>{fmt_pct(v["accuracy"][t][0], 1)}</strong>'
                           f'<span class="sub">{fmt_pct(v["accuracy"][t][1])}–{fmt_pct(v["accuracy"][t][2])}</span></td>'
                           if v["accuracy"][t] else '<td class="num">—</td>' for t in ("scenario", "intent"))
                 + (f'<td class="num"><strong>{fmt_pct(both[0], 1)}</strong><span class="sub">{fmt_pct(both[1])}–'
                    f'{fmt_pct(both[2])}</span></td>' if both else '<td class="num">—</td>')
                 + f'<td class="num">{v["ok"]}/{v["n"]}</td>'
                 + f'<td class="num">{fmt_count(v["input_tokens"])} / {fmt_count(v["output_tokens"])}</td>'
                 + cell(v["api_ms"]) + cell(v["wall"])
                 + f'<td class="num">{fmt_pct(v["model_share"])}</td></tr>')
    paired = q.get("paired")
    paired_text = ""
    if paired and paired["n"]:
        paired_text = (f'<p class="note">Pares em que os dois responderam: {paired["n"]}. Só o {esc(a.label(paired["a"]))} '
                       f'acertou os dois rótulos em {paired["only_a"]}; só o {esc(a.label(paired["b"]))}, em '
                       f'{paired["only_b"]}. McNemar exato: p = {fmt_num(paired["p"], 3)}. Mesmo par de rótulos: '
                       f'{fmt_pct(paired["agree"] / paired["n"])}.</p>')
    misses = ""
    if q["misses"]:
        lines = ""
        for miss in q["misses"]:
            case = miss["case"]
            outs = "".join(
                f'<td class="{"wrong" if k in miss["wrong"] else ""}">'
                f'{esc((miss["outputs"].get(k) or {}).get("scenario"))} / {esc((miss["outputs"].get(k) or {}).get("intent"))}'
                f'</td>' for k in keys)
            lines += (f'<tr><td>{esc(case.get("utt"))}<span class="sub">caso {esc(case.get("id"))}</span></td>'
                      f'<td>{esc(case.get("scenario"))} / {esc(case.get("intent"))}</td>{outs}</tr>')
        head = "".join(f"<th>{esc(a.label(k))}</th>" for k in keys)
        misses = (f'<details><summary>Frases com algum erro ({len(q["misses"])})</summary><table>'
                  f'<thead><tr><th>Frase</th><th>Esperado</th>{head}</tr></thead><tbody>{lines}</tbody></table></details>')
    model = a.config.get("model")
    versions = sorted({m for v in q["variants"].values() for m in v["model_versions"]} - {model})
    model_text = esc(model) + (f" (versão {esc(', '.join(versions))})" if versions else "")
    return f"""<section id="quality"><h2>Qualidade com o modelo real</h2>
<p class="lede">As duas classificações rodam com {model_text} em frases do MASSIVE {esc(a.manifest.get("dataset", {}).get("locale"))}, estratificadas por intenção. O gateway envia ao
Gemini a mesma requisição para os dois orquestradores, então uma diferença de acurácia vem do não-determinismo do
modelo ou de uma falha de encanamento, não do prompt. Intervalos de Wilson a 95%.</p>
<figure>{chart}<figcaption>Acurácia por tarefa; a barra é o IC 95%.</figcaption></figure>
<div class="table-wrap"><table><thead><tr><th>Variante</th><th>Domínio</th><th>Intenção</th><th>Ambos</th>
<th>Respondidas</th><th>Tokens<span class="sub">entrada / saída por execução</span></th>
<th>Latência da API<span class="sub">por chamada</span></th><th>Tempo de parede</th>
<th>Fração no modelo</th></tr></thead><tbody>{body}</tbody></table></div>
{paired_text}{misses}{errors_block(a, "quality")}</section>"""


def errors_block(a: Analysis, suite: str) -> str:
    failed = [row for row in a.suite(suite) if row["status"] != "ok"]
    if not failed:
        return ""
    counts = Counter((row["variant"], a.cause(row), (row.get("error") or "")[:200]) for row in failed)
    items = "".join(f"<li><strong>{esc(a.label(k))}</strong> × {n} · {esc(CAUSE[cause])}: <code>{esc(msg)}</code></li>"
                    for (k, cause, msg), n in counts.most_common())
    return f'<details class="errors"><summary>{len(failed)} execução(ões) com erro</summary><ul>{items}</ul></details>'


def source_of(a: Analysis, name: str) -> str | None:
    for base in (a.run_dir / "workflows", ROOT / "workflows"):
        if (base / name).exists():
            return (base / name).read_text(encoding="utf-8")
    return None


def loc(source: str) -> int:
    return sum(1 for line in source.splitlines()
               if line.strip() and not line.strip().startswith(("//", "#")))


def section_code(a: Analysis) -> str:
    mh, py = source_of(a, "classify.mh"), source_of(a, "classify_langgraph.py")
    if not mh or not py:
        return ""
    return f"""<section id="codigo"><h2>Código do workflow</h2>
<p class="lede">O mesmo workflow de classificação nos dois orquestradores: {loc(mh)} linhas de código em MHL e
{loc(py)} em Python com LangGraph (sem linhas vazias e comentários). O MHL declara o acesso ao modelo
(<code>extension model</code>) e o pacote <code>mhl.model.google</code> faz a chamada; o lado LangGraph escreve a
chamada HTTP à mão, com <code>urllib</code>, sem o ChatModel do LangChain.</p>
<div class="code-pair"><details><summary>workflows/classify.mh</summary><pre><code>{esc(mh)}</code></pre></details>
<details><summary>workflows/classify_langgraph.py</summary><pre><code>{esc(py)}</code></pre></details></div>
</section>"""


def section_method(a: Analysis) -> str:
    m, c, env = a.manifest, a.config, a.manifest.get("environment", {})
    dataset = m.get("dataset", {})
    config_rows = [
        ("Suítes", ", ".join(m.get("suites", []))),
        ("Semente / locale", f"{c.get('seed')} / {dataset.get('locale')} (partição {dataset.get('partition')})"),
        ("SHA-256 do arquivo do locale", dataset.get("locale_sha256")),
        ("Overhead", f"{c.get('runs')} execuções por orquestrador, modelo simulado com {fmt_ms(c.get('sim_latency_ms'))}"),
        ("Custo por passo", f"K = {', '.join(map(str, c.get('steps', [])))}; {c.get('reps')} repetições por célula"),
        ("Retomada", f"{c.get('reps')} repetições por ponto de falha e variante"),
        ("Qualidade", f"até {c.get('quality_cases')} frases, teto de {c.get('max_calls')} chamadas; "
                      f"{m.get('gemini_api_calls', 0)} feitas"),
        ("Aquecimento", f"{c.get('warmup')} execução(ões) descartada(s) por orquestrador"),
        ("Duração", f"{fmt_num(m.get('duration_s') or 0, 1)} s"
                    + (" (interrompida)" if m.get("interrupted") else "")),
    ]
    env_rows = [
        ("mhl", f"{env.get('mhl')} · mhl.model.google {env.get('mhl_model_google')}"),
        ("LangGraph", f"{env.get('langgraph')} · langgraph-checkpoint-sqlite {env.get('langgraph_checkpoint_sqlite')}"),
        ("Python", env.get("python")),
        ("Máquina", f"{env.get('cpu')} · {env.get('cores')} núcleos · {env.get('os')} {env.get('machine')}"),
        ("Commit do repositório", env.get("repo_commit")),
    ]
    table = lambda rows: "".join(f'<tr><th scope="row">{esc(k)}</th><td>{esc(v)}</td></tr>' for k, v in rows)  # noqa: E731
    return f"""<section id="metodo"><h2>Método</h2>
<div class="two"><table><tbody>{table(config_rows)}</tbody></table><table><tbody>{table(env_rows)}</tbody></table></div>
<h3>Como cada execução é medida</h3>
<ul class="plain">
<li>Cada execução roda em um processo novo e em um diretório temporário novo; nada é reaproveitado entre execuções,
salvo o cache do sistema operacional (o aquecimento o deixa quente para os dois).</li>
<li>Os dois workflows chamam um gateway local no lugar da API do Gemini. Ele registra quando cada requisição chega e
quando a resposta sai, no mesmo relógio do processo que lança o workflow. Daí vêm a <em>partida</em> (início do
processo → 1ª requisição), a <em>espera pelo modelo</em> (tempo com ao menos uma chamada em aberto), o
<em>encerramento</em> (última resposta → fim do processo) e a <em>orquestração</em> (parede − espera pelo modelo).</li>
<li>CPU e memória vêm de <code>wait4</code>: a CPU soma o processo e os descendentes que ele esperou (o processo da
extensão do MHL incluído); a memória é o pico do maior processo da árvore, não a soma.</li>
<li>A ordem dos orquestradores gira a cada execução, para que nenhum rode sempre primeiro.</li>
<li>Com o Gemini real, o gateway retenta erros transitórios da API (429, 5xx, rede) até 5 vezes, em até 50 s por
chamada. Esse tempo conta como espera pelo modelo; uma falha que persiste é contada como erro da API, não do
orquestrador.</li>
<li>Checkpoints ligados nos dois: o MHL grava um checkpoint em disco por passo (o padrão); o LangGraph usa SQLite
com <code>durability="sync"</code>.</li>
</ul>
<h3>O que estes números não dizem</h3>
<ul class="plain">
<li>Todas as medidas são de processo frio, como em <code>mhl run</code> ou num job agendado. Um servidor de longa
duração (<code>mhl serve</code>, ou o LangGraph dentro de uma API) paga a partida uma vez só: para esse cenário,
desconte a linha <em>Partida</em>.</li>
<li>O lado LangGraph chama o modelo com <code>urllib</code>, sem o ChatModel do LangChain, que somaria importações e
camadas. O MHL passa pelo pacote oficial <code>mhl.model.google</code> (o SDK genai num processo de extensão).</li>
<li>O gateway normaliza a requisição ao Gemini (prompt, schema e configuração iguais). Sozinho, o
<code>mhl.model.google</code> mandaria o schema como instrução de sistema e não como <code>responseJsonSchema</code>.</li>
<li>Uma máquina, um momento: há ruído do sistema operacional. As medianas e os intervalos mostram a dispersão;
diferenças dentro deles não devem ser lidas como reais.</li>
</ul>
<p class="note">Dados brutos: <a href="manifest.json">manifest.json</a> · <a href="results.jsonl">results.jsonl</a>.
Regerar esta página: <code>.venv/bin/python report.py {esc(a.run_dir.name)}</code>.</p>
</section>"""


CSS = """
:root{color-scheme:light;--page:#f9f9f9;--surface:#fff;--ink:#191919;--ink-2:#666;--grid:#e7e7e7;--axis:#c2c2c2;
--border:rgba(11,11,11,.10);--series-1:#257de0;--series-2:#f47230;--series-3:#00b894;--track:#efefef;--call:#8a8a8a;
--critical:#dc3c3d;--good:#0aac23;--wash:rgba(37,125,224,.07);--code:#f3f3f3}
@media (prefers-color-scheme:dark){:root{color-scheme:dark;--page:#0b0b0b;--surface:#191919;--ink:#efefef;--ink-2:#9c9c9c;
--grid:#303030;--axis:#474747;--border:rgba(255,255,255,.10);--series-1:#338ced;--series-2:#e76624;--series-3:#00a888;
--track:#2a2a2a;--call:#8c8c8c;--wash:rgba(51,140,237,.12);--code:#222}}
*{box-sizing:border-box}
body{margin:0;background:var(--page);color:var(--ink);font:15px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:1000px;margin:0 auto;padding:32px 24px 64px}
header h1{font-size:26px;margin:0 0 4px;letter-spacing:-.01em}
header p{margin:0;color:var(--ink-2)}
nav{display:flex;flex-wrap:wrap;gap:6px 16px;margin:18px 0 8px;font-size:14px}
nav a{color:var(--ink-2);text-decoration:none}nav a:hover{color:var(--ink)}
section{background:var(--surface);border:1px solid var(--border);border-radius:12px;padding:24px 28px;margin:20px 0}
h2{font-size:20px;margin:0 0 10px}h3{font-size:15px;margin:22px 0 6px}
.lede{color:var(--ink);max-width:78ch;margin:0 0 16px}
.note{color:var(--ink-2);font-size:13px;max-width:80ch}
.findings{padding-left:18px;margin:18px 0 0}.findings li{margin:0 0 10px;max-width:84ch}
.plain{padding-left:18px}.plain li{margin:0 0 6px;max-width:84ch}
.tiles{display:grid;grid-template-columns:repeat(auto-fit,minmax(210px,1fr));gap:12px}
.tile{border:1px solid var(--border);border-radius:10px;padding:14px 16px}
.tile-label{font-size:13px;color:var(--ink-2);margin-bottom:8px}
.tile-note{font-size:12px;color:var(--ink-2);margin-top:8px}
.kv{display:flex;align-items:center;gap:8px;font-size:14px;margin:4px 0}
.kv i,.key i{display:inline-block;width:10px;height:10px;border-radius:2px;flex:none}
.kv b{margin-left:auto;font-size:18px;font-weight:600}
.legend{display:flex;flex-wrap:wrap;gap:6px 18px;font-size:13px;color:var(--ink-2);margin:4px 0 8px}
.key{display:inline-flex;align-items:center;gap:6px}
figure{margin:12px 0 20px}figcaption{font-size:13px;color:var(--ink-2);margin-top:4px;max-width:80ch}
.chart{max-width:100%;height:auto;display:block;overflow:visible}
.chart .t{fill:var(--ink);font-size:13px}.chart .small{font-size:12px}.chart .muted{fill:var(--ink-2)}
.chart .strong{font-weight:600}.chart .tiny{font-size:10px}.chart .on-fill{fill:#fff}
.swatch{display:inline-block;width:14px;height:8px;border-radius:2px;vertical-align:middle}
.dot{display:inline-block;width:10px;height:10px;border-radius:50%;vertical-align:middle}
tr.group th{background:var(--page);font-size:13px;color:var(--ink-2);font-weight:600}.chart .axis{fill:var(--ink-2);font-size:11px;font-variant-numeric:tabular-nums}
.chart .grid{stroke:var(--grid);stroke-width:1}.chart .baseline{stroke:var(--axis);stroke-width:1}
.chart .refline{stroke:var(--ink-2);stroke-width:1}
.chart .median{stroke:var(--ink);stroke-width:2;stroke-linecap:round}
.chart .ring{stroke:var(--surface);stroke-width:2}
.chart .hit{fill:transparent;cursor:default}.chart .hit:hover,.chart .hit:focus{fill:var(--wash);outline:none}
.chart .track{fill:var(--track)}.chart .track:hover{fill:var(--grid)}
.chart .call{fill:var(--call)}.chart .call-repeated{fill:var(--critical)}
.chart [data-tip]:focus{outline:none}
.panels{display:flex;flex-wrap:wrap;gap:12px 24px}.panel{flex:1 1 360px}
table{width:100%;border-collapse:collapse;font-size:14px;margin:12px 0}
th,td{text-align:left;padding:8px 10px;border-bottom:1px solid var(--grid);vertical-align:top}
thead th{font-size:12px;color:var(--ink-2);font-weight:600;border-bottom:1px solid var(--axis)}
tbody th{font-weight:600}
.num{font-variant-numeric:tabular-nums}.num strong{white-space:nowrap}
.table-wrap{overflow-x:auto}
.sub{display:block;font-size:12px;color:var(--ink-2);font-weight:400}
tr.fit th,tr.fit td{background:var(--wash)}
td.wrong{color:var(--critical)}
.two{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:0 24px}
.two td{overflow-wrap:anywhere}.two th{width:38%}
details{margin:10px 0}summary{cursor:pointer;color:var(--ink-2);font-size:14px}
.code-pair{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:12px}
pre{background:var(--code);border-radius:8px;padding:12px;overflow:auto;font-size:12px;line-height:1.45}
code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.92em}
.errors code{white-space:pre-wrap}
#tip{position:fixed;z-index:10;pointer-events:none;background:var(--surface);color:var(--ink);border:1px solid var(--border);
border-radius:8px;padding:8px 10px;font-size:13px;white-space:pre-line;box-shadow:0 4px 16px rgba(0,0,0,.12);max-width:340px}
"""

SCRIPT = """
(() => {
  const tip = document.getElementById('tip');
  let active = null;
  const place = (x, y) => {
    const r = tip.getBoundingClientRect();
    let left = x + 14, top = y + 14;
    if (left + r.width > innerWidth - 8) left = x - r.width - 14;
    if (top + r.height > innerHeight - 8) top = y - r.height - 14;
    tip.style.left = Math.max(8, left) + 'px';
    tip.style.top = Math.max(8, top) + 'px';
  };
  const show = (el) => { active = el; tip.textContent = el.dataset.tip; tip.hidden = false; };
  const hide = () => { tip.hidden = true; active = null; };
  document.addEventListener('pointermove', (e) => {
    const el = e.target.closest && e.target.closest('[data-tip]');
    if (!el) { if (active) hide(); return; }
    if (el !== active) show(el);
    place(e.clientX, e.clientY);
  });
  document.addEventListener('focusin', (e) => {
    const el = e.target.closest && e.target.closest('[data-tip]');
    if (!el) return;
    show(el);
    const b = el.getBoundingClientRect();
    place(b.right, b.top);
  });
  document.addEventListener('focusout', hide);
})();
"""


def build(run_dir) -> str:
    a = Analysis(run_dir)
    m, env = a.manifest, a.manifest.get("environment", {})
    sections = [section_summary(a), section_overhead(a), section_scaling(a), section_resume(a),
                section_quality(a), section_code(a), section_method(a)]
    titles = {"resumo": "Conclusões", "overhead": "Overhead", "scaling": "Custo por passo", "resume": "Retomada",
              "quality": "Qualidade", "codigo": "Código", "metodo": "Método"}
    nav = "".join(f'<a href="#{key}">{name}</a>' for key, name in titles.items()
                  if any(f'<section id="{key}"' in s for s in sections))
    subtitle = (f"{esc(m.get('started_at', '')[:16].replace('T', ' '))} · {esc(', '.join(m.get('suites', [])))} · "
                f"{esc(env.get('mhl'))} × LangGraph {esc(env.get('langgraph'))} · {esc(env.get('cpu'))}")
    return f"""<!DOCTYPE html>
<html lang="pt-BR"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>MHL × LangGraph — relatório do benchmark</title><style>{CSS}</style></head>
<body><main>
<header><h1>MHL × LangGraph</h1><p>{subtitle}</p></header>
<nav>{nav}</nav>
{"".join(sections)}
</main><div id="tip" role="tooltip" hidden></div><script>{SCRIPT}</script></body></html>
"""


def write(run_dir) -> Path:
    path = Path(run_dir) / "report.html"
    path.write_text(build(run_dir), encoding="utf-8")
    return path


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("uso: report.py <diretório da rodada>")
    target = Path(sys.argv[1])
    if not target.is_absolute() and not target.exists():
        target = ROOT / "runs" / sys.argv[1]
    print(write(target))
    print(console_summary(target))

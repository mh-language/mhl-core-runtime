#!/usr/bin/env python3
"""Builds the report of a run directory, in Portuguese or English.

    .venv/bin/python report.py runs/latest                # report.html (pt)
    .venv/bin/python report.py runs/latest --lang en      # report-en.html
    .venv/bin/python report.py runs/latest --site         # site-pt.html: only the <section>s

benchmark.py calls write() and console_summary() at the end of every run (Portuguese by
default); running this file again regenerates the page from manifest.json and results.jsonl
without running anything. --site writes the <section> fragments the docs/site pages
(benchmark.html, benchmark-en.html) embed between their benchmark markers: no <html>, <head>
or <style>, data links pointing at benchmarks/<run-id>/.

Reads manifest schema 2 and 3. Every user-facing string lives in MSG, keyed by id, with the
Portuguese and the English text side by side.
"""
import argparse
from collections import Counter, defaultdict
import html
import json
from math import ceil, floor, log10, sqrt
from pathlib import Path
import re
import sys
import textwrap

from engines import DEFAULT_ENGINES, ENGINES, REFERENCE, VARIANTS
import stats

ROOT = Path(__file__).resolve().parent
LANGS = ("pt", "en")
HTML_LANG = {"pt": "pt-BR", "en": "en"}
# Everything about an engine (its variants, labels, colors, sources) comes from the registry.
COLD = tuple(engine.cold.key for engine in ENGINES.values())
SERVERS = tuple(engine.served.key for engine in ENGINES.values())
ORDER = (*(v.key for engine in ENGINES.values() for v in (engine.cold, engine.cached) if v), *SERVERS)
CACHE_COLOR = {"mhl-cache": "var(--series-3)",
               "langgraph-cache": "var(--series-4, #8a63d2)"}  # the site's CSS has no --series-4
COLOR = {v.key: CACHE_COLOR.get(v.key, engine.color) for engine in ENGINES.values() for v in engine.variants}
# The concurrency suite colors a variant by its engine and draws it by mode: a server is a solid
# line with filled markers, cold processes a dashed line with hollow ones.
FAULTS = ("intent", "kill", "done")
TASKS = ("scenario", "intent")
DEFAULT_LABELS = {v.key: v.label for engine in ENGINES.values() for v in engine.variants}
EN_LABELS = {"MHL + cache de agente": "MHL + agent cache", "LangGraph + cache de nó": "LangGraph + node cache",
             **{e.label: e.label_en for e in ENGINES.values() if e.label_en},
             **{e.served.label: f"{e.label_en or e.label} MCP server" for e in ENGINES.values()}}
SOURCE_URL = "https://github.com/mh-language/mhl-core-runtime/tree/main/benchmark"
MASSIVE_URL = "https://github.com/alexa/massive"
ABS_PATH = re.compile(r"(?<![\w.~-])/(?:Users|home|root|tmp|private|var|opt|mnt|srv|Volumes)/[^\s'\"<>,;)\]]*")

# --- messages ------------------------------------------------------------------------------
# id → (pt, en). Values are str.format templates. Ids ending in "_h" are HTML: the template's
# markup is trusted and Ctx.h escapes every value put into it.

MSG = {
    # numbers and generic words
    "ci95": ("IC 95% ", "95% CI "),
    "ci90": ("IC 90% ", "90% CI "),
    "no_data": ("sem dados", "no data"),
    "case": ("caso", "case"),
    "and": (" e ", " and "),
    # tasks, kinds, causes
    "task.scenario": ("domínio", "domain"),
    "task.intent": ("intenção", "intent"),
    "task.step": ("passo", "step"),
    "task.both": ("ambos os rótulos", "both labels"),
    "Task.scenario": ("Domínio", "Domain"),
    "Task.intent": ("Intenção", "Intent"),
    "Task.both": ("Ambos", "Both"),
    "kind.plain": ("Passos sem chamada ao modelo", "Steps without a model call"),
    "kind.agent": ("Passos com uma chamada ao modelo", "Steps with a model call"),
    "noun.agent": ("com chamada ao modelo", "with a model call"),
    "noun.plain": ("sem chamada ao modelo", "without a model call"),
    "cause.provider": ("erro da API do modelo", "model API error"),
    "cause.budget": ("teto de chamadas atingido", "call budget reached"),
    "cause.orchestrator": ("erro do workflow ou do orquestrador", "workflow or orchestrator error"),
    # fault descriptions
    "fault_head.intent": ("Falha no ramo de intenção, após a resposta de domínio",
                          "Failure in the intent branch, after the domain response"),
    "fault_head.kill": ("Queda por SIGKILL no meio do grupo paralelo, após a resposta de domínio",
                        "SIGKILL in the middle of the parallel group, after the domain response"),
    "fault_head.done": ("Falha no passo final, após as duas classificações",
                        "Failure in the final step, after both classifications"),
    "fault_where.intent": ("no ramo de intenção, depois que o ramo de domínio já recebeu a resposta do modelo",
                           "in the intent branch, after the domain branch has received its response"),
    "fault_where.kill": ("no meio do grupo paralelo, matando a árvore de processos com SIGKILL depois que o ramo "
                         "de domínio já recebeu a resposta",
                         "in the middle of the parallel group, killing the process tree with SIGKILL after the "
                         "domain branch has received its response"),
    "fault_where.done": ("no passo final, depois das duas classificações",
                         "in the final step, after both classifications"),
    "fault_short.intent": ("com a falha no ramo de intenção", "with the failure in the intent branch"),
    "fault_short.kill": ("com a queda por SIGKILL no meio do grupo paralelo",
                         "with the SIGKILL in the middle of the parallel group"),
    "fault_short.done": ("com a falha no passo final", "with the failure in the final step"),
    "fault_method.intent_h": ("<code>intent</code>: o ramo de intenção espera a chamada de domínio terminar e "
                              "então falha com um erro do próprio workflow.",
                              "<code>intent</code>: the intent branch waits for the domain call to finish, then "
                              "fails with an error raised by the workflow itself."),
    "fault_method.kill_h": ("<code>kill</code>: o ramo de intenção espera a chamada de domínio terminar; o gateway "
                            "aguarda 0,2 s e mata a árvore de processos inteira com SIGKILL. É uma queda no meio do "
                            "grupo paralelo, sem chance de o orquestrador gravar nada na saída.",
                            "<code>kill</code>: the intent branch waits for the domain call to finish; the gateway "
                            "waits 0.2 s and kills the whole process tree with SIGKILL. It is a crash in the middle "
                            "of the parallel group, with no chance for the orchestrator to save anything on the "
                            "way out."),
    "fault_method.done_h": ("<code>done</code>: o passo final falha depois das duas classificações.",
                            "<code>done</code>: the final step fails after both classifications."),
    "variant_method.mhl_h": ("MHL com <code>--no-cache</code>", "MHL with <code>--no-cache</code>"),
    "variant_method.mhl-cache_h": ("MHL com o cache de agente em disco", "MHL with the agent cache on disk"),
    "variant_method.langgraph_h": ("LangGraph", "LangGraph"),
    "variant_method.langgraph-cache_h": (
        "LangGraph com o cache de nó (<code>CachePolicy</code> com <code>SqliteCache</code>, chaveado pelo modelo "
        "e pelo prompt, como o cache de agente do MHL)",
        "LangGraph with the node cache (<code>CachePolicy</code> with <code>SqliteCache</code>, keyed on the model "
        "and the prompt, like MHL's agent cache)"),
    "count_word": (("um", "dois", "três", "quatro"), ("one", "two", "three", "four")),
    # findings
    "f.startup.title": ("Custo fixo de partida", "Fixed startup cost"),
    "f.startup": ("Do início do processo até a primeira chamada ao modelo: MHL {m}, {b} {g} (medianas); "
                  "{faster}. É o preço pago a cada execução em processo novo: carregar o runtime, ler o workflow e "
                  "abrir o caminho até o modelo.",
                  "From process start to the first model call: MHL {m}, {b} {g} (medians); {faster}. Every "
                  "run in a fresh process pays this cost to load the runtime, read the workflow and reach the "
                  "model."),
    "f.same": ("sem diferença detectável entre os dois", "no detectable difference between the two"),
    "f.faster": ("o {label} é {ratio} mais rápido", "{label} is {ratio} faster"),
    "f.orch.title": ("Orquestração por execução", "Orchestration per run"),
    "f.orch": ("Descontada a espera pelo modelo, uma classificação custa {om} no MHL e {og} no {b}; CPU de "
               "{cm} contra {cg}{mem}.",
               "Excluding model wait time, a classification costs {om} in MHL and {og} in {b}; CPU time is "
               "{cm} versus {cg}{mem}."),
    "f.orch.mem.rusage": (" e pico de memória do maior processo de {mm} contra {mg} (medida que favorece o MHL, cujo "
                          "modelo roda num processo de extensão à parte)",
                          ", and the largest process peaks at {mm} versus {mg} (a measure that favors MHL, whose "
                          "model runs in a separate extension process)"),
    "f.orch.mem.cgroup": (" e pico de memória da árvore de processos de {mm} contra {mg}",
                          ", and the whole process tree peaks at {mm} versus {mg}"),
    "f.orch.mem.none": ("; a memória não foi medida nesta rodada", "; memory was not measured in this run"),
    "f.par.title": ("Paralelismo real", "Parallel execution"),
    "f.par.parallel": ("em paralelo", "in parallel"),
    "f.par.serial": ("em série", "serially"),
    "f.par.partial": ("com paralelismo parcial", "with partial overlap"),
    "f.par.same": ("Os dois executam as chamadas de Domain e Intent {v}: a sobreposição mediana é de {pm} no MHL e "
                   "{pg} no {b}.",
                   "Both run the Domain and Intent calls {v}: the median overlap is {pm} in MHL and {pg} in "
                   "{b}."),
    "f.par.differ": ("O MHL executa as chamadas de Domain e Intent {vm} (sobreposição de {pm}); o {b}, {vg} "
                     "({pg}).",
                     "MHL runs the Domain and Intent calls {vm} (overlap {pm}); {b} runs them {vg} ({pg})."),
    "f.step.title": ("Custo marginal por passo ({noun})", "Marginal cost per step ({noun})"),
    "f.step": ("Cada passo {noun} acrescenta {sm} no MHL{cim} e {sg} no {b}{cig}.",
               "Each step {noun} adds {sm} in MHL{cim} and {sg} in {b}{cig}."),
    "f.step.noise": (" A diferença por passo está dentro do ruído; o que separa os dois é o custo fixo da execução: "
                     "{im} no MHL e {ig} no {b}.",
                     " The per-step difference is within the noise; what separates the two is the fixed cost of "
                     "a run: {im} in MHL and {ig} in {b}."),
    "f.step.cross": (" As retas se cruzam perto de {n} passos: acima disso o {who} fica mais barato por execução.",
                     " The lines cross near {n} steps: beyond that, {who} is cheaper per run."),
    "f.step.noci": (" Com uma execução por tamanho de cadeia, não há intervalo de confiança: a comparação das "
                    "inclinações fica em aberto.",
                    " With one run per chain length there is no confidence interval, so the slopes cannot be "
                    "compared."),
    # the same findings with several rivals: one per metric, every engine in it
    "x.part": ("{label} {value}{rel}", "{label} {value}{rel}"),
    "x.more": (" ({ratio} o MHL)", " ({ratio} MHL's)"),
    "x.less": (" (o MHL leva {ratio} esse tempo)", " (MHL takes {ratio} as long)"),
    "x.same": (" (sem diferença detectável)", " (no detectable difference)"),
    "f.startup.many": ("Do início do processo até a primeira chamada ao modelo (medianas): {parts}. É o preço pago a "
                       "cada execução em processo novo.",
                       "From process start to the first model call (medians): {parts}. Every run in a fresh process "
                       "pays this cost."),
    "f.orch.many": ("Descontada a espera pelo modelo, uma classificação custa (medianas): {parts}. CPU: {cpu}.{mem}",
                    "Excluding model wait time, a classification costs (medians): {parts}. CPU time: {cpu}.{mem}"),
    "f.orch.many.mem.rusage": (" Memória do maior processo, medida que favorece o MHL, cujo modelo roda numa extensão "
                               "à parte: {parts}.",
                               " Memory of the largest process, a measure that favors MHL, whose model runs in a "
                               "separate extension: {parts}."),
    "f.orch.many.mem.cgroup": (" Memória da árvore de processos: {parts}.", " Memory of the process tree: {parts}."),
    "f.par.many": ("Todos executam as chamadas de Domain e Intent {v} (sobreposição mediana: {p}).",
                   "All run the Domain and Intent calls {v} (median overlap: {p})."),
    "f.par.many.range": ("{low} a {high}", "{low} to {high}"),
    "f.par.many.differ": ("Domain e Intent: {parts}.", "Domain and Intent: {parts}."),
    "f.par.many.part": ("{label} {v} ({p})", "{label} {v} ({p})"),
    "f.step.many": ("Cada passo {noun} acrescenta: {parts}.", "Each step {noun} adds: {parts}."),
    "f.cc.many": ("Com {n} clientes simultâneos, a vazão em req/s (e o p95 da latência): {rps}. Orquestração por "
                  "requisição: {orch}. Pico de memória: {mem}. CPU por requisição: {cpu}.",
                  "With {n} concurrent clients, throughput in req/s (and p95 latency): {rps}. Orchestration per "
                  "request: {orch}. Peak memory: {mem}. CPU per request: {cpu}."),
    "f.superstep": (" O Agent Framework só grava um checkpoint ao fim do superstep, com todos os ramos prontos: o ramo "
                    "que já tinha terminado se perde, e a retomada paga a chamada dele de novo.",
                    " Agent Framework only writes a checkpoint at the end of a superstep, once every branch is done: "
                    "the branch that had finished is lost, and the resume pays for its call again."),
    "f.resume.title": ("Trabalho perdido na retomada", "Repeated work on resume"),
    "f.resume.intent": ("Quando o ramo de intenção falha depois que o de domínio já respondeu: {parts}.",
                        "When the intent branch fails after the domain branch has answered: {parts}."),
    "f.resume.part": ("{label} {what} (retomada em {ms})", "{label} {what} (recovery in {ms})"),
    "f.resume.none": ("não repete nenhuma chamada", "repeats no call"),
    "f.resume.some": ("repete {n} chamada(s) ao modelo por retomada", "repeats {n} model call(s) per resume"),
    "f.resume.domain": (" O MHL retoma o grupo parallel inteiro e executa Domain de novo; sem o cache de agente, "
                        "isso vira uma nova chamada paga.",
                        " MHL resumes the whole parallel group and runs Domain again; without the agent cache, "
                        "that is a new paid call."),
    "f.kill.title": ("Queda por SIGKILL no meio do grupo paralelo", "SIGKILL in the middle of the parallel group"),
    "f.kill": ("Quando a árvore de processos é morta depois que o ramo de domínio já respondeu: {parts}.",
               "When the process tree is killed after the domain branch has answered: {parts}."),
    "f.kill.mhl": (" O MHL refaz o grupo paralelo inteiro: o progresso de um grupo só é gravado quando a execução "
                   "para de forma ordenada.",
                   " MHL reruns the whole parallel group: a group's progress is only saved when the run stops in "
                   "an orderly way."),
    "f.kill.cache": (" Com o cache de agente, Domain roda de novo, mas a resposta vem do cache em disco.",
                     " With the agent cache, Domain runs again but its answer comes from the disk cache."),
    "f.kill.langgraph": (" O LangGraph grava a escrita de cada nó ao terminar e não refaz o ramo concluído.",
                         " LangGraph saves each node's write as it finishes and does not rerun the completed "
                         "branch."),
    "f.done.title": ("Falha depois do grupo paralelo", "Failure after the parallel group"),
    "f.done.zero": ("Com a falha no passo final, nenhuma variante repete chamadas: todas retomam a partir do "
                    "checkpoint posterior ao grupo paralelo.",
                    "When the final step fails, no variant repeats a call: all resume from the checkpoint after "
                    "the parallel group."),
    "f.done.some": ("Com a falha no passo final: {parts}.", "When the final step fails: {parts}."),
    "f.done.part": ("{label} repete {n} chamada(s)", "{label} repeats {n} call(s)"),
    "f.quality.title": ("Qualidade com o modelo real", "Accuracy with the live model"),
    "f.quality": ("Domínio e intenção corretos: {parts}.", "Both domain and intent correct: {parts}."),
    "f.quality.part": ("{label} {p} (IC 95% {low}–{high}, n = {n})", "{label} {p} (95% CI {low}–{high}, n = {n})"),
    "f.quality.paired": (" Em {n} pares, os dois deram o mesmo par de rótulos em {agree} dos casos; a diferença de "
                         "acerto {sig} significativa (McNemar exato, p = {p}).",
                         " In {n} pairs, the two returned the same pair of labels in {agree} of the cases; the "
                         "difference in accuracy {sig} significant (exact McNemar test, p = {p})."),
    "f.quality.is": ("é", "is"),
    "f.quality.isnot": ("não é", "is not"),
    "f.quality.errors": (" Execuções com erro: {parts}.", " Failed runs: {parts}."),
    "f.quality.provider": (" Nenhuma falha foi do orquestrador: a API recusou a chamada mesmo depois das "
                           "retentativas do gateway, e essas frases ficam fora da comparação pareada.",
                           " No failure came from an orchestrator: the API refused the call even after the "
                           "gateway's retries, and those utterances are left out of the paired comparison."),
    "f.equiv.title": ("Equivalência de acurácia", "Accuracy equivalence"),
    "f.equiv.title_nomargin": ("Diferença pareada de acurácia", "Paired accuracy difference"),
    "f.equiv": ("Diferença de acerto {a} − {b} nas mesmas frases, com IC 90%: {parts}.{verdict} κ de Cohen entre "
                "os rótulos dos dois: {kappas}.",
                "Accuracy difference {a} − {b} on the same utterances, with a 90% CI: {parts}.{verdict} Cohen's κ "
                "between the two orchestrators' labels: {kappas}."),
    "f.equiv.part": ("{task} {d} ({low} a {high})", "{task} {d} ({low} to {high})"),
    "f.equiv.all": (" Veredito: {verdict} nas três medidas.", " Verdict: {verdict} on all three measures."),
    "f.equiv.each": (" Veredito: {parts}.", " Verdict: {parts}."),
    "f.equiv.each_part": ("{task}, {verdict}", "{task}, {verdict}"),
    "f.equiv.kappa": ("{task} {k}", "{task} {k}"),
    "f.equiv.nomargin": (" Esta rodada não fixou margem de equivalência, então não há veredito.",
                         " This run set no equivalence margin, so there is no verdict."),
    "verdict.equivalent": ("equivalentes dentro de ±{m} pp", "equivalent within ±{m} pp"),
    "verdict.inconclusive": ("inconclusivo", "inconclusive"),
    "verdict.different": ("diferentes (McNemar p < 0,05 e o IC 90% exclui 0)",
                          "different (McNemar p < 0.05 and the 90% CI excludes 0)"),
    "f.share.title": ("Onde vai o tempo com o modelo real", "Where the time goes with the live model"),
    "f.share": ("O modelo responde por {parts} (medianas): o restante é orquestração.",
                "The model accounts for {parts} (medians): the rest is orchestration."),
    "f.share.part": ("{share} do tempo de parede no {label}", "{share} of the wall time in {label}"),
    # console
    "c.title": ("Conclusões", "Findings"),
    "c.nodata": ("Sem dados", "No data"),
    "c.nodata_text": ("nenhuma execução concluída", "no run completed"),
    "c.errors": ("{n} execução(ões) com erro ({detail}): veja a seção de cada suíte.",
                 "{n} failed run(s) ({detail}): see each suite's section."),
    "c.errors.part": ("{n} por {cause}", "{n} from {cause}"),
    # tiles and summary
    "s.title": ("Conclusões", "Findings"),
    "s.launch_delay_h": (
        "<strong>Ressalva desta rodada.</strong> Os tempos de parede dos processos novos incluem um atraso da medição, "
        "não dos motores{delay}: pôr cada processo no seu cgroup esperava o kernel, e a calibração da época não viu "
        "isso. O atraso é parecido para todos. Ele infla a partida, a orquestração, a retomada e os processos frios "
        "com poucos clientes, e deixa as razões entre os motores mais perto de 1× do que são; o custo por passo também "
        "sobe um pouco. CPU, memória, chamadas repetidas e servidores MCP não são afetados.",
        "<strong>A caveat for this run.</strong> The wall times of fresh processes include a delay of the measurement, "
        "not of the engines{delay}: putting each process in its cgroup waited for the kernel, and the calibration "
        "of the time missed it. The delay is similar for all of them. It inflates startup, orchestration, resume and "
        "the cold processes with few clients, and brings the ratios between engines closer to 1× than they are; the "
        "cost per step also rises a little. CPU, memory, repeated calls and the MCP servers are not affected."),
    "s.launch_delay.value": (" (mediana de cerca de {v} por partida)", " (a median of about {v} per start)"),
    "s.empty": ("Nenhuma execução concluída nesta rodada.", "No run completed in this run."),
    "tile.startup": ("Partida até a 1ª chamada ao modelo", "Startup to the first model call"),
    "tile.startup.note": ("mediana por execução em processo novo", "median per run in a fresh process"),
    "tile.step": ("Custo de cada passo extra", "Cost of each additional step"),
    "tile.step.note": ("inclinação da reta, passo com chamada ao modelo", "fitted slope, step with a model call"),
    "tile.repeat": ("Chamadas repetidas ao retomar", "Model calls repeated on resume"),
    "tile.repeat.intent": ("média por retomada, falha no ramo de intenção",
                           "mean per resume, failure in the intent branch"),
    "tile.repeat.kill": ("média por retomada, queda por SIGKILL no grupo paralelo",
                         "mean per resume, SIGKILL in the parallel group"),
    "tile.accuracy": ("Acurácia (domínio e intenção)", "Accuracy (domain and intent)"),
    "tile.accuracy.note": ("modelo real, {n} frases", "live model, {n} utterances"),
    # charts
    "chart.tip_metric": ("{label} · {name}\nmediana {m}\np25–p75 {p25}–{p75} · p95 {p95} · n = {n}",
                         "{label} · {name}\nmedian {m}\np25–p75 {p25}–{p75} · p95 {p95} · n = {n}"),
    "chart.reference": ("latência simulada do modelo ({ms})", "simulated model latency ({ms})"),
    "chart.strip_tip": ("{label} · caso {case}: {ms}", "{label} · case {case}: {ms}"),
    "chart.median": ("mediana {ms}", "median {ms}"),
    "chart.steps_axis": ("passos na cadeia", "steps in the chain"),
    "chart.no_runs": ("{title}: nenhuma execução concluída.", "{title}: no run completed."),
    "chart.line_tip": ("{label} · {steps} passo(s)\nmediana {m} (p25–p75 {p25}–{p75}, n = {n})",
                       "{label} · {steps} step(s)\nmedian {m} (p25–p75 {p25}–{p75}, n = {n})"),
    "tl.initial": ("1º processo", "1st process"),
    "tl.resume": ("retomada", "resume"),
    "tl.repeated_tip": ("\nrepetida: o processo anterior já tinha esta resposta",
                        "\nrepeated: the previous process already had this answer"),
    "tl.repeated": ("↺ repetida", "↺ repeated"),
    "tl.cached": ("do cache", "from cache"),
    "tl.cached_tip.mhl": ("Domain foi reexecutado e respondido pelo cache de agente, sem chamada ao modelo",
                          "Domain ran again and the agent cache answered it, without a model call"),
    "tl.cached_tip.langgraph": ("domain foi reexecutado e respondido pelo cache de nó, sem chamada ao modelo",
                                "domain ran again and the node cache answered it, without a model call"),
    "tl.failed": ("falhou", "failed"),
    "tl.killed": ("morto (SIGKILL)", "killed (SIGKILL)"),
    "tl.done": ("concluiu", "completed"),
    "tl.tip": ("{label} · {phase}\nparede {wall} · {calls} chamada(s) ao modelo\npassos executados: {steps}",
               "{label} · {phase}\nwall {wall} · {calls} model call(s)\nsteps run: {steps}"),
    # overhead
    "o.title": ("Overhead de orquestração", "Orchestration overhead"),
    "o.lede_h": ("O workflow de classificação (dois agentes em paralelo e um passo final) roda contra um modelo "
                 "simulado com latência fixa de {latency} que sempre devolve o rótulo esperado. Com o modelo "
                 "constante, toda diferença entre as colunas é do orquestrador: partida do processo, despacho dos "
                 "passos, checkpoints e encerramento. Pontos são medianas; a barra vai do p25 ao p75.",
                 "The classification workflow (two agents in parallel, then a final step) runs against a simulated "
                 "model with a fixed latency of {latency} that always returns the expected label. With the model "
                 "held constant, every difference between the columns comes from the orchestrator: process "
                 "startup, step dispatch, checkpoints and shutdown. Dots are medians; bars span p25 to p75."),
    "o.startup": ("Partida", "Startup"),
    "o.between": ("Entre chamadas", "Between calls"),
    "o.tail": ("Encerramento", "Shutdown"),
    "o.orchestration": ("Orquestração total", "Total orchestration"),
    "o.cpu": ("CPU", "CPU"),
    "o.breakdown": ("Custo de orquestração por componente", "Orchestration cost by component"),
    "o.breakdown.caption": ("Componentes do tempo gasto fora da espera pelo modelo, por execução.",
                            "Components of the time spent outside the model wait, per run."),
    "o.strip": ("Tempo de parede por execução", "Wall time per run"),
    "o.strip.caption": ("Tempo de parede de cada execução. Nenhuma pode ficar abaixo da latência simulada: a "
                        "distância até a linha é o custo do orquestrador.",
                        "Wall time of each run. None can be below the simulated latency: the distance to the line "
                        "is the orchestrator's cost."),
    "o.table": ("Métricas de orquestração", "Orchestration metrics"),
    "o.metric": ("Métrica (mediana, p25–p75 · p95)", "Metric (median, p25–p75 · p95)"),
    "o.wall": ("Tempo de parede", "Wall time"),
    "o.wall.hint": ("do início do processo ao fim", "from process start to exit"),
    "o.startup.hint": ("do início do processo à 1ª requisição ao modelo",
                       "from process start to the first model request"),
    "o.model": ("Espera pelo modelo", "Model wait"),
    "o.model.hint": ("tempo com ao menos uma chamada em aberto", "time with at least one call in flight"),
    "o.between.hint": ("orquestração entre a 1ª requisição e a última resposta",
                       "orchestration between the first request and the last response"),
    "o.tail.hint": ("da última resposta ao fim do processo", "from the last response to process exit"),
    "o.orchestration.hint": ("parede − espera pelo modelo", "wall time − model wait"),
    "o.cpu.hint.tree": ("usage_usec do cgroup: toda a árvore de processos",
                        "the cgroup's usage_usec: the whole process tree"),
    "o.cpu.hint.wait4": ("usuário + sistema do processo e dos descendentes que ele esperou (wait4)",
                         "user + system of the process and the descendants it waited for (wait4)"),
    "o.memory": ("Pico de memória", "Peak memory"),
    "o.memory.hint.cgroup": ("memory.peak do cgroup: a árvore de processos inteira",
                             "the cgroup's memory.peak: the whole process tree"),
    "o.memory.hint.rusage": ("RSS do maior processo da árvore, não a soma: favorece o MHL, cujo modelo roda num "
                             "processo de extensão, e não se compara com rodadas com cgroup",
                             "RSS of the largest process in the tree, not the sum: it favors MHL, whose model "
                             "runs in an extension process, and is not comparable with cgroup runs"),
    "o.memory.none_h": ("A memória não foi medida nesta rodada (<code>config.memory_method</code> = "
                        "<code>none</code>: Linux sem cgroup), então a tabela não traz pico de memória.",
                        "Memory was not measured in this run (<code>config.memory_method</code> = "
                        "<code>none</code>: Linux without a cgroup), so the table has no peak memory."),
    "o.memory.missing_h": ("A memória não foi registrada nesta rodada, então a tabela não traz pico de memória.",
                           "Memory was not recorded in this run, so the table has no peak memory."),
    "o.overlap": ("Sobreposição dos ramos", "Branch overlap"),
    "o.overlap.hint": ("interseção das chamadas Domain e Intent ÷ a mais curta",
                       "overlap of the Domain and Intent calls ÷ the shorter one"),
    "o.correct": ("Rótulos corretos", "Correct labels"),
    "o.correct.hint": ("o modelo simulado devolve o rótulo esperado: menos de 100% é defeito de encanamento",
                       "the simulated model returns the expected label: below 100% is a plumbing defect"),
    "o.errors": ("Execuções com erro", "Failed runs"),
    # scaling
    "sc.title": ("Custo por passo", "Cost per step"),
    "sc.lede_h": ("Uma cadeia de K passos sequenciais roda com K = {steps}, em dois tipos: passos que só atualizam o "
                  "estado (o custo do motor e do checkpoint de cada passo) e passos que fazem uma chamada ao modelo "
                  "simulado, sem latência (soma o caminho até o modelo). A reta ajustada por mínimos quadrados "
                  "separa o custo fixo da execução (intercepto) do custo marginal de cada passo (inclinação), com "
                  "IC 95% por bootstrap.",
                  "A chain of K sequential steps runs with K = {steps}, in two kinds: steps that only update the "
                  "state (the cost of the engine and of each step's checkpoint) and steps that make one call to "
                  "the simulated model, with no latency (adding the path to the model). A least-squares line "
                  "separates the fixed cost of a run (intercept) from the marginal cost of each step (slope), with "
                  "bootstrap 95% CIs."),
    "sc.note": ("Escalas verticais independentes por painel. Pontos claros são execuções; a linha liga as medianas.",
                "Each panel has its own vertical scale. Faint dots are runs; the line joins the medians."),
    "sc.table": ("Medições por tamanho da cadeia", "Measurements by chain length"),
    "sc.head": ("Cadeia (mediana, p25–p75 · p95)", "Chain (median, p25–p75 · p95)"),
    "sc.step1": ("{n} passo", "{n} step"),
    "sc.steps": ("{n} passos", "{n} steps"),
    "sc.intercept": ("Custo fixo", "Fixed cost"),
    "sc.slope": ("Custo por passo", "Cost per step"),
    "sc.intercept.hint": ("intercepto da reta", "fitted intercept"),
    "sc.slope.hint": ("inclinação da reta", "fitted slope"),
    # resume
    "r.title": ("Retomada após falha", "Recovery after failure"),
    "r.lede_h": ("Uma execução falha de propósito e é retomada em um processo novo, a partir do estado persistido. "
                 "A falha é injetada {where}. Uma chamada repetida é uma chamada que a retomada refaz embora o "
                 "processo anterior já tivesse a resposta: em produção, custo e latência pagos duas vezes. O modelo "
                 "é o simulado, com {latency} de latência.",
                 "A run fails on purpose and is resumed in a fresh process from its persisted state. The failure "
                 "is injected {where}. A repeated call is one the resumed process makes again although the "
                 "previous process already had its answer: in production, cost and latency paid twice. The model "
                 "is the simulated one, with {latency} of latency."),
    "r.where_one": ("em um ponto: {list}", "at one point: {list}"),
    "r.where_many": ("em {count} pontos: {list}", "at {count} points: {list}"),
    "r.legend.call": ("chamada ao modelo", "model call"),
    "r.legend.repeated": ("chamada repetida na retomada", "call repeated on resume"),
    "r.legend.failed": ("processo falhou ou foi morto", "process failed or was killed"),
    "r.legend.done": ("processo concluiu", "process completed"),
    "r.timeline": ("Linha do tempo de uma retomada por variante, {fault}",
                   "Timeline of one resume per variant, {fault}"),
    "r.timeline.caption": ("Uma execução representativa por variante (a de retomada mediana), {fault}. Cada faixa "
                           "cinza é um processo, medido do seu início; as barras internas são as chamadas ao "
                           "modelo, por tarefa. “do cache”: o passo de domínio foi reexecutado e respondido pelo "
                           "cache, sem chamada ao modelo.",
                           "One representative run per variant (the one with the median recovery), {fault}. Each "
                           "gray track is a process, timed from its start; the bars inside are the model calls, by "
                           "task. “from cache”: the domain step ran again and the cache answered it, without a "
                           "model call."),
    "r.table": ("Medições de retomada", "Recovery measurements"),
    "r.variant": ("Variante", "Variant"),
    "r.calls": ("Chamadas", "Calls"),
    "r.first": ("1º processo", "first process"),
    "r.resume": ("retomada", "resume"),
    "r.repeated": ("Repetidas", "Repeated"),
    "r.steps": ("Passos executados", "Steps run"),
    "r.on_resume": ("na retomada", "on resume"),
    "r.recovery": ("Retomada", "Recovery"),
    "r.median_iqr": ("mediana, p25–p75", "median, p25–p75"),
    "r.total": ("Total", "Total"),
    "r.total.hint": ("1º processo + retomada", "first process + resume"),
    "r.correct": ("Correto", "Correct"),
    "r.note_h": ("Chamadas são médias por execução. O MHL com cache de agente reexecuta os mesmos passos que o MHL "
                 "sem cache, mas responde do cache em disco (<code>cache: {{ ttl: 10m, storage: \"disk\" }}</code>) "
                 "a chamada que já tinha sido feita.",
                 "Calls are means per run. MHL with the agent cache reruns the same steps as MHL without it, but "
                 "answers the call it had already made from the disk cache (<code>cache: {{ ttl: 10m, storage: "
                 "\"disk\" }}</code>)."),
    "r.note.lgcache_h": (" O LangGraph com cache de nó usa <code>CachePolicy</code> com <code>SqliteCache</code>, "
                         "chaveado pelo modelo e pelo prompt: um nó que roda de novo com a mesma entrada é "
                         "respondido do cache.",
                         " LangGraph with the node cache uses <code>CachePolicy</code> with <code>SqliteCache</code>, "
                         "keyed on the model and the prompt: a node that runs again with the same input is answered "
                         "from the cache."),
    "r.note.kill_h": (" Na queda por SIGKILL, o 1º processo termina com o código −9.",
                      " In the SIGKILL fault, the first process exits with code −9."),
    # quality
    "q.title": ("Qualidade com o modelo real", "Accuracy with the live model"),
    "q.lede_h": ("As duas classificações rodam com {model} em frases do MASSIVE {locale}, estratificadas por "
                 "intenção. O gateway envia ao modelo a mesma requisição para os dois orquestradores, então uma "
                 "diferença de acurácia vem do não-determinismo do modelo ou de uma falha de encanamento, não do "
                 "prompt. Intervalos de Wilson a 95%.",
                 "Both classifications run with {model} on MASSIVE {locale} utterances, stratified by intent. The "
                 "gateway sends the model the same request for both orchestrators, so a difference in accuracy comes "
                 "from the model's nondeterminism or a plumbing failure, not from the prompt. 95% Wilson "
                 "intervals."),
    "q.version": (" (versão {v})", " (version {v})"),
    "q.bedrock": (" (Amazon Bedrock, {id})", " (Amazon Bedrock, {id})"),
    "q.chart": ("Acurácia com IC 95%", "Accuracy with 95% CI"),
    "q.chart.caption": ("Acurácia por tarefa; a barra é o IC 95%.", "Accuracy by task; the bar is the 95% CI."),
    "q.chart.tip": ("{label} · {name}\n{p} (IC 95% {low}–{high}, n = {n})",
                    "{label} · {name}\n{p} (95% CI {low}–{high}, n = {n})"),
    "q.table": ("Resultados de classificação", "Classification results"),
    "q.answered": ("Respondidas", "Answered"),
    "q.tokens": ("Tokens", "Tokens"),
    "q.tokens.hint": ("entrada / saída por execução", "input / output per run"),
    "q.api": ("Latência da API", "API latency"),
    "q.api.hint": ("por chamada", "per call"),
    "q.wall": ("Tempo de parede", "Wall time"),
    "q.share": ("Fração no modelo", "Share in the model"),
    "q.paired_h": ("Pares em que os dois responderam: {n}. Só o {a} acertou os dois rótulos em {oa}; só o {b}, em "
                   "{ob}. McNemar exato: p = {p}. Mesmo par de rótulos: {agree}.",
                   "Pairs where both answered: {n}. Only {a} got both labels right in {oa}; only {b}, in {ob}. "
                   "Exact McNemar test: p = {p}. Same pair of labels: {agree}."),
    "q.cmp.title": ("Comparação pareada {a} − {b}", "Paired comparison {a} − {b}"),
    "q.cmp.table": ("Diferença pareada de acurácia", "Paired accuracy difference"),
    "q.cmp.task": ("Tarefa", "Task"),
    "q.cmp.pairs": ("Pares", "Pairs"),
    "q.cmp.diff": ("Diferença", "Difference"),
    "q.cmp.diff.hint": ("pontos percentuais, IC 90%", "percentage points, 90% CI"),
    "q.cmp.mcnemar": ("McNemar", "McNemar"),
    "q.cmp.mcnemar.hint": ("p exato", "exact p"),
    "q.cmp.discordant": ("só um acerta: {a} × {b}", "only one right: {a} × {b}"),
    "q.cmp.verdict": ("Veredito", "Verdict"),
    "q.cmp.verdict.hint": ("margem ±{m} pp", "±{m} pp margin"),
    "q.cmp.agree": ("Concordância", "Agreement"),
    "q.cmp.agree.hint": ("mesmo rótulo", "same label"),
    "q.cmp.kappa": ("κ de Cohen", "Cohen's κ"),
    "q.cmp.note_h": ("A diferença é a acurácia do {a} menos a do {b} nas mesmas frases; o IC 90% vem de um bootstrap "
                     "que reamostra frases inteiras, com as duas respostas juntas. Equivalentes: o intervalo inteiro "
                     "fica dentro de ±{m} pp (TOST a 5%). Fora disso, o resultado é inconclusivo, não uma diferença, "
                     "salvo quando o McNemar e o intervalo excluem 0 juntos. Concordância e κ comparam os rótulos "
                     "que os dois devolveram, certos ou não.",
                     "The difference is {a}'s accuracy minus {b}'s on the same utterances; the 90% CI comes from a "
                     "bootstrap that resamples whole utterances, both answers together. Equivalent: the whole "
                     "interval lies within ±{m} pp (TOST at 5%). Otherwise the result is inconclusive, not a "
                     "difference, unless McNemar and the interval both exclude 0. Agreement and κ compare the labels "
                     "the two returned, right or wrong."),
    "q.cmp.note_nomargin_h": ("A diferença é a acurácia do {a} menos a do {b} nas mesmas frases; o IC 90% vem de um "
                              "bootstrap que reamostra frases inteiras. Esta rodada não registrou uma margem de "
                              "equivalência (<code>config.equivalence_margin_pp</code>), então a tabela não traz "
                              "veredito. Concordância e κ comparam os rótulos que os dois devolveram, certos ou não.",
                              "The difference is {a}'s accuracy minus {b}'s on the same utterances; the 90% CI "
                              "comes from a bootstrap that resamples whole utterances. This run recorded no "
                              "equivalence margin (<code>config.equivalence_margin_pp</code>), so the table has no "
                              "verdict. Agreement and κ compare the labels the two returned, right or wrong."),
    "q.misses": ("Frases com algum erro ({n})", "Utterances with any error ({n})"),
    "q.misses.table": ("Frases com algum erro de classificação", "Utterances with any classification error"),
    "q.utterance": ("Frase", "Utterance ({locale})"),
    "q.expected": ("Esperado", "Expected"),
    "q.failed_run": ("execução com erro", "failed run"),
    # errors
    "e.summary": ("{n} execução(ões) com erro", "{n} failed run(s)"),
    # code
    "code.title": ("Código do workflow", "Workflow code"),
    "code.lede.many_h": ("O mesmo workflow de classificação em cada motor, em linhas de código (sem linhas vazias e "
                         "comentários): {parts}. O MHL declara o acesso ao modelo (<code>extension model</code>) e o "
                         "pacote <code>mhl.model.google</code> faz a chamada; os outros escrevem a chamada HTTP à "
                         "mão, com o cliente da própria plataforma.",
                         "The same classification workflow in each engine, in lines of code (excluding blank lines and "
                         "comments): {parts}. MHL declares the model access (<code>extension model</code>) and the "
                         "<code>mhl.model.google</code> package makes the call; the others write the HTTP call by "
                         "hand, with their platform's own client."),
    "code.lede_h": ("O mesmo workflow de classificação nos dois orquestradores: {mh} linhas de código em MHL e {py} "
                    "em Python com LangGraph (sem linhas vazias e comentários). O MHL declara o acesso ao modelo "
                    "(<code>extension model</code>) e o pacote <code>mhl.model.google</code> faz a chamada; o lado "
                    "LangGraph escreve a chamada HTTP à mão, com <code>urllib</code>, sem o ChatModel do LangChain.",
                    "The same classification workflow in both orchestrators: {mh} lines of code in MHL and {py} in "
                    "Python with LangGraph (excluding blank lines and comments). MHL declares the model access "
                    "(<code>extension model</code>) and the <code>mhl.model.google</code> package makes the call; "
                    "the LangGraph side writes the HTTP call by hand, with <code>urllib</code>, without LangChain's "
                    "ChatModel."),
    # method
    "m.title": ("Método", "Methodology"),
    "m.suites": ("Suítes", "Suites"),
    "m.seed": ("Semente / locale", "Seed / locale"),
    "m.seed.value": ("{seed} / {locale} (partição {partition})", "{seed} / {locale} ({partition} split)"),
    "m.archive": ("SHA-256 do arquivo do dataset", "Dataset archive SHA-256"),
    "m.locale_sha": ("SHA-256 do arquivo do locale", "Locale file SHA-256"),
    "m.overhead": ("Overhead", "Overhead"),
    "m.overhead.value": ("{runs} execuções por orquestrador, modelo simulado com {latency}",
                         "{runs} runs per orchestrator, simulated model with {latency}"),
    "m.scaling": ("Custo por passo", "Cost per step"),
    "m.scaling.value": ("K = {steps}; {reps} repetição(ões) por célula", "K = {steps}; {reps} repetition(s) per cell"),
    "m.resume": ("Retomada", "Recovery"),
    "m.resume.value": ("{reps} repetição(ões) por ponto de falha e variante; falhas: {faults}",
                       "{reps} repetition(s) per failure point and variant; faults: {faults}"),
    "m.quality": ("Qualidade", "Accuracy"),
    "m.quality.value": ("até {cases} frases, teto de {cap} chamadas; {made} feitas",
                        "up to {cases} utterances, a cap of {cap} calls; {made} made"),
    "m.margin": ("Margem de equivalência", "Equivalence margin"),
    "m.margin.value": ("±{m} pp (TOST, IC 90%)", "±{m} pp (TOST, 90% CI)"),
    "m.variants": ("Variantes", "Variants"),
    "m.warmup": ("Aquecimento", "Warm-up"),
    "m.warmup.value": ("{n} execução(ões) descartada(s) por orquestrador", "{n} discarded run(s) per orchestrator"),
    "m.order": ("Ordem", "Order"),
    "m.order.shuffle": ("blocos sorteados (shuffle, semente {seed})", "shuffled blocks (shuffle, seed {seed})"),
    "m.order.rotate": ("alternância fixa (rotate)", "fixed rotation (rotate)"),
    "m.order.legacy": ("alternância fixa (rotate; rodada anterior a config.order)",
                       "fixed rotation (rotate; run predates config.order)"),
    "m.memory": ("Memória e CPU", "Memory and CPU"),
    "m.memory.cgroup": ("cgroup v2: pico de memória e CPU da árvore de processos inteira",
                        "cgroup v2: peak memory and CPU of the whole process tree"),
    "m.memory.rusage": ("rusage: CPU do processo e dos descendentes esperados (wait4); memória do maior processo",
                        "rusage: CPU of the process and the descendants it waited for (wait4); memory of the "
                        "largest process"),
    "m.memory.none": ("CPU por wait4; memória não medida", "CPU from wait4; memory not measured"),
    "m.calibration": ("Calibração do lançador", "Launcher calibration"),
    "m.calibration.value": ("{launcher} por partida ({plain} sem o lançador; mediana de {n} partidas de /bin/true)",
                            "{launcher} per start ({plain} without the launcher; median of {n} starts of /bin/true)"),
    "m.calibration.missing": ("não calibrado", "not calibrated"),
    "m.affinity": ("Afinidade de CPU", "CPU affinity"),
    "m.affinity.value": ("harness e gateway: {h} · orquestradores: {w}", "harness and gateway: {h} · orchestrators: {w}"),
    "m.affinity.none": ("sem fixação", "not pinned"),
    "m.affinity.any": ("qualquer CPU", "any CPU"),
    "m.load": ("Carga da máquina (1 min)", "Machine load (1 min)"),
    "m.load.start": ("início de {suite}", "{suite} start"),
    "m.load.end": ("fim", "end"),
    "m.duration": ("Duração", "Duration"),
    "m.interrupted": (" (interrompida)", " (interrupted)"),
    "m.extension": ("Extensão do modelo", "Model extension"),
    "m.official": ("Lista oficial de extensões", "Official extension list"),
    "m.provenance": ("Origem do binário", "Binary provenance"),
    "m.packages": ("Pacotes Python", "Python packages"),
    "m.packages.value": ("{n} pacotes · sha256 {sha}", "{n} packages · sha256 {sha}"),
    "m.machine": ("Máquina", "Machine"),
    "m.cores": ("{n} núcleos", "{n} cores"),
    "m.cpu_details": ("CPU (lscpu)", "CPU (lscpu)"),
    "m.ram": ("Memória", "Memory"),
    "m.ram.value": ("{total} de RAM", "{total} of RAM"),
    "m.ram.swap": (", {swap} de swap", ", {swap} of swap"),
    "m.kernel": ("Kernel", "Kernel"),
    "m.workfs": ("Diretório de trabalho", "Working directory"),
    "m.workfs.value": ("sistema de arquivos {fs}", "{fs} filesystem"),
    "m.commit": ("Commit do repositório", "Repository commit"),
    "m.measured": ("Como cada execução é medida", "How each run is measured"),
    "m.fresh_h": ("Cada execução roda em um processo novo e em um diretório temporário novo{fs}. Entre execuções "
                  "ficam o cache do sistema operacional (o aquecimento o deixa quente para todos) e o que cada motor "
                  "guarda fora desse diretório, como numa instalação de verdade: o bytecode compilado do Python, a "
                  "pasta pessoal do CrewAI e, a partir do MHL 3.10, o cache do usuário do MHL (as extensões já "
                  "verificadas; desde a 3.11, também os programas já lidos).",
                  "Each run starts in a fresh process and a fresh temporary directory{fs}. Between runs, the operating "
                  "system's cache remains (the warm-up leaves it warm for all), and so does what each engine keeps "
                  "outside that directory, as in a real installation: Python's compiled bytecode, CrewAI's home "
                  "folder and, from MHL 3.10 on, MHL's user cache (the extensions already verified; since 3.11, the "
                  "programs already read too)."),
    "m.fresh.fs_h": (" (sistema de arquivos <code>{fs}</code>)", " (filesystem: <code>{fs}</code>)"),
    "m.gateway_h": ("Os workflows chamam um gateway local no lugar da API do modelo. Ele registra quando cada "
                    "requisição chega e quando a resposta sai, no mesmo relógio do processo que lança o workflow. "
                    "Daí vêm a <em>partida</em> (início do processo → 1ª requisição), a <em>espera pelo modelo</em> "
                    "(tempo com ao menos uma chamada em aberto), o <em>encerramento</em> (última resposta → fim do "
                    "processo) e a <em>orquestração</em> (parede − espera pelo modelo).",
                    "The workflows call a local gateway instead of the model's API. It records when each request "
                    "arrives and when its response leaves, on the same clock as the process that launches the "
                    "workflow. That gives <em>startup</em> (process start → first request), <em>model wait</em> "
                    "(time with at least one call in flight), <em>shutdown</em> (last response → process exit) and "
                    "<em>orchestration</em> (wall time − model wait)."),
    "m.cpu.cgroup_h": ("Cada execução roda num cgroup v2 próprio. A memória é o <code>memory.peak</code> do cgroup, "
                       "isto é, o pico da árvore de processos inteira: o orquestrador, a extensão do MHL e qualquer "
                       "outro filho. A CPU é o <code>usage_usec</code> do cgroup, que conta todo processo da árvore, "
                       "mesmo os que ninguém esperou. {cache}",
                       "Each run gets a cgroup v2 of its own. Memory is the cgroup's <code>memory.peak</code>, the "
                       "peak of the whole process tree: the orchestrator, MHL's extension and any other child. CPU "
                       "is the cgroup's <code>usage_usec</code>, which counts every process in the tree, even those "
                       "nobody waited for. {cache}"),
    "m.cpu.cgroup.cache_h": ("O kernel cobra uma página de arquivo do cgroup que a leu primeiro. O executável e as "
                             "bibliotecas já estão em cache desde o aquecimento, então quase não entram na conta: o "
                             "número é a memória que cada execução acrescenta à máquina, menor que o RSS do processo, "
                             "e a diferença é maior para quem mapeia muito código compilado, como o .NET com "
                             "ReadyToRun.",
                             "The kernel charges a file page to the cgroup that read it first. The executable and its "
                             "libraries have been in the cache since the warm-up, so they barely count: the number is "
                             "the memory each run adds to the machine, less than the process's RSS, and the gap is "
                             "wider for whatever maps a lot of compiled code, such as .NET with ReadyToRun."),
    "m.cpu.rusage_h": ("Sem cgroup, a CPU vem de <code>wait4</code>: o processo e os descendentes que ele esperou (o "
                       "processo da extensão do MHL incluído). A memória é o pico do maior processo da árvore, sem "
                       "somar os demais. Essa medida favorece o MHL, que roda o modelo num processo de extensão à "
                       "parte, e não se compara com a de uma rodada com cgroup.",
                       "Without a cgroup, CPU comes from <code>wait4</code>: the process and the descendants it "
                       "waited for (MHL's extension process included). Memory is the peak of the largest process in "
                       "the tree, without adding the others. That measure favors MHL, which runs the model in a "
                       "separate extension process, and is not comparable with a cgroup run."),
    "m.cpu.none_h": ("Sem cgroup, a CPU vem de <code>wait4</code>: o processo e os descendentes que ele esperou. A "
                     "memória não foi medida: no Linux, o kernel preserva o pico de RSS de um processo através do "
                     "<code>exec</code>, e todo workflow nasce de um fork do harness, então o <code>ru_maxrss</code> "
                     "seria o pico do próprio harness.",
                     "Without a cgroup, CPU comes from <code>wait4</code>: the process and the descendants it "
                     "waited for. Memory was not measured: on Linux the kernel keeps a process's peak RSS across "
                     "<code>exec</code>, and every workflow is forked from the harness, so <code>ru_maxrss</code> "
                     "would be the harness's own peak."),
    "m.calibration_h": ("Um lançador <code>sh</code> escreve o próprio pid no cgroup e faz <code>exec</code> do "
                        "workflow. O custo dele entra no tempo de parede de todos os orquestradores igualmente: "
                        "{launcher} por execução, medido em <code>/bin/true</code> ({n} amostras).{missed}",
                        "A <code>sh</code> launcher writes its own pid into the cgroup and <code>exec</code>s the "
                        "workflow. Its cost lands equally on every orchestrator's wall time: {launcher} per run, "
                        "measured on <code>/bin/true</code> ({n} samples).{missed}"),
    "m.calibration.missed": (" As amostras foram coladas uma na outra, e por isso não viram o atraso descrito na "
                             "ressalva das conclusões.",
                             " The samples ran back to back, so they missed the delay the caveat in the findings "
                             "describes."),
    "m.calibration_missing_h": ("O custo do lançador do cgroup não foi calibrado nesta rodada.",
                                "The cgroup launcher's cost was not calibrated in this run."),
    "m.order.shuffle_h": ("As execuções formam blocos: cada bloco é um caso (ou uma célula de <code>scaling</code>) "
                          "e uma repetição, com uma execução de cada variante. A ordem das variantes dentro de cada "
                          "bloco e a ordem dos blocos são sorteadas com a semente {seed}, por suíte, e as suítes rodam "
                          "uma depois da outra. Assim, nem a posição dentro do bloco nem uma deriva da máquina ao "
                          "longo do tempo se alinham com um orquestrador.",
                          "Runs form blocks: each block is one case (or one <code>scaling</code> cell) and one "
                          "repetition, with one run of each variant. The order of the variants inside each block and "
                          "the order of the blocks are drawn with seed {seed}, per suite, and the suites run one "
                          "after the other. So neither the position inside a block nor a drift of the machine over "
                          "time lines up with one orchestrator."),
    "m.order.rotate_h": ("A ordem dos orquestradores gira a cada execução, para que nenhum rode sempre primeiro.",
                         "The order of the orchestrators rotates on every run, so that none always runs first."),
    "m.affinity_h": ("O harness e o gateway rodam nas CPUs {h}; os orquestradores, nas CPUs {w} "
                     "(<code>taskset</code>).",
                     "The harness and the gateway run on CPUs {h}; the orchestrators, on CPUs {w} "
                     "(<code>taskset</code>)."),
    "m.affinity.none_h": ("Sem fixação de CPU: harness, gateway e orquestradores dividem as mesmas CPUs.",
                          "No CPU pinning: harness, gateway and orchestrators share the same CPUs."),
    "m.warmup_h": ("As execuções de aquecimento ({n} por orquestrador), que cobrem a classificação e as cadeias, "
                   "são descartadas.",
                   "Warm-up runs ({n} per orchestrator), covering the classification and the chains, are "
                   "discarded."),
    "m.retries_h": ("Com o modelo real, o gateway retenta erros transitórios da API (408, 429, 5xx, rede) até 5 vezes, em "
                    "até 50 s por chamada. Esse tempo conta como espera pelo modelo; uma falha que persiste é contada "
                    "como erro da API, não do orquestrador.",
                    "With the live model, the gateway retries transient API errors (408, 429, 5xx, network) up to 5 "
                    "times, within 50 s per call. That time counts as model wait; a failure that persists counts "
                    "as an API error, not an orchestrator's."),
    "m.checkpoints_h": ("Checkpoints ligados nos dois: o MHL grava um checkpoint em disco por passo (o padrão); o "
                        "LangGraph usa SQLite com <code>durability=\"sync\"</code>.",
                        "Checkpoints on in both: MHL writes one checkpoint to disk per step (its default); LangGraph "
                        "uses SQLite with <code>durability=\"sync\"</code>."),
    "m.checkpoints.normal_h": (
        "Checkpoints ligados nos dois, com a mesma garantia: sobrevivem à queda do processo, não à do sistema "
        "operacional. O MHL grava um checkpoint por passo num arquivo e o renomeia, sem fsync (o padrão dele); o "
        "LangGraph usa SQLite em WAL com <code>durability=\"sync\"</code> e <code>synchronous=NORMAL</code>, "
        "que também não faz fsync a cada commit.",
        "Checkpoints on in both, with the same guarantee: they survive a crash of the process, not of the "
        "operating system. MHL writes one checkpoint per step to a file and renames it, without fsync (its "
        "default); LangGraph uses SQLite in WAL mode with <code>durability=\"sync\"</code> and "
        "<code>synchronous=NORMAL</code>, which does not fsync each commit either."),
    "m.checkpoints.full_h": (
        "Checkpoints ligados nos dois, com garantias diferentes: o MHL grava um checkpoint por passo num arquivo e "
        "o renomeia, sem fsync; o LangGraph usa SQLite com <code>durability=\"sync\"</code> e o "
        "<code>synchronous</code> padrão (FULL), que faz fsync a cada commit e sobrevive também à queda do sistema "
        "operacional.",
        "Checkpoints on in both, with different guarantees: MHL writes one checkpoint per step to a file and "
        "renames it, without fsync; LangGraph uses SQLite with <code>durability=\"sync\"</code> and the default "
        "<code>synchronous</code> (FULL), which fsyncs each commit and also survives a crash of the operating "
        "system."),
    "m.checkpoints.many_h": (
        "Checkpoints ligados em todos os motores. O MHL grava um por passo num arquivo e o renomeia, sem fsync. O "
        "LangGraph e o Python puro usam SQLite em WAL com <code>synchronous={sync}</code>; no LangGraph, com "
        "<code>durability=\"sync\"</code>. O Agent Framework grava um JSON por superstep "
        "(<code>FileSystemJsonCheckpointStore</code>), também sem fsync.",
        "Checkpoints on in every engine. MHL writes one per step to a file and renames it, without fsync. LangGraph "
        "and plain Python use SQLite in WAL mode with <code>synchronous={sync}</code>; LangGraph with "
        "<code>durability=\"sync\"</code>. Agent Framework writes one JSON per superstep "
        "(<code>FileSystemJsonCheckpointStore</code>), without fsync either."),
    "m.engine.crewai_h": (
        "<strong>CrewAI</strong> roda o workflow como um Flow, a API de orquestração dele, e não como um Crew de "
        "agentes: dois métodos <code>@start</code> em paralelo e um <code>@listen(and_(…))</code>. O checkpoint é o "
        "nativo (<code>CheckpointConfig</code>, com os padrões): um JSON por método concluído, gravado num arquivo "
        "temporário e renomeado, sem fsync. O <code>@persist</code>, que guarda só o estado, não retomaria de onde "
        "parou. A telemetria, o tracing e os painéis no terminal, ligados por padrão, foram desligados. A memória "
        "que todo Flow cria sozinho ficou: este workflow não a usa, mas carregar o banco vetorial dela (LanceDB) "
        "entra na partida, e a versão 1.15.54 não tem opção pública para desligá-la. Num teste à parte, num Mac com "
        "M4, um atributo interno que a desliga baixou a orquestração de 1.061 para 642 ms. Ele usa o "
        "mesmo interpretador dos outros motores em Python, num ambiente próprio, porque exige <code>mcp&lt;2</code>: "
        "o servidor MCP é o do LangGraph com o Flow no lugar do grafo e a versão 1 do SDK.",
        "<strong>CrewAI</strong> runs the workflow as a Flow, its orchestration API, not as a Crew of agents: two "
        "<code>@start</code> methods in parallel and one <code>@listen(and_(…))</code>. Checkpoints are its own "
        "(<code>CheckpointConfig</code> with its defaults): one JSON per finished method, written to a temporary "
        "file and renamed, without fsync. <code>@persist</code>, which keeps only the state, would not resume where "
        "the run stopped. Telemetry, tracing and the console panels, on by default, were turned off. The memory "
        "every Flow creates on its own stayed: this workflow does not use it, but loading its vector database "
        "(LanceDB) is part of the startup, and version 1.15.54 has no public option to turn it off. In a separate "
        "test, on an M4 Mac, an internal attribute that turns it off took orchestration from 1,061 to 642 ms. It uses the "
        "same interpreter as the other Python engines, in an environment of its own because it requires "
        "<code>mcp&lt;2</code>: its MCP server is LangGraph's with the Flow in place of the graph and version 1 of "
        "the SDK."),
    "m.engine.python_h": (
        "<strong>Python puro</strong> não é um concorrente, é o piso do lado Python: o mesmo workflow feito à mão, com "
        "threads e SQLite, o mesmo interpretador e a mesma chamada HTTP do LangGraph. A distância entre os dois é o "
        "custo do framework; o que sobra é o do CPython. O servidor MCP dele é o do LangGraph, sem o grafo.",
        "<strong>Plain Python</strong> is not a competitor but the floor on the Python side: the same workflow by "
        "hand, with threads and SQLite, the same interpreter and the same HTTP call as LangGraph. The distance "
        "between the two is the framework's cost; the rest is CPython's. Its MCP server is LangGraph's, without the "
        "graph."),
    "m.engine.agent-framework_h": (
        "<strong>Agent Framework</strong> é o Microsoft Agent Framework para .NET, publicado self-contained com "
        "ReadyToRun. O <code>WorkflowBuilder</code> exige um executor inicial, que aqui só repassa a entrada: um "
        "superstep a mais. A junção usa arestas diretas, e não <code>AddFanInBarrierEdge</code>: na versão 1.29.0, o "
        "checkpoint gravado logo depois da barreira não retoma. O servidor usa o SDK oficial do MCP para C# no "
        "Kestrel, num processo só, e responde por SSE. O JIT ainda otimiza o código quente durante a medida: com "
        "poucas requisições, a CPU por requisição do servidor inclui esse trabalho.",
        "<strong>Agent Framework</strong> is Microsoft Agent Framework for .NET, published self-contained with "
        "ReadyToRun. <code>WorkflowBuilder</code> requires one start executor, which here only passes the input on: "
        "one more superstep. The join uses direct edges rather than <code>AddFanInBarrierEdge</code>: in version "
        "1.29.0, a checkpoint written right after the barrier does not resume. The server uses the official MCP SDK "
        "for C# on Kestrel, in a single process, and answers over SSE. The JIT still optimizes hot code during the "
        "measurement: with few requests, the server's CPU per request includes that work."),
    "m.engine.agent-framework-aot_h": (
        "<strong>Agent Framework AOT</strong> é o mesmo código compilado para nativo (NativeAOT), sem JIT. É uma opção "
        "de publicação, não o padrão do .NET: exige que todas as dependências sejam compatíveis e, na versão 1.29.0, "
        "só funciona com checkpoint se o grafo não usar a barreira de junção.",
        "<strong>Agent Framework AOT</strong> is the same code compiled to native (NativeAOT), without a JIT. It is a "
        "publishing option, not .NET's default: every dependency must be compatible and, in version 1.29.0, it only "
        "works with checkpoints when the graph avoids the fan-in barrier."),
    "m.limit.author.many_h": ("O benchmark foi escrito e rodado pelo autor do MHL, inclusive os outros motores. Correções "
                              "são bem-vindas por issue.",
                              "The benchmark was written and run by the author of MHL, the other engines included. "
                              "Corrections are welcome as issues."),
    "m.limit.fsync_h": (
        "Nesta rodada o LangGraph faz fsync a cada checkpoint e o MHL não: o custo por passo do LangGraph inclui "
        "essa sincronização, que num disco de rede (EBS) domina a medida. No macOS o fsync não força a gravação "
        "no disco, então lá a diferença quase não aparece.",
        "In this run LangGraph fsyncs every checkpoint and MHL does not: LangGraph's per-step cost includes that "
        "sync, which dominates the measure on a network disk (EBS). On macOS fsync does not force the write to "
        "the disk, so the difference barely shows there."),
    "m.faults_h": ("Falhas injetadas na suíte <code>resume</code>:", "Faults injected by the <code>resume</code> suite:"),
    "m.variants_h": ("Variantes comparadas na retomada: {list}. A retomada roda em um processo novo, a partir do "
                     "estado salvo; uma chamada é repetida quando a retomada refaz uma chamada que o processo anterior "
                     "já tinha respondido.",
                     "Variants compared on resume: {list}. The resume runs in a fresh process from the saved state; "
                     "a call is repeated when the resume makes again a call the previous process already had an "
                     "answer for."),
    "m.equivalence_h": ("A diferença de acurácia entre os orquestradores é pareada: o intervalo de 90% vem de um "
                        "bootstrap que reamostra frases, com as duas respostas de cada frase juntas. Se o intervalo "
                        "inteiro fica dentro de (−{m}, +{m}) pp, os dois são equivalentes em acurácia (TOST a 5%). Se "
                        "não fica, o resultado é inconclusivo, não uma diferença. A margem, δ = {m} pontos "
                        "percentuais, foi fixada antes das rodadas publicadas.",
                        "The accuracy difference between the orchestrators is paired: the 90% interval comes from a "
                        "bootstrap that resamples utterances, with both answers of each utterance together. If the "
                        "whole interval lies inside (−{m}, +{m}) pp, the two are equivalent in accuracy (TOST at 5%). "
                        "If not, the result is inconclusive, not a difference. The margin, δ = {m} percentage "
                        "points, was fixed before the published runs."),
    "m.drift_h": ("Cada linha de <code>results.jsonl</code> traz <code>seq</code>, a ordem de execução. Uma suíte "
                  "com ao menos 8 execuções por variante termina com o ρ de Spearman entre essa ordem e a "
                  "orquestração, para verificar deriva.",
                  "Each line of <code>results.jsonl</code> carries <code>seq</code>, the run order. A suite with at "
                  "least 8 runs per variant ends with Spearman's ρ between that order and the orchestration time, "
                  "to check for drift."),
    "m.limits": ("O que estes números não dizem", "What these numbers do not say"),
    "m.limit.cold_h": ("Todas as medidas usam processos frios, como em <code>mhl run</code> ou em um job agendado. "
                       "Um servidor de longa duração paga a partida uma vez só, como <code>mhl serve</code> ou o "
                       "LangGraph dentro de uma API. Nesse cenário, desconte a linha <em>Partida</em>.",
                       "Every measurement uses cold processes, as in <code>mhl run</code> or a scheduled job. A "
                       "long-running server pays the startup once, like <code>mhl serve</code> or LangGraph inside "
                       "an API. For that setup, subtract the <em>Startup</em> row."),
    "m.limit.urllib_h": ("O lado LangGraph chama o modelo com <code>urllib</code>, sem o ChatModel do LangChain, que "
                         "acrescentaria importações e camadas. É a comparação conservadora: o LangGraph idiomático "
                         "custaria mais. O MHL usa o pacote oficial <code>mhl.model.google</code>, que roda o SDK "
                         "genai em um processo de extensão.",
                         "The LangGraph side calls the model with <code>urllib</code>, without LangChain's "
                         "ChatModel, which would add imports and layers. It is the conservative comparison: "
                         "idiomatic LangGraph would cost more. MHL uses the official <code>mhl.model.google</code> "
                         "package, which runs the genai SDK in an extension process."),
    "m.limit.gateway_h": ("O gateway padroniza a requisição. Sem ele, o <code>mhl.model.google</code> enviaria o "
                          "schema como instrução de sistema, e não como <code>responseJsonSchema</code>.",
                          "The gateway standardizes the request. Without it, <code>mhl.model.google</code> would "
                          "send the schema as a system instruction rather than as <code>responseJsonSchema</code>."),
    "m.limit.bedrock_h": (
        "Com o modelo real, o modelo é o <code>{id}</code> no Amazon Bedrock, chamado de {region}. Um "
        "perfil de inferência <code>global.</code> pode atender em outra região: o tempo da API varia com isso, a "
        "acurácia não. O gateway traduz a requisição de cada workflow para a API Converse, igual para os dois: o "
        "schema ganha <code>additionalProperties: false</code>, que o Bedrock exige, e o raciocínio do modelo fica "
        "desligado. Antes das medidas, uma chamada por schema compila a gramática da saída estruturada, fora das "
        "medidas.",
        "With the real model, the model is <code>{id}</code> on Amazon Bedrock, called from {region}. "
        "A <code>global.</code> inference profile may serve from another region: API time varies with that, "
        "accuracy does not. The gateway translates each workflow's request into the Converse API, the same for "
        "both: the schema gets <code>additionalProperties: false</code>, which Bedrock requires, and the model's "
        "thinking is off. Before the measurements, one call per schema compiles the structured output's grammar, outside "
        "the measurements."),
    "m.limit.memory_h": ("A memória só é comparável entre rodadas que usaram o mesmo método "
                         "(<code>config.memory_method</code>).{this}",
                         "Memory is only comparable between runs that used the same method "
                         "(<code>config.memory_method</code>).{this}"),
    "m.limit.memory.cgroup_h": (" Esta rodada usou <code>cgroup</code>: o pico da árvore de processos inteira.",
                                " This run used <code>cgroup</code>: the peak of the whole process tree."),
    "m.limit.memory.rusage_h": (" Esta rodada usou <code>rusage</code>: o pico do maior processo, que favorece o "
                                "MHL.",
                                " This run used <code>rusage</code>: the peak of the largest process, which favors "
                                "MHL."),
    "m.limit.memory.none_h": (" Esta rodada não mediu a memória (<code>none</code>).",
                              " This run did not measure memory (<code>none</code>)."),
    "m.limit.kill_h": ("Na queda por SIGKILL, o MHL refaz o grupo paralelo inteiro, a menos que o cache de agente "
                       "esteja ligado: o progresso de um grupo só é gravado quando a execução para de forma "
                       "ordenada. O LangGraph grava a escrita de cada nó ao terminar e não refaz o ramo concluído.",
                       "On a SIGKILL crash, MHL reruns the whole parallel group unless the agent cache is on: a "
                       "group's progress is only saved when the run stops in an orderly way. LangGraph saves each "
                       "node's write as it finishes and does not rerun the completed branch."),
    "m.limit.kill.data_h": ("Na queda por SIGKILL, as chamadas repetidas por retomada foram: {parts}.",
                            "On a SIGKILL crash, the calls repeated per resume were: {parts}."),
    "m.limit.machine_h": ("Os números valem para uma máquina e um momento{where}. Diferenças dentro dos intervalos "
                          "mostrados não devem ser lidas como reais.",
                          "The numbers hold for one machine at one moment{where}. Differences within the intervals "
                          "shown should not be read as real."),
    "m.limit.machine.ec2_h": (": uma instância {type}", ": one {type} instance"),
    "m.limit.machine.cpus_h": (", com o harness e os orquestradores em CPUs separadas",
                               ", with the harness and the orchestrators on separate CPUs"),
    "m.limit.author_h": ("O benchmark foi escrito e rodado pelo autor do MHL, inclusive o lado LangGraph. Correções "
                         "são bem-vindas por issue.",
                         "The benchmark was written and run by the author of MHL, the LangGraph side included. "
                         "Corrections are welcome as issues."),
    "m.dirty_h": ("O binário MHL desta rodada foi compilado com alterações locais (<code>{v}</code>).",
                  "The MHL binary for this run was built with local changes (<code>{v}</code>)."),
    "m.untagged_h": ("O binário MHL desta rodada não é uma release: foi compilado a partir de <code>{v}</code>.",
                     "The MHL binary for this run is not a release: it was built from <code>{v}</code>."),
    "m.release_h": ("O binário MHL desta rodada é o da release <code>{release}</code>, conferido contra o "
                    "<code>checksums.txt</code> dela.",
                    "The MHL binary for this run is release <code>{release}</code>'s, checked against its "
                    "<code>checksums.txt</code>."),
    "m.data_h": ("Dados brutos: <a href=\"manifest.json\">manifest.json</a> · <a href=\"results.jsonl\">results.jsonl"
                 "</a>. Regerar esta página: <code>.venv/bin/python report.py {run}{flag}</code>.",
                 "Raw data: <a href=\"manifest.json\">manifest.json</a> · <a href=\"results.jsonl\">results.jsonl</a>. "
                 "Regenerate this page: <code>.venv/bin/python report.py {run}{flag}</code>."),
    "m.site_data_h": ("<a href=\"benchmarks/{run}/manifest.json\">Manifesto da rodada</a> · <a "
                      "href=\"benchmarks/{run}/results.jsonl\">Resultados por execução (JSONL)</a> · <a "
                      "href=\"benchmarks/{run}/{page}\">Relatório completo</a> · <a href=\"{source}\">Código e "
                      "instruções do benchmark</a>",
                      "<a href=\"benchmarks/{run}/manifest.json\">Run manifest</a> · <a "
                      "href=\"benchmarks/{run}/results.jsonl\">Per-run results (JSONL)</a> · <a "
                      "href=\"benchmarks/{run}/{page}\">Full report</a> · <a href=\"{source}\">Benchmark source and "
                      "instructions</a>"),
    "m.license_h": ("A amostra de frases vem do <a href=\"{massive}\">MASSIVE 1.1</a>, © Amazon.com Inc. ou suas "
                    "afiliadas, sob a licença <a href=\"{license}\">CC BY 4.0</a>.",
                    "The utterance sample comes from <a href=\"{massive}\">MASSIVE 1.1</a>, © Amazon.com Inc. or its "
                    "affiliates, under the <a href=\"{license}\">CC BY 4.0 license</a>."),
    # concurrency
    "cc.title": ("Concorrência: servidores MCP e processos frios", "Concurrency: MCP servers and cold processes"),
    "cc.lede_h": ("Cada orquestrador recebe N clientes ao mesmo tempo, de dois jeitos. Como servidor MCP (linha "
                  "cheia): o <code>mhl serve mcp --http</code>, ou o grafo do LangGraph atrás do SDK oficial do MCP; "
                  "cada cliente chama a ferramenta <code>Classify</code> de novo assim que a chamada anterior "
                  "responde (laço fechado). Como processos frios (linha tracejada): N execuções simultâneas de "
                  "<code>mhl run</code> ou do script do LangGraph, cada uma num processo novo, como nas outras "
                  "suítes. N = {levels}; {window} medidos por nível, depois de {warmup} de aquecimento; {reps} "
                  "repetição(ões) por nível; modelo simulado com {latency} por chamada.",
                  "Each orchestrator takes N clients at once, in two ways. As an MCP server (solid line): "
                  "<code>mhl serve mcp --http</code>, or the LangGraph graph behind the official MCP SDK; each "
                  "client calls the <code>Classify</code> tool again as soon as the previous call answers (a closed "
                  "loop). As cold processes (dashed line): N concurrent executions of <code>mhl run</code> or of "
                  "the LangGraph script, each in a fresh process, as in the other suites. N = {levels}; {window} "
                  "measured per level after {warmup} of warm-up; {reps} repetition(s) per level; simulated model "
                  "with {latency} per call."),
    "cc.lede.many_h": ("Cada motor recebe N clientes ao mesmo tempo, de dois jeitos. Como servidor MCP (linha cheia), "
                       "cada cliente chama a ferramenta <code>Classify</code> de novo assim que a chamada anterior "
                       "responde (laço fechado). Como processos frios (linha tracejada), são N execuções simultâneas, "
                       "cada uma num processo novo, como nas outras suítes. N = {levels}; {window} medidos por nível, "
                       "depois de {warmup} de aquecimento; {reps} repetição(ões) por nível; modelo simulado com "
                       "{latency} por chamada.",
                       "Each engine takes N clients at once, in two ways. As an MCP server (solid line), each client "
                       "calls the <code>Classify</code> tool again as soon as the previous call answers (a closed "
                       "loop). As cold processes (dashed line), there are N concurrent executions, each in a fresh "
                       "process, as in the other suites. N = {levels}; {window} measured per level after {warmup} of "
                       "warm-up; {reps} repetition(s) per level; simulated model with {latency} per call."),
    "cc.group.serve": ("Servidores MCP", "MCP servers"),
    "cc.group.cold": ("Processos frios", "Cold processes"),
    "cc.cold": ("{label} (processos frios)", "{label} (cold processes)"),
    "cc.throughput": ("Vazão (requisições por segundo)", "Throughput (requests per second)"),
    "cc.latency": ("Latência p95", "p95 latency"),
    "cc.memory": ("Memória (pico do nível)", "Memory (level peak)"),
    "cc.cpu": ("CPU por requisição", "CPU per request"),
    "cc.clients_axis": ("clientes simultâneos (N)", "concurrent clients (N)"),
    "cc.tip": ("{label} · N = {n} · {stat}: {value}", "{label} · N = {n} · {stat}: {value}"),
    "cc.stat.median": ("mediana das repetições", "median of the repetitions"),
    "cc.stat.p95": ("p95", "p95"),
    "cc.note": ("Escalas verticais independentes por painel; os níveis ficam a distâncias iguais no eixo horizontal. "
                "Vazão, memória e CPU são a mediana das repetições do nível; a latência junta as requisições de "
                "todas elas. A tabela traz também p50 e p99.",
                "Independent vertical scales per panel; the levels sit at equal distances on the horizontal axis. "
                "Throughput, memory and CPU are the median of the level's repetitions; latency pools the requests "
                "of all of them. The table also has p50 and p99."),
    "cc.note.many": ("Escalas verticais independentes por painel; os níveis ficam a distâncias iguais no eixo "
                     "horizontal. Vazão, memória e CPU são a mediana das repetições do nível; a orquestração, a "
                     "mediana das requisições de todas elas. A tabela traz também a latência (p50, p95 e p99).",
                     "Independent vertical scales per panel; the levels sit at equal distances on the horizontal "
                     "axis. Throughput, memory and CPU are the median of the level's repetitions; orchestration is "
                     "the median of the requests of all of them. The table also has the latency (p50, p95 and p99)."),
    "cc.stat.requests": ("mediana das requisições", "median of the requests"),
    "cc.table": ("Medições por nível de concorrência", "Measurements by concurrency level"),
    "cc.level": ("{n} clientes simultâneos", "{n} concurrent clients"),
    "cc.level1": ("1 cliente", "1 client"),
    "cc.h.variant": ("Variante", "Variant"),
    "cc.h.throughput": ("Vazão", "Throughput"),
    "cc.h.latency": ("Latência p50 · p95 · p99", "Latency p50 · p95 · p99"),
    "cc.h.orch": ("Orquestração por requisição", "Orchestration per request"),
    "cc.h.memory": ("Memória (pico)", "Memory (peak)"),
    "cc.h.cpu": ("CPU por requisição", "CPU per request"),
    "cc.h.failed": ("Falhas", "Failures"),
    "cc.rps": ("{v} req/s", "{v} req/s"),
    "cc.range": ("{low}–{high}", "{low}–{high}"),
    "cc.anon": ("anônima {v}", "anonymous {v}"),
    "cc.failed": ("{f} de {n}", "{f} of {n}"),
    "cc.memory.cgroup_h": ("Memória: o pico do cgroup do nível (<code>memory.peak</code>): o servidor inteiro (no "
                           "MHL, com a extensão do modelo; no LangGraph, com todos os processos do uvicorn), ou todos "
                           "os processos frios do nível juntos. Inclui o cache de página dos "
                           "arquivos que eles gravam; a linha <em>anônima</em> é a mediana da memória anônima "
                           "durante a janela, sem esse cache. O código dos executáveis e das bibliotecas, já em "
                           "cache antes do nível, quase não entra em nenhum dos dois números.",
                           "Memory: the level cgroup's peak (<code>memory.peak</code>): the whole server (MHL's with "
                           "the model extension; LangGraph's with every uvicorn process), or every cold process of the "
                           "level together. It includes the page cache of "
                           "the files they write; the <em>anonymous</em> line is the median anonymous memory during "
                           "the window, without that cache. The code of the executables and libraries, cached "
                           "before the level starts, barely counts in either number."),
    "cc.memory.ps_h": ("Memória: a maior soma de RSS amostrada com <code>ps</code> a cada 0,2 s (sem cgroup). Ela "
                       "conta mais de uma vez as páginas que os processos compartilham, o que pesa contra quem roda "
                       "vários processos (os processos frios e {servers}); serve para ver a "
                       "tendência, não o valor exato.",
                       "Memory: the largest RSS sum sampled with <code>ps</code> every 0.2 s (no cgroup). It counts "
                       "pages the processes share more than once, which weighs against whatever runs several "
                       "processes (the cold processes and {servers}); read it for the trend, not the exact "
                       "value."),
    "cc.servers.langgraph": ("o servidor do LangGraph", "LangGraph's server"),
    "cc.servers.python": ("os servidores em Python", "the Python servers"),
    "cc.harness_h": ("O harness (clientes e gateway) usou até {pct} de uma CPU em N = {n}. Perto de 100%, parte da "
                     "latência desse nível vem do próprio cliente, não do orquestrador.",
                     "The harness (clients and gateway) used up to {pct} of one CPU at N = {n}. Near 100%, part of "
                     "that level's latency comes from the client itself, not from the orchestrator."),
    "f.cc.servers.title": ("Servidores MCP sob carga", "MCP servers under load"),
    "f.cc.cold.title": ("Processos frios sob carga", "Cold processes under load"),
    "f.cc.modes.title": ("Servidor MCP e processos frios sob carga", "MCP server and cold processes under load"),
    "f.cc.pair": ("Com {n} clientes simultâneos, {a} atendeu {ta} req/s, com latência p95 de {pa} e {oa} de "
                  "orquestração por requisição (mediana); {b} atendeu {tb} req/s, com p95 de {pb} e {ob}. Memória "
                  "no pico: {ma} contra {mb}; CPU por requisição: {ca} contra {cb}.",
                  "With {n} concurrent clients, {a} served {ta} req/s, with a p95 latency of {pa} and {oa} of "
                  "orchestration per request (median); {b} served {tb} req/s, with a p95 of {pb} and {ob}. Peak "
                  "memory: {ma} against {mb}; CPU per request: {ca} against {cb}."),
    "f.cc.scale": (" De 1 para {n} clientes, a vazão cresceu {xa} e {xb}, respectivamente; {n}× seria a escala "
                   "perfeita de um laço fechado.",
                   " From 1 to {n} clients, throughput grew {xa} and {xb} respectively; {n}× would be a closed "
                   "loop's perfect scaling."),
    "f.cc.harness": (" O harness usou {pct} de uma CPU nesse nível: parte da latência pode vir do cliente.",
                     " The harness used {pct} of one CPU at that level: part of the latency may come from the "
                     "client."),
    "tile.cc": ("Orquestração por requisição, {n} clientes", "Orchestration per request, {n} clients"),
    "tile.cc.serve": ("Orquestração por requisição, servidor MCP, {n} clientes",
                      "Orchestration per request, MCP server, {n} clients"),
    "tile.cc.note": ("mediana sob carga, sem a espera pelo modelo", "median under load, model wait excluded"),
    "m.concurrency": ("Concorrência", "Concurrency"),
    "m.concurrency.value": ("N = {levels}; {window} medidos por nível após {warmup} de aquecimento; {reps} "
                            "repetição(ões); modelo simulado com {latency}; servidor do LangGraph com {workers} "
                            "processo(s) do uvicorn",
                            "N = {levels}; {window} measured per level after {warmup} of warm-up; {reps} "
                            "repetition(s); simulated model with {latency}; LangGraph server with {workers} uvicorn "
                            "process(es)"),
    "m.concurrency_h": (
        "Na suíte <code>concurrency</code>, cada nível sobe um servidor novo, num cgroup próprio quando há cgroup. "
        "O do MHL é o <code>mhl serve mcp --http</code>, sem <code>--state-dir</code> (sessões em memória), que roda "
        "cada execução num diretório temporário. O do LangGraph é <code>workflows/classify_langgraph_mcp.py</code>: o "
        "mesmo grafo e o mesmo checkpointer SQLite das outras suítes, atrás do SDK oficial do MCP para Python, sem "
        "sessão e com respostas JSON, sob o uvicorn com {workers} processo(s), cada um com até 256 threads para as "
        "execuções e um arquivo SQLite próprio. Os dois gravam no mesmo disco de trabalho das outras suítes. Cada "
        "cliente usa uma conexão HTTP persistente, e o <code>tools/call</code> é síncrono. Cada requisição manda "
        "prompts próprios, marcados com o número dela, para o gateway saber a que requisição cada chamada ao modelo "
        "pertence: a orquestração de uma requisição é a latência dela menos a união das suas chamadas. A vazão "
        "conta as requisições concluídas dentro da janela; a latência, as que começaram dentro dela. A CPU por "
        "requisição é a CPU do nível durante a janela dividida pelas requisições concluídas.",
        "In the <code>concurrency</code> suite, each level starts a fresh server, in a cgroup of its own when there "
        "is one. MHL's is <code>mhl serve mcp --http</code>, without <code>--state-dir</code> (sessions in memory), "
        "which runs each execution in a temporary directory. LangGraph's is "
        "<code>workflows/classify_langgraph_mcp.py</code>: the same graph and SQLite checkpointer as the other "
        "suites, behind the official MCP SDK for Python, without sessions and with JSON responses, under uvicorn "
        "with {workers} process(es), each with up to 256 threads for the executions and a SQLite file of its own. "
        "Both write to the same working disk as the other suites. Each client uses a persistent HTTP connection, "
        "and <code>tools/call</code> is synchronous. Each request sends prompts of its own, tagged with its number, "
        "so the gateway knows which request each model call belongs to: a request's orchestration time is its "
        "latency minus the union of its calls. Throughput counts the requests that finished inside the window; "
        "latency, those that started inside it. CPU per request is the level's CPU during the window divided by "
        "the requests that finished."),
    "m.concurrency.stretched_h": (
        "A janela de um nível abre depois que cada cliente termina a primeira requisição e dura {asked} ou 3 vezes a "
        "latência mediana delas, o que for maior, com a mesma regra para todos os motores. Os clientes começam "
        "juntos, e uma CPU saturada conclui as execuções em levas: uma janela menor que uma leva não mediria a "
        "vazão. A janela mais longa desta rodada teve {longest}.",
        "A level's window opens once every client has finished its first request and lasts {asked} or 3 times their "
        "median latency, whichever is longer, by the same rule for every engine. The clients start together, and a "
        "saturated CPU finishes the runs in waves: a window shorter than a wave would not measure throughput. The "
        "longest window of this run was {longest}."),
    "m.limit.cold.serve_h": ("As suítes <code>overhead</code>, <code>scaling</code>, <code>resume</code> e "
                             "<code>quality</code> usam processos frios, como em <code>mhl run</code> ou em um job "
                             "agendado. A suíte <code>concurrency</code> mede também o outro cenário, um servidor "
                             "de longa duração, que paga a partida uma vez só.",
                             "The <code>overhead</code>, <code>scaling</code>, <code>resume</code> and "
                             "<code>quality</code> suites use cold processes, as in <code>mhl run</code> or a "
                             "scheduled job. The <code>concurrency</code> suite also measures the other setup, a "
                             "long-running server, which pays the startup once."),
    "m.limit.concurrency_h": (
        "O LangGraph não traz um servidor MCP: o da suíte <code>concurrency</code> foi escrito para o benchmark com "
        "o SDK oficial do MCP e é uma implantação possível, não a do produto (a LangGraph Platform e o "
        "<code>langgraph dev</code> não foram medidos). Ele roda {workers} processo(s) do uvicorn, um por CPU dos "
        "orquestradores, porque um processo Python executa código Python numa CPU por vez (GIL); o "
        "<code>mhl serve</code> é um processo só, que usa as mesmas CPUs. É um laço fechado: a vazão é a que N "
        "clientes alcançam esperando cada resposta, não a vazão máxima sob chegada aberta. Clientes e gateway "
        "dividem a CPU do harness; a fração usada fica em cada linha (<code>harness_cpu</code>).",
        "LangGraph ships no MCP server: the <code>concurrency</code> suite's was written for the benchmark with the "
        "official MCP SDK and is one possible deployment, not the product's (LangGraph Platform and "
        "<code>langgraph dev</code> were not measured). It runs {workers} uvicorn process(es), one per orchestrator "
        "CPU, because a Python process runs Python code on one CPU at a time (the GIL); <code>mhl serve</code> is a "
        "single process using the same CPUs. It is a closed loop: throughput is what N clients reach while waiting "
        "for each answer, not the maximum throughput under open arrivals. Clients and gateway share the harness's "
        "CPU; the share used is in each row (<code>harness_cpu</code>)."),
    "nav.concurrency": ("Concorrência", "Concurrency"),
    # live: the MCP servers under concurrency with the real model
    "nav.live": ("Modelo real", "Real model"),
    "lv.title": ("Servidores MCP sob concorrência, com o modelo real",
                 "MCP servers under concurrency, with the real model"),
    "lv.lede_h": ("Os mesmos servidores MCP da suíte <code>concurrency</code>, agora com o {model} respondendo de "
                  "verdade. Cada um dos N clientes chama a ferramenta <code>Classify</code> de novo assim que a "
                  "chamada anterior responde (laço fechado), e cada chamada faz duas requisições ao modelo em "
                  "paralelo. N = {levels}; {window} medidos por nível, depois de {warmup} de aquecimento; {reps} "
                  "repetição(ões) por nível. O tempo do modelo varia de chamada para chamada e domina a latência: "
                  "o que compara os orquestradores é a orquestração, a latência de cada requisição menos o tempo "
                  "em que ela esperou o modelo.",
                  "The same MCP servers as in the <code>concurrency</code> suite, now with {model} really "
                  "answering. Each of the N clients calls the <code>Classify</code> tool again as soon as the "
                  "previous call answers (a closed loop), and each call makes two requests to the model in "
                  "parallel. N = {levels}; {window} measured per level after {warmup} of warm-up; {reps} "
                  "repetition(s) per level. The model's time varies from call to call and dominates the latency: "
                  "what compares the orchestrators is the orchestration, each request's latency minus the time "
                  "it spent waiting for the model."),
    "lv.orch": ("Orquestração por requisição (mediana)", "Orchestration per request (median)"),
    "lv.orch95": ("Orquestração por requisição (p95)", "Orchestration per request (p95)"),
    "lv.note": ("Escalas verticais independentes por painel. A vazão é a mediana das repetições do nível, e o teto "
                "dela é o modelo: N clientes dividido pelo tempo de uma requisição. A orquestração junta as "
                "requisições de todas as repetições.",
                "Independent vertical scales per panel. Throughput is the median of the level's repetitions, and "
                "its ceiling is the model: N clients divided by the time of one request. Orchestration pools the "
                "requests of all repetitions."),
    "lv.table": ("Medições por nível, com o modelo real", "Measurements by level, with the real model"),
    "lv.h.model": ("Modelo p50 · p95", "Model p50 · p95"),
    "lv.h.share": ("Orquestração na latência", "Orchestration share of latency"),
    "lv.h.faithful": ("Respostas fiéis", "Faithful answers"),
    "lv.h.correct": ("Acertos", "Correct"),
    "lv.of": ("{k} de {n}", "{k} of {n}"),
    "lv.faithful_h": ("<strong>Respostas fiéis</strong>: requisições que devolveram, nas duas tarefas, o rótulo que "
                      "o modelo deu à chamada daquela mesma requisição. Sob carga, um servidor não pode entregar a um "
                      "cliente a resposta de outro. <strong>Acertos</strong> compara com o gabarito do MASSIVE, e "
                      "mede o modelo, não o orquestrador: todos mandam a mesma requisição.",
                      "<strong>Faithful answers</strong>: requests that returned, for both tasks, the label the "
                      "model gave to that very request's call. Under load, a server must not hand one client "
                      "another's answer. <strong>Correct</strong> compares with MASSIVE's gold labels and measures "
                      "the model, not the orchestrator: they all send the same request."),
    "lv.spend_h": ("<strong>Gasto da suíte</strong>: {calls} chamadas ao modelo, {tin} tokens de entrada e {tout} "
                   "de saída (o raciocínio conta como saída){cost}; {retries} chamada(s) repetida(s) pelo SDK "
                   "depois de um erro transitório da API, tempo que entra na espera pelo modelo.",
                   "<strong>What the suite spent</strong>: {calls} model calls, {tin} input tokens and {tout} "
                   "output tokens (thinking counts as output){cost}; {retries} call(s) retried by the SDK after "
                   "a transient API error, time that counts as waiting for the model."),
    "lv.cost": (", cerca de US$ {usd}", ", about US$ {usd}"),
    "lv.budget_h": ("O teto de chamadas ao modelo (<code>--max-calls</code>) acabou antes do fim: os níveis que "
                    "faltam não rodaram, e o último pode ter menos requisições.",
                    "The model call budget (<code>--max-calls</code>) ran out before the end: the remaining levels "
                    "did not run, and the last one may have fewer requests."),
    "f.lv.title": ("Com o modelo real ({model}), N = {n}", "With the real model ({model}), N = {n}"),
    "f.lv": ("Orquestração por requisição, mediana (parcela da latência): {orch}. Vazão: {rps}. O modelo levou "
             "{model_ms} por requisição (mediana). Respostas fiéis: {faithful}.",
             "Orchestration per request, median (share of latency): {orch}. Throughput: {rps}. The model took "
             "{model_ms} per request (median). Faithful answers: {faithful}."),
    "f.lv.part": ("{label} {ms} ({share})", "{label} {ms} ({share})"),
    "f.lv.rps": ("{label} {v} req/s", "{label} {v} req/s"),
    "f.lv.faithful": ("{label} {k}/{n}", "{label} {k}/{n}"),
    "m.live": ("Modelo real sob concorrência", "Real model under concurrency"),
    "m.live.value": ("{model} ({provider}); N = {levels}; {window} medidos por nível após {warmup} de aquecimento; "
                     "{reps} repetição(ões); teto de {cap} chamadas, {made} feitas",
                     "{model} ({provider}); N = {levels}; {window} measured per level after {warmup} of warm-up; "
                     "{reps} repetition(s); budget of {cap} calls, {made} made"),
    # drift
    "d.line_h": ("Deriva ao longo da suíte (ρ de Spearman entre <code>seq</code> e a orquestração normalizada pela "
                 "mediana de cada célula): {parts}. Perto de 0, nenhuma tendência; |ρ| ≥ 0,5 indica que a máquina "
                 "ficou mais lenta ou mais rápida ao longo da suíte.",
                 "Drift over the suite (Spearman's ρ between <code>seq</code> and the orchestration time normalized "
                 "by each cell's median): {parts}. Near 0, no trend; |ρ| ≥ 0.5 means the machine got slower or "
                 "faster over the suite."),
    "d.part": ("{label} {rho} (n = {n})", "{label} {rho} (n = {n})"),
    "d.flag": (", possível deriva", ", possible drift"),
    # page
    "p.title": ("{names} — relatório do benchmark", "{names} — benchmark report"),
    "p.other": ("English", "Português"),
    "nav.resumo": ("Conclusões", "Findings"),
    "nav.overhead": ("Overhead", "Overhead"),
    "nav.scaling": ("Custo por passo", "Cost per step"),
    "nav.resume": ("Retomada", "Recovery"),
    "nav.quality": ("Qualidade", "Accuracy"),
    "nav.codigo": ("Código", "Code"),
    "nav.metodo": ("Método", "Methodology"),
}


# --- formatting ----------------------------------------------------------------------------

class Raw(str):
    """HTML that Ctx.h puts into a template as is."""


def esc(value) -> str:
    return html.escape("" if value is None else str(value), quote=True)


def scrub(value) -> str:
    """The text with every absolute path cut to its last component: no page shows a local path."""
    text = "" if value is None else str(value)
    return ABS_PATH.sub(lambda m: "…/" + m.group(0).rstrip("/").rsplit("/", 1)[-1], text)


def fmt_num(value: float, digits: int = 0, lang: str = "pt") -> str:
    """pt: 1.234,5 · en: 1,234.5"""
    text = f"{value:,.{digits}f}"
    if lang == "pt":
        text = text.replace(",", "\0").replace(".", ",").replace("\0", ".")
    return text


def fmt_ms(value, lang: str = "pt") -> str:
    if value is None:
        return "—"
    if abs(value) < 0.005:
        value = 0.0
    size = abs(value)
    if size >= 10_000:
        return fmt_num(value / 1000, 1, lang) + " s"
    if size >= 1000:
        return fmt_num(value / 1000, 2, lang) + " s"
    if size >= 100:
        return fmt_num(value, 0, lang) + " ms"
    if size >= 10:
        return fmt_num(value, 1, lang) + " ms"
    return fmt_num(value, 2, lang) + " ms"


def fmt_pct(value, digits: int = 0, lang: str = "pt") -> str:
    return "—" if value is None else fmt_num(100 * value, digits, lang) + "%"


def fmt_ratio(value: float, lang: str = "pt") -> str:
    return fmt_num(value, 1 if value < 10 else 0, lang) + "×"


def fmt_mb(value, lang: str = "pt") -> str:
    return "—" if value is None else fmt_num(value, 0, lang) + " MB"


def fmt_count(value, lang: str = "pt") -> str:
    if value is None:
        return "—"
    return fmt_num(value, 0 if float(value).is_integer() else 1, lang)


def fmt_pp(value, lang: str = "pt") -> str:
    """A difference of proportions (a fraction) in signed percentage points: +1,5 pp, −2,0 pp, 0,0 pp."""
    if value is None:
        return "—"
    points = round(100 * value, 1)
    if points == 0:
        return fmt_num(0, 1, lang) + " pp"
    return ("+" if points > 0 else "−") + fmt_num(abs(points), 1, lang) + " pp"


def fmt_signed(value, digits: int = 2, lang: str = "pt") -> str:
    """A coefficient with a real minus sign: −0,12."""
    if value is None:
        return "—"
    text = fmt_num(abs(value), digits, lang)
    return ("−" + text) if value < 0 and text.strip("0,.") else text


class Ctx:
    """One rendering: an analysis (None for compare.py), a language and whether it is the site fragment."""

    def __init__(self, analysis=None, lang: str = "pt", site: bool = False, labels=None, messages=None):
        if lang not in LANGS:
            raise ValueError(f"unknown language {lang!r}: expected one of {', '.join(LANGS)}")
        self.a, self.lang, self.site = analysis, lang, site
        self.index = LANGS.index(lang)
        self.labels = labels if labels is not None else (analysis.labels if analysis else {})
        self.messages = messages or MSG

    def t(self, key: str, **values) -> str:
        """A plain-text message (escape it before putting it into HTML)."""
        return self.messages[key][self.index].format(**values)

    def h(self, key: str, **values) -> Raw:
        """An HTML message: its markup is trusted, every value is escaped unless it is Raw."""
        return Raw(self.t(key, **{k: v if isinstance(v, Raw) else esc(v) for k, v in values.items()}))

    def word(self, key: str, n: int) -> str:
        words = self.messages[key][self.index]
        return words[n - 1] if 0 < n <= len(words) else self.num(n)

    def join(self, items) -> str:
        """a, b e c · a, b and c"""
        items = list(items)
        if len(items) < 2:
            return "".join(items)
        return ", ".join(items[:-1]) + self.t("and") + items[-1]

    def num(self, value, digits=0):
        return fmt_num(value, digits, self.lang)

    def ms(self, value):
        return fmt_ms(value, self.lang)

    def pct(self, value, digits=0):
        return fmt_pct(value, digits, self.lang)

    def ratio(self, value):
        return fmt_ratio(value, self.lang)

    def mb(self, value):
        return fmt_mb(value, self.lang)

    def count(self, value):
        return fmt_count(value, self.lang)

    def pp(self, value):
        return fmt_pp(value, self.lang)

    def signed(self, value, digits=2):
        return fmt_signed(value, digits, self.lang)

    def label(self, key: str) -> str:
        text = self.labels.get(key) or DEFAULT_LABELS.get(key, key)
        return EN_LABELS.get(text, text) if self.lang == "en" else text


# --- statistics the report adds ----------------------------------------------------------

def ranks(values) -> list[float]:
    """1-based ranks, ties sharing their mean rank."""
    order = sorted(range(len(values)), key=lambda i: values[i])
    result = [0.0] * len(values)
    i = 0
    while i < len(order):
        j = i
        while j + 1 < len(order) and values[order[j + 1]] == values[order[i]]:
            j += 1
        for k in range(i, j + 1):
            result[order[k]] = (i + j) / 2 + 1
        i = j + 1
    return result


def spearman(xs, ys):
    """Spearman's ρ (Pearson on ranks), or None with fewer than 3 points or a constant series."""
    if len(xs) != len(ys) or len(xs) < 3:
        return None
    rx, ry = ranks(xs), ranks(ys)
    mx, my = sum(rx) / len(rx), sum(ry) / len(ry)
    sxy = sum((a - mx) * (b - my) for a, b in zip(rx, ry))
    sxx = sum((a - mx) ** 2 for a in rx)
    syy = sum((b - my) ** 2 for b in ry)
    if sxx == 0 or syy == 0:
        return None
    return sxy / sqrt(sxx * syy)


def equivalence_verdict(interval, margin_pp, p_value):
    """'equivalent', 'different' or 'inconclusive' for a paired difference — None without a margin.

    interval: (diff, low, high) as fractions, a 90% CI (TOST at 5%); margin_pp: δ in percentage
    points. Equivalent when the whole interval lies inside (−δ, δ). Never 'different' unless the
    interval excludes 0 and the exact McNemar test is significant too; anything else is
    inconclusive, not a difference.
    """
    if margin_pp is None or interval is None:
        return None
    if stats.equivalent(interval, margin_pp / 100):
        return "equivalent"
    _, low, high = interval
    if (low > 0 or high < 0) and p_value is not None and p_value < 0.05:
        return "different"
    return "inconclusive"


# --- analysis ----------------------------------------------------------------------------

DRIFT_CELL = {"overhead": lambda row: (row["variant"],),
              "scaling": lambda row: (row["variant"], row["kind"], row["steps"]),
              "resume": lambda row: (row["variant"], row["fault"]),
              "quality": lambda row: (row["variant"],)}


class Analysis:
    def __init__(self, run_dir):
        self.run_dir = Path(run_dir).resolve()
        self.manifest = json.loads((self.run_dir / "manifest.json").read_text(encoding="utf-8"))
        results = self.run_dir / "results.jsonl"
        lines = results.read_text(encoding="utf-8").splitlines() if results.exists() else []
        self.rows = [json.loads(line) for line in lines if line.strip()]
        self.config = self.manifest.get("config", {})
        self.schema = self.manifest.get("schema", 2)
        self.labels = {key: value["label"] for key, value in self.manifest.get("variants", {}).items()}
        self.cases = {case["id"]: case for case in self.manifest.get("dataset", {}).get("cases", [])}
        # Schema 2 had no memory_method: it was always wait4's largest process.
        self.memory_method = self.config.get("memory_method") or "rusage"
        self.mem_field = {"cgroup": "mem_peak_mb", "rusage": "max_rss_mb"}.get(self.memory_method)
        procs = [p for row in self.rows for p in row.get("processes", [])]
        self.cpu_tree = any(p.get("cpu_tree_ms") is not None for p in procs)
        self.margin_pp = self.config.get("equivalence_margin_pp")
        # Runs before --engines existed always compared the two default engines.
        self.engines = [k for k in self.config.get("engines") or DEFAULT_ENGINES if k in ENGINES]
        self.overhead = self._overhead()
        self.scaling = self._scaling()
        self.resume = self._resume()
        self.quality = self._quality()
        self.concurrency = self._levels("concurrency")
        self.live = self._levels("live")
        if self.overhead and not any(v["summary"]["rss"] for v in self.overhead.values()):
            self.mem_field = None  # declared but every value is null: say "not measured", never 0
        if self.memory_method != "cgroup" and self.mem_field is None:
            self.memory_method = "none"

    @property
    def run_id(self) -> str:
        return self.run_dir.name

    @property
    def launch_delay_missed(self) -> bool:
        """Whether the run's calibration launched back to back (no gap_ms), which hides what moving
        a process to its cgroup costs (benchmark.calibrate)."""
        return self.memory_method == "cgroup" and "gap_ms" not in (self.config.get("calibration") or {})

    def launch_delay_ms(self) -> float | None:
        """That cost, from the scaling suite: the median excess over the fastest run of the same cell,
        among runs started long enough after the previous one for the kernel to make them wait."""
        rows = sorted((r for r in self.rows if r["suite"] == "scaling" and r["status"] == "ok" and "started_s" in r),
                      key=lambda r: r["seq"])
        cell = lambda r: (r["variant"], r["kind"], r["steps"])  # noqa: E731
        wall = lambda r: r["processes"][0]["wall_ms"]  # noqa: E731
        fastest = {}
        for r in rows:
            fastest[cell(r)] = min(wall(r), fastest.get(cell(r), wall(r)))
        late = [wall(r) - fastest[cell(r)] for before, r in zip(rows, rows[1:])
                if r["started_s"] - before["started_s"] > 0.2]
        return stats.quantile(late, 0.5) if len(late) >= 20 else None

    def cpu_of(self, proc: dict):
        """The cgroup's whole-tree CPU when the run measured it, else wait4's."""
        value = proc.get("cpu_tree_ms")
        return value if value is not None else proc.get("cpu_ms")

    def mem_of(self, proc: dict):
        return proc.get(self.mem_field) if self.mem_field else None

    @staticmethod
    def cause(row: dict) -> str:
        """Why a failed execution failed: the model provider, the call budget or the orchestrator."""
        errors = [c.get("error") or "" for c in row.get("calls", []) if c.get("status") != 200]
        errors += [text or "" for text, _ in row.get("model_errors", [])]  # a level of the live suite
        if any(e.startswith(("Gemini", "Bedrock", "Anthropic")) for e in errors):
            return "provider"
        if any("budget" in e for e in errors):
            return "budget"
        return "orchestrator"

    def suite(self, name: str) -> list[dict]:
        return [row for row in self.rows if row["suite"] == name]

    @staticmethod
    def variants(rows) -> list[str]:
        present = {row["variant"] for row in rows}
        return [key for key in ORDER if key in present] + sorted(present - set(ORDER))

    def _overhead(self):
        rows = self.suite("overhead")
        if not rows:
            return None
        result = {}
        fields = (("wall", "wall_ms"), ("startup", "startup_ms"), ("model", "model_ms"), ("tail", "tail_ms"),
                  ("orchestration", "orchestration_ms"), ("overlap", "parallel_overlap"))
        for key in self.variants(rows):
            mine = [row for row in rows if row["variant"] == key]
            ok = [row for row in mine if row["status"] == "ok"]
            procs = [row["processes"][0] for row in ok]
            metrics = {name: [p[field] for p in procs if p.get(field) is not None] for name, field in fields}
            metrics["cpu"] = [v for v in map(self.cpu_of, procs) if v is not None]
            metrics["rss"] = [v for v in map(self.mem_of, procs) if v is not None]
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
                fit = stats.linear_fit_ci(points) if len(by_steps) >= 2 else None
                if fit:
                    # With one run per chain length the bootstrap only redraws the same line: no interval.
                    fit["ci"] = min(len(v) for v in by_steps.values()) >= 2
                result[kind][key] = {"points": points, "errors": len(mine) - len(ok),
                                     "by_steps": {s: stats.summary(v) for s, v in sorted(by_steps.items())},
                                     "fit": fit}
        return result or None

    def _resume(self):
        rows = self.suite("resume")
        if not rows:
            return None
        present = {row["fault"] for row in rows}
        result = {}
        for fault in [f for f in FAULTS if f in present] + sorted(present - set(FAULTS)):
            of_fault = [row for row in rows if row["fault"] == fault]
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
                    "killed": sum(e["killed"] for e in executions),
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
        procs = {p["phase"]: p for p in row.get("processes", [])}
        calls = row.get("calls", [])
        answered = {c["task"] for c in calls if c["phase"] == "initial" and c["status"] == 200}
        resumed = [c for c in calls if c["phase"] == "resume"]
        ok = row["status"] == "ok" and "resume" in procs
        initial = procs.get("initial", {})
        return {"ok": ok, "error": row.get("error"), "row": row,
                "recovered": ok and all((row.get("correct") or {"_": False}).values()),
                "killed": (initial.get("exit_code") or 0) < 0,
                "initial_calls": sum(c["phase"] == "initial" for c in calls),
                "resume_calls": len(resumed),
                "repeated": sum(c["task"] in answered for c in resumed),
                "executed": procs.get("resume", {}).get("executed"),
                "resume_wall": procs["resume"]["wall_ms"] if ok else None,
                "total_wall": sum(p["wall_ms"] for p in row["processes"]) if ok else None}

    def _levels(self, suite: str):
        """Per variant and level: the repetitions' throughput, memory and CPU, and every request's
        latency and orchestration pooled. The live suite's levels add the model's time, the answers
        that are the model's own and the tokens spent."""
        rows = self.suite(suite)
        if not rows:
            return None
        result = {}
        for key in self.variants(rows):
            mine = [row for row in rows if row["variant"] == key]
            levels = {}
            for n in sorted({row["concurrency"] for row in mine}):
                at = [row for row in mine if row["concurrency"] == n]
                ok = [row for row in at if row["status"] == "ok"]
                latency = [v for row in ok for v in row.get("latency_ms", [])]
                levels[n] = {
                    "reps": len(at), "ok": len(ok),
                    "errors": [row.get("error") for row in at if row["status"] != "ok"],
                    "requests": sum(row.get("requests", 0) for row in ok),
                    "failed": sum(row.get("failed", 0) for row in ok),
                    "correct": sum(row.get("correct", 0) for row in ok),
                    "throughput": stats.summary([row.get("throughput_rps") for row in ok]),
                    "latency": stats.summary(latency),
                    "p99": stats.quantile(latency, 0.99) if latency else None,
                    "orchestration": stats.summary([v for row in ok for v in row.get("orchestration_ms", [])]),
                    "memory": stats.summary([row.get("mem_peak_mb") for row in ok]),
                    "anon": stats.summary([row.get("anon_window_mb") for row in ok]),
                    "cpu": stats.summary([row.get("cpu_per_request_ms") for row in ok]),
                    "harness": max((row.get("harness_cpu") or 0 for row in ok), default=None),
                    "mem_methods": sorted({row.get("mem_method") for row in ok if row.get("mem_method")}),
                    "model": stats.summary([v for row in ok for v in row.get("model_request_ms", [])]),
                    "faithful": sum(row.get("faithful", 0) for row in ok),
                    "calls": sum(row.get("model_calls_total", 0) for row in at),
                    "input_tokens": sum(row.get("input_tokens", 0) for row in at),
                    "output_tokens": sum(row.get("output_tokens", 0) for row in at),
                    "retries": sum(row.get("model_retries", 0) for row in at),
                    "budget": any(row.get("budget_exhausted") for row in at),
                }
            result[key] = levels
        return result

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
                "accuracy": {task: stats.wilson(sum(row["correct"][task] for row in ok), len(ok)) for task in TASKS},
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
        result["comparisons"] = [found for key in keys if key != REFERENCE
                                 and (found := self._compare(by_case, REFERENCE, key))]
        result["misses"] = [
            {"case": self.cases.get(case_id, {"id": case_id}), "outputs": {k: r["output"] for k, r in runs.items()},
             "wrong": {k for k, r in runs.items() if not all(r["correct"].values())}}
            for case_id, runs in by_case.items() if any(not all(r["correct"].values()) for r in runs.values())]
        return result

    def _compare(self, by_case, a, b):
        """a − b per task over the cases both answered: paired difference (90% CI), McNemar,
        equivalence verdict against the manifest's margin, label agreement and Cohen's κ."""
        pairs = [(case[a], case[b]) for case in by_case.values() if a in case and b in case]
        if not pairs:
            return None

        def correct(row, task):
            return all(row["correct"].values()) if task == "both" else bool(row["correct"].get(task))

        def label(row, task):
            output = row.get("output") or {}
            return tuple(output.get(t) for t in TASKS) if task == "both" else output.get(task)

        tasks = {}
        for task in (*TASKS, "both"):
            hits = [(correct(x, task), correct(y, task)) for x, y in pairs]
            only_a = sum(x and not y for x, y in hits)
            only_b = sum(y and not x for x, y in hits)
            interval = stats.paired_difference(hits)
            p = stats.mcnemar_exact(only_a, only_b)
            agreement, kappa = stats.cohen_kappa([label(x, task) for x, _ in pairs],
                                                 [label(y, task) for _, y in pairs])
            tasks[task] = {"n": len(pairs), "only_a": only_a, "only_b": only_b, "diff": interval, "p": p,
                           "agreement": agreement, "kappa": kappa,
                           "verdict": equivalence_verdict(interval, self.margin_pp, p)}
        return {"a": a, "b": b, "margin_pp": self.margin_pp, "tasks": tasks}

    def drift(self, suite: str, minimum: int = 8):
        """{variant: (ρ, n)}: Spearman's ρ between run order (seq) and the orchestration time, normalized by
        the median of its cell so a scaling run's chain length or a resume's fault doesn't count as drift."""
        rows = [row for row in self.suite(suite) if row["status"] == "ok" and row.get("seq") is not None
                and row.get("processes") and row["processes"][0].get("orchestration_ms") is not None]
        cell = DRIFT_CELL.get(suite)
        if not rows or not cell:
            return None
        cells = defaultdict(list)
        for row in rows:
            cells[cell(row)].append(row["processes"][0]["orchestration_ms"])
        medians = {key: stats.median(values) for key, values in cells.items()}
        result = {}
        for key in self.variants(rows):
            mine = [row for row in rows if row["variant"] == key]
            if len(mine) < minimum:
                continue
            ys = [row["processes"][0]["orchestration_ms"] / (medians[cell(row)] or 1) for row in mine]
            rho = spearman([row["seq"] for row in mine], ys)
            if rho is not None:
                result[key] = (rho, len(mine))
        return result or None


# --- findings ----------------------------------------------------------------------------

def ci_text(c: Ctx, low, high, fmt=None, prefix: str = "ci95") -> str:
    """The interval, or nothing when it collapses to a point (too few runs to estimate it)."""
    fmt = fmt or c.ms
    if low is None or high is None or fmt(low) == fmt(high):
        return ""
    return f"{c.t(prefix)}{fmt(low)}–{fmt(high)}"


def faster(c: Ctx, key_a: str, values_a, key_b: str, values_b) -> str:
    """'X é N× mais rápido que Y', or no detectable difference, from medians and a bootstrap CI."""
    found = stats.median_ratio(values_b, values_a)
    if not found:
        return ""
    ratio, low, high = found
    if low is not None and high is not None and low <= 1 <= high:
        return c.t("f.same")
    if ratio >= 1:
        return c.t("f.faster", label=c.label(key_a), ratio=c.ratio(ratio))
    return c.t("f.faster", label=c.label(key_b), ratio=c.ratio(1 / ratio))


def resume_parts(c: Ctx, variants: dict) -> list[str]:
    parts = []
    for key, v in variants.items():
        if not v["ok"]:
            continue
        repeated = v["repeated"]
        what = c.t("f.resume.none") if repeated == 0 else c.t("f.resume.some", n=c.count(repeated))
        parts.append(c.t("f.resume.part", label=c.label(key), what=what, ms=c.ms(v["resume_wall"]["median"])))
    return parts


def reran_domain(v) -> bool:
    return bool(v and v["ok"] and any(step.lower() == "domain" for step in v["executed"]))


def overlap_verdict(c: Ctx, value) -> str:
    return c.t("f.par.parallel" if value >= 0.8 else "f.par.serial" if value <= 0.2 else "f.par.partial")


def overhead_pair(c: Ctx, rival: str) -> list[tuple[str, str]]:
    """The overhead findings of MHL against a single other engine."""
    a, o, b, out = c.a, c.a.overhead, c.label(rival), []
    m, g = o[REFERENCE]["summary"], o[rival]["summary"]
    if m["startup"] and g["startup"]:
        out.append((c.t("f.startup.title"),
                    c.t("f.startup", b=b, m=c.ms(m["startup"]["median"]), g=c.ms(g["startup"]["median"]),
                        faster=faster(c, REFERENCE, o[REFERENCE]["values"]["startup"],
                                      rival, o[rival]["values"]["startup"]))))
    if m["orchestration"] and g["orchestration"]:
        if a.mem_field and m["rss"] and g["rss"]:
            mem = c.t(f"f.orch.mem.{a.memory_method}", mm=c.mb(m["rss"]["median"]), mg=c.mb(g["rss"]["median"]))
        else:
            mem = c.t("f.orch.mem.none")
        out.append((c.t("f.orch.title"),
                    c.t("f.orch", b=b, om=c.ms(m["orchestration"]["median"]), og=c.ms(g["orchestration"]["median"]),
                        cm=c.ms(m["cpu"]["median"]) if m["cpu"] else "—",
                        cg=c.ms(g["cpu"]["median"]) if g["cpu"] else "—", mem=mem)))
    if a.config.get("sim_latency_ms", 0) >= 50 and m["overlap"] and g["overlap"]:
        vm, vg = m["overlap"]["median"], g["overlap"]["median"]
        if overlap_verdict(c, vm) == overlap_verdict(c, vg):
            text = c.t("f.par.same", b=b, v=overlap_verdict(c, vm), pm=c.pct(vm), pg=c.pct(vg))
        else:
            text = c.t("f.par.differ", b=b, vm=overlap_verdict(c, vm), pm=c.pct(vm), vg=overlap_verdict(c, vg),
                       pg=c.pct(vg))
        out.append((c.t("f.par.title"), text))
    return out


def against_reference(c: Ctx, values, reference) -> str:
    """How a rival's median compares with MHL's, in either direction: (8,8× o MHL), (o MHL gasta 2,9× mais) or
    no detectable difference when the bootstrap CI of the ratio includes 1."""
    found = stats.median_ratio(values, reference)
    if not found:
        return ""
    ratio, low, high = found
    if low is not None and high is not None and low <= 1 <= high:
        return c.t("x.same")
    return c.t("x.more", ratio=c.ratio(ratio)) if ratio >= 1 else c.t("x.less", ratio=c.ratio(1 / ratio))


def overhead_many(c: Ctx, rivals: list[str]) -> list[tuple[str, str]]:
    """The overhead findings with several rivals: one per metric, listing every engine."""
    a, o, out = c.a, c.a.overhead, []
    keys = [REFERENCE, *rivals]

    def parts(metric, fmt, relate=True):
        listed = []
        for key in keys:
            summary = o[key]["summary"][metric]
            if summary:
                rel = (against_reference(c, o[key]["values"][metric], o[REFERENCE]["values"][metric])
                       if relate and key != REFERENCE else "")
                listed.append(c.t("x.part", label=c.label(key), value=fmt(summary["median"]), rel=rel))
        return "; ".join(listed)

    out.append((c.t("f.startup.title"), c.t("f.startup.many", parts=parts("startup", c.ms))))
    mem = (c.t(f"f.orch.many.mem.{a.memory_method}", parts=parts("rss", c.mb, False)) if a.mem_field else "")
    out.append((c.t("f.orch.title"), c.t("f.orch.many", parts=parts("orchestration", c.ms),
                                         cpu=parts("cpu", c.ms, False), mem=mem)))
    overlaps = {key: o[key]["summary"]["overlap"]["median"] for key in keys if o[key]["summary"]["overlap"]}
    if a.config.get("sim_latency_ms", 0) >= 50 and overlaps:
        verdicts = {key: overlap_verdict(c, value) for key, value in overlaps.items()}
        if len(set(verdicts.values())) == 1:
            low, high = c.pct(min(overlaps.values())), c.pct(max(overlaps.values()))
            text = c.t("f.par.many", v=verdicts[next(iter(verdicts))],
                       p=low if low == high else c.t("f.par.many.range", low=low, high=high))
        else:
            text = c.t("f.par.many.differ", parts="; ".join(
                c.t("f.par.many.part", label=c.label(key), v=verdicts[key], p=c.pct(overlaps[key])) for key in overlaps))
        out.append((c.t("f.par.title"), text))
    return out


def slope_ci(c: Ctx, fit) -> str:
    found = ci_text(c, fit["slope_low"], fit["slope_high"]) if fit["ci"] else ""
    return f" ({found})" if found else ""


def step_pair(c: Ctx, kind: str, fits: dict, rival: str) -> str:
    fm, fg, b = fits[REFERENCE], fits[rival], c.label(rival)
    text = c.t("f.step", b=b, noun=c.t(f"noun.{kind}"), sm=c.ms(fm["slope"]), sg=c.ms(fg["slope"]),
               cim=slope_ci(c, fm), cig=slope_ci(c, fg))
    separated = fm["slope_high"] < fg["slope_low"] or fg["slope_high"] < fm["slope_low"]
    if not (fm["ci"] and fg["ci"]):
        return text + c.t("f.step.noci")
    if not separated:
        return text + c.t("f.step.noise", b=b, im=c.ms(fm["intercept"]), ig=c.ms(fg["intercept"]))
    cross = (fg["intercept"] - fm["intercept"]) / (fm["slope"] - fg["slope"])
    if 1 < cross < 10_000:
        text += c.t("f.step.cross", n=c.num(cross), who=b if fm["slope"] > fg["slope"] else c.label(REFERENCE))
    return text


def step_many(c: Ctx, kind: str, fits: dict) -> str:
    text = c.t("f.step.many", noun=c.t(f"noun.{kind}"), parts="; ".join(
        c.t("x.part", label=c.label(key), value=c.ms(fit["slope"]), rel=slope_ci(c, fit)) for key, fit in fits.items()))
    return text if all(fit["ci"] for fit in fits.values()) else text + c.t("f.step.noci")


def superstep_note(c: Ctx, variants: dict) -> str:
    lost = any(reran_domain(variants.get(key)) and variants[key]["repeated"] > 0
               for key in ("agent-framework", "agent-framework-aot"))
    return c.t("f.superstep") if lost else ""


def findings(c: Ctx) -> list[tuple[str, str]]:
    a, out = c.a, []
    o = a.overhead
    others = [key for key in o or {} if key != REFERENCE]
    if o and REFERENCE in o and len(others) == 1:
        out += overhead_pair(c, others[0])
    elif o and REFERENCE in o and others:
        out += overhead_many(c, others)
    for kind in ("agent", "plain"):
        fits = {k: v["fit"] for k, v in ((a.scaling or {}).get(kind) or {}).items() if v["fit"]}
        others = [key for key in fits if key != REFERENCE]
        if REFERENCE in fits and others:
            text = step_pair(c, kind, fits, others[0]) if len(others) == 1 else step_many(c, kind, fits)
            out.append((c.t("f.step.title", noun=c.t(f"noun.{kind}")), text))
    out += concurrency_findings(c)
    out += live_findings(c)
    r = a.resume
    if r and "intent" in r:
        text = c.t("f.resume.intent", parts="; ".join(resume_parts(c, r["intent"])))
        if reran_domain(r["intent"].get("mhl")):
            text += c.t("f.resume.domain")
        text += superstep_note(c, r["intent"])
        out.append((c.t("f.resume.title"), text))
    if r and "kill" in r:
        variants = r["kill"]
        text = c.t("f.kill", parts="; ".join(resume_parts(c, variants)))
        mhl, cached, lg = variants.get("mhl"), variants.get("mhl-cache"), variants.get("langgraph")
        if reran_domain(mhl) and mhl["repeated"] > 0:
            text += c.t("f.kill.mhl")
            if reran_domain(cached) and cached["repeated"] == 0:
                text += c.t("f.kill.cache")
        if lg and lg["ok"] and lg["repeated"] == 0 and not reran_domain(lg):
            text += c.t("f.kill.langgraph")
        text += superstep_note(c, variants)
        out.append((c.t("f.kill.title"), text))
    if r and "done" in r:
        repeats = {key: v["repeated"] for key, v in r["done"].items() if v["ok"]}
        if repeats and all(value == 0 for value in repeats.values()):
            out.append((c.t("f.done.title"), c.t("f.done.zero")))
        elif repeats:
            out.append((c.t("f.done.title"), c.t("f.done.some", parts="; ".join(
                c.t("f.done.part", label=c.label(k), n=c.count(v)) for k, v in repeats.items()))))
    q = a.quality
    if q and q["variants"]:
        parts = []
        for key, v in q["variants"].items():
            if v["both"]:
                p, low, high = v["both"]
                parts.append(c.t("f.quality.part", label=c.label(key), p=c.pct(p), low=c.pct(low), high=c.pct(high),
                                 n=v["ok"]))
        text = c.t("f.quality", parts="; ".join(parts))
        paired = q.get("paired")
        if paired and paired["n"]:
            significant = paired["p"] < 0.05
            text += c.t("f.quality.paired", n=paired["n"], agree=c.pct(paired["agree"] / paired["n"]),
                        sig=c.t("f.quality.is" if significant else "f.quality.isnot"), p=c.num(paired["p"], 2))
        failed = [row for row in a.suite("quality") if row["status"] != "ok"]
        if failed:
            causes = Counter((row["variant"], a.cause(row)) for row in failed)
            text += c.t("f.quality.errors", parts="; ".join(
                f"{c.label(k)} {n} ({c.t('cause.' + cause)})" for (k, cause), n in sorted(causes.items())))
            if all(a.cause(row) == "provider" for row in failed):
                text += c.t("f.quality.provider")
        out.append((c.t("f.quality.title"), text))
        out += [equivalence_finding(c, comparison) for comparison in q["comparisons"]]
        shares = {key: v["model_share"] for key, v in q["variants"].items() if v["model_share"] is not None}
        if shares:
            out.append((c.t("f.share.title"), c.t("f.share", parts=c.t("and").join(
                c.t("f.share.part", share=c.pct(share), label=c.label(key)) for key, share in shares.items()))))
    return out


def concurrency_levels(cc: dict, key: str) -> dict:
    return {n: lv for n, lv in (cc.get(key) or {}).items() if lv["ok"] and lv["throughput"] and lv["latency"]}


def cc_label(c: Ctx, key: str) -> str:
    """A concurrency variant's name: a server's label says so already, a cold one gets "(cold processes)"."""
    return c.label(key) if key in SERVERS else c.t("cc.cold", label=c.label(key))


def concurrency_pair(c: Ctx, a: str, b: str, title: str):
    """The finding comparing two concurrency variants at the highest level both completed."""
    cc = c.a.concurrency
    la, lb = concurrency_levels(cc, a), concurrency_levels(cc, b)
    common = sorted(set(la) & set(lb))
    if not common:
        return None
    med = lambda summary, fmt: fmt(summary["median"]) if summary else "—"  # noqa: E731
    rps = lambda summary: c.num(summary["median"], 1) if summary else "—"  # noqa: E731
    n = common[-1]
    x, y = la[n], lb[n]
    text = c.t("f.cc.pair", n=n, a=cc_label(c, a), b=cc_label(c, b), ta=rps(x["throughput"]),
               tb=rps(y["throughput"]), pa=c.ms(x["latency"]["p95"]), pb=c.ms(y["latency"]["p95"]),
               oa=med(x["orchestration"], c.ms), ob=med(y["orchestration"], c.ms), ma=med(x["memory"], c.mb),
               mb=med(y["memory"], c.mb), ca=med(x["cpu"], c.ms), cb=med(y["cpu"], c.ms))
    if common[0] == 1 and n > 1:
        grew = lambda levels: c.ratio(levels[n]["throughput"]["median"] / levels[1]["throughput"]["median"])  # noqa: E731
        text += c.t("f.cc.scale", n=n, xa=grew(la), xb=grew(lb))
    return [c.t(title), text]


def concurrency_group(c: Ctx, keys, title: str):
    """The finding of one mode: MHL against its single rival, or every engine listed at the highest
    level they all completed."""
    present = [key for key in keys if concurrency_levels(c.a.concurrency, key)]
    if present[:1] != [keys[0]] or len(present) < 2:
        return None
    if len(present) == 2:
        return concurrency_pair(c, *present, title)
    levels = {key: concurrency_levels(c.a.concurrency, key) for key in present}
    common = sorted(set.intersection(*(set(found) for found in levels.values())))
    if not common:
        return None
    n = common[-1]

    def parts(value):
        return "; ".join(f"{c.label(VARIANTS[key].engine)} {value(levels[key][n])}" for key in present)

    def median(metric, fmt):
        return parts(lambda lv: fmt(lv[metric]["median"]) if lv[metric] else "—")

    served = parts(lambda lv: f"{c.num(lv['throughput']['median'], 1)} ({c.ms(lv['latency']['p95'])})")
    return [c.t(title), c.t("f.cc.many", n=n, rps=served, orch=median("orchestration", c.ms),
                            mem=median("memory", c.mb), cpu=median("cpu", c.ms))]


def concurrency_findings(c: Ctx) -> list[tuple[str, str]]:
    """Servers against servers and cold processes against cold processes; a run with MHL alone
    compares its two modes."""
    cc = c.a.concurrency
    if not cc:
        return []
    out = [f for f in (concurrency_group(c, SERVERS, "f.cc.servers.title"),
                       concurrency_group(c, COLD, "f.cc.cold.title")) if f]
    if not out:
        out = [f for f in (concurrency_pair(c, "mhl-serve", "mhl", "f.cc.modes.title"),) if f]
    if not out:
        return []
    busiest = max((lv["harness"] or 0 for levels in cc.values() for lv in levels.values()), default=0)
    if busiest >= 0.7:
        out[-1][1] += c.t("f.cc.harness", pct=c.pct(busiest))
    return [tuple(f) for f in out]


def live_share(lv) -> float | None:
    """The orchestration's share of a level's latency, median over median."""
    if not (lv["orchestration"] and lv["latency"] and lv["latency"]["median"]):
        return None
    return lv["orchestration"]["median"] / lv["latency"]["median"]


def live_findings(c: Ctx) -> list[tuple[str, str]]:
    """Every server at the highest level they all completed with the real model."""
    live = c.a.live
    if not live:
        return []
    levels = {key: concurrency_levels(live, key) for key in live}
    levels = {key: found for key, found in levels.items() if found}
    common = sorted(set.intersection(*(set(found) for found in levels.values()))) if levels else []
    if not common:
        return []
    n = common[-1]
    name = lambda key: c.label(VARIANTS[key].engine) if key in VARIANTS else c.label(key)  # noqa: E731
    at = {key: found[n] for key, found in levels.items()}
    share = lambda lv: c.pct(live_share(lv), 1) if live_share(lv) is not None else "—"  # noqa: E731
    orch = "; ".join(c.t("f.lv.part", label=name(k), ms=c.ms(lv["orchestration"]["median"]) if lv["orchestration"] else "—",
                         share=share(lv)) for k, lv in at.items())
    rps = "; ".join(c.t("f.lv.rps", label=name(k), v=c.num(lv["throughput"]["median"], 1)) for k, lv in at.items())
    kept = "; ".join(c.t("f.lv.faithful", label=name(k), k=c.count(lv["faithful"]),
                         n=c.count(lv["requests"] - lv["failed"])) for k, lv in at.items())
    model = [lv["model"]["median"] for lv in at.values() if lv["model"]]
    return [(c.t("f.lv.title", model=c.a.config.get("model", "?"), n=c.num(n)),
             c.t("f.lv", orch=orch, rps=rps, faithful=kept, model_ms=c.ms(stats.median(model)) if model else "—"))]


def verdict_text(c: Ctx, verdict, margin_pp) -> str:
    return "" if verdict is None else c.t(f"verdict.{verdict}", m=c.count(margin_pp))


def equivalence_finding(c: Ctx, comparison) -> tuple[str, str]:
    margin = comparison["margin_pp"]
    parts, kappas, verdicts = [], [], {}
    for task in ("both", *TASKS):
        t = comparison["tasks"][task]
        diff, low, high = t["diff"]
        parts.append(c.t("f.equiv.part", task=c.t(f"task.{task}"), d=c.pp(diff), low=c.pp(low), high=c.pp(high)))
        verdicts[task] = verdict_text(c, t["verdict"], margin)
        if task != "both":
            kappas.append(c.t("f.equiv.kappa", task=c.t(f"task.{task}"), k=c.signed(t["kappa"])))
    verdict = ""
    if margin is not None:
        if len(set(verdicts.values())) == 1:
            verdict = c.t("f.equiv.all", verdict=verdicts["both"])
        else:
            verdict = c.t("f.equiv.each", parts="; ".join(
                c.t("f.equiv.each_part", task=c.t(f"task.{task}"), verdict=v) for task, v in verdicts.items()))
    text = c.t("f.equiv", a=c.label(comparison["a"]), b=c.label(comparison["b"]), parts="; ".join(parts),
               verdict=verdict, kappas=", ".join(kappas))
    if margin is None:
        text += c.t("f.equiv.nomargin")
    return (c.t("f.equiv.title" if margin is not None else "f.equiv.title_nomargin"), text)


def console_summary(run_dir, lang: str = "pt") -> str:
    c = Ctx(Analysis(run_dir), lang)
    lines = [c.t("c.title")]
    for title, body in findings(c) or [(c.t("c.nodata"), c.t("c.nodata_text"))]:
        lines.append(f"\n• {title}")
        lines += textwrap.wrap(body, width=96, initial_indent="  ", subsequent_indent="  ")
    causes = Counter(c.a.cause(row) for row in c.a.rows if row["status"] != "ok")
    if causes:
        detail = ", ".join(c.t("c.errors.part", n=n, cause=c.t("cause." + cause)) for cause, n in causes.most_common())
        lines.append("\n" + c.t("c.errors", n=sum(causes.values()), detail=detail))
    return "\n".join(lines)


# --- SVG building blocks -----------------------------------------------------------------

def nice_ticks(maximum: float, count: int = 5) -> list[float]:
    maximum = maximum if maximum and maximum > 0 else 1
    raw = maximum / count
    magnitude = 10 ** floor(log10(raw))
    step = next(m * magnitude for m in (1, 2, 2.5, 5, 10) if m * magnitude >= raw)
    return [i * step for i in range(int(ceil(maximum / step - 1e-9)) + 1)]


def axis_formatter(c: Ctx, ticks, unit: str):
    if unit == "pct":
        return lambda v: c.num(100 * v) + "%"
    if unit == "mb":
        return lambda v: c.num(v) + " MB" if v else "0"
    if unit == "rps":
        return lambda v: c.num(v, 0 if ticks[-1] >= 10 else 1) if v else "0"
    if ticks[-1] >= 2000:
        step = ticks[1] - ticks[0] if len(ticks) > 1 else ticks[-1]
        digits = 0 if step >= 1000 and float(step / 1000).is_integer() else 1
        return lambda v: c.num(v / 1000, digits) + " s" if v else "0"
    return lambda v: c.num(v) + " ms" if v else "0"


def svg(width: int, height: int, label: str, body: list[str]) -> str:
    return (f'<svg class="chart" viewBox="0 0 {width} {height}" width="{width}" role="img" '
            f'aria-label="{esc(label)}">' + "".join(body) + "</svg>")


def chart_box(chart: str, label: str) -> str:
    """The wrapper the site uses around every chart: scrollable on narrow screens."""
    return f'<div class="chart-scroll" tabindex="0" role="region" aria-label="{esc(label)}">{chart}</div>'


def table_box(table: str, label: str) -> str:
    return f'<div class="table-wrap" tabindex="0" role="region" aria-label="{esc(label)}">{table}</div>'


def text(x, y, content, cls="t", anchor="start", extra="") -> str:
    return f'<text x="{x:.1f}" y="{y:.1f}" class="{cls}" text-anchor="{anchor}"{extra}>{esc(content)}</text>'


def x_axis(body, ticks, scale, top, bottom, fmt):
    for tick in ticks:
        x = scale(tick)
        body.append(f'<line x1="{x:.1f}" x2="{x:.1f}" y1="{top}" y2="{bottom}" class="grid"/>')
        body.append(text(x, bottom + 16, fmt(tick), "axis", "middle"))
    body.append(f'<line x1="{scale(0):.1f}" x2="{scale(0):.1f}" y1="{top}" y2="{bottom}" class="baseline"/>')


def legend(c: Ctx, keys) -> str:
    items = "".join(f'<span class="key"><i style="background:{COLOR.get(k, "var(--ink-2)")}"></i>{esc(c.label(k))}'
                    f'</span>' for k in keys)
    return f'<div class="legend">{items}</div>'


def dot_range_chart(c: Ctx, rows, keys, unit: str, label: str, maximum=None, stacked: bool = False) -> str:
    """Rows of lanes: a dot at the middle value and a whisker over a range, one lane per key.

    rows: [(row label, {key: (low, middle, high, tooltip)})]; unit: "ms", "pct" or "mb". Lane
    labels and colors come from c.label(key) and COLOR[key]. stacked puts each row label on a
    line of its own above its lanes, for labels too long to share the line with the first lane.
    """
    width, left, right, lane, gap, top = 760, 200, 96, 22, 16, 8
    head = 20 if stacked else 0
    values = [v[2] if v[2] is not None else v[1] for _, cells in rows for v in cells.values()
              if v and v[1] is not None]
    ticks = nice_ticks(maximum if maximum is not None else max(values or [1]) * 1.05)
    scale = lambda v: left + (v / ticks[-1]) * (width - left - right)  # noqa: E731
    fmt = axis_formatter(c, ticks, unit)
    value_fmt = {"pct": c.pct, "mb": c.mb}.get(unit, c.ms)
    block = len(keys) * lane + head
    height = top + len(rows) * (block + gap) + 26
    body = []
    bottom = height - 26
    x_axis(body, ticks, scale, top, bottom, fmt)
    y = top
    for row_label, cells in rows:
        body.append(text(0, y + (14 if stacked else lane * 0.5 + 4), row_label, "t strong"))
        for index, key in enumerate(keys):
            cy = y + head + index * lane + lane / 2
            body.append(text(left - 10, cy + 4, c.label(key), "t muted small", "end"))
            cell = cells.get(key)
            if not cell or cell[1] is None:
                body.append(text(scale(0) + 6, cy + 4, c.t("no_data"), "t muted small"))
                continue
            low, middle, high, tip = cell
            color = COLOR.get(key, "var(--ink-2)")
            if low is not None and high is not None:
                body.append(f'<line x1="{scale(low):.1f}" x2="{scale(high):.1f}" y1="{cy:.1f}" y2="{cy:.1f}" '
                            f'stroke="{color}" stroke-width="2" stroke-linecap="round" opacity="0.55"/>')
            body.append(f'<circle cx="{scale(middle):.1f}" cy="{cy:.1f}" r="5" fill="{color}" class="ring"/>')
            body.append(text(scale(max(middle, high or middle)) + 9, cy + 4, value_fmt(middle), "t small"))
            body.append(f'<rect class="hit" x="{left}" y="{cy - lane / 2:.1f}" width="{width - left}" '
                        f'height="{lane}" tabindex="0" data-tip="{esc(tip)}"/>')
        y += block + gap
    return legend(c, keys) + chart_box(svg(width, height, label, body), label)


def strip_chart(c: Ctx, groups, label: str, reference=None) -> str:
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
    x_axis(body, ticks, scale, top, bottom, axis_formatter(c, ticks, "ms"))
    if reference:
        x = scale(reference)
        body.append(f'<line x1="{x:.1f}" x2="{x:.1f}" y1="{top - 6}" y2="{bottom}" class="refline"/>')
        body.append(text(x + 4, top - 10, c.t("chart.reference", ms=c.ms(reference)), "t muted small"))
    for index, (key, runs) in enumerate(groups):
        cy = top + index * lane + lane / 2
        body.append(text(left - 10, cy + 4, c.label(key), "t strong", "end"))
        for i, (value, case_id) in enumerate(runs):
            jitter = ((i * 0.618034) % 1 - 0.5) * lane * 0.55
            tip = c.t("chart.strip_tip", label=c.label(key), case=case_id, ms=c.ms(value))
            body.append(f'<circle cx="{scale(value):.1f}" cy="{cy + jitter:.1f}" r="4" fill="{COLOR[key]}" '
                        f'opacity="0.6" class="ring" data-tip="{esc(tip)}"/>')
        middle = stats.median([v for v, _ in runs])
        x = scale(middle)
        body.append(f'<line x1="{x:.1f}" x2="{x:.1f}" y1="{cy - lane * 0.38:.1f}" y2="{cy + lane * 0.38:.1f}" '
                    f'class="median"/>')
        body.append(text(width - right + 12, cy + 4, c.t("chart.median", ms=c.ms(middle)), "t small"))
    return chart_box(svg(width, height, label, body), label)


def line_panel(c: Ctx, title: str, series: dict, label: str) -> str:
    """Wall time against chain length: faint dots per run, the median line per variant."""
    width, height, left, right, top, bottom_pad = 370, 250, 58, 84, 30, 34
    series = {key: v for key, v in series.items() if v["points"]}
    if not series:
        return f'<p class="note">{esc(c.t("chart.no_runs", title=title))}</p>'
    xs = sorted({x for v in series.values() for x, _ in v["points"]})
    ys = [y for v in series.values() for _, y in v["points"]]
    y_ticks = nice_ticks(max(ys) * 1.05)
    x_ticks = nice_ticks(max(xs), 4)
    sx = lambda v: left + v / x_ticks[-1] * (width - left - right)  # noqa: E731
    sy = lambda v: height - bottom_pad - v / y_ticks[-1] * (height - bottom_pad - top)  # noqa: E731
    fmt = axis_formatter(c, y_ticks, "ms")
    body = [text(0, 14, title, "t strong")]
    for tick in y_ticks:
        y = sy(tick)
        body.append(f'<line x1="{left}" x2="{width - right}" y1="{y:.1f}" y2="{y:.1f}" class="grid"/>')
        body.append(text(left - 6, y + 4, fmt(tick), "axis", "end"))
    for tick in x_ticks:
        body.append(text(sx(tick), height - bottom_pad + 16, c.num(tick), "axis", "middle"))
    body.append(text((left + width - right) / 2, height - 4, c.t("chart.steps_axis"), "axis", "middle"))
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
            tip = c.t("chart.line_tip", label=c.label(key), steps=steps, m=c.ms(s["median"]), p25=c.ms(s["p25"]),
                      p75=c.ms(s["p75"]), n=s["n"])
            body.append(f'<circle cx="{sx(steps):.1f}" cy="{sy(s["median"]):.1f}" r="4" fill="{color}" class="ring"/>')
            body.append(f'<circle cx="{sx(steps):.1f}" cy="{sy(s["median"]):.1f}" r="13" class="hit" '
                        f'tabindex="0" data-tip="{esc(tip)}"/>')
        ends.append((sy(medians[-1][1]), sx(medians[-1][0]), c.label(key)))
    ends.sort()
    if all(b[0] - a_[0] >= 14 for a_, b in zip(ends, ends[1:])):
        for y, x, name in ends:
            body.append(text(x + 8, y + 4, name, "t small"))
    return chart_box(svg(width, height, label, body), label)


def line_swatch(key: str) -> str:
    """A concurrency line's legend sample: solid with a filled marker for a server, dashed with a
    hollow one for cold processes."""
    color = COLOR.get(key, "var(--ink-2)")
    served = key in SERVERS
    dash = "" if served else ' stroke-dasharray="5 4"'
    return (f'<svg class="swatch-line" width="22" height="10" aria-hidden="true">'
            f'<line x1="1" y1="5" x2="21" y2="5" stroke="{color}" stroke-width="2"{dash}/>'
            f'<circle cx="11" cy="5" r="3.5" fill="{color if served else "var(--surface)"}" stroke="{color}" '
            'stroke-width="2"/></svg>')


def line_legend(c: Ctx, keys) -> str:
    items = "".join(f'<span class="key">{line_swatch(k)}{esc(cc_label(c, k))}</span>' for k in keys)
    return f'<div class="legend">{items}</div>'


def level_panel(c: Ctx, title: str, series: dict, unit: str, label: str, stat: str = "median") -> str:
    """A metric against the concurrency level, over equally spaced levels: one line per variant,
    colored by engine and drawn by mode (line_swatch). Cold processes go under the servers."""
    width, height, left, right, top, bottom_pad = 370, 250, 58, 24, 30, 34
    levels = sorted({n for v in series.values() for n, y in v.items() if y is not None})
    values = [y for v in series.values() for y in v.values() if y is not None]
    if not values:
        return f'<p class="note">{esc(c.t("chart.no_runs", title=title))}</p>'
    y_ticks = nice_ticks(max(values) * 1.05)
    sx = lambda n: left + (levels.index(n) + 0.5) / len(levels) * (width - left - right)  # noqa: E731
    sy = lambda v: height - bottom_pad - v / y_ticks[-1] * (height - bottom_pad - top)  # noqa: E731
    fmt = axis_formatter(c, y_ticks, unit)
    value_fmt = {"mb": c.mb, "rps": lambda v: c.t("cc.rps", v=c.num(v, 1))}.get(unit, c.ms)
    body = [text(0, 14, title, "t strong")]
    for tick in y_ticks:
        y = sy(tick)
        body.append(f'<line x1="{left}" x2="{width - right}" y1="{y:.1f}" y2="{y:.1f}" class="grid"/>')
        body.append(text(left - 6, y + 4, fmt(tick), "axis", "end"))
    for n in levels:
        body.append(text(sx(n), height - bottom_pad + 16, c.num(n), "axis", "middle"))
    body.append(text((left + width - right) / 2, height - 4, c.t("cc.clients_axis"), "axis", "middle"))
    body.append(f'<line x1="{left}" x2="{width - right}" y1="{sy(0):.1f}" y2="{sy(0):.1f}" class="baseline"/>')
    for key in sorted(series, key=lambda k: k in SERVERS):
        color, served = COLOR.get(key, "var(--ink-2)"), key in SERVERS
        known = [(n, y) for n, y in sorted(series[key].items()) if y is not None]
        if len(known) > 1:
            path = " ".join(f"{sx(n):.1f},{sy(y):.1f}" for n, y in known)
            dash = "" if served else ' stroke-dasharray="5 4"'
            body.append(f'<polyline points="{path}" fill="none" stroke="{color}" stroke-width="2"{dash} '
                        'stroke-linejoin="round" stroke-linecap="round"/>')
        for n, y in known:
            tip = c.t("cc.tip", label=cc_label(c, key), n=c.num(n), stat=c.t(f"cc.stat.{stat}"), value=value_fmt(y))
            body.append(f'<circle cx="{sx(n):.1f}" cy="{sy(y):.1f}" r="4" fill="{color if served else "var(--surface)"}" '
                        f'stroke="{color}" stroke-width="2"/>')
            body.append(f'<circle cx="{sx(n):.1f}" cy="{sy(y):.1f}" r="12" class="hit" tabindex="0" '
                        f'data-tip="{esc(tip)}"/>')
    return chart_box(svg(width, height, label, body), label)


def timeline_chart(c: Ctx, executions: dict, label: str) -> str:
    """A Gantt of one representative resumed execution per variant: processes and model calls."""
    width, left, right, sub, gap = 760, 210, 120, 15, 10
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
    x_axis(body, ticks, scale, 8, bottom, axis_formatter(c, ticks, "ms"))
    variants = c.a.manifest.get("variants", {}) if c.a else {}
    y = 8
    for kind, key, proc in rows:
        if kind == "head":
            body.append(f'<rect x="0" y="{y + 5}" width="10" height="10" rx="2" fill="{COLOR[key]}"/>')
            body.append(text(16, y + 14, c.label(key), "t strong"))
            y += 22
            continue
        execution = executions[key]
        phase = proc["phase"]
        body.append(text(16, y + sub - 2, c.t("tl.initial" if phase == "initial" else "tl.resume"), "t"))
        for index, task in enumerate(TASKS):
            body.append(text(left - 8, y + 4 + index * sub + sub / 2 + 3, c.t(f"task.{task}"), "t muted small", "end"))
        body.append(f'<rect x="{scale(0):.1f}" y="{y:.1f}" width="{scale(proc["wall_ms"]) - scale(0):.1f}" '
                    f'height="{lane}" rx="4" class="track" tabindex="0" data-tip="'
                    f'{esc(timeline_tip(c, key, proc))}"/>')
        answered = {x["task"] for x in execution["row"]["calls"] if x["phase"] == "initial" and x["status"] == 200}
        calls = [x for x in execution["row"]["calls"] if x["phase"] == phase and "start_ms" in x]
        for call in calls:
            index = 0 if call["task"] == "scenario" else 1
            cy = y + 4 + index * sub
            repeated = phase == "resume" and call["task"] in answered
            x1, x2 = scale(call["start_ms"]), max(scale(call["end_ms"]), scale(call["start_ms"]) + 2)
            name = c.t(f"task.{call['task']}") if f"task.{call['task']}" in c.messages else call["task"]
            tip = f"{name}: {c.ms(call['start_ms'])} → {c.ms(call['end_ms'])}" + (
                c.t("tl.repeated_tip") if repeated else "")
            body.append(f'<rect x="{x1:.1f}" y="{cy:.1f}" width="{x2 - x1:.1f}" height="{sub - 3}" rx="2" '
                        f'class="{"call-repeated" if repeated else "call"}" tabindex="0" data-tip="{esc(tip)}"/>')
            if repeated and x2 - x1 >= 64:
                body.append(text(x1 + 5, cy + sub - 6, c.t("tl.repeated"), "t tiny on-fill"))
        variant = variants.get(key, {})
        cached = (phase == "resume" and variant.get("agent_cache")
                  and "scenario" in answered and not any(x["task"] == "scenario" for x in calls)
                  and any(step.lower() == "domain" for step in proc.get("executed") or ()))
        if cached:
            engine = variant.get("engine") or ("langgraph" if key.startswith("langgraph") else "mhl")
            body.append(text(scale(0) + 6, y + 4 + sub - 5, c.t("tl.cached"), "t muted small",
                             extra=f' data-tip="{esc(c.t("tl.cached_tip." + engine))}"'))
        end = scale(proc["wall_ms"]) + 6
        code = proc.get("exit_code") or 0
        status = "tl.killed" if code < 0 else "tl.failed" if code else "tl.done"
        body.append(f'<circle cx="{end + 5:.1f}" cy="{y + lane / 2:.1f}" r="5" '
                    f'fill="{"var(--critical)" if code else "var(--good)"}"/>')
        body.append(text(end + 14, y + lane / 2 + 4, c.t(status), "t small"))
        y += lane + gap
    return chart_box(svg(width, height, label, body), label)


def timeline_tip(c: Ctx, key: str, proc: dict) -> str:
    return c.t("tl.tip", label=c.label(key), phase=c.t("tl.initial" if proc["phase"] == "initial" else "tl.resume"),
               wall=c.ms(proc["wall_ms"]), calls=proc.get("model_calls"),
               steps=", ".join(proc.get("executed") or []) or "—")


# --- HTML sections -----------------------------------------------------------------------

def cell(summary, fmt) -> str:
    if not summary:
        return '<td class="num">—</td>'
    if summary["n"] < 2:
        return f'<td class="num"><strong>{fmt(summary["median"])}</strong><span class="sub">n = 1</span></td>'
    return (f'<td class="num"><strong>{fmt(summary["median"])}</strong>'
            f'<span class="sub">{fmt(summary["p25"])}–{fmt(summary["p75"])} · p95 {fmt(summary["p95"])}</span></td>')


def kpi_tiles(c: Ctx) -> str:
    a, tiles = c.a, []

    def tile(title, entries, note, lines=False):
        mark = lambda k: line_swatch(k) if lines else f'<i style="background:{COLOR.get(k, "var(--ink-2)")}"></i>'  # noqa: E731
        name = lambda k: cc_label(c, k) if lines else c.label(k)  # noqa: E731
        rows = "".join(f'<div class="kv">{mark(k)}<span>{esc(name(k))}</span><b>{esc(v)}</b></div>'
                       for k, v in entries)
        tiles.append(f'<div class="tile"><div class="tile-label">{esc(title)}</div>{rows}'
                     f'<div class="tile-note">{esc(note)}</div></div>')

    if a.overhead:
        tile(c.t("tile.startup"),
             [(k, c.ms(v["summary"]["startup"]["median"])) for k, v in a.overhead.items() if v["summary"]["startup"]],
             c.t("tile.startup.note"))
    if a.scaling and "agent" in a.scaling:
        tile(c.t("tile.step"), [(k, c.ms(v["fit"]["slope"])) for k, v in a.scaling["agent"].items() if v["fit"]],
             c.t("tile.step.note"))
    if a.resume:
        fault = "kill" if "kill" in a.resume else "intent" if "intent" in a.resume else None
        if fault:
            tile(c.t("tile.repeat"), [(k, c.count(v["repeated"])) for k, v in a.resume[fault].items() if v["ok"]],
                 c.t(f"tile.repeat.{fault}"))
    if a.concurrency:
        done = {k: concurrency_levels(a.concurrency, k) for k in concurrency_keys(a.concurrency)}
        done = {k: levels for k, levels in done.items() if levels}
        common = sorted(set.intersection(*(set(levels) for levels in done.values()))) if done else []
        if common:
            n = common[-1]
            entries = [(k, c.ms(levels[n]["orchestration"]["median"])) for k, levels in done.items()
                       if levels[n]["orchestration"]]
            if len(a.engines) > 2:  # ten rows do not fit a tile: the servers, by engine
                tile(c.t("tile.cc.serve", n=c.num(n)), [(VARIANTS[k].engine, v) for k, v in entries if k in SERVERS],
                     c.t("tile.cc.note"))
            else:
                tile(c.t("tile.cc", n=c.num(n)), entries, c.t("tile.cc.note"), lines=True)
    if a.quality and a.quality["variants"]:
        tile(c.t("tile.accuracy"),
             [(k, c.pct(v["both"][0])) for k, v in a.quality["variants"].items() if v["both"]],
             c.t("tile.accuracy.note", n=max(v["ok"] for v in a.quality["variants"].values())))
    return f'<div class="tiles">{"".join(tiles)}</div>' if tiles else ""


def section_summary(c: Ctx) -> str:
    items = "".join(f"<li><strong>{esc(title)}.</strong> {esc(body)}</li>" for title, body in findings(c))
    if not items:
        items = f"<li>{esc(c.t('s.empty'))}</li>"
    caveat = ""
    if c.a.launch_delay_missed:
        delay = c.a.launch_delay_ms()
        value = c.t("s.launch_delay.value", v=f"{round(delay)} ms") if delay else ""
        caveat = f'<p class="note">{c.h("s.launch_delay_h", delay=value)}</p>'
    return (f'<section id="resumo"><h2>{esc(c.t("s.title"))}</h2>{caveat}{kpi_tiles(c)}'
            f'<ul class="findings">{items}</ul></section>')


def concurrency_keys(cc: dict) -> list[str]:
    known = (*SERVERS, *COLD)
    return [k for k in known if k in cc] + [k for k in cc if k not in known]


def section_concurrency(c: Ctx) -> str:
    a, cc = c.a, c.a.concurrency
    if not cc:
        return ""
    cfg, keys = a.config, concurrency_keys(cc)

    many = len(a.engines) > 2

    def panels_of(shown):
        def pick(metric, stat="median"):
            return {k: {n: lv[metric][stat] if lv[metric] else None for n, lv in cc[k].items()} for k in shown}

        # The servers' latencies are all the model's, give or take a few ms: with many lines, show those ms.
        second = (level_panel(c, c.t("cc.h.orch"), pick("orchestration"), "ms", c.t("cc.h.orch"), stat="requests") if many
                  else level_panel(c, c.t("cc.latency"), pick("latency", "p95"), "ms", c.t("cc.latency"), stat="p95"))
        panels = [level_panel(c, c.t("cc.throughput"), pick("throughput"), "rps", c.t("cc.throughput")), second,
                  level_panel(c, c.t("cc.memory"), pick("memory"), "mb", c.t("cc.memory")),
                  level_panel(c, c.t("cc.cpu"), pick("cpu"), "ms", c.t("cc.cpu"))]
        return (f'{line_legend(c, shown)}<div class="panels">'
                + "".join(f'<div class="panel">{panel}</div>' for panel in panels) + "</div>")

    if many:  # ten lines in one panel say nothing: one group of panels per mode
        modes = [(name, [k for k in keys if (k in SERVERS) == served]) for name, served in (("serve", True), ("cold", False))]
        panels_html = "".join(f'<h3>{esc(c.t(f"cc.group.{name}"))}</h3>{panels_of(shown)}' for name, shown in modes if shown)
    else:
        panels_html = panels_of(keys)

    def value(text_, sub=""):
        return (f'<td class="num"><strong>{esc(text_)}</strong>'
                + (f'<span class="sub">{esc(sub)}</span>' if sub else "") + "</td>")

    def spread(summary, fmt):
        return c.t("cc.range", low=fmt(summary["min"]), high=fmt(summary["max"])) if summary and summary["n"] > 1 else ""

    heads = [c.t("cc.h.variant"), c.t("cc.h.throughput"), c.t("cc.h.latency"), c.t("cc.h.orch"),
             c.t("cc.h.memory"), c.t("cc.h.cpu"), c.t("cc.h.failed")]
    body = ""
    for n in sorted({n for k in keys for n in cc[k]}):
        level = c.t("cc.level1") if n == 1 else c.t("cc.level", n=c.num(n))
        body += f'<tr class="group"><th colspan="{len(heads)}">{esc(level)}</th></tr>'
        for k in keys:
            lv = cc[k].get(n)
            if lv is None:
                continue
            if not lv["ok"]:
                body += (f'<tr><th scope="row">{esc(cc_label(c, k))}</th>' + '<td class="num">—</td>' * (len(heads) - 2)
                         + value(c.t("cc.failed", f=len(lv["errors"]), n=lv["reps"])) + "</tr>")
                continue
            rps = lambda v: c.num(v, 1)  # noqa: E731
            t, lat, mem, anon = lv["throughput"], lv["latency"], lv["memory"], lv["anon"]
            body += (f'<tr><th scope="row">{esc(cc_label(c, k))}</th>'
                     + value(c.t("cc.rps", v=rps(t["median"])), spread(t, rps))
                     + value(f'{c.ms(lat["median"])} · {c.ms(lat["p95"])} · {c.ms(lv["p99"])}')
                     + cell(lv["orchestration"], c.ms)
                     + value(c.mb(mem["median"]) if mem else "—", c.t("cc.anon", v=c.mb(anon["median"])) if anon else "")
                     + value(c.ms(lv["cpu"]["median"]) if lv["cpu"] else "—")
                     + value(c.t("cc.failed", f=c.count(lv["failed"]), n=c.count(lv["requests"])))
                     + "</tr>")
    head = "".join(f"<th>{esc(h)}</th>" for h in heads)
    table = table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>", c.t("cc.table"))
    python_servers = c.t("cc.servers.python" if "python" in a.engines else "cc.servers.langgraph")
    methods = sorted({m for k in keys for lv in cc[k].values() for m in lv["mem_methods"]})
    notes = "".join(f'<p class="note">{c.h(f"cc.memory.{m}_h", servers=python_servers)}</p>' for m in methods if f"cc.memory.{m}_h" in c.messages)
    busiest = max(((lv["harness"] or 0, n) for k in keys for n, lv in cc[k].items()), default=(0, None))
    if busiest[0] >= 0.5:
        notes += f'<p class="note">{c.h("cc.harness_h", pct=c.pct(busiest[0]), n=c.num(busiest[1]))}</p>'
    levels = ", ".join(c.num(n) for n in cfg.get("concurrency", []))
    seconds = lambda v: f"{c.num(v, 0 if float(v).is_integer() else 1)} s"  # noqa: E731
    lede = c.h("cc.lede.many_h" if many else "cc.lede_h", levels=levels, window=seconds(cfg.get("concurrency_window_s", 0)),
               warmup=seconds(cfg.get("concurrency_warmup_s", 0)), reps=cfg.get("concurrency_reps"),
               latency=c.ms(cfg.get("sim_latency_ms")))
    return f"""<section id="concurrency"><h2>{esc(c.t("cc.title"))}</h2>
<p class="lede">{lede}</p>
{panels_html}
<p class="note">{esc(c.t("cc.note.many" if many else "cc.note"))}</p>
{table}
{notes}{errors_block(c, "concurrency")}</section>"""


def section_live(c: Ctx) -> str:
    a, live = c.a, c.a.live
    if not live:
        return ""
    cfg, keys = a.config, concurrency_keys(live)

    def pick(metric, stat="median"):
        return {k: {n: lv[metric][stat] if lv[metric] else None for n, lv in live[k].items()} for k in keys}

    panels = [level_panel(c, c.t("lv.orch"), pick("orchestration"), "ms", c.t("lv.orch"), stat="requests"),
              level_panel(c, c.t("lv.orch95"), pick("orchestration", "p95"), "ms", c.t("lv.orch95"), stat="p95"),
              level_panel(c, c.t("cc.throughput"), pick("throughput"), "rps", c.t("cc.throughput")),
              level_panel(c, c.t("cc.memory"), pick("memory"), "mb", c.t("cc.memory"))]
    panels_html = (f'{line_legend(c, keys)}<div class="panels">'
                   + "".join(f'<div class="panel">{panel}</div>' for panel in panels) + "</div>")

    def value(text_, sub=""):
        return (f'<td class="num"><strong>{esc(text_)}</strong>'
                + (f'<span class="sub">{esc(sub)}</span>' if sub else "") + "</td>")

    heads = [c.t("cc.h.variant"), c.t("cc.h.throughput"), c.t("cc.h.latency"), c.t("lv.h.model"), c.t("cc.h.orch"),
             c.t("lv.h.share"), c.t("cc.h.memory"), c.t("cc.h.cpu"), c.t("lv.h.faithful"), c.t("lv.h.correct"),
             c.t("cc.h.failed")]
    body = ""
    for n in sorted({n for k in keys for n in live[k]}):
        level = c.t("cc.level1") if n == 1 else c.t("cc.level", n=c.num(n))
        body += f'<tr class="group"><th colspan="{len(heads)}">{esc(level)}</th></tr>'
        for k in keys:
            lv = live[k].get(n)
            if lv is None:
                continue
            if not (lv["ok"] and lv["latency"]):
                body += (f'<tr><th scope="row">{esc(c.label(k))}</th>' + '<td class="num">—</td>' * (len(heads) - 2)
                         + value(c.t("cc.failed", f=len(lv["errors"]), n=lv["reps"])) + "</tr>")
                continue
            t, lat, mem, anon, model = lv["throughput"], lv["latency"], lv["memory"], lv["anon"], lv["model"]
            answered, share = lv["requests"] - lv["failed"], live_share(lv)
            body += (f'<tr><th scope="row">{esc(c.label(k))}</th>'
                     + value(c.t("cc.rps", v=c.num(t["median"], 1)) if t else "—")
                     + value(f'{c.ms(lat["median"])} · {c.ms(lat["p95"])} · {c.ms(lv["p99"])}')
                     + value(f'{c.ms(model["median"])} · {c.ms(model["p95"])}' if model else "—")
                     + cell(lv["orchestration"], c.ms)
                     + value(c.pct(share, 1) if share is not None else "—")
                     + value(c.mb(mem["median"]) if mem else "—", c.t("cc.anon", v=c.mb(anon["median"])) if anon else "")
                     + value(c.ms(lv["cpu"]["median"]) if lv["cpu"] else "—")
                     + value(c.t("lv.of", k=c.count(lv["faithful"]), n=c.count(answered)))
                     + value(c.t("lv.of", k=c.count(lv["correct"]), n=c.count(answered)))
                     + value(c.t("cc.failed", f=c.count(lv["failed"]), n=c.count(lv["requests"])))
                     + "</tr>")
    head = "".join(f"<th>{esc(h)}</th>" for h in heads)
    table = table_box(f"<table><thead><tr>{head}</tr></thead><tbody>{body}</tbody></table>", c.t("lv.table"))
    every = [lv for k in keys for lv in live[k].values()]
    spent = {field: sum(lv[field] for lv in every) for field in ("calls", "input_tokens", "output_tokens", "retries")}
    price = cfg.get("model_price_usd_mtok")
    cost = ""
    if price:
        usd = (spent["input_tokens"] * price[0] + spent["output_tokens"] * price[1]) / 1e6
        cost = c.t("lv.cost", usd=c.num(usd, 2))
    notes = f'<p class="note">{c.h("lv.faithful_h")}</p>'
    notes += (f'<p class="note">' + c.h("lv.spend_h", calls=c.count(spent["calls"]), tin=c.count(spent["input_tokens"]),
                                       tout=c.count(spent["output_tokens"]), cost=cost,
                                       retries=c.count(spent["retries"])) + "</p>")
    if any(lv["budget"] for lv in every):
        notes += f'<p class="note">{c.h("lv.budget_h")}</p>'
    seconds = lambda v: f"{c.num(v, 0 if float(v).is_integer() else 1)} s"  # noqa: E731
    lede = c.h("lv.lede_h", model=cfg.get("model", "?"), levels=", ".join(c.num(n) for n in cfg.get("live_concurrency", [])),
               window=seconds(cfg.get("live_window_s", 0)), warmup=seconds(cfg.get("live_warmup_s", 0)),
               reps=cfg.get("live_reps"))
    return f"""<section id="live"><h2>{esc(c.t("lv.title"))}</h2>
<p class="lede">{lede}</p>
{panels_html}
<p class="note">{esc(c.t("lv.note"))}</p>
{table}
{notes}{errors_block(c, "live")}</section>"""


def drift_note(c: Ctx, suite: str) -> str:
    found = c.a.drift(suite)
    if not found:
        return ""
    parts = [c.t("d.part", label=c.label(k), rho=c.signed(rho), n=n) + (c.t("d.flag") if abs(rho) >= 0.5 else "")
             for k, (rho, n) in found.items()]
    return f'<p class="note">{c.h("d.line_h", parts="; ".join(parts))}</p>'


def section_overhead(c: Ctx) -> str:
    a, o = c.a, c.a.overhead
    if not o:
        return ""
    keys = list(o)
    latency = a.config.get("sim_latency_ms")
    names = [(metric, c.t(f"o.{metric}")) for metric in ("startup", "between", "tail", "orchestration", "cpu")]
    rows = []
    for metric, name in names:
        cells = {}
        for key in keys:
            s = o[key]["summary"][metric]
            cells[key] = (s["p25"], s["median"], s["p75"],
                          c.t("chart.tip_metric", label=c.label(key), name=name, m=c.ms(s["median"]),
                              p25=c.ms(s["p25"]), p75=c.ms(s["p75"]), p95=c.ms(s["p95"]), n=s["n"])) if s else None
        rows.append((name, cells))
    breakdown = dot_range_chart(c, rows, keys, "ms", c.t("o.breakdown"))
    strip = strip_chart(c, [(k, o[k]["runs"]) for k in keys], c.t("o.strip"), latency)
    table_rows = [
        (c.t("o.wall"), "wall", c.ms, c.t("o.wall.hint")),
        (c.t("o.startup"), "startup", c.ms, c.t("o.startup.hint")),
        (c.t("o.model"), "model", c.ms, c.t("o.model.hint")),
        (c.t("o.between"), "between", c.ms, c.t("o.between.hint")),
        (c.t("o.tail"), "tail", c.ms, c.t("o.tail.hint")),
        (c.t("o.orchestration"), "orchestration", c.ms, c.t("o.orchestration.hint")),
        (c.t("o.cpu"), "cpu", c.ms, c.t("o.cpu.hint.tree" if a.cpu_tree else "o.cpu.hint.wait4")),
    ]
    if a.mem_field:
        table_rows.append((c.t("o.memory"), "rss", c.mb, c.t(f"o.memory.hint.{a.memory_method}")))
    table_rows.append((c.t("o.overlap"), "overlap", c.pct, c.t("o.overlap.hint")))
    head = "".join(f"<th>{esc(c.label(k))}</th>" for k in keys)
    body = "".join(f'<tr><th scope="row">{esc(name)}<span class="sub">{esc(hint)}</span></th>'
                   + "".join(cell(o[k]["summary"][metric], fmt) for k in keys) + "</tr>"
                   for name, metric, fmt, hint in table_rows)
    body += (f'<tr><th scope="row">{esc(c.t("o.correct"))}<span class="sub">{esc(c.t("o.correct.hint"))}</span></th>'
             + "".join(f'<td class="num">{o[k]["correct"]}/{o[k]["ok"]}</td>' for k in keys) + "</tr>")
    body += (f'<tr><th scope="row">{esc(c.t("o.errors"))}</th>'
             + "".join(f'<td class="num">{len(o[k]["errors"])}/{o[k]["n"]}</td>' for k in keys) + "</tr>")
    table = table_box(f'<table><thead><tr><th>{esc(c.t("o.metric"))}</th>{head}</tr></thead><tbody>{body}</tbody>'
                      f'</table>', c.t("o.table"))
    memory_note = "" if a.mem_field else (
        f'<p class="note">{c.h("o.memory.none_h" if a.memory_method == "none" else "o.memory.missing_h")}</p>')
    return f"""<section id="overhead"><h2>{esc(c.t("o.title"))}</h2>
<p class="lede">{c.h("o.lede_h", latency=c.ms(latency))}</p>
<figure>{breakdown}<figcaption>{esc(c.t("o.breakdown.caption"))}</figcaption></figure>
<figure>{strip}<figcaption>{esc(c.t("o.strip.caption"))}</figcaption></figure>
{table}
{memory_note}{drift_note(c, "overhead")}{errors_block(c, "overhead")}</section>"""


def section_scaling(c: Ctx) -> str:
    s = c.a.scaling
    if not s:
        return ""
    panels = "".join(f'<div class="panel">{line_panel(c, c.t(f"kind.{kind}"), series, c.t(f"kind.{kind}"))}</div>'
                     for kind, series in s.items())
    keys = [k for k in ORDER if any(k in series for series in s.values())]
    head = "".join(f"<th>{esc(c.label(k))}</th>" for k in keys)
    body = ""
    for kind, series in s.items():
        body += f'<tr class="group"><th colspan="{len(keys) + 1}">{esc(c.t(f"kind.{kind}"))}</th></tr>'
        steps = sorted({x for v in series.values() for x in v["by_steps"]})
        for count in steps:
            body += (f'<tr><th scope="row">{esc(c.t("sc.step1" if count == 1 else "sc.steps", n=c.num(count)))}</th>'
                     + "".join(cell(series.get(k, {}).get("by_steps", {}).get(count), c.ms) for k in keys) + "</tr>")
        for field in ("intercept", "slope"):
            cells = ""
            for k in keys:
                fit = series.get(k, {}).get("fit")
                interval = ci_text(c, fit[field + "_low"], fit[field + "_high"]) if fit and fit["ci"] else ""
                cells += ('<td class="num">—</td>' if not fit else
                          f'<td class="num"><strong>{c.ms(fit[field])}</strong><span class="sub">'
                          f'{esc(interval)}</span></td>')
            body += (f'<tr class="fit"><th scope="row">{esc(c.t(f"sc.{field}"))}<span class="sub">'
                     f'{esc(c.t(f"sc.{field}.hint"))}</span></th>{cells}</tr>')
    steps_text = ", ".join(c.num(x) for x in c.a.config.get("steps", []))
    table = table_box(f'<table><thead><tr><th>{esc(c.t("sc.head"))}</th>{head}</tr></thead><tbody>{body}</tbody>'
                      f'</table>', c.t("sc.table"))
    return f"""<section id="scaling"><h2>{esc(c.t("sc.title"))}</h2>
<p class="lede">{c.h("sc.lede_h", steps=steps_text)}</p>
{legend(c, keys)}<div class="panels">{panels}</div>
<p class="note">{esc(c.t("sc.note"))}</p>
{table}
{drift_note(c, "scaling")}{errors_block(c, "scaling")}</section>"""


def section_resume(c: Ctx) -> str:
    a, r = c.a, c.a.resume
    if not r:
        return ""
    figures = ""
    key_row = (f'<div class="legend"><span class="key"><i class="swatch" style="background:var(--call)"></i>'
               f'{esc(c.t("r.legend.call"))}</span><span class="key"><i class="swatch" style="background:'
               f'var(--critical)"></i>{esc(c.t("r.legend.repeated"))}</span><span class="key"><i class="dot" '
               f'style="background:var(--critical)"></i>{esc(c.t("r.legend.failed"))}</span><span class="key">'
               f'<i class="dot" style="background:var(--good)"></i>{esc(c.t("r.legend.done"))}</span></div>')
    for fault in ("intent", "kill"):
        if fault not in r:
            continue
        executions = {k: v["representative"] for k, v in r[fault].items() if v["representative"]}
        if executions:
            where = c.t(f"fault_short.{fault}")
            figures += (f'<figure>{key_row}{timeline_chart(c, executions, c.t("r.timeline", fault=where))}'
                        f'<figcaption>{esc(c.t("r.timeline.caption", fault=where))}</figcaption></figure>')
    body = ""
    for fault, variants in r.items():
        head = c.t(f"fault_head.{fault}") if f"fault_head.{fault}" in c.messages else fault
        body += f'<tr class="group"><th colspan="8">{esc(head)}</th></tr>'
        for key, v in variants.items():
            executed = ", ".join(v["executed"]) or "—"
            body += (f'<tr><th scope="row">{esc(c.label(key))}</th>'
                     f'<td class="num">{c.count(v["initial_calls"])}</td><td class="num">{c.count(v["resume_calls"])}'
                     f'</td><td class="num"><strong>{c.count(v["repeated"])}</strong></td><td>{esc(executed)}</td>'
                     f'{cell(v["resume_wall"], c.ms)}{cell(v["total_wall"], c.ms)}'
                     f'<td class="num">{v["recovered"]}/{v["n"]}</td></tr>')
    present = [f for f in FAULTS if f in r]
    places = [c.t(f"fault_where.{f}") for f in present]
    where = (c.t("r.where_one", list=places[0]) if len(places) == 1 else
             c.t("r.where_many", count=c.word("count_word", len(places)), list="; ".join(places)))
    resume_variants = {row["variant"] for row in a.suite("resume")}
    note = c.h("r.note_h")
    if "langgraph-cache" in resume_variants:
        note += c.h("r.note.lgcache_h")
    if "kill" in r:
        note += c.h("r.note.kill_h")
    table = table_box(
        f'<table><thead><tr><th>{esc(c.t("r.variant"))}</th><th>{esc(c.t("r.calls"))}<span class="sub">'
        f'{esc(c.t("r.first"))}</span></th>\n<th>{esc(c.t("r.calls"))}<span class="sub">{esc(c.t("r.resume"))}'
        f'</span></th><th>{esc(c.t("r.repeated"))}</th><th>{esc(c.t("r.steps"))}<span class="sub">'
        f'{esc(c.t("r.on_resume"))}</span></th>\n<th>{esc(c.t("r.recovery"))}<span class="sub">'
        f'{esc(c.t("r.median_iqr"))}</span></th><th>{esc(c.t("r.total"))}<span class="sub">'
        f'{esc(c.t("r.total.hint"))}</span></th>\n<th>{esc(c.t("r.correct"))}</th></tr></thead><tbody>{body}'
        f'</tbody></table>', c.t("r.table"))
    return f"""<section id="resume"><h2>{esc(c.t("r.title"))}</h2>
<p class="lede">{c.h("r.lede_h", where=where, latency=c.ms(a.config.get("sim_latency_ms")))}</p>
{figures}
{table}
<p class="note">{note}</p>
{drift_note(c, "resume")}{errors_block(c, "resume")}</section>"""


def comparison_block(c: Ctx, comparison) -> str:
    margin = comparison["margin_pp"]
    names = {"a": c.label(comparison["a"]), "b": c.label(comparison["b"])}
    verdict_head = (f'<th>{esc(c.t("q.cmp.verdict"))}<span class="sub">'
                    f'{esc(c.t("q.cmp.verdict.hint", m=c.count(margin)))}</span></th>' if margin is not None else "")
    body = ""
    for task in ("both", *TASKS):
        t = comparison["tasks"][task]
        diff, low, high = t["diff"]
        verdict = verdict_text(c, t["verdict"], margin)
        body += (f'<tr><th scope="row">{esc(c.t(f"Task.{task}"))}</th><td class="num">{t["n"]}</td>'
                 f'<td class="num"><strong>{c.pp(diff)}</strong><span class="sub">'
                 f'{esc(c.t("ci90"))}{c.pp(low)} … {c.pp(high)}</span></td>'
                 f'<td class="num">{c.num(t["p"], 3)}<span class="sub">'
                 f'{esc(c.t("q.cmp.discordant", a=t["only_a"], b=t["only_b"]))}</span></td>'
                 + (f'<td><strong>{esc(verdict)}</strong></td>' if margin is not None else "")
                 + f'<td class="num">{c.pct(t["agreement"])}</td><td class="num">{c.signed(t["kappa"])}</td></tr>')
    head = (f'<tr><th>{esc(c.t("q.cmp.task"))}</th><th>{esc(c.t("q.cmp.pairs"))}</th>'
            f'<th>{esc(c.t("q.cmp.diff"))}<span class="sub">{esc(c.t("q.cmp.diff.hint"))}</span></th>'
            f'<th>{esc(c.t("q.cmp.mcnemar"))}<span class="sub">{esc(c.t("q.cmp.mcnemar.hint"))}</span></th>'
            f'{verdict_head}<th>{esc(c.t("q.cmp.agree"))}<span class="sub">{esc(c.t("q.cmp.agree.hint"))}</span></th>'
            f'<th>{esc(c.t("q.cmp.kappa"))}</th></tr>')
    note = (c.h("q.cmp.note_h", m=c.count(margin), **names) if margin is not None else
            c.h("q.cmp.note_nomargin_h", **names))
    return (f'<h3>{esc(c.t("q.cmp.title", **names))}</h3>'
            + table_box(f'<table><thead>{head}</thead><tbody>{body}</tbody></table>', c.t("q.cmp.table"))
            + f'<p class="note">{note}</p>')


def section_quality(c: Ctx) -> str:
    a, q = c.a, c.a.quality
    if not q:
        return ""
    keys = list(q["variants"])
    rows = []
    for task in (*TASKS, "both"):
        name = c.t(f"Task.{task}")
        cells = {}
        for key in keys:
            v = q["variants"][key]
            value = v["both"] if task == "both" else v["accuracy"][task]
            cells[key] = (value[1], value[0], value[2],
                          c.t("q.chart.tip", label=c.label(key), name=name, p=c.pct(value[0], 1), low=c.pct(value[1]),
                              high=c.pct(value[2]), n=v["ok"])) if value else None
        rows.append((name, cells))
    chart = dot_range_chart(c, rows, keys, "pct", c.t("q.chart"), maximum=1)
    body = ""
    for key in keys:
        v = q["variants"][key]
        both = v["both"]
        body += (f'<tr><th scope="row">{esc(c.label(key))}</th>'
                 + "".join(f'<td class="num"><strong>{c.pct(v["accuracy"][t][0], 1)}</strong>'
                           f'<span class="sub">{c.pct(v["accuracy"][t][1])}–{c.pct(v["accuracy"][t][2])}</span></td>'
                           if v["accuracy"][t] else '<td class="num">—</td>' for t in TASKS)
                 + (f'<td class="num"><strong>{c.pct(both[0], 1)}</strong><span class="sub">{c.pct(both[1])}–'
                    f'{c.pct(both[2])}</span></td>' if both else '<td class="num">—</td>')
                 + f'<td class="num">{v["ok"]}/{v["n"]}</td>'
                 + f'<td class="num">{c.count(v["input_tokens"])} / {c.count(v["output_tokens"])}</td>'
                 + cell(v["api_ms"], c.ms) + cell(v["wall"], c.ms)
                 + f'<td class="num">{c.pct(v["model_share"])}</td></tr>')
    paired = q.get("paired")
    paired_text = ""
    if paired and paired["n"]:
        note = c.h("q.paired_h", n=paired["n"], a=c.label(paired["a"]), oa=paired["only_a"], b=c.label(paired["b"]),
                   ob=paired["only_b"], p=c.num(paired["p"], 3), agree=c.pct(paired["agree"] / paired["n"]))
        paired_text = f'<p class="note">{note}</p>'
    locale = a.manifest.get("dataset", {}).get("locale")
    misses = ""
    if q["misses"]:
        lines = ""
        for miss in q["misses"]:
            case = miss["case"]
            outs = ""
            for k in keys:
                output = miss["outputs"].get(k)
                if output is None:
                    outs += f'<td><span class="sub">{esc(c.t("q.failed_run"))}</span></td>'
                    continue
                outs += (f'<td class="{"wrong" if k in miss["wrong"] else ""}">'
                         f'{esc(output.get("scenario"))} / {esc(output.get("intent"))}</td>')
            lines += (f'<tr><td><span lang="{esc(locale)}">{esc(case.get("utt"))}</span><span class="sub">'
                      f'{esc(c.t("case"))} {esc(case.get("id"))}</span></td>'
                      f'<td>{esc(case.get("scenario"))} / {esc(case.get("intent"))}</td>{outs}</tr>')
        head = "".join(f"<th>{esc(c.label(k))}</th>" for k in keys)
        misses = (f'<details><summary>{esc(c.t("q.misses", n=len(q["misses"])))}</summary>'
                  + table_box(f'<table><thead><tr><th>{esc(c.t("q.utterance", locale=locale))}</th>'
                              f'<th>{esc(c.t("q.expected"))}</th>{head}</tr></thead><tbody>{lines}</tbody></table>',
                              c.t("q.misses.table"))
                  + '</details>')
    model = a.config.get("model")
    versions = sorted({m for v in q["variants"].values() for m in v["model_versions"]} - {model})
    model_text = (model or "") + (c.t("q.version", v=", ".join(versions)) if versions else "")
    if a.config.get("model_provider") == "bedrock":
        model_text += c.t("q.bedrock", id=a.config.get("model_id"))
    table = table_box(
        f'<table><thead><tr><th>{esc(c.t("r.variant"))}</th><th>{esc(c.t("Task.scenario"))}</th>'
        f'<th>{esc(c.t("Task.intent"))}</th><th>{esc(c.t("Task.both"))}</th>\n<th>{esc(c.t("q.answered"))}</th>'
        f'<th>{esc(c.t("q.tokens"))}<span class="sub">{esc(c.t("q.tokens.hint"))}</span></th>\n'
        f'<th>{esc(c.t("q.api"))}<span class="sub">{esc(c.t("q.api.hint"))}</span></th><th>{esc(c.t("q.wall"))}</th>'
        f'\n<th>{esc(c.t("q.share"))}</th></tr></thead><tbody>{body}</tbody></table>', c.t("q.table"))
    tail = "".join(comparison_block(c, found) for found in q["comparisons"]) + misses + drift_note(c, "quality") + errors_block(c, "quality")
    return f"""<section id="quality"><h2>{esc(c.t("q.title"))}</h2>
<p class="lede">{c.h("q.lede_h", model=model_text, locale=locale)}</p>
<figure>{chart}<figcaption>{esc(c.t("q.chart.caption"))}</figcaption></figure>
{table}
{paired_text}{tail}</section>"""


def errors_block(c: Ctx, suite: str) -> str:
    a = c.a
    failed = [row for row in a.suite(suite) if row["status"] != "ok"]
    if not failed:
        return ""
    counts = Counter((row["variant"], a.cause(row), scrub(row.get("error") or "")[:200]) for row in failed)
    items = "".join(f"<li><strong>{esc(c.label(k))}</strong> × {n} · {esc(c.t('cause.' + cause))}: "
                    f"<code>{esc(msg)}</code></li>" for (k, cause, msg), n in counts.most_common())
    return (f'<details class="errors"><summary>{esc(c.t("e.summary", n=len(failed)))}</summary><ul>{items}</ul>'
            f'</details>')


def source_of(a: Analysis, name: str) -> str | None:
    for base in (a.run_dir / "workflows", ROOT / "workflows"):
        if (base / name).exists():
            return (base / name).read_text(encoding="utf-8")
    return None


def loc(source: str) -> int:
    return sum(1 for line in source.splitlines()
               if line.strip() and not line.strip().startswith(("//", "#")))


def section_code(c: Ctx) -> str:
    sources = {}  # one per program: two build modes of the same code count once
    for key in c.a.engines:
        engine = ENGINES[key]
        text = source_of(c.a, engine.source)
        if text and engine.source not in sources:
            sources[engine.source] = (c.label(engine.cold.key), text)
    if len(sources) < 2:
        return ""
    if tuple(c.a.engines) == DEFAULT_ENGINES:
        mh, py = (loc(text) for _, text in sources.values())
        lede = c.h("code.lede_h", mh=mh, py=py)
    else:
        lede = c.h("code.lede.many_h", parts="; ".join(f"{label} {loc(text)}" for label, text in sources.values()))
    blocks = "\n".join(f"<details><summary>workflows/{name}</summary><pre><code>{esc(scrub(text))}</code></pre></details>"
                       for name, (_, text) in sources.items())
    return f"""<section id="codigo"><h2>{esc(c.t("code.title"))}</h2>
<p class="lede">{lede}</p>
<div class="code-pair">{blocks}</div>
</section>"""


def present_faults(a: Analysis) -> list[str]:
    """The faults the resume suite actually ran, in display order."""
    found = {row["fault"] for row in a.suite("resume")}
    return [f for f in FAULTS if f in found] + sorted(found - set(FAULTS))


def gib(meminfo_value) -> float | None:
    """A /proc/meminfo value ('8124452 kB') in GiB, or None when it doesn't parse."""
    if not meminfo_value:
        return None
    match = re.match(r"\s*(\d+)\s*kB", str(meminfo_value))
    return None if not match else int(match.group(1)) / 1024 / 1024


def method_rows(c: Ctx):
    a = c.a
    m, cfg, env = a.manifest, a.config, a.manifest.get("environment", {})
    dataset = m.get("dataset", {})
    order = cfg.get("order")
    resume_reps = cfg.get("resume_reps", cfg.get("reps"))
    config_rows = [
        (c.t("m.suites"), ", ".join(m.get("suites", []))),
        (c.t("m.seed"), c.t("m.seed.value", seed=cfg.get("seed"), locale=dataset.get("locale"),
                            partition=dataset.get("partition"))),
    ]
    if dataset.get("archive_sha256"):
        config_rows.append((c.t("m.archive"), dataset["archive_sha256"]))
    config_rows.append((c.t("m.locale_sha"), dataset.get("locale_sha256")))
    suites = m.get("suites", [])
    if "overhead" in suites:
        config_rows.append((c.t("m.overhead"), c.t("m.overhead.value", runs=cfg.get("runs"),
                                                   latency=c.ms(cfg.get("sim_latency_ms")))))
    if "scaling" in suites:
        config_rows.append((c.t("m.scaling"), c.t("m.scaling.value", steps=", ".join(map(str, cfg.get("steps", []))),
                                                  reps=cfg.get("scaling_reps", cfg.get("reps")))))
    if "resume" in suites:
        config_rows.append((c.t("m.resume"), c.t("m.resume.value", reps=resume_reps,
                                                 faults=", ".join(present_faults(a)))))
    if "concurrency" in suites:
        config_rows.append((c.t("m.concurrency"), c.t(
            "m.concurrency.value", workers=cfg.get("langgraph_workers", "—"),
            levels=", ".join(map(str, cfg.get("concurrency", []))),
            window=f"{c.num(cfg.get('concurrency_window_s') or 0, 1)} s",
            warmup=f"{c.num(cfg.get('concurrency_warmup_s') or 0, 1)} s", reps=cfg.get("concurrency_reps"),
            latency=c.ms(cfg.get("sim_latency_ms")))))
    if "live" in suites:
        seconds = lambda v: f"{c.num(v or 0, 1)} s"  # noqa: E731
        config_rows.append((c.t("m.live"), c.t(
            "m.live.value", model=cfg.get("model"), provider=cfg.get("model_provider"),
            levels=", ".join(map(str, cfg.get("live_concurrency", []))), window=seconds(cfg.get("live_window_s")),
            warmup=seconds(cfg.get("live_warmup_s")), reps=cfg.get("live_reps"), cap=cfg.get("max_calls"),
            made=m.get("model_api_calls", 0))))
    if "quality" in suites:
        config_rows.append((c.t("m.quality"), c.t("m.quality.value", cases=cfg.get("quality_cases"),
                                                  cap=cfg.get("max_calls"), made=m.get("model_api_calls", m.get("gemini_api_calls", 0)))))
        if a.margin_pp is not None:
            config_rows.append((c.t("m.margin"), c.t("m.margin.value", m=c.count(a.margin_pp))))
    by_suite = defaultdict(list)
    for suite in suites:
        names = ", ".join(c.label(k) for k in a.variants(a.suite(suite)))
        if names:
            by_suite[names].append(suite)
    if by_suite:
        config_rows.append((c.t("m.variants"), " · ".join(f"{', '.join(s)}: {names}" for names, s in by_suite.items())))
    config_rows.append((c.t("m.warmup"), c.t("m.warmup.value", n=cfg.get("warmup"))))
    config_rows.append((c.t("m.order"), c.t("m.order.shuffle", seed=cfg.get("order_seed", cfg.get("seed")))
                        if order == "shuffle" else c.t("m.order.rotate") if order else c.t("m.order.legacy")))
    config_rows.append((c.t("m.memory"), c.t(f"m.memory.{a.memory_method}")))
    if a.memory_method == "cgroup":
        calibration = cfg.get("calibration")
        config_rows.append((c.t("m.calibration"), c.t("m.calibration.value", launcher=c.ms(calibration["launcher_ms"]),
                                                      plain=c.ms(calibration.get("plain_start_ms")),
                                                      n=calibration.get("samples"))
                            if calibration else c.t("m.calibration.missing")))
    if "cpus" in cfg:
        cpus = cfg.get("cpus") or {}
        config_rows.append((c.t("m.affinity"), c.t("m.affinity.value", h=cpus.get("harness") or c.t("m.affinity.any"),
                                                   w=cpus.get("workload") or c.t("m.affinity.any"))
                            if cpus.get("harness") or cpus.get("workload") else c.t("m.affinity.none")))
    load = m.get("load") or {}
    if load:
        parts = [f"{c.t('m.load.start', suite=s)} {c.num(v['start'][0], 2)}" for s, v in load.items()
                 if s != "end" and isinstance(v, dict) and v.get("start")]
        if load.get("end"):
            parts.append(f"{c.t('m.load.end')} {c.num(load['end'][0], 2)}")
        if parts:
            config_rows.append((c.t("m.load"), " · ".join(parts)))
    config_rows.append((c.t("m.duration"), f"{c.num(m.get('duration_s') or 0, 1)} s"
                        + (c.t("m.interrupted") if m.get("interrupted") else "")))

    mhl = env.get("mhl")
    env_rows = [("mhl", " · ".join(x for x in (mhl, env.get("mhl_sha256") and f"sha256 {env['mhl_sha256']}") if x))]
    provenance = env.get("provenance")
    if isinstance(provenance, dict) and provenance:
        env_rows.append((c.t("m.provenance"), " · ".join(f"{k} {v}" for k, v in provenance.items())))
    lock = ((env.get("extensions_lock") or {}).get("extensions") or {}).get("mhl.model.google") or {}
    tag = re.search(r"/download/([^/]+)/", lock.get("source") or "")
    extension = " · ".join(x for x in (f"mhl.model.google {env.get('mhl_model_google')}",
                                       tag and tag.group(1), lock.get("sha256") and f"sha256 {lock['sha256']}") if x)
    env_rows.append((c.t("m.extension"), extension))
    if env.get("official_list_sha256"):
        env_rows.append((c.t("m.official"), f"sha256 {env['official_list_sha256']}"))
    for key in a.engines:
        if key == "langgraph":
            env_rows.append(("LangGraph", f"{env.get('langgraph')} · langgraph-checkpoint-sqlite "
                                          f"{env.get('langgraph_checkpoint_sqlite')}"))
        elif key != REFERENCE:
            found = (env.get("engines") or {}).get(key) or {}
            env_rows.append((c.label(key), " · ".join(f"{name} {v}" for name, v in found.items() if v) or "—"))
    python = env.get("python")
    build = env.get("python_build")
    env_rows.append(("Python", build or python))
    if env.get("packages_sha256"):
        env_rows.append((c.t("m.packages"), c.t("m.packages.value", n=len(env.get("packages") or []),
                                                sha=env["packages_sha256"])))
    ec2 = env.get("ec2") or {}
    machine = [ec2.get("instance_type"), env.get("cpu"), env.get("cores") and c.t("m.cores", n=env["cores"]),
               " ".join(x for x in (env.get("os_release") or env.get("os"), env.get("machine")) if x)]
    env_rows.append((c.t("m.machine"), " · ".join(str(x) for x in machine if x)))
    if ec2:
        env_rows.append(("EC2", " · ".join(str(ec2[k]) for k in ("availability_zone", "region", "ami_id")
                                           if ec2.get(k) and not (k == "region" and ec2.get("availability_zone")))))
    details = env.get("cpu_details") or {}
    if details:
        env_rows.append((c.t("m.cpu_details"), " · ".join(f"{k}: {v}" for k, v in details.items())))
    memory = env.get("memory") or {}
    total = gib(memory.get("MemTotal"))
    if total:
        swap = gib(memory.get("SwapTotal"))
        env_rows.append((c.t("m.ram"), c.t("m.ram.value", total=f"{c.num(total, 1)} GiB")
                         + (c.t("m.ram.swap", swap=f"{c.num(swap, 1)} GiB") if swap else "")))
    kernel = [f"clocksource {env['clocksource']}" if env.get("clocksource") else None,
              f"THP {env['transparent_hugepage']}" if env.get("transparent_hugepage") else None]
    if any(kernel):
        env_rows.append((c.t("m.kernel"), " · ".join(x for x in kernel if x)))
    if env.get("work_dir_fs"):
        env_rows.append((c.t("m.workfs"), c.t("m.workfs.value", fs=env["work_dir_fs"])))
    env_rows.append((c.t("m.commit"), env.get("repo_commit")))
    return config_rows, env_rows


def method_items(c: Ctx) -> list[str]:
    a = c.a
    cfg, env, suites = a.config, a.manifest.get("environment", {}), a.manifest.get("suites", [])
    fs = env.get("work_dir_fs")
    items = [c.h("m.fresh_h", fs=c.h("m.fresh.fs_h", fs=fs) if fs else Raw("")), c.h("m.gateway_h"),
             c.h(f"m.cpu.{a.memory_method}_h",
                 **({"cache": c.h("m.cpu.cgroup.cache_h")} if a.memory_method == "cgroup" else {}))]
    if a.memory_method == "cgroup":
        calibration = cfg.get("calibration")
        items.append(c.h("m.calibration_h", launcher=c.ms(calibration["launcher_ms"]), n=calibration.get("samples"),
                         missed=c.t("m.calibration.missed") if a.launch_delay_missed else "")
                     if calibration else c.h("m.calibration_missing_h"))
    items.append(c.h("m.order.shuffle_h", seed=cfg.get("order_seed", cfg.get("seed")))
                 if cfg.get("order") == "shuffle" else c.h("m.order.rotate_h"))
    if "cpus" in cfg:
        cpus = cfg.get("cpus") or {}
        items.append(c.h("m.affinity_h", h=cpus.get("harness") or c.t("m.affinity.any"),
                         w=cpus.get("workload") or c.t("m.affinity.any"))
                     if cpus.get("harness") or cpus.get("workload") else c.h("m.affinity.none_h"))
    if cfg.get("warmup"):
        items.append(c.h("m.warmup_h", n=cfg["warmup"]))
    if any(row.get("seq") is not None for row in a.rows):
        items.append(c.h("m.drift_h"))
    if "concurrency" in suites:
        items.append(c.h("m.concurrency_h", workers=cfg.get("langgraph_workers", "—")))
        asked = cfg.get("concurrency_window_s") or 0
        longest = max((row.get("window_s") or 0 for row in a.suite("concurrency")), default=0)
        if longest > asked:
            items.append(c.h("m.concurrency.stretched_h", asked=f"{c.num(asked, 1)} s", longest=f"{c.num(longest, 1)} s"))
    if "quality" in suites:
        items.append(c.h("m.retries_h"))
    sync = (c.a.config.get("langgraph_sqlite_synchronous") or "FULL").upper()  # runs before the flag: FULL
    if tuple(a.engines) == DEFAULT_ENGINES:
        items.append(c.h("m.checkpoints.normal_h" if sync == "NORMAL" else "m.checkpoints.full_h"))
    else:
        items.append(c.h("m.checkpoints.many_h", sync=sync))
        items += [c.h(f"m.engine.{key}_h") for key in a.engines if f"m.engine.{key}_h" in c.messages]
    faults = present_faults(a)
    if "resume" in suites and faults:
        listed = "".join(f"<li>{c.h(f'fault_method.{fault}_h')}</li>" for fault in faults
                         if f"fault_method.{fault}_h" in c.messages)
        items.append(Raw(f'{c.h("m.faults_h")}<ul class="plain">{listed}</ul>'))
        variants = a.variants(a.suite("resume"))
        if variants:
            # Schema 3 recorded how each variant runs; before it, only the label is certain.
            described = [c.h(f"variant_method.{k}_h") if a.schema >= 3 and f"variant_method.{k}_h" in c.messages
                         else esc(c.label(k)) for k in variants]
            items.append(c.h("m.variants_h", list=Raw(c.join(described))))
    if "quality" in suites and a.margin_pp is not None:
        items.append(c.h("m.equivalence_h", m=c.count(a.margin_pp)))
    return items


def limit_items(c: Ctx) -> list[str]:
    a = c.a
    cfg, env = a.config, a.manifest.get("environment", {})
    serving = "concurrency" in a.manifest.get("suites", [])
    items = [c.h("m.limit.cold.serve_h" if serving else "m.limit.cold_h"), c.h("m.limit.urllib_h"), c.h("m.limit.gateway_h"),
             c.h("m.limit.memory_h", this=c.h(f"m.limit.memory.{a.memory_method}_h"))]
    if {"quality", "live"} & set(a.manifest.get("suites", [])) and cfg.get("model_provider") == "bedrock":
        items.append(c.h("m.limit.bedrock_h", id=cfg.get("model_id"), region=cfg.get("model_region")))
    kill = (a.resume or {}).get("kill")
    if kill:
        mhl, cached, lg = kill.get("mhl"), kill.get("mhl-cache"), kill.get("langgraph")
        as_documented = (reran_domain(mhl) and mhl["repeated"] > 0
                         and (not cached or cached["ok"] and cached["repeated"] == 0)
                         and (not lg or lg["ok"] and lg["repeated"] == 0)
                         and all(k.startswith(("mhl", "langgraph")) for k in kill))
        if as_documented:
            items.append(c.h("m.limit.kill_h"))
        else:
            items.append(c.h("m.limit.kill.data_h", parts="; ".join(
                f"{c.label(k)} {c.count(v['repeated'])}" for k, v in kill.items() if v["ok"])))
    ec2 = (env.get("ec2") or {}).get("instance_type")
    cpus = cfg.get("cpus") or {}
    where = Raw("")
    if ec2:
        where = Raw(c.h("m.limit.machine.ec2_h", type=ec2)
                    + (c.h("m.limit.machine.cpus_h") if cpus.get("harness") and cpus.get("workload") else ""))
    elif cpus.get("harness") and cpus.get("workload"):
        where = c.h("m.limit.machine.cpus_h")
    items.append(c.h("m.limit.machine_h", where=where))
    if (cfg.get("langgraph_sqlite_synchronous") or "FULL").upper() == "FULL" and env.get("os", "").startswith("Linux"):
        items.append(c.h("m.limit.fsync_h"))
    if serving:
        items.append(c.h("m.limit.concurrency_h", workers=cfg.get("langgraph_workers", "—")))
    items.append(c.h("m.limit.author_h" if tuple(a.engines) == DEFAULT_ENGINES else "m.limit.author.many_h"))
    return items


def build_notes(c: Ctx) -> str:
    env = c.a.manifest.get("environment", {})
    version = env.get("mhl") or ""
    provenance = env.get("provenance") if isinstance(env.get("provenance"), dict) else {}
    notes = []
    if provenance.get("release"):
        notes.append(c.h("m.release_h", release=provenance["release"]))
    elif "dirty" in version:
        notes.append(c.h("m.dirty_h", v=version.split()[-1]))
    elif re.search(r"-\d+-g[0-9a-f]+", version):
        notes.append(c.h("m.untagged_h", v=version.split()[-1]))
    return "".join(f'<p class="note">{note}</p>' for note in notes)


def section_method(c: Ctx) -> str:
    config_rows, env_rows = method_rows(c)
    table = lambda rows: "".join(f'<tr><th scope="row">{esc(k)}</th><td>{esc(scrub(v))}</td></tr>'  # noqa: E731
                                 for k, v in rows)
    measured = "".join(f"<li>{item}</li>" for item in method_items(c))
    limits = "".join(f"<li>{item}</li>" for item in limit_items(c))
    run = c.a.run_id
    if c.site:
        page = "report.html" if c.lang == "pt" else f"report-{c.lang}.html"
        license_url = f"benchmarks/{run}/MASSIVE-LICENSE.txt"
        data = (f'<p class="note">{c.h("m.site_data_h", run=run, page=page, source=SOURCE_URL)}</p>'
                f'<p class="note">{c.h("m.license_h", massive=MASSIVE_URL, license=license_url)}</p>')
    else:
        data = f'<p class="note">{c.h("m.data_h", run=run, flag="" if c.lang == "pt" else f" --lang {c.lang}")}</p>'
    return f"""<section id="metodo"><h2>{esc(c.t("m.title"))}</h2>
<div class="two"><table><tbody>{table(config_rows)}</tbody></table><table><tbody>{table(env_rows)}</tbody></table></div>
<h3>{esc(c.t("m.measured"))}</h3>
<ul class="plain">{measured}</ul>
<h3>{esc(c.t("m.limits"))}</h3>
<ul class="plain">{limits}</ul>
{build_notes(c)}{data}
</section>"""


CSS = """
:root{color-scheme:light;--page:#f9f9f9;--surface:#fff;--ink:#191919;--ink-2:#666;--grid:#e7e7e7;--axis:#c2c2c2;
--border:rgba(11,11,11,.10);--series-1:#257de0;--series-2:#f47230;--series-3:#00b894;--series-4:#8a63d2;
--series-5:#4e5d04;--series-6:#a13b85;--series-7:#ef93bc;--series-8:#3d9d80;--track:#efefef;--call:#8a8a8a;--critical:#dc3c3d;--good:#0aac23;--wash:rgba(37,125,224,.07);--code:#f3f3f3}
@media (prefers-color-scheme:dark){:root{color-scheme:dark;--page:#0b0b0b;--surface:#191919;--ink:#efefef;--ink-2:#9c9c9c;
--grid:#303030;--axis:#474747;--border:rgba(255,255,255,.10);--series-1:#338ced;--series-2:#e76624;--series-3:#00a888;
--series-4:#a387e6;--series-5:#895709;--series-6:#93398e;--series-7:#d95c9a;--series-8:#04785d;--track:#2a2a2a;--call:#8c8c8c;--wash:rgba(51,140,237,.12);--code:#222}}
*{box-sizing:border-box}
body{margin:0;background:var(--page);color:var(--ink);font:15px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:1000px;margin:0 auto;padding:32px 24px 64px}
header h1{font-size:26px;margin:0 0 4px;letter-spacing:-.01em}
header p{margin:0;color:var(--ink-2)}header a{color:var(--ink-2)}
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
.kv i,.key i{display:inline-block;width:10px;height:10px;border-radius:2px;flex:none}.swatch-line{flex:none}
.kv b{margin-left:auto;font-size:18px;font-weight:600;white-space:nowrap}
.legend{display:flex;flex-wrap:wrap;gap:6px 18px;font-size:13px;color:var(--ink-2);margin:4px 0 8px}
.key{display:inline-flex;align-items:center;gap:6px}
figure{margin:12px 0 20px}figcaption{font-size:13px;color:var(--ink-2);margin-top:4px;max-width:80ch}
.chart-scroll{overflow-x:auto}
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

SECTION_IDS = ("resumo", "overhead", "scaling", "resume", "concurrency", "live", "quality", "codigo", "metodo")


def sections(c: Ctx) -> list[str]:
    return [section_summary(c), section_overhead(c), section_scaling(c), section_resume(c),
            section_concurrency(c), section_live(c), section_quality(c), section_code(c), section_method(c)]


def page_name(lang: str) -> str:
    return "report.html" if lang == "pt" else f"report-{lang}.html"


def page(title: str, lang: str, header: str, nav: str, body: str) -> str:
    """The self-contained page shell (CSS, tooltip script) shared with compare.py."""
    return f"""<!DOCTYPE html>
<html lang="{HTML_LANG[lang]}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{esc(title)}</title><style>{CSS}</style></head>
<body><main>
{header}
<nav>{nav}</nav>
{body}
</main><div id="tip" role="tooltip" hidden></div><script>{SCRIPT}</script></body></html>
"""


def build(run_dir, lang: str = "pt", site: bool = False) -> str:
    """The whole page, or with site=True only the <section> fragments for docs/site."""
    c = Ctx(Analysis(run_dir), lang, site)
    parts = sections(c)
    if site:
        return "\n\n".join(part for part in parts if part) + "\n"
    m, env = c.a.manifest, c.a.manifest.get("environment", {})
    nav = "".join(f'<a href="#{key}">{esc(c.t("nav." + key))}</a>' for key in SECTION_IDS
                  if any(f'<section id="{key}"' in s for s in parts))
    other = "en" if lang == "pt" else "pt"
    rivals = [f"LangGraph {env.get('langgraph')}" if key == "langgraph" else c.label(key)
              for key in c.a.engines if key != REFERENCE]
    names = " × ".join(c.label(key) for key in c.a.engines)
    subtitle = (f"{esc(m.get('started_at', '')[:16].replace('T', ' '))} · {esc(', '.join(m.get('suites', [])))} · "
                f"{esc(env.get('mhl'))} × {esc(' × '.join(rivals))} · {esc(env.get('cpu'))} · "
                f'<a href="{page_name(other)}" hreflang="{HTML_LANG[other]}">{esc(c.t("p.other"))}</a>')
    header = f"<header><h1>{esc(names)}</h1><p>{subtitle}</p></header>"
    return page(c.t("p.title", names=names), lang, header, nav, "".join(parts))


def write(run_dir, lang: str = "pt") -> Path:
    path = Path(run_dir) / page_name(lang)
    path.write_text(build(run_dir, lang), encoding="utf-8")
    return path


def write_site(run_dir, lang: str = "pt") -> Path:
    path = Path(run_dir) / f"site-{lang}.html"
    path.write_text(build(run_dir, lang, site=True), encoding="utf-8")
    return path


def resolve_run(name: str) -> Path:
    target = Path(name)
    if not target.is_absolute() and not target.exists():
        target = ROOT / "runs" / name
    return target


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Regenerates a run's report (report.html / report-<lang>.html).")
    parser.add_argument("run", help="run directory (or its name under runs/)")
    parser.add_argument("--lang", choices=LANGS, default="pt", help="page language (default: pt)")
    parser.add_argument("--site", action="store_true",
                        help="write only the <section> fragments for docs/site to site-<lang>.html")
    args = parser.parse_args(argv)
    target = resolve_run(args.run)
    if not (target / "manifest.json").exists():
        parser.error(f"no manifest.json in {args.run}")
    if args.site:
        print(write_site(target, args.lang))
        return 0
    print(write(target, args.lang))
    print(console_summary(target, args.lang))
    return 0


if __name__ == "__main__":
    sys.exit(main())

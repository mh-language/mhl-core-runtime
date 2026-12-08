# Classifica uma frase do MASSIVE: domínio e intenção em paralelo (LangGraph).
# O gateway do benchmark responde no lugar da API do Gemini.
# Uso: classify_langgraph.py '<inputs json>' [--resume]
import json
import os
import sys
from typing import TypedDict
from urllib.request import Request, urlopen

from langgraph.checkpoint.sqlite import SqliteSaver
from langgraph.graph import END, START, StateGraph
from langgraph.types import CachePolicy

from checkpoint_db import checkpoint_db, node_cache


class State(TypedDict, total=False):
    scenario_prompt: str
    intent_prompt: str
    scenario: str
    intent: str


class InjectedFailure(Exception):
    pass


def post(path, payload):
    request = Request(os.environ["BENCH_GATEWAY"] + path, json.dumps(payload).encode(),
                      {"Content-Type": "application/json"})
    with urlopen(request, timeout=60) as response:
        return json.load(response)


def classify(prompt):
    result = post(f"/v1beta/models/{os.environ['BENCH_MODEL']}:generateContent",
                  {"contents": [{"role": "user", "parts": [{"text": prompt}]}]})
    parts = result["candidates"][0]["content"]["parts"]
    return json.loads("".join(p["text"] for p in parts if not p.get("thought")))["label"]


def domain(state):
    return {"scenario": classify(state["scenario_prompt"])}


def intent(state):
    # Falha injetada: espera a chamada de domínio terminar e falha antes de chamar o modelo.
    # Com "kill", o gateway mata o processo durante essa espera (uma queda no meio do grupo).
    if os.environ["BENCH_FAULT"] in ("intent", "kill"):
        post("/fault", {})
        raise InjectedFailure("injected benchmark failure")
    return {"intent": classify(state["intent_prompt"])}


def done(state):
    # Falha injetada: as duas classificações já terminaram.
    if os.environ["BENCH_FAULT"] == "done":
        raise InjectedFailure("injected benchmark failure")
    return {}


def main():
    # BENCH_NODE_CACHE=1: as classificações usam o cache de nó do LangGraph, guardado no diretório
    # da execução, como o cache de agente do MHL. A chave é o que o nó manda ao modelo (modelo +
    # prompt), como a do MHL; a padrão é o estado inteiro, que muda quando a thread já tem rótulos.
    cached = os.environ.get("BENCH_NODE_CACHE") == "1"
    builder = StateGraph(State)
    for node, prompt in ((domain, "scenario_prompt"), (intent, "intent_prompt"), (done, None)):
        policy = None
        if cached and prompt:
            policy = CachePolicy(key_func=lambda state, field=prompt: f"{os.environ['BENCH_MODEL']}\n{state[field]}",
                                 ttl=600)
        builder.add_node(node.__name__, node, cache_policy=policy)
    builder.add_edge(START, "domain")
    builder.add_edge(START, "intent")
    builder.add_edge(["domain", "intent"], "done")
    builder.add_edge("done", END)
    config = {"configurable": {"thread_id": "benchmark"}}
    inputs = None if "--resume" in sys.argv else json.loads(sys.argv[1])
    executed = []
    conn = checkpoint_db("state.sqlite")
    try:
        graph = builder.compile(checkpointer=SqliteSaver(conn), cache=node_cache("cache.sqlite") if cached else None)
        try:
            for update in graph.stream(inputs, config, stream_mode="updates", durability="sync"):
                # Na retomada, o LangGraph reemite a escrita salva de um nó já concluído com
                # __metadata__.cached: o nó não executou de novo.
                if not (update.get("__metadata__") or {}).get("cached"):
                    executed.extend(name for name in update if not name.startswith("__"))
        except InjectedFailure as error:
            print(json.dumps({"ok": False, "error": str(error), "executed": executed}))
            return 1
        values = graph.get_state(config).values
    finally:
        conn.close()
    print(json.dumps({"ok": True, "executed": executed, "vars": values}))
    return 0


if __name__ == "__main__":
    sys.exit(main())

# O workflow de classificação do LangGraph servido como ferramenta MCP: o par do `mhl serve mcp
# --http` na suíte concurrency. O LangGraph não traz um servidor MCP; este usa o SDK oficial do MCP
# (MCPServer, Streamable HTTP), sem estado entre requisições e com respostas JSON, sob o uvicorn com
# um processo por CPU dos orquestradores, para usar as mesmas CPUs que o MHL usa (o modo sem estado
# deixa qualquer processo atender qualquer requisição).
#
# Cada processo compila o grafo uma vez, com os mesmos nós de classify_langgraph.py, e guarda os
# checkpoints num SQLite próprio (WAL, como nas outras suítes); cada chamada é uma thread nova do
# grafo. O grafo é síncrono, como em classify_langgraph.py, e roda numa thread do anyio; o limite
# padrão do anyio (40 threads por processo) sobe para BENCH_LANGGRAPH_THREADS, para que o limite
# não seja uma fila escondida.
#
# Uso: python -m uvicorn classify_langgraph_mcp:app --app-dir workflows --workers N --port P
import os
from typing import TypedDict
from uuid import uuid4

import anyio.to_thread
from langgraph.checkpoint.sqlite import SqliteSaver
from langgraph.graph import END, START, StateGraph
from mcp.server.mcpserver import MCPServer
from starlette.responses import PlainTextResponse

from checkpoint_db import checkpoint_db
from classify_langgraph import State, domain, done, intent

THREADS = int(os.environ.get("BENCH_LANGGRAPH_THREADS", "256"))


class Classification(TypedDict):
    scenario: str
    intent: str


def build():
    builder = StateGraph(State)
    for node in (domain, intent, done):
        builder.add_node(node.__name__, node)
    builder.add_edge(START, "domain")
    builder.add_edge(START, "intent")
    builder.add_edge(["domain", "intent"], "done")
    builder.add_edge("done", END)
    return builder.compile(checkpointer=SqliteSaver(checkpoint_db(f"state-{os.getpid()}.sqlite")))


GRAPH = build()
server = MCPServer("mhl-bench-langgraph", log_level="WARNING")


def run(scenario_prompt: str, intent_prompt: str) -> Classification:
    values = GRAPH.invoke({"scenario_prompt": scenario_prompt, "intent_prompt": intent_prompt},
                          {"configurable": {"thread_id": uuid4().hex}}, durability="sync")
    return {"scenario": values["scenario"], "intent": values["intent"]}


@server.tool(name="Classify", description="Classifica o domínio e a intenção de uma frase.")
async def classify(scenario_prompt: str, intent_prompt: str) -> Classification:
    limiter = anyio.to_thread.current_default_thread_limiter()
    if limiter.total_tokens < THREADS:
        limiter.total_tokens = THREADS
    return await anyio.to_thread.run_sync(run, scenario_prompt, intent_prompt)


@server.custom_route("/readyz", methods=["GET"])
async def readyz(_request):
    return PlainTextResponse("ok")


app = server.streamable_http_app(json_response=True, stateless_http=True)

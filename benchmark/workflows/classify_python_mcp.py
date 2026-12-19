# O workflow de classify_python.py servido como ferramenta MCP, do mesmo jeito que o do LangGraph
# (classify_langgraph_mcp.py): o SDK oficial do MCP, sem estado, com respostas JSON, sob o uvicorn com
# um processo por CPU dos orquestradores, e um SQLite de checkpoints por processo. A diferença entre os
# dois servidores é só o grafo.
#
# Uso: python -m uvicorn classify_python_mcp:app --app-dir workflows --workers N --port P
import os
from concurrent.futures import ThreadPoolExecutor
from typing import TypedDict
from uuid import uuid4

import anyio.to_thread
from mcp.server.mcpserver import MCPServer
from starlette.responses import PlainTextResponse

from classify_python import Checkpoints, run_workflow

THREADS = int(os.environ.get("BENCH_LANGGRAPH_THREADS", "256"))


class Classification(TypedDict):
    scenario: str
    intent: str


CHECKPOINTS = Checkpoints(f"state-{os.getpid()}.sqlite")
POOL = ThreadPoolExecutor(2 * THREADS)  # dois ramos por requisição: o pool nunca é uma fila escondida
server = MCPServer("mhl-bench-python", log_level="WARNING")


def run(scenario_prompt: str, intent_prompt: str) -> Classification:
    inputs = {"scenario_prompt": scenario_prompt, "intent_prompt": intent_prompt}
    return run_workflow(CHECKPOINTS, POOL, uuid4().hex, inputs, [])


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

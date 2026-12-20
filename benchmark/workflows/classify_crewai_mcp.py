# O workflow de classificação do CrewAI servido como ferramenta MCP, como o do LangGraph
# (classify_langgraph_mcp.py): o CrewAI não traz um servidor MCP, então este usa o SDK oficial do MCP, sem
# estado entre requisições, com respostas JSON, sob o uvicorn com um processo por CPU dos orquestradores.
# O SDK é a versão 1 (FastMCP), porque o CrewAI exige mcp<2; os outros servidores Python usam a 2.
#
# Cada chamada é um Flow novo, com os checkpoints num diretório temporário próprio, como no servidor do MHL.
# O Flow roda no laço de eventos (kickoff_async) e os métodos síncronos dele em threads; o limite padrão do
# asyncio (CPUs + 4) sobe, para que não seja uma fila escondida.
#
# Uso: python -m uvicorn classify_crewai_mcp:app --app-dir workflows --workers N --port P
import asyncio
import os
from concurrent.futures import ThreadPoolExecutor
from tempfile import TemporaryDirectory
from typing import TypedDict

from crewai.events.utils.console_formatter import set_suppress_console_output
from mcp.server.fastmcp import FastMCP
from starlette.responses import PlainTextResponse

from classify_crewai import Classify, checkpoints

# Dois ramos por requisição, como no servidor em Python puro.
THREADS = ThreadPoolExecutor(2 * int(os.environ.get("BENCH_LANGGRAPH_THREADS", "256")))


class Classification(TypedDict):
    scenario: str
    intent: str


server = FastMCP("mhl-bench-crewai", log_level="WARNING", json_response=True, stateless_http=True)


@server.tool(name="Classify", description="Classifica o domínio e a intenção de uma frase.")
async def classify(scenario_prompt: str, intent_prompt: str) -> Classification:
    set_suppress_console_output(True)
    asyncio.get_running_loop().set_default_executor(THREADS)
    with TemporaryDirectory(prefix="crewai-") as directory:
        flow = Classify(checkpoint=checkpoints(directory))
        await flow.kickoff_async(inputs={"scenario_prompt": scenario_prompt, "intent_prompt": intent_prompt})
    return {"scenario": flow.state.scenario, "intent": flow.state.intent}


@server.custom_route("/readyz", methods=["GET"])
async def readyz(_request):
    return PlainTextResponse("ok")


app = server.streamable_http_app()

# Cadeia de K passos sequenciais (LangGraph), para medir o custo de cada passo.
# kind "plain": o passo só atualiza o estado. kind "agent": o passo chama o modelo.
# Uso: chain_langgraph.py <K> <plain|agent> '<inputs json>'
import json
import operator
import os
import sys
from typing import Annotated, TypedDict
from urllib.request import Request, urlopen

from langgraph.checkpoint.sqlite import SqliteSaver

from checkpoint_db import checkpoint_db
from langgraph.graph import END, START, StateGraph


class State(TypedDict, total=False):
    topic: str
    trail: Annotated[list[str], operator.add]


def generate(prompt):
    request = Request(
        f"{os.environ['BENCH_GATEWAY']}/v1beta/models/{os.environ['BENCH_MODEL']}:generateContent",
        json.dumps({"contents": [{"role": "user", "parts": [{"text": prompt}]}]}).encode(),
        {"Content-Type": "application/json"})
    with urlopen(request, timeout=60) as response:
        result = json.load(response)
    return "".join(p["text"] for p in result["candidates"][0]["content"]["parts"])


def make_step(index, kind):
    def step(state):
        value = generate(f"passo {index}: {state['topic']}") if kind == "agent" else str(index)
        return {"trail": [value]}
    return step


def main():
    steps, kind, inputs = int(sys.argv[1]), sys.argv[2], json.loads(sys.argv[3])
    builder = StateGraph(State)
    previous = START
    for index in range(1, steps + 1):
        builder.add_node(f"s{index}", make_step(index, kind))
        builder.add_edge(previous, f"s{index}")
        previous = f"s{index}"
    builder.add_edge(previous, END)
    config = {"configurable": {"thread_id": "benchmark"}}
    executed = []
    conn = checkpoint_db("state.sqlite")
    try:
        graph = builder.compile(checkpointer=SqliteSaver(conn))
        for update in graph.stream(inputs, config, stream_mode="updates", durability="sync"):
            executed.extend(name for name in update if not name.startswith("__"))
        values = graph.get_state(config).values
    finally:
        conn.close()
    print(json.dumps({"ok": True, "executed": executed, "vars": values}))
    return 0


if __name__ == "__main__":
    sys.exit(main())

# Cadeia de K passos sequenciais (CrewAI Flows), para medir o custo de cada passo: um método por passo, cada
# um ouvindo o anterior. kind "plain": o passo só atualiza o estado. kind "agent": o passo chama o modelo.
# Uso: chain_crewai.py <K> <plain|agent> '<inputs json>'
import json
import sys

from crewai.events.utils.console_formatter import set_suppress_console_output
from crewai.flow.flow import Flow, listen, start
from pydantic import BaseModel

from classify_crewai import checkpoints, generate


class State(BaseModel):
    topic: str = ""
    trail: list[str] = []


EXECUTED = []


def make_step(index, kind):
    def step(self):
        self.state.trail.append(generate(f"passo {index}: {self.state.topic}") if kind == "agent" else str(index))
        EXECUTED.append(f"s{index}")
    step.__name__ = f"s{index}"
    return start()(step) if index == 1 else listen(f"s{index - 1}")(step)


def main():
    set_suppress_console_output(True)
    steps, kind, inputs = int(sys.argv[1]), sys.argv[2], json.loads(sys.argv[3])
    Chain = type("Chain", (Flow[State],), {f"s{index}": make_step(index, kind) for index in range(1, steps + 1)})
    flow = Chain(checkpoint=checkpoints("checkpoints"))
    flow.kickoff(inputs=inputs)
    print(json.dumps({"ok": True, "executed": EXECUTED, "vars": flow.state.model_dump()}))
    return 0


if __name__ == "__main__":
    sys.exit(main())

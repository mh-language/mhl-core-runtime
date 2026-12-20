# Classifica uma frase do MASSIVE: domínio e intenção em paralelo (CrewAI Flows).
# O gateway do benchmark responde no lugar da API do Gemini.
# Uso: classify_crewai.py '<inputs json>' [--resume]
#
# Roda no ambiente .venv-crewai. O harness desliga a telemetria e o tracing, que saem pela rede, e dá ao
# CrewAI uma pasta pessoal só dele (engines.py, CrewAI.environment).
import json
import os
import sys
from pathlib import Path
from urllib.request import Request, urlopen

from crewai.events.utils.console_formatter import set_suppress_console_output
from crewai.flow.flow import Flow, and_, listen, start
from crewai.state.checkpoint_config import CheckpointConfig
from pydantic import BaseModel


class State(BaseModel):
    scenario_prompt: str = ""
    intent_prompt: str = ""
    scenario: str = ""
    intent: str = ""


class InjectedFailure(Exception):
    pass


def post(path, payload):
    request = Request(os.environ["BENCH_GATEWAY"] + path, json.dumps(payload).encode(),
                      {"Content-Type": "application/json"})
    with urlopen(request, timeout=60) as response:
        return json.load(response)


def generate(prompt):
    result = post(f"/v1beta/models/{os.environ['BENCH_MODEL']}:generateContent",
                  {"contents": [{"role": "user", "parts": [{"text": prompt}]}]})
    return "".join(p["text"] for p in result["candidates"][0]["content"]["parts"] if not p.get("thought"))


def classify(prompt):
    return json.loads(generate(prompt))["label"]


EXECUTED = []


class Classify(Flow[State]):
    @start()
    def domain(self):
        self.state.scenario = classify(self.state.scenario_prompt)
        EXECUTED.append("domain")

    @start()
    def intent(self):
        # Falha injetada: espera a chamada de domínio terminar e falha antes de chamar o modelo.
        # Com "kill", o gateway mata o processo durante essa espera (uma queda no meio do grupo).
        if os.environ["BENCH_FAULT"] in ("intent", "kill"):
            post("/fault", {})
            raise InjectedFailure("injected benchmark failure")
        self.state.intent = classify(self.state.intent_prompt)
        EXECUTED.append("intent")

    @listen(and_(domain, intent))
    def done(self):
        # Falha injetada: as duas classificações já terminaram.
        if os.environ["BENCH_FAULT"] == "done":
            raise InjectedFailure("injected benchmark failure")
        EXECUTED.append("done")


def checkpoints(directory):
    """Um checkpoint por método concluído, no formato padrão do CrewAI: um JSON gravado num arquivo
    temporário e renomeado, sem fsync, a mesma garantia do MHL. O @persist guarda só o estado, sem os
    métodos concluídos, e a retomada dele refaz o fluxo inteiro."""
    return CheckpointConfig(location=str(directory))


def latest(directory):
    return max(Path(directory).glob("main/*.json"), key=lambda path: path.stat().st_mtime_ns)


def main():
    set_suppress_console_output(True)  # sem os painéis de progresso, que custam tempo e vão para o stdout
    try:
        if "--resume" in sys.argv:
            flow = Classify.from_checkpoint(CheckpointConfig(restore_from=str(latest("checkpoints"))))
            flow.kickoff()
        else:
            flow = Classify(checkpoint=checkpoints("checkpoints"))
            flow.kickoff(inputs=json.loads(sys.argv[1]))
    except InjectedFailure as error:
        print(json.dumps({"ok": False, "error": str(error), "executed": EXECUTED}))
        return 1
    print(json.dumps({"ok": True, "executed": EXECUTED, "vars": flow.state.model_dump()}))
    return 0


if __name__ == "__main__":
    sys.exit(main())

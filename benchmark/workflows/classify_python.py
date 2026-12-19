# O workflow de classificação em Python puro, sem framework: o piso do lado Python. Faz à mão só o que
# o caso pede (dois ramos em threads, uma junção, um checkpoint em SQLite por passo e a retomada), com a
# mesma chamada HTTP de classify_langgraph.py, o mesmo interpretador e o mesmo SQLite (WAL e synchronous
# de checkpoint_db.py). A diferença para o LangGraph é, então, o custo do framework, não o do CPython.
import json
import os
import sys
from concurrent.futures import ThreadPoolExecutor, as_completed
from threading import Lock
from urllib.request import Request, urlopen

from checkpoint_db import checkpoint_db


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


class Checkpoints:
    """O valor de cada passo concluído, uma linha por execução e passo, gravada antes do passo seguinte."""

    def __init__(self, path):
        self.conn, self.lock = checkpoint_db(path), Lock()
        self.conn.execute("CREATE TABLE IF NOT EXISTS steps (run TEXT, step TEXT, value TEXT, PRIMARY KEY (run, step))")

    def load(self, run):
        with self.lock:
            rows = self.conn.execute("SELECT step, value FROM steps WHERE run = ?", (run,)).fetchall()
        return {step: json.loads(value) for step, value in rows}

    def save(self, run, step, value):
        with self.lock, self.conn:
            self.conn.execute("INSERT OR REPLACE INTO steps VALUES (?, ?, ?)", (run, step, json.dumps(value)))

    def close(self):
        self.conn.close()


def domain(inputs):
    return classify(inputs["scenario_prompt"])


def intent(inputs):
    # Falha injetada: espera a chamada de domínio terminar e falha antes de chamar o modelo.
    # Com "kill", o gateway mata o processo durante essa espera (uma queda no meio do grupo).
    if os.environ["BENCH_FAULT"] in ("intent", "kill"):
        post("/fault", {})
        raise InjectedFailure("injected benchmark failure")
    return classify(inputs["intent_prompt"])


def done():
    # Falha injetada: as duas classificações já terminaram.
    if os.environ["BENCH_FAULT"] == "done":
        raise InjectedFailure("injected benchmark failure")


def run_workflow(checkpoints, pool, run, inputs, executed):
    """Roda os passos que ainda não têm checkpoint; inputs None retoma a execução gravada."""
    saved = checkpoints.load(run) if inputs is None else {}
    if inputs is None:
        inputs = saved["inputs"]
    else:
        checkpoints.save(run, "inputs", inputs)
    branches = {pool.submit(step, inputs): step.__name__ for step in (domain, intent) if step.__name__ not in saved}
    failure = None
    for branch in as_completed(branches):
        name = branches[branch]
        try:
            saved[name] = branch.result()
        except InjectedFailure as error:
            failure = error
            continue
        checkpoints.save(run, name, saved[name])  # o ramo que terminou não se perde se o outro falhar
        executed.append(name)
    if failure:
        raise failure
    done()
    checkpoints.save(run, "done", True)
    executed.append("done")
    return {"scenario": saved["domain"], "intent": saved["intent"]}


def main():
    inputs = None if "--resume" in sys.argv else json.loads(sys.argv[1])
    executed = []
    checkpoints = Checkpoints("state.sqlite")
    try:
        with ThreadPoolExecutor(2) as pool:
            values = run_workflow(checkpoints, pool, "benchmark", inputs, executed)
    except InjectedFailure as error:
        print(json.dumps({"ok": False, "error": str(error), "executed": executed}))
        return 1
    finally:
        checkpoints.close()
    print(json.dumps({"ok": True, "executed": executed, "vars": values}))
    return 0


if __name__ == "__main__":
    sys.exit(main())

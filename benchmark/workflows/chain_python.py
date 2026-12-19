# Cadeia de K passos sequenciais em Python puro, para medir o custo de cada passo: um laço que grava um
# checkpoint por passo. kind "plain": o passo só acrescenta um valor. kind "agent": o passo chama o modelo.
# Uso: chain_python.py <K> <plain|agent> '<inputs json>'
import json
import sys

from classify_python import Checkpoints, generate


def main():
    steps, kind, inputs = int(sys.argv[1]), sys.argv[2], json.loads(sys.argv[3])
    executed, trail = [], []
    checkpoints = Checkpoints("state.sqlite")
    try:
        checkpoints.save("benchmark", "inputs", inputs)
        for index in range(1, steps + 1):
            trail.append(generate(f"passo {index}: {inputs['topic']}") if kind == "agent" else str(index))
            checkpoints.save("benchmark", f"s{index}", trail)
            executed.append(f"s{index}")
    finally:
        checkpoints.close()
    print(json.dumps({"ok": True, "executed": executed, "vars": {**inputs, "trail": trail}}))
    return 0


if __name__ == "__main__":
    sys.exit(main())

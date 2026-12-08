# MHL × LangGraph

Este benchmark compara o MHL com o LangGraph no mesmo workflow de agentes e responde a quatro perguntas. Cada execução termina com uma página `report.html`, que traz as conclusões em texto, gráficos e tabelas.

| Suíte | Pergunta | Modelo | Custo |
| --- | --- | --- | --- |
| `overhead` | Quanto custa orquestrar uma execução, descontada a espera pelo modelo? Os dois ramos paralelos rodam de fato em paralelo? | simulado, 300 ms | nenhum |
| `scaling` | Quanto custa cada passo a mais, com e sem chamada ao modelo? A partir de quantos passos um orquestrador ultrapassa o outro? | simulado, 0 ms | nenhum |
| `resume` | Quando uma execução falha e é retomada em outro processo, quantas chamadas ao modelo ela repete? | simulado, 300 ms | nenhum |
| `quality` | Com o Gemini real, as respostas estão certas? Os dois orquestradores chegam ao mesmo resultado? | Gemini | tokens |

As três primeiras suítes usam um modelo simulado com latência fixa. Elas rodam sem chave de API e dão o mesmo resultado em qualquer máquina, salvo o ruído do sistema operacional. Com o modelo constante, as diferenças medidas vêm só do orquestrador. A quarta suíte usa o modelo real e mede a qualidade das respostas.

## Como rodar

Na raiz do repositório, compile o `mhl` e instale o LangGraph em um ambiente virtual. O Python é o CPython 3.13.9 do [uv](https://docs.astral.sh/uv/), o mesmo build em todas as máquinas, e os pacotes vêm de `requirements.lock`, com o sha256 de cada wheel:

```sh
(cd src/mhl-runtime && make build)
cd benchmark
uv venv --python 3.13.9 --managed-python .venv
uv pip sync --python .venv/bin/python --require-hashes --only-binary :all: --compile-bytecode requirements.lock
```

```sh
.venv/bin/python benchmark.py                  # overhead, scaling e resume: ~2 min, sem chave
.venv/bin/python benchmark.py --suites all     # inclui quality: precisa de GEMINI_API_KEY
.venv/bin/python benchmark.py --open           # abre o relatório no navegador ao final
```

Na primeira execução, o script baixa o MASSIVE 1.1 (40 MB) para `massive-1.1.tar.gz` e confere o sha256 fixado em `massive.py`. Antes de cada rodada, empacota a extensão oficial `mhl.model.google` em `.mhl/extensions-<versão>-<so>-<arq>/`, com `mhl extension bundle`, que confere o pacote contra o sha256 da lista oficial, e roda `mhl extension doctor`. Cada rodada grava os arquivos abaixo em `runs/<data-hora>/`, e `runs/latest` aponta para a última.

- `report.html`: o relatório.
- `results.jsonl`: uma linha por execução, com os processos, as chamadas ao modelo e os rótulos.
- `manifest.json`: configuração, amostra do dataset, versões, sha256 do `mhl` e da lista oficial, pacotes Python e máquina.
- `workflows/`: cópia exata dos workflows que rodaram.

Para refazer a página sem rodar nada de novo, use `.venv/bin/python report.py runs/latest`. Interromper com Ctrl-C (ou SIGINT) gera o relatório com as execuções já concluídas.

Para medir uma release, e não o binário compilado localmente, baixe o arquivo dela, confira-o contra o `checksums.txt` e passe a lista oficial da mesma tag:

```sh
git show v3.5.1:src/mhl-runtime/internal/extension/official/extensions.json > /tmp/official-v3.5.1.json
.venv/bin/python benchmark.py --mhl /caminho/do/mhl --expect-mhl-version 3.5.1 \
    --official-list /tmp/official-v3.5.1.json
```

Para rodar numa máquina limpa da AWS (x86 e Graviton), veja [`aws/README.md`](aws/README.md).

| Opção | Padrão | Efeito |
| --- | --- | --- |
| `--suites` | `offline` | `offline` roda as três suítes simuladas, `all` roda as quatro. Também aceita uma lista, como `overhead,resume`. |
| `--runs` | 20 | Execuções por orquestrador na suíte `overhead`. |
| `--reps` | 5 | Padrão de `--scaling-reps` e `--resume-reps`. |
| `--scaling-reps` | `--reps` | Repetições por célula na suíte `scaling`. |
| `--resume-reps` | `--reps` | Repetições por ponto de falha na suíte `resume`. |
| `--steps` | `1,8,32` | Tamanhos da cadeia na suíte `scaling`. |
| `--sim-latency-ms` | 300 | Latência do modelo simulado nas suítes `overhead` e `resume`. |
| `--quality-cases` | 40 | Frases do MASSIVE na suíte `quality`. |
| `--max-calls` | 4 × casos | Teto de chamadas à API do Gemini. |
| `--model` | `gemini-3.5-flash-lite` | Modelo da suíte `quality`. |
| `--seed` | 42 | Semente da amostra do MASSIVE. |
| `--order` | `shuffle` | Ordem das execuções: blocos aleatórios (`shuffle`) ou alternância fixa (`rotate`, a das rodadas antigas). |
| `--order-seed` | `--seed` | Semente da ordem. |
| `--warmup` | 2 | Execuções descartadas por orquestrador antes de medir, nos dois workloads. |
| `--mhl` | `../src/mhl-runtime/dist/mhl` | Binário `mhl` a medir. |
| `--expect-mhl-version` | | Aborta se `mhl version` for outra. |
| `--official-list` | a do repositório | Lista oficial de extensões; para uma release, a da tag dela. |
| `--extensions-dir` | `.mhl/extensions-<versão>-<so>-<arq>` | Onde fica o bundle da extensão. |
| `--memory` | `auto` | `cgroup` mede a árvore de processos (Linux), `rusage` o maior processo (só no macOS); `auto` usa o cgroup quando há `--cgroup-root`. |
| `--cgroup-root` | `$BENCH_CGROUP_ROOT` | Um cgroup v2 delegado ao harness, como o de uma unit do systemd com `Delegate=yes`. |
| `--cpus-harness`, `--cpus-workload` | | CPUs do harness e do gateway, e dos orquestradores (via `taskset`). Só no Linux. |
| `--work-dir` | o temporário do sistema | Onde ficam os diretórios de cada execução e seus checkpoints. |
| `--langgraph-sync` | `normal` | `PRAGMA synchronous` do SQLite do LangGraph: `normal` dá a garantia do MHL, `full` faz fsync a cada checkpoint. |
| `--source-commit` | `$BENCH_SOURCE_COMMIT` | Commit do código, quando ele chega sem `.git`. |
| `--provenance` | | JSON com a origem do binário (tag, sha256 do `checksums.txt`), copiado para o manifest. |

## Como medimos

Os dois workflows chamam um gateway local (`gateway.py`) no lugar da API do Gemini. O gateway registra quando cada requisição chega e quando a resposta sai, no mesmo relógio do processo que lança o workflow. Com esses registros, o tempo de cada processo se divide em quatro partes:

- **Partida**: do início do processo até a primeira requisição ao modelo. Inclui carregar o runtime, ler o workflow e, no MHL, iniciar o processo da extensão.
- **Espera pelo modelo**: o tempo em que há ao menos uma chamada aberta.
- **Entre chamadas**: o restante do tempo entre a primeira requisição e a última resposta.
- **Encerramento**: da última resposta até o fim do processo.

A **orquestração** é o tempo de parede menos a espera pelo modelo.

**CPU e memória.** No Linux, com `--cgroup-root`, cada execução roda num cgroup v2 próprio. A memória é o `memory.peak` do cgroup, isto é, o pico da árvore de processos inteira: o orquestrador, a extensão do MHL e qualquer outro filho. A CPU é o `usage_usec` do cgroup, que conta todo processo da árvore, mesmo os que ninguém esperou. Um lançador `sh` escreve o próprio pid no cgroup e faz `exec` do workflow; o custo dele entra no tempo de parede dos dois orquestradores igualmente, e o manifest registra quanto é (`config.calibration.launcher_ms`, medido em `/bin/true`). Sem cgroup, a CPU vem de `wait4` (o processo e os descendentes que ele esperou). No macOS, a memória é então o pico do maior processo, sem somar os demais. Essa medida favorece o MHL, que roda o modelo num processo de extensão à parte, e não se compara com a do cgroup. No Linux, sem cgroup, a memória não é medida: o kernel preserva o pico de RSS de um processo através do `exec`, e todo workflow nasce de um fork do harness, então o `ru_maxrss` seria o pico do próprio harness. O relatório diz qual método a rodada usou (`config.memory_method`: `cgroup`, `rusage` ou `none`).

**Ordem.** Cada execução roda em um processo novo e em um diretório temporário novo. As execuções formam blocos: cada bloco é um caso (ou uma célula de `scaling`) e uma repetição, com uma execução de cada variante. A ordem das variantes dentro de cada bloco e a ordem dos blocos são sorteadas com `--order-seed`, por suíte, e as suítes rodam uma depois da outra. Assim, nem a posição dentro do bloco nem uma deriva da máquina ao longo do tempo se alinham com um orquestrador. Cada linha de `results.jsonl` traz `seq` e `started_s`, para verificar deriva, e o manifest traz a carga da máquina no começo de cada suíte. As execuções de aquecimento, que cobrem a classificação e as cadeias, são descartadas.

Os dois orquestradores gravam checkpoints, com a mesma garantia: sobrevivem à queda do processo, não à do sistema operacional. O MHL grava um por passo num arquivo e o renomeia, sem fsync, que é o padrão dele. O LangGraph grava em SQLite em WAL com `durability="sync"` e `synchronous=NORMAL` (`workflows/checkpoint_db.py`), que também não faz fsync a cada commit. O padrão do SQLite (`FULL`) faz fsync a cada commit: num disco de rede, como o EBS, isso custa cerca de 5 ms por passo e dominaria a medida. `--langgraph-sync full` mede essa variante. As rodadas anteriores a essa opção usaram o padrão `FULL`.

**Workloads.** `workflows/classify.mh` e `workflows/classify_langgraph.py` classificam o domínio e a intenção de uma frase com dois agentes em paralelo e depois executam um passo final. A suíte `scaling` gera cadeias de K passos sequenciais. No MHL, elas ficam em `runs/<rodada>/workflows/chain-*.mh`. No LangGraph, o grafo é montado em `workflows/chain_langgraph.py`. Há dois tipos de passo: um só atualiza o estado, o outro faz uma chamada ao modelo.

**Falhas injetadas.** A suíte `resume` injeta a falha em três pontos:

- `intent`: o ramo de intenção espera a chamada de domínio terminar e então falha com um erro do próprio workflow.
- `kill`: o ramo de intenção espera a chamada de domínio terminar; o gateway aguarda 0,2 s e mata a árvore de processos inteira com SIGKILL. É uma queda no meio do grupo paralelo, sem chance de o orquestrador gravar nada na saída.
- `done`: o passo final falha depois das duas classificações.

A retomada roda em um processo novo, a partir do estado salvo. Uma chamada é contada como repetida quando a retomada refaz uma chamada que o processo anterior já tinha respondido. A suíte compara quatro variantes: MHL com `--no-cache`, MHL com o cache de agente em disco, LangGraph, e LangGraph com o cache de nó (`CachePolicy` com `SqliteCache`, chaveado pelo modelo e pelo prompt, como o cache de agente do MHL).

**Qualidade.** A amostra vem da partição de teste do MASSIVE `pt-PT`. Ela é estratificada por intenção, então as primeiras 59 frases cobrem cada intenção uma vez. O gateway envia ao Gemini a mesma requisição pelos dois orquestradores, com o mesmo prompt, o mesmo schema e a mesma configuração. Por isso, uma diferença de acurácia entre eles vem do não-determinismo do modelo ou de uma falha de encanamento. O gateway tenta de novo os erros transitórios da API (429, 5xx e falhas de rede), até 5 tentativas e 50 s por chamada, e esse tempo entra na espera pelo modelo. Quando o erro persiste, o relatório o atribui à API, e não ao orquestrador. O relatório mostra intervalos de Wilson, o teste exato de McNemar sobre os pares, a concordância entre os rótulos dos dois e o κ de Cohen.

**Margem de equivalência, fixada antes das rodadas publicadas: δ = 3 pontos percentuais.** A diferença de acurácia entre os orquestradores é pareada: o intervalo de 90% vem de um bootstrap que reamostra frases, com as duas respostas de cada frase juntas. Se o intervalo inteiro fica dentro de (−3, +3) pp, os dois são equivalentes em acurácia (TOST a 5%). Se não fica, o resultado é inconclusivo, não uma diferença. As rodadas publicadas usam `--quality-cases 400`.

## Limites

- Todas as medidas usam processos frios, como em `mhl run` ou em um job agendado. Um servidor de longa duração paga a partida uma vez só, como `mhl serve` ou o LangGraph dentro de uma API. Nesse cenário, desconte a linha **Partida**.
- O lado LangGraph chama o modelo com `urllib`, sem o ChatModel do LangChain, que acrescentaria importações e camadas. É a comparação conservadora: o LangGraph idiomático custaria mais. O MHL usa o pacote oficial `mhl.model.google`, que roda o SDK genai em um processo de extensão.
- O gateway padroniza a requisição. Sem ele, o `mhl.model.google` enviaria o schema como instrução de sistema, e não como `responseJsonSchema`.
- A memória só é comparável entre rodadas que usaram o mesmo método (`config.memory_method`). A do macOS é a do maior processo.
- Na queda por SIGKILL, o MHL refaz o grupo paralelo inteiro, a menos que o cache de agente esteja ligado: o progresso de um grupo só é gravado quando a execução para de forma ordenada. O LangGraph grava a escrita de cada nó ao terminar e não refaz o ramo concluído.
- Os números valem para uma máquina e um momento. Na AWS, uma instância de cada tipo, com o harness e os orquestradores em CPUs separadas. Diferenças dentro dos intervalos mostrados não devem ser lidas como reais.
- O benchmark foi escrito e rodado pelo autor do MHL, inclusive o lado LangGraph. Correções são bem-vindas por issue.

## Arquivos

| Arquivo | Papel |
| --- | --- |
| `benchmark.py` | Linha de comando: prepara o ambiente, planeja e executa as suítes, grava os resultados e gera o relatório. |
| `gateway.py` | Gateway do modelo, com os backends simulado e Gemini e o registro do tempo de cada chamada. |
| `massive.py` | Download do dataset, amostra reproduzível, prompts e schemas. |
| `stats.py` | Quantis, bootstrap, diferença pareada, ajuste linear, intervalo de Wilson, teste de McNemar e κ de Cohen, só com a biblioteca padrão. |
| `cgroups.py` | Um cgroup v2 por execução: pico de memória e CPU da árvore de processos. |
| `report.py` | Análise e página HTML autocontida, com SVG inline e sem dependências externas. |
| `workflows/` | Os workflows comparados. |
| `dependencies.txt`, `requirements.lock` | As versões fixadas e o lock com os hashes, gerado por `uv pip compile dependencies.txt --universal --generate-hashes --python-version 3.13 --only-binary :all: --no-header -o requirements.lock`. |
| `tests/` | Testes de unidade do harness: `.venv/bin/python -m unittest discover -s tests`. |
| `aws/` | Scripts para rodar numa instância EC2 descartável. |

## Dataset

O [MASSIVE 1.1](https://github.com/alexa/massive) é da Amazon e usa a licença CC BY 4.0, reproduzida em `MASSIVE-LICENSE.txt`. Alterações: o benchmark usa um subconjunto estratificado da partição de teste `pt-PT`, embrulhado em prompts de classificação; as frases da amostra ficam no `manifest.json` de cada rodada. Referências: [FitzGerald et al., 2023](https://aclanthology.org/2023.acl-long.235/) e [Bastianelli et al., 2020 (SLURP)](https://aclanthology.org/2020.emnlp-main.588/).

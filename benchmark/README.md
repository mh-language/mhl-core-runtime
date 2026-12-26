# MHL × outros orquestradores

Este benchmark compara o MHL com outros orquestradores no mesmo workflow de agentes e responde a seis perguntas. Por padrão, o outro é o LangGraph; `--engines` escolhe os demais. Cada execução termina com uma página `report.html`, que traz as conclusões em texto, gráficos e tabelas.

| Suíte | Pergunta | Modelo | Custo |
| --- | --- | --- | --- |
| `overhead` | Quanto custa orquestrar uma execução, descontada a espera pelo modelo? Os dois ramos paralelos rodam de fato em paralelo? | simulado, 300 ms | nenhum |
| `scaling` | Quanto custa cada passo a mais, com e sem chamada ao modelo? A partir de quantos passos um orquestrador ultrapassa o outro? | simulado, 0 ms | nenhum |
| `resume` | Quando uma execução falha e é retomada em outro processo, quantas chamadas ao modelo ela repete? | simulado, 300 ms | nenhum |
| `concurrency` | Com N clientes ao mesmo tempo, quanto cada orquestrador atende, com que latência, memória e CPU, como servidor MCP e como N processos frios simultâneos? | simulado, 300 ms | nenhum |
| `quality` | Com o modelo real, as respostas estão certas? Os orquestradores chegam ao mesmo resultado? | Claude Haiku 5.5 no Amazon Bedrock (ou Gemini) | tokens |
| `live` | Com o modelo real atrás do servidor MCP e N clientes ao mesmo tempo, quanto da latência é do orquestrador? Cada cliente recebe a resposta da própria requisição? | o de `--model`, como o Claude Fable 5.2 pela API da Anthropic | tokens |

As quatro primeiras suítes usam um modelo simulado com latência fixa. Elas rodam sem chave de API e dão o mesmo resultado em qualquer máquina, salvo o ruído do sistema operacional. Com o modelo constante, as diferenças medidas vêm só do orquestrador. A `quality` usa o modelo real e mede a qualidade das respostas. A `live` repete os servidores MCP da `concurrency` com o modelo real, e só roda quando nomeada em `--suites`.

| Motor (`--engines`) | O que é | Precisa de |
| --- | --- | --- |
| `mhl` | O MHL, a referência: sempre roda, e o relatório compara os outros com ele. | o binário `mhl` |
| `langgraph` | LangGraph com checkpoints em SQLite. | o ambiente virtual abaixo |
| `crewai` | CrewAI Flows, a API de orquestração do CrewAI, com os checkpoints dele em JSON. | um ambiente virtual próprio, `.venv-crewai` |
| `python` | O mesmo workflow à mão, só com a biblioteca padrão e SQLite. Não é um concorrente, é o piso do lado Python: a distância até o LangGraph é o custo do framework. | o mesmo ambiente virtual |
| `agent-framework` | Microsoft Agent Framework para .NET, publicado self-contained com ReadyToRun. | o SDK do .NET 11.0.100 |
| `agent-framework-aot` | O mesmo código compilado para nativo (NativeAOT). | o mesmo SDK e um linker C (no macOS, as Command Line Tools; no Linux, o clang) |

## Como rodar

Na raiz do repositório, compile o `mhl` e instale o LangGraph em um ambiente virtual. O Python é o CPython 3.13.9 do [uv](https://docs.astral.sh/uv/), o mesmo build em todas as máquinas, e os pacotes vêm de `requirements.lock`, com o sha256 de cada wheel:

```sh
(cd src/mhl-runtime && make build)
cd benchmark
uv venv --python 3.13.9 --managed-python .venv
uv pip sync --python .venv/bin/python --require-hashes --only-binary :all: --compile-bytecode requirements.lock
```

O motor `crewai` precisa de um segundo ambiente, com o mesmo Python, porque o CrewAI exige `mcp<2` e o resto do harness usa o `mcp` 2:

```sh
uv venv --python 3.13.9 --managed-python .venv-crewai
uv pip sync --python .venv-crewai/bin/python --require-hashes --only-binary :all: --compile-bytecode requirements-crewai.lock
```

```sh
.venv/bin/python benchmark.py                  # overhead, scaling, resume e concurrency: ~5 min, sem chave
.venv/bin/python benchmark.py --suites all     # inclui quality: precisa de credenciais da AWS com acesso ao Bedrock
.venv/bin/python benchmark.py --engines all    # os seis motores, nas suítes simuladas: ~20 min
.venv/bin/python benchmark.py --open           # abre o relatório no navegador ao final
```

A suíte `live` chama a API da Anthropic e gasta tokens. Antes da primeira medida, o harness faz uma chamada por schema, mostra quantos tokens ela usou e quanto custaria o teto de chamadas (`--max-calls`):

```sh
ant auth login   # ou defina ANTHROPIC_API_KEY; CLI ant: https://platform.claude.com/docs/en/cli-sdks-libraries/cli/quickstart
.venv/bin/python benchmark.py --suites live --model claude-haiku-5-5 --provider anthropic \
    --live-concurrency 1,4 --live-reps 1 --max-calls 200      # ensaio barato, centavos
.venv/bin/python benchmark.py --suites live --model claude-fable-5-2 --open
.venv/bin/python benchmark.py --suites live --model claude-fable-5-2 --engines all --live-concurrency 1,4,16,64
```

Na primeira execução, o script baixa o MASSIVE 1.1 (40 MB) para `massive-1.1.tar.gz` e confere o sha256 fixado em `massive.py`. Antes de cada rodada, empacota a extensão oficial `mhl.model.google` em `.mhl/extensions-<versão>-<so>-<arq>/`, com `mhl extension bundle`, que confere o pacote contra o sha256 da lista oficial, e roda `mhl extension doctor`. Cada rodada grava os arquivos abaixo em `runs/<data-hora>/`, e `runs/latest` aponta para a última.

- `report.html`: o relatório.
- `results.jsonl`: uma linha por execução, com os processos, as chamadas ao modelo e os rótulos.
- `manifest.json`: configuração, amostra do dataset, versões, sha256 do `mhl` e da lista oficial, pacotes Python e máquina.
- `workflows/`: cópia exata dos workflows que rodaram.

Os programas do Agent Framework são compilados antes da primeira rodada, em `.build/<motor>-<plataforma>-<digest das fontes>/`, com as versões e os hashes de `packages.lock.json` (ou `packages.aot.lock.json`). Os locks foram gerados pelo SDK 11.0.100, que publica os programas com o runtime .NET 10.0.15. Com outro SDK, a versão do compilador nativo muda, e o restore travado falha. Só uma mudança nas fontes os recompila, e nada é compilado durante as medidas.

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
| `--suites` | `offline` | `offline` roda as quatro suítes simuladas, `all` roda as cinco. Também aceita uma lista, como `overhead,resume`. |
| `--engines` | `mhl,langgraph` | Motores a comparar, separados por vírgula, ou `all`. O `mhl` sempre entra. |
| `--runs` | 20 | Execuções por orquestrador na suíte `overhead`. |
| `--reps` | 5 | Padrão de `--scaling-reps` e `--resume-reps`. |
| `--scaling-reps` | `--reps` | Repetições por célula na suíte `scaling`. |
| `--resume-reps` | `--reps` | Repetições por ponto de falha na suíte `resume`. |
| `--steps` | `1,8,32` | Tamanhos da cadeia na suíte `scaling`. |
| `--sim-latency-ms` | 300 | Latência do modelo simulado nas suítes `overhead`, `resume` e `concurrency`. |
| `--concurrency` | `1,4,16` | Níveis da suíte `concurrency`: quantos clientes ao mesmo tempo. |
| `--concurrency-reps` | 2 | Repetições de cada nível, cada uma com um servidor novo. |
| `--concurrency-window` | 10 | Segundos medidos em cada nível. |
| `--concurrency-warmup` | 3 | Segundos descartados no começo de cada nível, antes da janela. |
| `--langgraph-workers` | as CPUs de `--cpus-workload` (sem elas, todas) | Processos do uvicorn nos servidores MCP em Python: o do LangGraph, o do CrewAI e o do Python puro. |
| `--live-concurrency` | `1,4,16` | Níveis da suíte `live`. |
| `--live-reps` | 2 | Repetições de cada nível da suíte `live`. |
| `--live-window` | 20 | Segundos medidos em cada nível da suíte `live`. |
| `--live-warmup` | 3 | Segundos descartados no começo de cada nível da suíte `live`. |
| `--quality-cases` | 40 | Frases do MASSIVE na suíte `quality`. |
| `--max-calls` | 2 × motores × casos, mais as chamadas que os níveis de `live` fariam a 1 s por requisição, com 25% de folga | Teto de chamadas à API do modelo. Quando acaba, a suíte para. |
| `--model` | `claude-haiku-5-5` | Modelo das suítes `quality` e `live`: `claude-haiku-5-5` ou `claude-haiku-4-5` pelo Amazon Bedrock; `claude-fable-5-2`, `claude-opus-5-6` ou `claude-sonnet-5-6` pela API da Anthropic; `gemini-3.5-flash-lite` / `gemini-3.1-flash-lite` pela API do Gemini (com `GEMINI_API_KEY`). |
| `--provider` | o do modelo | `anthropic` manda o `claude-haiku-5-5` pela API da Anthropic, e `bedrock` manda os outros `claude-*` pelo Bedrock. |
| `--model-price` | o preço de lista do modelo | USD por milhão de tokens, `entrada,saída`, para a linha de custo do relatório. |
| `--bedrock-region` | `AWS_REGION`, a da instância, a do AWS CLI | Região do endpoint do Bedrock. |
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

Os workflows chamam um gateway local (`gateway.py`) no lugar da API do modelo, sempre no formato da API do Gemini. O gateway registra quando cada requisição chega e quando a resposta sai, no mesmo relógio do processo que lança o workflow. Com esses registros, o tempo de cada processo se divide em quatro partes:

- **Partida**: do início do processo até a primeira requisição ao modelo. Inclui carregar o runtime, ler o workflow e, no MHL, iniciar o processo da extensão.
- **Espera pelo modelo**: o tempo em que há ao menos uma chamada aberta.
- **Entre chamadas**: o restante do tempo entre a primeira requisição e a última resposta.
- **Encerramento**: da última resposta até o fim do processo.

A **orquestração** é o tempo de parede menos a espera pelo modelo.

**CPU e memória.** No Linux, com `--cgroup-root`, cada execução roda num cgroup v2 próprio. A memória é o `memory.peak` do cgroup, isto é, o pico da árvore de processos inteira: o orquestrador, a extensão do MHL e qualquer outro filho. A CPU é o `usage_usec` do cgroup, que conta todo processo da árvore, mesmo os que ninguém esperou. O kernel cobra uma página de arquivo do cgroup que a leu primeiro, então o executável e as bibliotecas, já em cache desde o aquecimento, quase não entram na conta: o número é a memória que cada execução acrescenta à máquina, menor que o RSS do processo. A diferença é maior para quem mapeia muito código compilado (o Agent Framework com ReadyToRun marca 16 MB na AWS e 74 MB de RSS no macOS). Um lançador `sh` escreve o próprio pid no cgroup e faz `exec` do workflow; o custo dele entra no tempo de parede de todos os orquestradores igualmente, e o manifest registra quanto é (`config.calibration.launcher_ms`, medido em `/bin/true` com 300 ms entre uma partida e outra, como nos workflows). Pôr um processo num cgroup espera um período de graça do RCU, de 25 a 100 ms numa EC2 ociosa, a menos que outro tenha sido posto logo antes. Por isso o cgroup2 precisa da opção `favordynmods` (Linux 6.0 ou mais novo; `mount -o remount,favordynmods /sys/fs/cgroup`), e o harness não começa a medir se o lançador custar mais de 3 ms. As rodadas da AWS até 19/12/2026 não tinham a opção, e os relatórios delas trazem a ressalva. Sem cgroup, a CPU vem de `wait4` (o processo e os descendentes que ele esperou). No macOS, a memória é então o pico do maior processo, sem somar os demais. Essa medida favorece o MHL, que roda o modelo num processo de extensão à parte, e não se compara com a do cgroup. No Linux, sem cgroup, a memória não é medida: o kernel preserva o pico de RSS de um processo através do `exec`, e todo workflow nasce de um fork do harness, então o `ru_maxrss` seria o pico do próprio harness. O relatório diz qual método a rodada usou (`config.memory_method`: `cgroup`, `rusage` ou `none`).

**Ordem.** Cada execução roda em um processo novo e em um diretório temporário novo. As execuções formam blocos: cada bloco é um caso (ou uma célula de `scaling`) e uma repetição, com uma execução de cada variante. A ordem das variantes dentro de cada bloco e a ordem dos blocos são sorteadas com `--order-seed`, por suíte, e as suítes rodam uma depois da outra. Assim, nem a posição dentro do bloco nem uma deriva da máquina ao longo do tempo se alinham com um orquestrador. Cada linha de `results.jsonl` traz `seq` e `started_s`, para verificar deriva, e o manifest traz a carga da máquina no começo de cada suíte. As execuções de aquecimento, que cobrem a classificação e as cadeias, são descartadas.

Todos os orquestradores gravam checkpoints, com a mesma garantia: sobrevivem à queda do processo, não à do sistema operacional. O MHL grava um por passo num arquivo e o renomeia, sem fsync, que é o padrão dele. O LangGraph grava em SQLite em WAL com `durability="sync"` e `synchronous=NORMAL` (`workflows/checkpoint_db.py`), que também não faz fsync a cada commit. O padrão do SQLite (`FULL`) faz fsync a cada commit: num disco de rede, como o EBS, isso custa cerca de 5 ms por passo e dominaria a medida. `--langgraph-sync full` mede essa variante. As rodadas anteriores a essa opção usaram o padrão `FULL`. O Python puro usa o mesmo SQLite, com uma escrita por passo. O Agent Framework grava um JSON por superstep (`FileSystemJsonCheckpointStore`), também sem fsync. O CrewAI grava um JSON por método concluído (`CheckpointConfig`), num arquivo temporário que ele renomeia, sem fsync.

**Concorrência (`serve.py`).** A suíte `concurrency` mede cada orquestrador em dois modos de implantação, com os mesmos workflows das outras suítes. Cada nível N roda uma vez por variante e repetição, todas na mesma ordem embaralhada dos outros blocos:

- **MHL servidor MCP**: um `mhl serve mcp --http` novo por nível, sem `--state-dir` (sessões em memória), num cgroup próprio e nas CPUs dos orquestradores. N clientes, cada um com uma conexão HTTP persistente e uma sessão MCP (`initialize`), chamam a ferramenta `Classify` com `tools/call` síncrono, cada um assim que a chamada anterior responde (laço fechado). O servidor inicia o processo da extensão uma vez e todas as execuções o compartilham. Ele roda cada execução num diretório temporário; `TMPDIR` põe esse diretório no `--work-dir`, onde as outras suítes guardam o estado.
- **LangGraph servidor MCP**: o LangGraph não traz um servidor MCP, então o benchmark tem o seu, `workflows/classify_langgraph_mcp.py`. Ele põe o mesmo grafo e o mesmo checkpointer SQLite de `classify_langgraph.py` atrás do SDK oficial do MCP para Python (`mcp`), sem sessão (`stateless_http`) e com respostas JSON, e roda sob o uvicorn com `--langgraph-workers` processos, um por CPU dos orquestradores: um processo Python executa código Python numa CPU por vez (GIL), e o `mhl serve` usa todas essas CPUs. Cada processo grava num arquivo SQLite próprio e roda cada execução numa thread, até 256 (o padrão do SDK é 40, pouco para N = 64). Sobe no mesmo tipo de cgroup e nas mesmas CPUs que o do MHL.
- **Python puro servidor MCP**: `workflows/classify_python_mcp.py`, igual ao do LangGraph, sem o grafo.
- **CrewAI servidor MCP**: `workflows/classify_crewai_mcp.py`, igual ao do LangGraph, com um Flow novo por requisição no lugar do grafo e a versão 1 do SDK do MCP. Cada requisição tem um diretório de checkpoints próprio, como no MHL.
- **Agent Framework servidor MCP**: `workflows/agent_framework/server`, com o SDK oficial do MCP para C# (`ModelContextProtocol.AspNetCore`) no Kestrel. É um processo só, que usa todas as CPUs, e responde por SSE, o padrão desse SDK. Cada requisição tem um diretório de checkpoints próprio, porque o `FileSystemJsonCheckpointStore` trava o índice do diretório.
- **Processos frios**: N clientes, cada um rodando o comando do motor (`mhl run --no-cache`, `python classify_langgraph.py`…) de novo assim que o anterior termina, cada execução num processo e num diretório novos, como nas outras suítes. Todos os processos do nível rodam num mesmo cgroup, então o pico de memória é o que as N execuções ocupam juntas.

Cada nível começa com `--concurrency-warmup` segundos descartados e mede `--concurrency-window` segundos. Quando as execuções são lentas, os dois se esticam, por uma regra igual para todos os motores: a janela só abre depois que cada cliente termina a primeira requisição e dura pelo menos 3 vezes a latência mediana delas. Os N clientes começam juntos, então uma CPU saturada conclui as execuções em levas, e uma janela menor que uma leva não contaria nenhuma ou contaria todas. Cada linha de `results.jsonl` traz o aquecimento e a janela que teve. As rodadas anteriores a essa regra usaram janelas fixas. A **vazão** conta as requisições concluídas dentro da janela, e a **latência** usa as que começaram dentro dela, todas esperadas até o fim. Cada requisição manda prompts próprios, marcados com o número dela, para o gateway saber a que requisição cada chamada ao modelo pertence. A **orquestração** de uma requisição é a latência dela menos a união das suas chamadas ao modelo. A **memória** é o `memory.peak` do cgroup do nível, com o cache de página dos arquivos gravados, e a mediana da memória anônima na janela, sem esse cache. Sem cgroup (macOS), é a maior soma de RSS amostrada com `ps` a cada 0,2 s, que conta mais de uma vez as páginas compartilhadas. A **CPU por requisição** é a CPU do cgroup durante a janela dividida pelas requisições concluídas. Clientes e gateway rodam no harness, na CPU dele, e cada linha registra a fração dessa CPU que usaram (`harness_cpu`): perto de 100%, parte da latência vem do próprio cliente.

**Modelo real sob concorrência (suíte `live`).** São os mesmos servidores MCP, clientes e regras de janela da suíte `concurrency`, sem os processos frios, com o modelo real no lugar do simulado. O gateway continua no meio: os workflows falam a API do Gemini com ele, e o `claude_api.py` manda cada requisição pela API Messages com o SDK oficial, a mesma para todos os motores: o prompt, a saída estruturada com o schema da tarefa, esforço `low` e teto de 1.024 tokens. O raciocínio fica por conta do modelo, porque o Claude Fable 5.2 não aceita desligá-lo; ele conta como saída. A chave da API fica no harness e não chega a nenhum workflow. Cada nível registra o que o modelo simulado não mostra:

- **Tempo do modelo por requisição** (p50 e p95). Ele varia e domina a latência, então a vazão tem o teto de N dividido por esse tempo, igual para todos. O que compara os motores é a **orquestração** (latência menos a espera pelo modelo) e a parcela dela na latência.
- **Respostas fiéis**: a requisição devolveu, nas duas tarefas, o rótulo que o modelo deu à chamada dela. O gateway sabe a que requisição cada chamada pertence, pelo prompt marcado. Um servidor que troca respostas entre clientes sob carga aparece aqui.
- **Acertos**, contra o gabarito do MASSIVE. Medem o modelo, não o orquestrador.
- **Tokens e custo** do nível, com o aquecimento, e as chamadas que o SDK repetiu depois de um erro transitório (429, 5xx). Essa espera entra no tempo do modelo. Uma recusa do modelo conta como chamada falha: o harness não pede um modelo substituto, que mudaria o que é medido.

A ordem dos níveis é sorteada como nas outras suítes, para que uma mudança de latência da API ao longo da rodada não se alinhe com um motor.

**Workloads.** `workflows/classify.mh` e `workflows/classify_langgraph.py` classificam o domínio e a intenção de uma frase com dois agentes em paralelo e depois executam um passo final. A suíte `scaling` gera cadeias de K passos sequenciais. No MHL, elas ficam em `runs/<rodada>/workflows/chain-*.mh`. Nos outros motores, o programa monta a cadeia (`workflows/chain_langgraph.py`, `chain_crewai.py`, `chain_python.py`, `agent_framework/Chain.cs`). Há dois tipos de passo: um só atualiza o estado, o outro faz uma chamada ao modelo.

**Falhas injetadas.** A suíte `resume` injeta a falha em três pontos:

- `intent`: o ramo de intenção espera a chamada de domínio terminar e então falha com um erro do próprio workflow.
- `kill`: o ramo de intenção espera a chamada de domínio terminar; o gateway aguarda 0,2 s e mata a árvore de processos inteira com SIGKILL. É uma queda no meio do grupo paralelo, sem chance de o orquestrador gravar nada na saída.
- `done`: o passo final falha depois das duas classificações.

A retomada roda em um processo novo, a partir do estado salvo. Uma chamada é contada como repetida quando a retomada refaz uma chamada que o processo anterior já tinha respondido. Além de cada motor, a suíte roda duas variantes com cache. Com os motores padrão são quatro: MHL com `--no-cache`, MHL com o cache de agente em disco, LangGraph, e LangGraph com o cache de nó (`CachePolicy` com `SqliteCache`, chaveado pelo modelo e pelo prompt, como o cache de agente do MHL).

**CrewAI.** O programa usa um Flow, a API de orquestração do CrewAI, e não um Crew, em que agentes decidem os passos: é o equivalente direto dos outros motores. As escolhas, na versão 1.15.54:

- O checkpoint é o `CheckpointConfig`, com os padrões. Ele grava o estado, os métodos concluídos e o registro de eventos da execução, e por isso cada arquivo cresce com o número de passos. O `@persist` guarda só o estado: ao retomar, o Flow começa do início.
- A telemetria e o tracing são desligados (`CREWAI_DISABLE_TELEMETRY`, `OTEL_SDK_DISABLED`, `CREWAI_TRACING_ENABLED`), para nada sair da máquina. Os painéis de progresso no terminal, ligados por padrão nos Flows, também: eles custariam tempo. É a comparação favorável ao CrewAI.
- A memória que todo Flow cria sozinho fica ligada, o padrão documentado. Este workflow não a usa, mas carregar o banco vetorial dela (LanceDB) entra na partida. Não há opção pública para desligá-la. O atributo interno `_skip_auto_memory` baixou a orquestração de 1.061 para 642 ms e a memória de 243 para 166 MB (medianas de 20 execuções alternadas, num Mac com M4).
- Ele cria uma chave e pastas na pasta pessoal do usuário. O harness dá a ele uma só dele, `.build/crewai-home`, mantida entre as execuções, como a de um usuário real.

**Agent Framework.** Três escolhas do programa vêm do framework, na versão 1.29.0:

- O `WorkflowBuilder` exige um executor inicial, que aqui só repassa a entrada aos dois ramos. É um superstep a mais que nos outros motores.
- A junção usa duas arestas diretas e um contador, e não `AddFanInBarrierEdge`. Um checkpoint gravado logo depois da barreira não retoma ("Cannot interpret incoming message of type PortableValue"), e o estado da barreira não é serializável em NativeAOT.
- O checkpoint só é gravado ao fim do superstep. Quando um ramo falha, o resultado do outro, já concluído, se perde, e a retomada repete a chamada dele.

O programa é medido em dois modos de publicação porque eles dão resultados muito diferentes. O ReadyToRun mantém o JIT e leva código pré-compilado para acelerar a partida; é uma opção, não o padrão do `dotnet publish`. O NativeAOT elimina o JIT, mas exige que todas as dependências sejam compatíveis. Nos dois, o workflow vai compilado no executável, e mudar o fluxo exige publicar de novo; o MHL e os programas em Python leem o fonte a cada execução. O custo de compilar não é medido.

**Qualidade.** A amostra vem da partição de teste do MASSIVE `pt-PT`. Ela é estratificada por intenção, então as primeiras 59 frases cobrem cada intenção uma vez. O gateway envia ao modelo a mesma requisição pelos dois orquestradores, com o mesmo prompt, o mesmo schema e a mesma configuração. Por isso, uma diferença de acurácia entre eles vem do não-determinismo do modelo ou de uma falha de encanamento. O gateway tenta de novo os erros transitórios da API (408, 429, 5xx e falhas de rede), até 5 tentativas e 50 s por chamada, e esse tempo entra na espera pelo modelo. Quando o erro persiste, o relatório o atribui à API, e não ao orquestrador. O relatório mostra intervalos de Wilson e, para o MHL com cada um dos outros motores, o teste exato de McNemar sobre os pares, a concordância entre os rótulos dos dois e o κ de Cohen.

**O modelo real é o Claude Haiku 5.5 no Amazon Bedrock** (`--model claude-haiku-5-5`, o padrão), pelo perfil de inferência global `global.anthropic.claude-haiku-5-5`, que pode atender em outra região. Os workflows continuam falando a API do Gemini com o gateway, e o `bedrock.py` traduz cada requisição para a API Converse: o mesmo prompt, `maxTokens` 128, o raciocínio desligado (o Haiku 5.5 raciocina por padrão, e isso é cobrado como saída) e a saída estruturada com o schema da tarefa, ao qual o Bedrock exige `additionalProperties: false`. A resposta volta no formato do Gemini. As credenciais vêm, nesta ordem, de `AWS_BEARER_TOKEN_BEDROCK`, de `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, da role da instância EC2 ou do `aws configure export-credentials` (perfis e SSO do AWS CLI), e saem do ambiente antes de qualquer processo filho. Na primeira chamada com um schema novo, o Bedrock compila a gramática da saída estruturada, o que pode levar ~90 s: antes da suíte, o harness faz uma chamada por schema, fora das medidas (`config.model_prime_ms`). A conta precisa ter aceitado a oferta do modelo no Marketplace uma vez (`aws bedrock create-foundation-model-agreement`, ou o console do Bedrock); sem isso, o Bedrock responde 403 "not available for this account". A identidade precisa de `bedrock:InvokeModel` no perfil e no modelo. Com `--model gemini-*`, o gateway chama a API do Gemini com `GEMINI_API_KEY`, como nas rodadas anteriores.

**Margem de equivalência, fixada antes das rodadas publicadas: δ = 3 pontos percentuais.** A diferença de acurácia entre os orquestradores é pareada: o intervalo de 90% vem de um bootstrap que reamostra frases, com as duas respostas de cada frase juntas. Se o intervalo inteiro fica dentro de (−3, +3) pp, os dois são equivalentes em acurácia (TOST a 5%). Se não fica, o resultado é inconclusivo, não uma diferença. As rodadas publicadas usam `--quality-cases 400`.

## Limites

- As suítes `overhead`, `scaling`, `resume` e `quality` usam processos frios, como em `mhl run` ou em um job agendado. Um servidor de longa duração paga a partida uma vez só, como `mhl serve` ou o LangGraph dentro de uma API. Nesse cenário, desconte a linha **Partida**.
- O servidor MCP do LangGraph da suíte `concurrency` foi escrito para o benchmark: é uma implantação possível, não a do produto. A LangGraph Platform e o `langgraph dev` não foram medidos. Compare servidor com servidor e processo frio com processo frio. A suíte é um laço fechado: a vazão é a que N clientes alcançam esperando cada resposta, não a vazão máxima sob chegada aberta.
- O lado LangGraph chama o modelo com `urllib`, sem o ChatModel do LangChain, que acrescentaria importações e camadas. É a comparação conservadora: o LangGraph idiomático custaria mais. Pelo mesmo critério, o CrewAI e o Python puro usam `urllib`, sem o `LLM` do CrewAI, e o Agent Framework, `HttpClient`, sem um `AIAgent`. O MHL usa o pacote oficial `mhl.model.google`, que roda o SDK genai em um processo de extensão.
- Na suíte `live`, o limite de taxa da conta na API (requisições e tokens por minuto) pode ser o gargalo nos níveis altos: as repetições do SDK aparecem no relatório, e nesse caso a vazão mede a conta, não o servidor. O workload continua pequeno (duas chamadas curtas por requisição): com respostas longas ou em streaming, a parcela do orquestrador seria outra.
- O gateway padroniza a requisição. Sem ele, o `mhl.model.google` enviaria o schema como instrução de sistema, e não como `responseJsonSchema`.
- A memória só é comparável entre rodadas que usaram o mesmo método (`config.memory_method`). A do macOS é a do maior processo.
- Na queda por SIGKILL, o MHL refaz o grupo paralelo inteiro, a menos que o cache de agente esteja ligado: o progresso de um grupo só é gravado quando a execução para de forma ordenada. O LangGraph grava a escrita de cada nó ao terminar e não refaz o ramo concluído. O Agent Framework também perde o ramo concluído, porque só grava ao fim do superstep.
- Os números valem para uma máquina e um momento. Na AWS, uma instância de cada tipo, com o harness e os orquestradores em CPUs separadas. Diferenças dentro dos intervalos mostrados não devem ser lidas como reais.
- O benchmark foi escrito e rodado pelo autor do MHL, inclusive os outros motores. Correções são bem-vindas por issue.

## Arquivos

| Arquivo | Papel |
| --- | --- |
| `benchmark.py` | Linha de comando: prepara o ambiente, planeja e executa as suítes, grava os resultados e gera o relatório. |
| `engines.py` | Os motores: como cada um prepara o ambiente, inicia um processo, sobe o servidor MCP e informa as versões. Um motor novo é uma classe aqui e os programas dele em `workflows/`. |
| `gateway.py` | Gateway do modelo, com o backend simulado e o modelo real (Gemini ou Bedrock), e o registro do tempo de cada chamada. |
| `bedrock.py` | O Amazon Bedrock só com a biblioteca padrão: credenciais, assinatura SigV4 e a tradução para a API Converse e de volta. |
| `claude_api.py` | A API da Anthropic pelo SDK oficial: a requisição normalizada, a tradução da resposta e os preços usados na linha de custo. |
| `massive.py` | Download do dataset, amostra reproduzível, prompts e schemas. |
| `stats.py` | Quantis, bootstrap, diferença pareada, ajuste linear, intervalo de Wilson, teste de McNemar e κ de Cohen, só com a biblioteca padrão. |
| `serve.py` | As suítes `concurrency` e `live`: os servidores MCP, o cliente MCP, os N clientes em laço fechado e a medida de cada nível. |
| `cgroups.py` | Um cgroup v2 por execução: pico de memória e CPU da árvore de processos. |
| `report.py` | Análise e página HTML autocontida, com SVG inline e sem dependências externas. |
| `site_benchmark.py` | O relatório por execução do site (`docs/site/benchmark.html` e `-en.html`), feito só com as rodadas publicadas em `docs/site/benchmarks/`. As seções de qualidade e tokens ficam como estão na página, porque vêm de uma rodada anterior. Rode antes do `site_concurrency.py`. |
| `site_concurrency.py` | O relatório de concorrência do site (`docs/site/benchmark-concurrency.html` e `-en.html`), feito só com as rodadas publicadas em `docs/site/benchmarks/`; o cabeçalho e o rodapé vêm de `benchmark.html`. |
| `workflows/` | Os workflows comparados. O Agent Framework fica em `workflows/agent_framework/`, com um projeto para o processo frio e outro para o servidor. |
| `dependencies.txt`, `requirements.lock` | As versões fixadas e o lock com os hashes, gerado por `uv pip compile dependencies.txt --universal --generate-hashes --python-version 3.13 --only-binary :all: --no-header -o requirements.lock`. |
| `dependencies-crewai.txt`, `requirements-crewai.lock` | O mesmo para o ambiente do CrewAI. |
| `tests/` | Testes de unidade do harness: `.venv/bin/python -m unittest discover -s tests`. |
| `aws/` | Scripts para rodar numa instância EC2 descartável. |

## Dataset

O [MASSIVE 1.1](https://github.com/alexa/massive) é da Amazon e usa a licença CC BY 4.0, reproduzida em `MASSIVE-LICENSE.txt`. Alterações: o benchmark usa um subconjunto estratificado da partição de teste `pt-PT`, embrulhado em prompts de classificação; as frases da amostra ficam no `manifest.json` de cada rodada. Referências: [FitzGerald et al., 2023](https://aclanthology.org/2023.acl-long.235/) e [Bastianelli et al., 2020 (SLURP)](https://aclanthology.org/2020.emnlp-main.588/).

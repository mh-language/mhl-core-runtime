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

Use Python 3.13. Na raiz do repositório, compile o `mhl` e instale o LangGraph em um ambiente virtual:

```sh
(cd src/mhl-runtime && make build)
cd benchmark
python3.13 -m venv .venv
.venv/bin/python -m pip install -r dependencies.txt
```

```sh
.venv/bin/python benchmark.py                  # overhead, scaling e resume: ~2 min, sem chave
.venv/bin/python benchmark.py --suites all     # inclui quality: precisa de GEMINI_API_KEY
.venv/bin/python benchmark.py --open           # abre o relatório no navegador ao final
```

Na primeira execução, o script baixa o MASSIVE 1.1 (40 MB) para `massive-1.1.tar.gz`. Também empacota a extensão oficial `mhl.model.google` em `.mhl/benchmark-extensions`. Cada rodada grava os arquivos abaixo em `runs/<data-hora>/`, e `runs/latest` aponta para a última.

- `report.html`: o relatório.
- `results.jsonl`: uma linha por execução, com os processos, as chamadas ao modelo e os rótulos.
- `manifest.json`: configuração, amostra do dataset, versões e máquina.
- `workflows/`: cópia exata dos workflows que rodaram.

Para refazer a página sem rodar nada de novo, use `.venv/bin/python report.py runs/latest`. Interromper com Ctrl-C gera o relatório com as execuções já concluídas.

| Opção | Padrão | Efeito |
| --- | --- | --- |
| `--suites` | `offline` | `offline` roda as três suítes simuladas, `all` roda as quatro. Também aceita uma lista, como `overhead,resume`. |
| `--runs` | 20 | Execuções por orquestrador na suíte `overhead`. |
| `--reps` | 5 | Repetições por célula nas suítes `scaling` e `resume`. |
| `--steps` | `1,8,32` | Tamanhos da cadeia na suíte `scaling`. |
| `--sim-latency-ms` | 300 | Latência do modelo simulado nas suítes `overhead` e `resume`. |
| `--quality-cases` | 40 | Frases do MASSIVE na suíte `quality`. |
| `--max-calls` | 4 × casos | Teto de chamadas à API do Gemini. |
| `--model` | `gemini-3.5-flash-lite` | Modelo da suíte `quality`. |
| `--seed` | 42 | Semente da amostra do MASSIVE. |
| `--warmup` | 2 | Execuções descartadas por orquestrador antes de medir. |
| `--mhl` | `../src/mhl-runtime/dist/mhl` | Binário `mhl` a medir. |

## Como medimos

Os dois workflows chamam um gateway local (`gateway.py`) no lugar da API do Gemini. O gateway registra quando cada requisição chega e quando a resposta sai, no mesmo relógio do processo que lança o workflow. Com esses registros, o tempo de cada processo se divide em quatro partes:

- **Partida**: do início do processo até a primeira requisição ao modelo. Inclui carregar o runtime, ler o workflow e, no MHL, iniciar o processo da extensão.
- **Espera pelo modelo**: o tempo em que há ao menos uma chamada aberta.
- **Entre chamadas**: o restante do tempo entre a primeira requisição e a última resposta.
- **Encerramento**: da última resposta até o fim do processo.

A **orquestração** é o tempo de parede menos a espera pelo modelo. A CPU e o pico de memória vêm de `wait4`. A CPU soma o processo e seus descendentes, inclusive a extensão do MHL. A memória é o pico do maior processo, sem somar os demais.

Cada execução roda em um processo novo e em um diretório temporário novo. A ordem dos orquestradores alterna a cada execução, e as execuções de aquecimento são descartadas. Os dois orquestradores gravam checkpoints. O MHL grava um por passo em disco, que é o padrão dele. O LangGraph grava em SQLite com `durability="sync"`.

**Workloads.** `workflows/classify.mh` e `workflows/classify_langgraph.py` classificam o domínio e a intenção de uma frase com dois agentes em paralelo e depois executam um passo final. A suíte `scaling` gera cadeias de K passos sequenciais. No MHL, elas ficam em `runs/<rodada>/workflows/chain-*.mh`. No LangGraph, o grafo é montado em `workflows/chain_langgraph.py`. Há dois tipos de passo: um só atualiza o estado, o outro faz uma chamada ao modelo.

**Falhas injetadas.** A suíte `resume` injeta a falha em dois pontos. Em `intent`, o ramo de intenção espera a chamada de domínio terminar e então falha. Em `done`, o passo final falha depois das duas classificações. A retomada roda em um processo novo, a partir do estado salvo. Uma chamada é contada como repetida quando a retomada refaz uma chamada que o processo anterior já tinha respondido. A suíte compara três variantes: MHL com `--no-cache`, MHL com o cache de agente em disco e LangGraph.

**Qualidade.** A amostra vem da partição de teste do MASSIVE `pt-PT`. Ela é estratificada por intenção, então as primeiras 59 frases cobrem cada intenção uma vez. O gateway envia ao Gemini a mesma requisição pelos dois orquestradores, com o mesmo prompt, o mesmo schema e a mesma configuração. Por isso, uma diferença de acurácia entre eles vem do não-determinismo do modelo ou de uma falha de encanamento. O gateway tenta de novo os erros transitórios da API (429, 5xx e falhas de rede), até 5 tentativas e 50 s por chamada, e esse tempo entra na espera pelo modelo. Quando o erro persiste, o relatório o atribui à API, e não ao orquestrador. O relatório mostra intervalos de Wilson e o teste exato de McNemar sobre os pares.

## Limites

- Todas as medidas usam processos frios, como em `mhl run` ou em um job agendado. Um servidor de longa duração paga a partida uma vez só, como `mhl serve` ou o LangGraph dentro de uma API. Nesse cenário, desconte a linha **Partida**.
- O lado LangGraph chama o modelo com `urllib`, sem o ChatModel do LangChain, que acrescentaria importações e camadas. O MHL usa o pacote oficial `mhl.model.google`, que roda o SDK genai em um processo de extensão.
- O gateway padroniza a requisição. Sem ele, o `mhl.model.google` enviaria o schema como instrução de sistema, e não como `responseJsonSchema`.
- Os números valem para uma máquina e um momento. Diferenças dentro dos intervalos mostrados não devem ser lidas como reais.

## Arquivos

| Arquivo | Papel |
| --- | --- |
| `benchmark.py` | Linha de comando: prepara o ambiente, planeja e executa as suítes, grava os resultados e gera o relatório. |
| `gateway.py` | Gateway do modelo, com os backends simulado e Gemini e o registro do tempo de cada chamada. |
| `massive.py` | Download do dataset, amostra reproduzível, prompts e schemas. |
| `stats.py` | Quantis, bootstrap, ajuste linear, intervalo de Wilson e teste de McNemar, só com a biblioteca padrão. |
| `report.py` | Análise e página HTML autocontida, com SVG inline e sem dependências externas. |
| `workflows/` | Os workflows comparados. |

## Dataset

O [MASSIVE 1.1](https://github.com/alexa/massive) é da Amazon e usa a licença CC BY 4.0, reproduzida em `MASSIVE-LICENSE.txt`. Referências: [FitzGerald et al., 2023](https://aclanthology.org/2023.acl-long.235/) e [Bastianelli et al., 2020 (SLURP)](https://aclanthology.org/2020.emnlp-main.588/).

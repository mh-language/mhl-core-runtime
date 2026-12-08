# mhl: lacunas frente aos harnesses de agentes

_Atualizado em 2026-12-08, sobre o mhl 3.3.1 e a `main`, que já traz (ainda sem release) o tracing, as fases 1 e 2 do sandbox, os guardrails, os evals e o engine de API com o pacote da Anthropic. Os pacotes da OpenAI e do Google estão na branch `feat/model-openai-google`._

## Resumo

O mhl cobre bem o que fica em volta do modelo: fluxo, estado durável, aprovação humana e exposição via MCP e A2A. Frente aos harnesses da Anthropic, OpenAI e Google, faltam cinco coisas. Nenhuma exige mudar o modelo de execução do mhl, mas duas pedem decisões de desenho antes de qualquer código.

Por impacto, a maior lacuna é um engine que chame as APIs dos modelos com loop de ferramentas. Pela relação entre impacto e esforço, a sequência sugerida é outra:

1. **Tracing com OpenTelemetry.** Esforço médio, nenhuma mudança na linguagem, e serve de base para medir as demais.
2. **Guardrails de conteúdo.** Esforço baixo: o padrão já existe com `after` e `fail()`, falta um tipo de falha e um evento próprios.
3. **Evals com score.** Esforço médio, reaproveitando a infraestrutura do `mhl test`.
4. **Sandbox de execução.** Esforço alto, entregue em fases. A fase 1, isolar o servidor num container, é barata e corre junto com o tracing.
5. **Engine de API com loop de ferramentas.** Maior impacto e maior esforço; depende de decidir se o agente passa a declarar ferramentas.

**Andamento.** O tracing, as fases 1 e 2 do sandbox, os guardrails e os evals estão feitos (veja a situação nas Lacunas 4, 2, 3 e 5). A primeira parte do engine de API está feita (Lacuna 1): o pacote da Anthropic na `main`, os da OpenAI e do Google na branch `feat/model-openai-google`. Falta a fase 3 do sandbox.

## Escopo e método

O mhl é o harness de fora: ele orquestra outros harnesses, não roda o loop do modelo. Um `agent` é um processo `cli/*` (Claude Code, Codex ou qualquer CLI) ou uma chamada `ollama/*` a `/api/generate`. Por isso, o loop entre modelo e ferramentas, a compactação de contexto e a leitura do CLAUDE.md ficam com o agente chamado.

A comparação usa uma tabela de cinco camadas (orquestração, estado, regras, execução, verificação) que descreve Claude Code e Agent SDK, Codex e Agents SDK, e ADK e Vertex Agent Engine. A tabela foi tomada como referência sem conferir as fontes dela.

O lado do mhl foi conferido no código do runtime (`src/mhl-runtime`, versão 3.3.1) e na referência da linguagem (`docs/site/Docs-Reference.dc.html`). Esforço é uma estimativa relativa (baixo, médio, alto), não uma medida em dias.

## O que o mhl já cobre

Nas cinco camadas, o mhl já tem primitivas próprias; as lacunas estão dentro de cada camada, não em camadas inteiras ausentes.

| Camada | Primitivas do mhl | Onde no runtime |
| --- | --- | --- |
| Orquestração e loop | `workflow` com `goto` e `entry route`; `loop workflow max N`; `parallel` com `merge`; `spawn` com `concurrency N`; stages; `router` com `.delegate` e `.select` (seleção determinística, cascata por LLM opcional) | `internal/engine/runtime`, `internal/engine/interpreter` |
| Estado e memória | Checkpoint por step; `--resume` e `--resume --from <stage>`; sessões; variáveis `mem`; memória kv, json, log e jsonl; `extension state` (postgres, redis, sqlite) com lease entre réplicas; `cache:` de resposta do agente | `internal/engine/runtime`, `internal/mcpserver/runlock.go`, `internal/features/memory` |
| Regras e contexto | `prompt` com composição, frontmatter e variantes por harness (`for "pattern"`); `skill`; `schema`; hook `before` que injeta dados no prompt; `mhl init` gera AGENTS.md e `.mhl/skills` | `interpreter/prompt_variants.go`, `interpreter/agent_hooks.go`, `internal/scaffold` |
| Execução | Native ops (`cmd`, `fs`, `git`, `http`, `json` e outras); `tool`; cliente MCP (`mhl.mcp`) e servidor (`mhl serve mcp`); cliente A2A (`mhl.a2a`) e servidor (`mhl serve a2a`); extensões fora do processo; `cwd`, `env_clear`, `timeout` com kill do grupo de processos | `internal/features/nativeops`, `internal/extension/external`, `internal/mcpserver`, `internal/a2aserver` |
| Verificação e segurança | Assinatura tipada e contrato de `output:`; `schema:` na resposta do agente; `mhl lint`; `mhl test`; gate tipado `pause(reason, decision: T)`; redação de segredos; credencial que falha fechado; bearer, principal e Origin no `serve`; métricas Prometheus em `/metrics`; eventos jsonl; `run/logs` | `internal/lang/lint`, `interpreter/gate.go`, `internal/features/auth`, `mcpserver/metrics.go` |

## Lacuna 1: engine de API com loop de ferramentas

O mhl não fala direto com as APIs da Anthropic, da OpenAI ou do Google. Um agente que usa ferramentas precisa de um CLI (Claude Code, Codex) que rode o próprio loop. O engine `ollama/*` faz uma única chamada a `/api/generate`, sem ferramentas.

**Por que importa.** Os três fornecedores põem esse loop no centro do harness (Runner do Agents SDK, ADK Runner, Agent SDK). Sem ele, o mhl depende de um CLI instalado, não controla quais ferramentas o modelo vê e não enxerga tokens nem passos internos.

**Estado atual.**

- `internal/features/adapters` tem dois adapters: `cli.go` (subprocesso) e `ollama.go` (HTTP, uma chamada).
- O agente não declara ferramentas, por desenho. Uma ferramenta entra pelo hook `before`, que roda antes do prompt e passa o resultado como texto.
- O contrato de extensão já tem chamadas da extensão para o host (`log`, `secret.resolve`), mas nenhuma para executar uma ferramenta.

**Proposta.** Um engine de API como pacote oficial, fora do runtime, na mesma direção da Fase 4, que tirou MCP e A2A do runtime.

1. Um kind de extensão `model` (por exemplo `mhl.model.anthropic` e `mhl.model.openai`) que recebe prompt, schema e ferramentas, roda o loop e devolve a resposta final e o registro dos passos.
2. Um engine no agente que delega a chamada a essa extensão. `retry`, `cache`, `fallback`, `timeout` e os hooks continuam valendo.
3. Ferramentas declaradas no agente, por exemplo `tools: [Repo.read_file, Issues]`, aceitando métodos de `tool` e extensões `mcp`.
4. Uma chamada nova da extensão para o host, `tool.call`. Cada execução passa pelo runtime, que aplica redação, timeout e log.
5. O registro dos passos vira eventos jsonl e spans (Lacuna 4).

**Alternativas.**

- Adapter embutido, como o `ollama.go`. É mais simples, mas traz SDKs e mudanças de API dos fornecedores para o ciclo de release da linguagem.
- Ficar só com o CLI, que é o que existe hoje.

**Esforço.** Alto. O mais caro é o `tool.call` no meio do loop e a mudança de desenho de deixar o agente declarar ferramentas.

**Situação (na `main`; os pacotes da OpenAI e do Google na branch `feat/model-openai-google`).** A primeira parte está feita como proposta: o agente declara `tools:`, o engine é um pacote oficial do kind `model`, e há um pacote por fornecedor: Anthropic, OpenAI e Google.

- `engine: Claude`, um nome em vez de uma string, aponta para uma declaração `extension model Claude from "mhl.model.anthropic" { ... }`. O runtime chama um único método, `generate(prompt, schema?, tools?)`, e espera `{text, usage?, turns?}`.
- `tools:` é uma lista literal de métodos (`Repo.read_file`) ou de tools inteiras (`Repo`, todos os métodos que não são `internal`). O modelo vê cada uma como `Tool-method`. A descrição é o comentário `///` do método, que o parser passou a ler, ou a assinatura. O schema de entrada sai dos tipos dos parâmetros.
- `tool.call {call, name, arguments}` é a chamada nova da extensão para o host. O runtime roda o método no escopo do agente, confere os tipos dos argumentos, roda uma ferramenta por vez, abre um span `mhl.tool` e redige o resultado. Uma ferramenta que falha volta ao modelo como erro (`tool_error`) e a chamada continua. Uma ferramenta não pode fazer `pause`, `break` nem `goto`.
- `timeout` cobre a chamada inteira, ferramentas incluídas. `retry`, `fallback`, `cache`, `rate_limit`, `guard` e os hooks valem como em qualquer agente. A chave do cache inclui as propriedades da extensão e os nomes das ferramentas.
- Um agente com engine de modelo recusa as propriedades de processo e de Ollama (`command`, `args`, `cwd`, `env`, `sandbox`, `temperature` e outras). `tools:` num agente `cli/*` é erro. O `mhl lint` e o runtime conferem as duas coisas.
- O pacote `mhl.model.anthropic` usa o SDK oficial em Go e roda o loop manual da Messages API. O padrão é `claude-opus-5-5`. As propriedades são `api_key` (obrigatória e sensível), `model`, `system`, `max_tokens`, `max_turns`, `effort`, `fallbacks` e `base_url`. Os fallbacks de recusa do servidor vêm ligados nos modelos que os aceitam.
- O pacote `mhl.model.openai` usa o SDK oficial em Go e roda o loop de function calling da Responses API. Cada turno se encadeia ao anterior por `previous_response_id`, então a API guarda as respostas da chamada, como faz por padrão. Uma organização com retenção zero de dados ainda não consegue usá-lo. O SDK exige o Go 1.26, e o CI dos pacotes passou a usar a versão do `go.mod` desse pacote.
- O pacote `mhl.model.google` usa o SDK oficial em Go (`google.golang.org/genai`) e roda o loop de function calling do `generateContent` da Gemini API. Cada turno reenvia a conversa inteira, com os turnos do modelo como vieram, assinaturas de pensamento incluídas. Só a Gemini API com chave: a Vertex AI fica de fora.
- Os três pacotes usam os mesmos nomes de propriedade: `api_key`, `model`, `system`, `max_tokens`, `max_turns`, `effort` e `base_url`. Nos da OpenAI e do Google, `model` é obrigatório, sem padrão.

Diferenças em relação à proposta:

- `tools:` aceita só métodos de `tool`, não extensões `mcp`. Para expor um servidor MCP ao modelo, um método de `tool` embrulha a chamada.
- O registro dos passos virou spans (`mhl.tool` e o uso de tokens no span da tentativa), não eventos jsonl.
- Com `schema:`, o pacote pede JSON no prompt de sistema e o runtime valida a resposta. Ele não usa structured outputs, porque o schema do mhl nem sempre cabe nas restrições da API.
- Não há pacote para a Azure OpenAI nem para a Vertex AI, que autenticam de outro jeito.

O teste ponta a ponta (`smoke.sh` de cada pacote) roda contra uma API falsa do fornecedor. Nenhuma chamada real às APIs da Anthropic, da OpenAI ou do Google foi feita.

## Lacuna 2: sandbox de execução

Agentes `cli/*`, `cmd.exec` e extensões rodam como processos locais, com as permissões do usuário que roda o mhl. O que o runtime controla é o ciclo de vida do processo, não o que ele pode tocar.

**Por que importa.** O Codex executa em ambiente isolado (remoto, container ou local), e o ADK tem execução isolada de código. Um workflow servido por `mhl serve` executa o que o agente decidir com o acesso do servidor inteiro.

**Estado atual.**

- `tools.Cmd` controla `cwd`, variáveis de ambiente (`env`, `env_remove`, `env_clear`) e `timeout`. O kill alcança o grupo de processos (`Setpgid` no Unix, Job Object no Windows).
- Nas extensões, o host aplica `secrets` e `environment`. `network`, `subprocess` e `filesystem` são declarados no manifesto, mas o código os chama de "advisory, for an external policy layer or a future OS sandbox" (`internal/extension/external/manifest.go`).
- O único Dockerfile do repositório é o dos testes e2e (`tests_e2e/cloud`).

**Proposta em três fases.**

1. **Isolar o servidor inteiro (esforço baixo).** Documentar e testar `mhl serve` num container sem privilégios, com um volume de trabalho e rede restrita. Não muda a linguagem.
2. **Sandbox por chamada (esforço médio).** Uma propriedade `sandbox:` no agente e em `cmd.exec`, por exemplo `sandbox: { image: "node:22", network: false }`. O runtime roda o processo num container, monta o `cwd` e falha antes de começar se não houver runtime de container.
3. **Aplicar as permissões de extensão (esforço alto).** Transformar `filesystem` e `network` do manifesto em restrições reais, com Landlock no Linux e sandbox-exec no macOS. O Windows fica para depois.

**Esforço.** Alto no total. A fase 1 já resolve a maior parte do risco de um servidor exposto.

**Situação (na `main`).** A fase 1 está feita, sem mudar o runtime. `deploy/container` é uma receita Docker Compose para `mhl serve mcp --http`, e funciona com o mhl 3.3.1:

- O mhl roda como um usuário sem privilégios (65532), sem capabilities e com `no-new-privileges`. A imagem e a pasta de workflows são somente leitura. Ele só grava nos volumes `/work` (o diretório de trabalho) e `/state` (`--state-dir`).
- A rede do container não tem rota para fora nem DNS externo. A saída passa por um proxy (tinyproxy) que só aceita os hosts de `egress-allow.txt`, vazio por padrão. A entrada passa por um socat publicado em loopback.
- `deploy/container/check.sh` verifica cada limite numa pilha rodando. O teste é só local, porque o CI não roda Docker.
- A seção `#container` do Docs-Servers documenta a receita, a variante stdio sem rede e o equivalente em Kubernetes.

**Situação da fase 2.** Feita como proposta: `sandbox: { image, network, read_only, credentials }` vale no agente `cli/*` e no `cmd.exec`/`cmd.exec_all`, e o Docker ou o Podman é uma dependência opcional. Estas regras foram acrescentadas:

- O runtime é `MHL_SANDBOX_RUNTIME`, se definido, senão `docker`, senão `podman`. Sem nenhum, a chamada falha antes de começar, sem retry, e nunca roda no host.
- O container só vê o diretório de trabalho (`cwd`, ou o do mhl), montado em `/work`. `read_only: true` monta esse diretório só para leitura.
- O ambiente começa vazio: só entra o que `env` define, mais `HOME=/tmp` e o contexto de trace. Um valor entra pelo nome (`-e NOME`), pelo ambiente do cliente, e não aparece na linha de comando. A exceção são as variáveis que o próprio cliente lê (`PATH`, `HOME`, `DOCKER_*` e outras), que vão com o valor.
- Sem rede, a não ser com `network: true`. O processo roda com o uid:gid de quem chama (no Podman, `--userns=keep-id`), sem capabilities, sem escalada de privilégio e com um init.
- `timeout`, `kill_grace`, o timeout do step e o cancelamento chegam ao processo dentro do container. Depois que o processo para, o container é removido à força, porque matar o cliente não o derruba. Todo container leva o label `mhl.sandbox`.
- `credentials: ["~/.codex"]` monta caminhos do home de quem chama, em leitura e escrita, no mesmo lugar sob o `HOME` do container: o login de um CLI, que ele pode renovar no próprio arquivo. O caminho tem que existir, e `~` sozinho ou `..` são recusados. Um login guardado num cofre do sistema (o Keychain do macOS, onde o Claude Code guarda a assinatura) não é arquivo: nesse caso o token vai pelo `env` (`claude setup-token` → `CLAUDE_CODE_OAUTH_TOKEN`).
- O sandbox entra na chave do `cache:`. Um comando relativo é procurado sob `/work`, não no diretório do mhl.
- O CI não roda Docker: os testes herméticos usam um runtime falso, e `make sandbox-test` confere cada limite contra um Docker real. O caminho do Podman não foi verificado com um Podman de verdade.

Continua em aberto:

- Combinar as duas fases exige cuidado: montar o socket do Docker no container do servidor entrega o Docker do host, que equivale a root. O sandbox por chamada serve onde o mhl roda num host ou numa VM só dele.
- `network: true` libera a rede inteira. Uma lista de hosts por chamada exigiria um proxy, como o da fase 1.
- Não há limites de memória e CPU nem montagens genéricas, só as de `credentials` sob o home. Ficam para quando houver um caso concreto.
- As permissões declaradas no manifesto de uma extensão seguem sem aplicação (fase 3). O container limita a extensão, o manifesto não.
- O proxy da fase 1 filtra por nome de host. Liberar um host libera todos os caminhos dele.

Fora do escopo da fase 1, o Dockerfile de `tests_e2e/cloud` continua quebrado: aponta para `tests/cloud/`, e o `go mod download` falha.

## Lacuna 3: guardrails de conteúdo

O mhl valida a forma do que entra e sai, mas não tem uma primitiva para validar o conteúdo (PII, assunto fora do escopo, injeção de prompt). Dá para fazer isso hoje, só que sem nome, sem tipo de falha e sem evento próprios.

**Por que importa.** O Agents SDK da OpenAI tem guardrails de entrada e saída como conceito próprio, e o ADK tem guardrails nativos e callbacks. Sem a primitiva, cada workflow escreve a sua versão e uma recusa por política aparece como uma falha comum.

**Estado atual.**

- `schema:` valida a estrutura da resposta, e a assinatura tipada valida a saída do workflow.
- O hook `after` recebe a resposta em `result`, pode trocar o texto e pode interromper a chamada com `fail()`. O `before` roda antes do prompt.
- `runtime.StepError.Kind` é um conjunto fechado (`failed`, `timeout`, `cancelled`, `max_step_visits`), com `runtime_error` como resto. Uma recusa por guardrail vira `failed`.

**Proposta.** Uma propriedade `guard:` no agente, com verificações de entrada e de saída.

1. Forma: `guard: { input: [Policy.no_pii], output: [Policy.no_secrets] }`. Cada item é um método de `tool` ou um lambda que recebe o texto e devolve `{ ok, reason }`.
2. As verificações de entrada rodam depois do `before` e da montagem do prompt, antes da chamada. As de saída rodam sobre a resposta, antes do `after`.
3. Uma recusa falha a chamada com um novo `Kind`, `guardrail`, que chega ao `stop_failure` como `reason`. `retry_on: ["guardrail"]` permite pedir de novo ao modelo quando a saída é recusada.
4. Cada verificação gera um evento `guard` no jsonl e um span (Lacuna 4).
5. Uma verificação pode chamar outro agente, o que cobre moderação por LLM sem uma primitiva extra.

**Alternativa.** Só documentar o padrão com `after` e `fail()`. É o caminho mais barato, mas deixa a recusa indistinguível de um erro comum.

**Esforço.** Baixo a médio. Uma propriedade nova de agente toca `ast/agentprops.go`, o lint, as tabelas do LSP e a referência, como manda o CLAUDE.md.

**Situação.** Feita como proposta, com estas regras a mais:

- Uma verificação devolve `true`, `false` ou `{ ok, reason }`. Se lança um erro ou devolve outra coisa, a chamada falha com esse erro, sem retry nem fallback, porque todas as pernas encontrariam a mesma verificação.
- Uma recusa de entrada falha a chamada antes de qualquer processo começar: sem retry e sem fallback.
- Uma recusa de saída falha só aquela tentativa. Depois do `retry`, o `fallback` responde, e a resposta dele passa pelo mesmo guard. O guard é do agente chamado, como `before` e `after`.
- Uma resposta recusada nunca entra no cache, e uma resposta do cache passa pelo guard como uma nova.
- `--format json` e o `tools/call` do MCP devolvem `kind: "guardrail"` com `guard: { agent, phase, check }`. O span `mhl.guard` não grava o texto verificado nem o motivo da recusa.
- O roteador aplica o guard do agente escolhido. A chamada de decisão do roteador não passa por guard.

## Lacuna 4: tracing distribuído com OpenTelemetry

O mhl tem eventos, logs e métricas, mas não tem traces. Não dá para seguir uma execução do cliente que chamou `serve` até o agente e as ferramentas, nem ver onde o tempo foi gasto.

**Por que importa.** O ADK inspeciona traces no próprio estúdio, e a tabela atribui à OpenAI telemetria local com LogQL e PromQL. Num servidor com várias réplicas e execuções simultâneas, log com prefixo não substitui um trace.

**Estado atual.**

- `mhl run --format jsonl` emite `run_start`, `step_start`, `step_end`, `log` e `result`, a partir de `execsvc.Request.OnStart`, `OnStep` e `OnStepEnd`.
- `trace: true` num agente escreve as linhas "calling..." e "response:" na saída.
- `serve mcp --http` expõe métricas Prometheus em `/metrics` (`mhl_serve_runs_total`, `mhl_serve_run_duration_seconds`, `mhl_serve_runs_active`, entre outras). O `serve a2a` não tem `/metrics`.
- Não há dependência de OpenTelemetry no `go.mod`, e nada lê ou propaga `traceparent`.

**Proposta.**

1. Exportador OTLP ligado pelas variáveis padrão (`OTEL_EXPORTER_OTLP_ENDPOINT` e afins). Sem elas, nada é exportado.
2. Uma hierarquia de spans: execução (workflow, sessão, principal), step (nome, stage, tentativa), chamada de agente (engine, tentativa, cache, código de saída) e, abaixo dela, native ops, chamadas de extensão e de ferramenta.
3. Propagação: o `traceparent` recebido por `serve mcp --http` e `serve a2a` vira o pai da execução. Na saída, `mhl.mcp` e `mhl.a2a` o repassam, e um agente `cli/*` o recebe numa variável de ambiente, como `TRACEPARENT`.
4. Os pontos de entrada já existem: os callbacks do `execsvc`, a tentativa de agente no `interpreter` e o `nativeOpCall` em `tool.go`.

**Esforço.** Médio. A decisão principal é aceitar o SDK do OpenTelemetry como dependência do runtime ou isolá-lo atrás de uma build tag.

**Situação (na `main`, ainda sem release).** Implementada em duas partes, para que uma mudança de padrão de tracing não force o core a mudar:

- **Core (`internal/features/telemetry`).** Tem modelo de spans próprio e propagação W3C (`traceparent`), sem dependência nova: o binário cresce 50 KB. Entrega os spans em lote a uma extensão do kind novo `telemetry`, escolhida por `MHL_TELEMETRY=<id>`. Sem ela, nada é gravado e o contexto do chamador passa adiante.
- **Pacote `mhl.otel` (`src/mhl-packages`).** Traduz os spans para OTLP com os clientes oficiais do OpenTelemetry, em `http/protobuf` ou `grpc`, configurado pelas variáveis `OTEL_*`. Outro backend é outro pacote do mesmo kind.

Diferenças em relação à proposta:

- O span de execução não grava o principal, e o de agente não grava o código de saída. Spans não carregam identidade nem conteúdo.
- Ficam para depois:
  - o repasse do `traceparent` pelos pacotes `mhl.mcp` e `mhl.a2a`;
  - o `_meta.traceparent` no `serve mcp` via stdio;
  - o trace de um `run/start` que a intake durável entrega a outra réplica, que hoje começa um trace novo;
  - amostragem.

Para chegar a quem usa o mhl, faltam três releases, nesta ordem:

1. um release do runtime, que traz `MHL_TELEMETRY`;
2. um `packages-v*` com o `mhl.otel` (o `smoke.sh` dele só roda num runtime que já tenha `MHL_TELEMETRY`);
3. `make official-list` no runtime, para listar o `mhl.otel`.

Até o passo 3, `mhl extension install mhl.otel` por id não funciona. Só funciona a instalação a partir de um diretório ou de uma URL com `--allow-unofficial`.

## Lacuna 5: evals com dataset e score

O `mhl test` verifica se um workflow faz o que deveria, mas é binário e determinístico. Falta medir qualidade sobre um conjunto de casos, com nota, limiar e comparação entre versões.

**Por que importa.** O ADK traz suítes de avaliação, e a Anthropic usa um agente avaliador independente. Sem evals, trocar um prompt, um modelo ou uma variante `for "pattern"` não tem como ser medido antes do merge.

**Estado atual.**

- `test` com `describe` e asserções (`are_equal`, `is_true`, `includes` e outras); uma falha marca o caso como falho.
- `Name.run(inputs)` dentro de um `describe` roda o workflow num ambiente descartável e devolve o resultado como objeto, até quando ele falha. `Name.run(decisions: [...])` responde aos gates.
- `cache:` no agente e `--no-cache` em `mhl run` já controlam o reuso de respostas.

**Proposta.** Uma declaração `eval` e um comando `mhl eval`.

1. A declaração nomeia o workflow, o arquivo de casos (jsonl com `input` e `expected` por linha), os scorers e os limiares.
2. Um scorer é um lambda que recebe o caso e o resultado e devolve um número de 0 a 1. Pode chamar um agente, o que cobre o LLM como juiz.
3. `mhl eval <arquivo|dir>` roda os casos com concorrência limitada, repetindo cada um N vezes para medir variação, e grava um relatório json.
4. `--baseline <relatório>` compara com uma execução anterior. A saída é diferente de zero abaixo do limiar ou numa regressão, o que permite usar no CI.
5. A execução de cada caso reaproveita o mesmo caminho de `Name.run` (`interpreter/test_run.go`).

**Esforço.** Médio. As decisões são se `eval` é uma declaração nova ou uma extensão do `test`, e se o cache de agente fica ligado por padrão (economiza, mas esconde variação).

**Situação.** Feita como proposta: `eval` é uma declaração nova, que só o `mhl eval` roda, e o cache de agente fica desligado, com `--cache` para ligar. Estas regras foram acrescentadas:

- `cases` aceita um arquivo jsonl relativo ao arquivo da declaração ou uma expressão que dá um array. Um caso tem `input`, `expected`, e opcionalmente `id` e `decisions`. Os outros campos vão para os scorers.
- Um scorer também pode ser um `Tool.method`. Ele devolve um número de 0 a 1, `true` ou `false`. Se lança um erro ou devolve outra coisa, a nota da execução é 0 e o erro aparece no relatório, sem parar o eval.
- Uma execução que falha, ou um caso que o workflow recusa, recebe nota assim mesmo, com `state: "failed"`. O resultado ganha `ms`, a duração da execução.
- A variação é a média, entre os casos, do desvio padrão das repetições de cada caso.
- A comparação com o `--baseline` usa a média arredondada a 4 casas, como o relatório grava. `--tolerance` dá a folga.
- Um `loop workflow` ainda não pode ser avaliado. O relatório nunca grava a saída de uma execução, e os erros passam pela redação.
- Um eval não é importado com o arquivo e não muda o digest do checkpoint. Com tracing, cada eval é um span `mhl.eval`, com um `mhl.eval.run` por execução.

## O que fica de fora por desenho

Dois itens da tabela de referência não são lacunas do mhl, porque pertencem ao agente que ele chama.

- **Compactação de contexto.** Cada step chama o agente do zero, com o contexto passado explicitamente pelo prompt ou pelo `before`, e `parallel` e `spawn` isolam os ramos. A compactação de uma conversa longa é feita pelo CLI chamado. Só passa a ser assunto do mhl com a Lacuna 1, e mesmo então dentro da extensão que roda o loop.
- **CLAUDE.md, AGENTS.md e GEMINI.md.** Quem lê esses arquivos é o CLI, no diretório em que roda. O papel do mhl é escolher esse diretório (`cwd` por agente) e gerar o AGENTS.md no `mhl init`. Para um agente `ollama/*`, um `prompt` lido de arquivo cumpre a mesma função.

## Priorização

Isolar o servidor num container e ligar o tracing rendem mais por esforço. O engine de API é a aposta grande e fica por último, porque depende das outras peças.

| Item | Impacto | Esforço | Quadrante |
| --- | --- | --- | --- |
| Sandbox, fase 1 | alto | baixo | ganho rápido |
| Tracing (OTel) | médio a alto | médio | ganho rápido |
| Guardrails | médio | baixo a médio | ganho rápido |
| Evals com score | médio | médio | ganho rápido |
| Sandbox, fases 2 e 3 | alto | médio a alto | aposta grande |
| Engine de API | alto | alto | aposta grande |

Os níveis são estimativas relativas, não medidas. Nenhum item tem impacto baixo.

Sequência sugerida e o que cada passo destrava:

1. **Tracing com OpenTelemetry**, com a fase 1 do sandbox em paralelo, já que esta é só documentação e teste. O tracing dá os spans que os passos seguintes emitem. _Feito: os dois estão na `main`._
2. **Guardrails de conteúdo.** O evento `guard` e o `Kind` novo já nascem visíveis nos traces. _Feito._
3. **Evals com score.** Medem o efeito de guardrails, prompts e modelos antes do merge. _Feito._
4. **Sandbox, fases 2 e 3.** _Fase 2 feita; a fase 3 é a próxima._
5. **Engine de API com loop de ferramentas.** Usa o tracing para os passos internos, os guardrails nas ferramentas e os evals para validar a troca de engine. _Primeira parte feita: o pacote da Anthropic está na `main`, os da OpenAI e do Google na branch `feat/model-openai-google`._

## Decisões em aberto

Sete decisões destravam as propostas; as três primeiras mudam o desenho da linguagem e vêm antes de qualquer código.

- [x] O agente passa a declarar ferramentas (`tools:`)? Sim, mas só num agente com engine de modelo. Num agente `cli/*`, o CLI roda as próprias ferramentas e `tools:` é erro.
- [x] O engine de API sai como pacote oficial, com um kind `model`, ou como adapter embutido no runtime? Como pacote oficial do kind `model`: `mhl.model.anthropic`, `mhl.model.openai` e `mhl.model.google`.
- [x] `guardrail` entra no conjunto fechado de `StepError.Kind`? Isso muda o contrato do `reason` em `stop_failure`. Sim: o `stop_failure` recebe `reason: "guardrail"`, e quem trata outros motivos não muda.
- [x] O SDK do OpenTelemetry entra como dependência do runtime ou fica atrás de uma build tag? Nenhum dos dois: o core fica neutro e o OpenTelemetry vive no pacote `mhl.otel`, do kind `telemetry`.
- [x] `eval` é uma declaração nova ou uma extensão do `test`? E o cache de agente fica ligado por padrão nos evals? Uma declaração nova, que só o `mhl eval` roda. O cache fica desligado, e `--cache` o liga.
- [x] O sandbox por chamada pode exigir Docker ou Podman como dependência opcional? Sim: sem `sandbox:` nada muda, e com ele a chamada falha com uma mensagem clara quando não há runtime de container.
- [ ] Um agente `cli/*` deve poder continuar a mesma conversa em vários steps, em vez de começar do zero a cada chamada?

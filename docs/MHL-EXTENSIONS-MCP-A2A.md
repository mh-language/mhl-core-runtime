# Nota de design: MCP e A2A como pacotes oficiais

**Status:** fase 1 publicada (v2.4.0); fases 2 e 3 feitas (`mhl.a2a` e `mhl.mcp` publicados e na lista oficial, instalados por id; a distribuição não os leva, ver a decisão na seção 4); fase 4 feita no `## Unreleased` (o runtime não tem mais clientes MCP/A2A; ver a seção 6) · **Data:** 2026-12-05

**Contexto:** os clientes MCP e A2A eram extensões embutidas no runtime (`internal/extbuiltin`
registrava `mcp.NewExtension()` e `a2a.NewExtension()`); desde a fase 4 são só os pacotes. Os dois protocolos lançam revisões com
frequência. Hoje cada revisão exige um release da linguagem, e o código de compatibilidade se
acumula no runtime. Esta nota retoma o plano removido `docs/plano-extensoes-mcp-a2a.md`
(`git show '0b341bd^:docs/plano-extensoes-mcp-a2a.md'`). As fases 1 a 6.2 daquele plano já
estão implementadas: contrato de extensão, processo externo persistente, `secret.resolve`,
`install` e lock. A fase 6.3 reservava o modelo in-process para as extensões oficiais. Esta
nota inverte essa decisão.

---

## 1. O que se quer

O runtime deixa de conhecer MCP e A2A como **clientes**. O código sai para dois pacotes em
`src/mhl-packages`, `mhl.mcp` e `mhl.a2a`, com release próprio nas tags `packages-v*`. O
runtime passa a ter um único contrato de compatibilidade a manter: a API de extensões
(`api_version`). Uma revisão nova de protocolo passa a ser um release de pacote, e o projeto a
adota pelo lock.

O que **não** muda:

- **A sintaxe.** `extension mcp GitHub { ... }` e `extension a2a X { ... }` continuam válidos,
  e o `DefinitionDigest` não muda.
- **A experiência padrão.** Os pacotes vêm junto com o runtime (seção 4), então MCP e A2A
  funcionam sem rodar `mhl extension install`.
- **Os servidores.** `mhl serve mcp` e `mhl serve a2a` continuam no runtime, porque são a
  interface do próprio runtime (seção 7).

## 2. O problema

- **MCP.** O cliente (`features/mcp`) negocia quatro revisões: 2026-07-28, 2025-11-25,
  2025-06-18 e 2025-03-26, além de `protocol: "auto"`. As mesmas quatro aparecem em mais dois
  pontos. O servidor (`mcpserver`) as negocia de novo. O lint as conhece por
  `ast.MCPProtocolFromProps` (`lang/ast/mcpconfig.go`, usado em `lint/checks.go:857`). Assim,
  cada revisão nova toca `lang`, `features` e `lint`.
- **A2A.** O cliente segue o mesmo padrão, com tamanho menor: cerca de 650 linhas em
  `client.go`, `extension.go` e `protocol.go`.
- **Tabelas à mão.** O LSP duplica os métodos em tabelas escritas à mão:
  `mcpServerMethodSigs` e `a2aAgentMethodSigs` em `lsp/signatures.go:319`, e
  `lsp/symbols.go:199`.
- **Versão do cliente.** O runtime carimba a própria versão no cliente (`cli/cli.go:53-58`).
- **Efeito na cadeia de releases.** Uma revisão nova obriga um release `vX.Y.Z`. O studio
  (sidecar) e a extensão VS Code (`bin/`) precisam então ser revendorizados.

## 3. Onde cada parte fica

| Parte | Hoje | Depois |
| --- | --- | --- |
| Cliente MCP (`internal/features/mcp`) | built-in | pacote `mhl.mcp` |
| Cliente A2A (`internal/features/a2a`) | built-in | pacote `mhl.a2a` |
| `mhl serve mcp` (`internal/mcpserver`) | runtime | runtime, com janela de revisões (seção 7) |
| `mhl serve a2a` (`internal/a2aserver`) | runtime | runtime |
| Lint do `protocol:` | `lint/checks.go` + `ast/mcpconfig.go` | `values` no manifesto do pacote (P5) |
| Assinaturas no LSP | tabelas em `lsp/` | lidas dos manifestos (P6) |
| Carimbo de versão (`cli.go:53-58`) | runtime | o pacote informa a própria versão no `clientInfo` |

Cada pacote fica em Go, no layout `src/` dos demais. O código é **portado, não importado**:
um módulo de `src/mhl-packages` não pode importar o `internal/` do runtime. Cada pacote Go
atual reimplementa o loop JSON-RPC em `src/main.go`, com 330 a 500 linhas, e estes seriam a
sexta e a sétima cópias. Um SDK compartilhado é uma oportunidade, não um pré-requisito (D6).

## 4. Arquitetura alvo: extensões embutidas na distribuição

> **Decisão de 2026-12-05: a distribuição não leva os pacotes.** O pin virou uma **lista
> oficial** (`src/mhl-runtime/internal/extension/official/extensions.json`, embutida no
> binário), e `mhl extension install mhl.mcp` instala a versão listada. Usar MCP ou A2A pelos
> pacotes é opcional: só um projeto que instala o pacote o usa, e os outros seguem com o
> built-in. Os arquivos de release, os instaladores, o studio e o VS Code levam só o runtime.
> O resto desta seção descreve o desenho anterior, mantido como registro. O mecanismo de
> bundle (`BundledDir`, `mhl extension bundle`) continua no runtime, para quem distribui o
> `mhl`, mas nenhuma distribuição deste repositório o usa. Com a fase 4 feita, quem usa
> `mcp`/`a2a` sem instalar o pacote recebe um aviso do lint e um erro na chamada, os dois com
> o comando `mhl extension install`.

Sem nenhuma outra mudança, tirar o built-in do runtime obrigaria cada projeto a instalar os
pacotes e a manter um lock, inclusive em `mhl serve`, no studio e no VS Code. Para evitar
isso, o runtime passa a ser distribuído **com** os pacotes oficiais:

- **Pin.** Um arquivo versionado em `src/mhl-runtime/bundled-extensions.json` lista, para
  cada pacote, a tag `packages-v*`, a URL do arquivo e o sha256. É o mesmo papel do
  `mhlRuntime` no `package.json` da extensão VS Code, no sentido inverso.
- **Release.** O GoReleaser baixa os arquivos pinados, confere o sha256 e coloca as
  extensões ao lado do binário, em `extensions/<id>/`, em cada arquivo de release. Os
  arquivos de release já são cobertos pelo checksum do próprio release, que é a política de
  confiança exigida pela fase 5 do plano antigo. Nada é baixado em tempo de execução.
- **Descoberta.** `external.Discover` ganha uma terceira origem, relativa a
  `os.Executable()`. A precedência é: **lock do projeto > embutida > built-in** (a última só
  existe enquanto a fase 4 não termina). Um projeto que pina `mhl.mcp` no lock usa a versão
  pinada, e `mhl extension doctor` mostra de qual origem cada extensão veio.
- **Ordem de release, sem ciclo.** Os pacotes `packages-vN` são testados contra o runtime
  *já lançado* `vM` (`fetch-runtime.sh`). O runtime `vM+1` pina `packages-vN`, e o gate da
  linguagem roda os testes funcionais de MCP e A2A com os pacotes pinados. `docs/RELEASING.md`
  ganha o passo "atualizar o pin".

## 5. Pré-requisitos no runtime

Todos são aditivos: entram num minor do runtime sem mudar o comportamento atual. Implementados
na fase 1; o que mudou em relação a esta proposta está na seção 13.

- **P1. Extensões embutidas.** Implementa a seção 4: o pin, o passo do GoReleaser, a origem
  relativa ao executável, a regra de precedência no `Registry.Lookup` e o `doctor`. Hoje a
  regra é que um kind seja declarado por exatamente uma extensão do lock. Com a mudança, o
  kind passa a ser resolvido por origem.
- **P2. Propriedades sensíveis.** Hoje o A2A built-in chama `auth.Register` para os headers
  `Authorization`, `Proxy-Authorization` e `Cookie` (`a2a/extension.go`, `Bind`). Num pacote,
  o valor de `"Bearer " + env("GITHUB_TOKEN")` é avaliado no host e enviado nas props. Se o
  pacote ecoar esse valor num erro ou num `log`, ele vaza, porque a redação só cobre o que
  passou por `secret.resolve`.
  - Proposta: `PropertySpec` e o manifesto ganham `sensitive: true` (escalar) e
    `sensitive_keys: [...]` (chaves de um objeto).
  - O host registra esses valores na redação no `Bind`, antes de enviá-los.
  - Vale para os headers do MCP HTTP e do A2A.
- **P3. Ambiente do processo.** Uma extensão externa só recebe `MHL_EXTENSION_API`,
  `MHL_EXTENSION_ID` e o `env` do manifesto (`external/manifest.go`, `launchEnv`). Já um
  servidor MCP stdio lançado pelo built-in herda o ambiente inteiro (`exec.CommandContext`
  sem `Env`, em `mcp/client.go:318` e `mcp/handshake.go:158`).
  - Portado como está, `command: "npx"` deixa de achar o `PATH`.
  - Pelo mesmo motivo, um servidor que lê o token do ambiente deixa de recebê-lo.
  - É a única quebra visível da migração. A decisão está em D2.
  - Implementado como `permissions.environment` no manifesto: uma lista de variáveis do host
    que o processo herda, ou `"*"` para todas. Vale para qualquer extensão, no mesmo modelo de
    `permissions.secrets` (o manifesto declara, o host aplica, o lock registra a escolha).
- **P4. Cancelamento.** Quando o contexto é cancelado, `process.call` para de esperar a
  resposta, mas não avisa a extensão (`external/process.go:114`). O built-in, ao contrário,
  aborta a chamada em andamento por `goctx`.
  - Proposta: uma notificação `$/cancel {id}`, opcional para a extensão, anunciada pela
    capability `cancel`. A `api_version` continua "1".
  - `mhl.mcp` repassa o cancelamento ao servidor como `notifications/cancelled`.
  - `mhl.a2a` para o polling.
- **P5. Validação estática de valores.** O `Validate` de uma extensão externa só confere
  nomes de propriedade.
  - Proposta: `PropertySpec` ganha `values` (um enum), conferido pelo lint e pelo LSP sem
    iniciar o processo da extensão.
  - Com isso, `protocol: "2024-01-01"` continua sendo erro de lint, mas a lista de revisões
    vem do manifesto do pacote.
  - Depois, saem `ast.MCPProtocolFromProps` e o check em `lint/checks.go:845-870`.
- **P6. LSP a partir dos manifestos.** `lsp/projectext.go` já lê os manifestos do lock sem
  iniciar processos. A mudança estende essa leitura às extensões embutidas e substitui as
  tabelas de `signatures.go` e `symbols.go`. Os testes do LSP passam a usar um manifesto de
  fixture.

## 6. Fases

**Fase 0: linha de base.**
- O built-in fica congelado: nenhuma revisão nova de protocolo entra no runtime depois que
  esta nota for aceita, porque revisões novas já vão para o pacote.
- Registrar os números de referência do `bench_test.go` externo: cold start 6,4 ms, chamada
  quente 14,8 µs e payload grande 1,36 ms.
- Capturar a saída dos samples MCP e A2A atuais, para servir de comparação.

**Fase 1: pré-requisitos (minor do runtime).** P1 a P6 entram nesse minor. O built-in
continua registrado e nada muda para quem usa a linguagem. Implementada; ver a seção 13.

**Fase 2: piloto com A2A.**
- Primeiro, ligar o pin à distribuição, que a fase 1 deixou de fora por não haver o que
  embutir: um passo do GoReleaser que roda `mhl extension bundle --target` por plataforma e
  põe `extensions/` em cada arquivo; `install.sh` e `install.ps1` copiando essa pasta;
  `npm run sidecar` (studio) e `scripts/vendor-runtime.mjs` (VS Code) fazendo o mesmo; e
  `make functional-test` rodando com o bundle (`make bundle`).
- `mhl.a2a` 1.0 é o menor dos dois: 1 sample e cerca de 150 linhas de teste Go.
- Entra em `packages-vN` com smoke hermético contra um servidor A2A falso (sem Docker,
  conforme a política de `packages.yml`).
- O runtime seguinte pina esse bundle. Pela precedência, o pacote embutido vence o built-in,
  que fica como rollback.
- Saída: `sample/features/a2a` passa com o pacote, o teste de redação dos headers (P2) passa e
  os benchmarks ficam dentro do orçamento (seção 10).

**Fase 3: MCP.**
- `mhl.mcp` 1.0 tem comportamento idêntico ao built-in: as mesmas quatro revisões e o mesmo
  `auto`.
- Os 5 samples `stdio_mock_server_*` viram o smoke hermético do pacote.
- Para esta fase, P3 e P4 são obrigatórios.
- Saída: os mesmos critérios da fase 2, mais `command: "npx"` funcionando sem configuração.

**Fase 4: remoção (feita em 2026-12-05, no `## Unreleased`).**
- O plano pedia pelo menos um major com os pacotes embutidos antes. Essa espera foi
  dispensada: a linguagem tem uso baixíssimo, e os pacotes já passavam a suíte do runtime.
- Saíram `internal/features/{mcp,a2a}`, o `extbuiltin` e o carimbo de versão em `cli.go`.
- A lista oficial ganhou um mapa `kinds` (`mcp` → `mhl.mcp`, `a2a` → `mhl.a2a`). Com ele, a
  mensagem "no extension registered for kind" sugere `mhl extension install mhl.mcp`, e o lint
  (logo, o editor) avisa numa declaração `extension mcp|a2a` que nenhum pacote instalado serve.
  É aviso, não erro: o lint vê o que está instalado onde ele roda.
- A partir daí, uma revisão de protocolo nova é só `packages-v*` mais um pin no próximo
  runtime. Um projeto que não quer esperar o pin adota a revisão pelo lock.

## 7. Lado servidor

`mhl serve mcp` e `mhl serve a2a` expõem o runtime e não saem dele. O custo de
compatibilidade que resta fica restrito a esses servidores. A política proposta (D4):

- suportar a revisão atual mais as N anteriores;
- anunciar a remoção de uma revisão como `Deprecated` no CHANGELOG um minor antes;
- remover num minor seguinte.

Hoje `sample/features/mcp/serve_mcp_marks_a_paused_tools_call.mh` testa o servidor por meio
do cliente MCP. Ele vira um teste Go em `internal/mcpserver`, para que o teste do servidor não
dependa do pacote cliente.

## 8. Testes e CI

| O quê | Depois |
| --- | --- |
| `sample/features/mcp`: 5 `stdio_mock_server_*` | smoke hermético de `mhl.mcp` (`packages.yml`) |
| `sample/features/mcp/github_mcp_calls_the_real_api.mh` | pacote; continua `incomplete` sem `GITHUB_TOKEN` |
| `sample/features/mcp/extension_keyword_resolves_through_the_adapter.mh`, `agents` (2), `a2a` (1), `syntax/extension_declaration` (2) | gate da linguagem, com os pacotes pinados (exercitam a linguagem, não o protocolo) |
| `serve_mcp_marks_a_paused_tools_call.mh` | teste Go em `mcpserver` |
| `test/fixtures` 3.1, 3.3, 3.7 | continuam: são parse, e a sintaxe não muda |
| Go: `cli/{mcp,a2a,agent_hooks}_test`, `interpreter/extension_test` | extensão falsa via `RegisterBuiltin`; o que testa protocolo vai para o pacote |
| Go: `lsp/{definition,backendparamdocs,signaturehelp,completion}_test` | manifesto de fixture (P6) |
| Go: `lint/lint_test`, `parser/parser_test` (check de `protocol:`) | teste de `values` (P5) |

O gate da linguagem passa a baixar os pacotes pinados, com o mesmo código do GoReleaser.
Assim, `make functional-test` roda contra os mesmos binários que vão no release.

Como ficou na fase 4: `make test` e `make functional-test` montam a lista oficial em
`dist/official-extensions` (uma vez; o gate faz cache pelo hash da lista) e rodam com
`MHL_BUNDLED_EXTENSIONS` apontando para lá. Os testes `cli/{mcp,a2a,agent_hooks}_test`
continuam no runtime e rodam contra os pacotes: sob um `go test` puro são pulados com a
instrução, e falham se `MHL_BUNDLED_EXTENSIONS` estiver definido sem o pacote. Os testes do
LSP usam uma extensão falsa (`queue`, via `RegisterBuiltin`). Os dois testes de `protocol:` do
lint viraram o teste do aviso; a regra de `values` já era coberta com um tipo falso.

## 9. Outros consumidores

- **Studio.** `npm run sidecar` passa a copiar `extensions/` para junto do sidecar. O Tauri
  precisa empacotar essa pasta como resource.
- **VS Code.** `scripts/vendor-runtime.mjs` passa a incluir `extensions/` em `bin/`. Sem a
  pasta, o LSP fica sem completion para `mcp` e `a2a`, como acontece com qualquer extensão
  não instalada.
- **`mhl serve` em container** (`tests_e2e/cloud`): a imagem precisa copiar o arquivo de
  release inteiro, não só o binário. Um pack (`mhl pack`) ignora entradas ocultas e não leva
  o `.mhl/` do projeto. As extensões embutidas resolvem esse caso sem mudança no pack.
- **`go install` e build a partir do código.** Esses binários não trazem extensões
  embutidas. `make build` baixa as pinadas para `dist/`. Para quem usa `go install`, isso
  fica documentado, e a mensagem de erro (fase 4) aponta o `install`.

## 10. Critérios de aceite

- Uma revisão MCP nova sai em `packages-v*` e é usada por um projeto, via lock, sem release
  do runtime.
- Depois da fase 4, `grep -rn '2025-06-18' src/mhl-runtime/internal` só encontra
  `mcpserver`.
- Todos os samples da seção 8 passam com saída equivalente à capturada na fase 0.
- Um valor `sensitive` (P2) nunca aparece em erro, `log` de extensão, checkpoint ou saída
  `--format json`. Há um teste para cada caminho.
- Cancelar o run aborta um `tools/call` em andamento em até 1 s (P4).
- Overhead em relação ao built-in: cold start ≤ 10 ms por extensão e por run, e chamada
  quente ≤ 50 µs.
- Studio e VS Code oferecem completion para `extension mcp` sem nenhum `install`.

## 11. Compatibilidade

- **Sintaxe, AST e digest:** sem mudança. Checkpoints guardam valores simples, sem estado do
  cliente.
- **Comportamento:** `mhl.mcp` 1.x e `mhl.a2a` 1.x reproduzem o built-in. Descontinuar uma
  revisão é um major do pacote, não do runtime.
- **Ambiente dos servidores stdio:** é a única diferença potencial (P3, D2).
- **Lock:** um pin de projeto sempre vence o pacote embutido. Um lock sem MCP continua
  funcionando, porque o pacote embutido cobre esse caso.
- **Manifesto:** `sensitive`, `sensitive_keys`, `values` e a capability `cancel` são
  opcionais. Um pacote antigo continua válido, e a `api_version` permanece "1".

## 12. Decisões em aberto

- **D1. Embutir ou só instalar.** Recomendação: embutir. A alternativa (só
  `mhl extension install`) é mais simples no runtime, mas quebra `mhl serve`, studio e VS Code
  para quem não tem lock.
- **D2. Ambiente do servidor stdio.** O mecanismo foi resolvido na fase 1:
  `permissions.environment`, para qualquer extensão, sem tratamento especial para as
  embutidas. Falta decidir o que `mhl.mcp` pede:
  - (A) `["*"]`, que preserva o comportamento atual;
  - (B) uma lista (`PATH`, `HOME`, `SYSTEMROOT`, ...) mais uma propriedade `env:` explícita e
    `sensitive` na declaração `mcp`. É mais segura, mas é uma quebra.
  - Recomendação: (A) no 1.x, com aviso de lint quando um servidor stdio não declara `env:`,
    e (B) no 2.0.
  - Decidido na fase 3: (A), sem o aviso de lint (ver a seção 15).
- **D3. Quem atualiza o pin.** Recomendação: manualmente, por
  `src/mhl-runtime/release.sh --bump vX.Y.Z --packages packages-vN`, como o `--runtime` da
  extensão VS Code.
- **D4. Janela de revisões do servidor:** qual é o valor de N, e se a janela é contada em
  revisões ou em meses.
- **D5. Versão dos pacotes por faixa de protocolo.** Por exemplo, `mhl.mcp` 2.x sem a
  2025-03-26. Ou então manter todas as revisões até haver custo real.
- **D6. SDK Go compartilhado** para o lado da extensão, em `src/mhl-packages/sdk/go`, para
  não fazer a sétima cópia do loop JSON-RPC. Pode entrar antes da fase 2 ou depois da fase 3.
  `mhl.a2a` e `mhl.mcp` repetem o mesmo loop (concorrência, `$/cancel`, shutdown, limite de
  8 MiB); se o SDK vier, eles são os primeiros a migrar.

## 13. Estado da fase 1

Implementado no runtime, com testes:

- **P1.** `external.BundledDir` procura `<exe>/extensions` e depois
  `<exe>/../lib/mhl/extensions`, cada um com `<id>/` e um `extensions.lock` no formato do
  lock de projeto; `MHL_BUNDLED_EXTENSIONS` sobrepõe, e vazio desliga. `external.Discover`
  carrega também o bundle (um id que o projeto pina nunca vem do bundle, mesmo quebrado).
  O `Registry` ordena por `extension.Origin` (`builtin` < `bundled` < `project`), e uma
  extensão com a ID de outra menos explícita a substitui. `mhl extension list`/`doctor`
  mostram a origem. `mhl extension bundle <pin> --out <dir> [--target os/arch]` monta o
  diretório a partir de `src/mhl-runtime/bundled-extensions.json` (vazio por enquanto);
  `make bundle` faz isso para o host.
- **P2.** `PropertySpec.Sensitive` e `SensitiveKeys` (no `.mh`: `sensitive` e
  `sensitive ["Authorization"]`), registrados para redação em `Registry.Resolve` antes do
  `Bind`, via `extension.SecretRegistrar`. O A2A built-in deixou de fazer isso à mão no
  `Bind`, e o MCP passou a mascarar também um header literal.
- **P3.** `permissions.environment` (ver P3 e D2).
- **P4.** `$/cancel {id}`, enviado só a quem anuncia a capability `cancel` no `initialize`.
- **P5.** `PropertySpec.Values` (no `.mh`: `in ["a", "b"]`), checado por `mhl lint` num
  literal e por `Registry.Resolve` no valor avaliado. O check de `protocol:` do lint virou
  genérico, e `ast.MCPProtocolFromProps` foi removido já nesta fase: a lista de revisões
  agora é dado da spec do MCP.
- **P6.** O LSP e o lint resolvem a spec com `external.SpecFor`, com a mesma precedência do
  runtime; as tabelas `mcpServerMethodSigs`/`a2aAgentMethodSigs` saíram.

Ficou para a fase 2: a ligação do pin com GoReleaser, instaladores, studio e VS Code (fase 2,
primeiro item). Com o pin vazio não havia como validar essa ligação ponta a ponta.

## 14. Estado da fase 2

O pacote existe e foi validado. A publicação e o pin estão na seção 16.

- **`src/mhl-packages/mhl.a2a`** (`mhl-a2a` 1.0.0-beta.1, Go, só biblioteca padrão) é um port
  de `internal/features/a2a` com a mesma id, declaração, resultados e texto de erro. O
  host prefixa `Nome.método: `, então o pacote devolve só o resto da mensagem.
  - `extension.mh` usa P2 (`headers: object sensitive ["Authorization", ...]`) e P3
    (`environment` com as variáveis de proxy e de CA).
  - A capability `cancel` (P4) faz o `$/cancel` parar a requisição ou o polling. O
    built-in, com `time.Sleep`, seguia até o `poll_timeout`.
  - Diferenças deliberadas:
    - `User-Agent: mhl-a2a/<versão>`, que `headers:` pode sobrescrever;
    - um resultado acima de 8 MiB, o limite de linha do host, vira erro da chamada em vez
      de derrubar o processo;
    - os erros de argumento ganham `:` depois do método.
- **Paridade.**
  - Os quatro testes de `internal/cli/a2a_test.go` passam com o pacote embutido
    (`MHL_BUNDLED_EXTENSIONS` apontando para um `mhl extension bundle` dele), além de
    passarem com o built-in.
  - O `smoke.sh` do pacote refaz esses cenários pelo binário `mhl` contra um agente falso
    em python3 (127.0.0.1). Ele confere pelo User-Agent que quem atendeu foi o pacote.
- **Orçamento (seção 10).** Medido com o binário real em darwin/arm64:
  - cold start até a resposta do `initialize`: 3,2 ms de mediana;
  - chamada quente (ida e volta pelo protocolo): 17 µs de mediana.
- **Runtime.** Uma extensão de origem `bundled` não emite mais o aviso de permissões
  `network`/`filesystem`/`subprocess` não aplicadas. Sem isso, embutir o `mhl.a2a`
  acrescentaria uma linha de aviso a todo run que hoje usa o built-in em silêncio.
- **Compatibilidade de release.**
  - A v2.3.0 não carrega o pacote: não lê `sensitive [...]` e reserva o id do built-in.
  - O `smoke.sh` detecta isso (`mhl extension bundle` não existe) e sai com 77.
  - `package_release.py` aceita o skip num snapshot, então o CI em `main` fica verde, e o
    recusa numa release `packages-v*`.
  - Por isso a ordem é obrigatória: primeiro o minor da linguagem com a fase 1, depois o
    `packages-vN` com o `mhl.a2a`, e só então o pin.

Os três primeiros passos que faltavam (o minor da linguagem, o `packages-vN` e o pin) estão
feitos; ver a seção 16.

## 15. Estado da fase 3

O pacote existe e foi validado. A publicação e o pin estão na seção 16.

- **`src/mhl-packages/mhl.mcp`** (`mhl-mcp` 1.0.0-beta.1, Go, só biblioteca padrão) é um port
  de `internal/features/mcp`. Mantém as mesmas revisões (2026-07-28 stateless, os handshakes
  2025-11-25 e 2025-06-18, `auto`), a mesma declaração e os mesmos resultados.
  `clientInfo.version` vem do `host_version` do `initialize` da extensão, como no built-in.
  - `extension.mh` usa P2 (`headers` sensível), P5 (`protocol: string in [...]`) e P3 com
    `environment: ["*"]` (D2, opção A).
  - P4: o ctx da chamada chega a todo o cliente.
    - No stdio, o `$/cancel` mata o processo do servidor na hora.
    - No HTTP, aborta a requisição e manda ao servidor um `notifications/cancelled`
      best-effort, porque no Streamable HTTP uma conexão derrubada não é cancelamento. O
      motivo é "cancelled by the caller" ou "timed out". A notificação sai num ctx destacado,
      com 2 s de folga, e nunca para o `initialize`.
    - O built-in não tinha ctx: cada chamada ia até o timeout de 30 s.
  - Diferenças deliberadas:
    - `User-Agent: mhl-mcp/<versão>`, que `headers:` pode sobrescrever;
    - um resultado acima de 8 MiB vira erro da chamada;
    - os erros de argumento ganham `:` depois do método.
- **Paridade.**
  - Os 21 testes de `internal/cli` que passam por MCP ou A2A (`TestMCP`, `TestA2A`, hooks de
    agente) passam com o pacote embutido e com o built-in.
  - A suíte inteira do runtime e `make functional-test` também passam com os dois pacotes
    embutidos.
  - Os 5 samples `stdio_mock_server_*.mh` passam pelo pacote. Um build instrumentado
    confirmou que cada um iniciou um processo `mhl-mcp`.
  - O `smoke.sh` roda esses samples num projeto que trava o pacote, contra servidores falsos
    (sh e python3, 127.0.0.1). Ele cobre:
    - `command: "npx"` achado pelo `PATH`, com o ambiente e o cwd herdados e o processo do
      pacote como pai do servidor (o critério de saída da fase);
    - `auto` caindo para o handshake, em stdio e em HTTP;
    - a redação de um header literal;
    - argumentos `x-mcp-header` em `Mcp-Param-*`;
    - um resultado `input_required` recusado com o texto do built-in;
    - o User-Agent do pacote em toda requisição HTTP.
- **Orçamento (seção 10).** Medido com o binário real em darwin/arm64:
  - cold start até a resposta do `initialize`: 3,1 ms de mediana;
  - chamada quente: 17,5 µs de mediana.
- **D2.** Ficou a opção (A), sem o aviso de lint. A declaração `mcp` não tem `env:`, então o
  aviso dispararia em todo servidor stdio sem dar ao usuário o que fazer. Ele entra junto com
  a propriedade `env:` da opção (B), no 2.0.
- **Runtime e manifestos.**
  - `methodSpecFromAST` passou a marcar o parâmetro com default como `nome?: tipo`, como as
    outras assinaturas do LSP.
  - Com um parâmetro por linha, um `///` na linha do parâmetro documenta aquele parâmetro.
    Assim os manifestos dos dois pacotes reproduzem a ajuda de assinatura do built-in, que os
    testes do LSP conferem.
  - Os testes que contam extensões descobertas deixaram de herdar `MHL_BUNDLED_EXTENSIONS` do
    ambiente. Com isso, `MHL_BUNDLED_EXTENSIONS=<bundle> go test ./...` vira um teste de
    paridade dos pacotes.
- **Compatibilidade de release.** É a mesma do `mhl.a2a`: a v2.3.0 não carrega o pacote, e o
  smoke sai com 77.

O que faltava, para os dois pacotes juntos, está na seção 16.

## 16. Publicação e pin

- **v2.4.0** (2026-12-05) é o minor da linguagem com a fase 1. É o primeiro runtime que
  carrega os dois pacotes.
- **`packages-v1.0.0`** (2026-12-05) traz `mhl.a2a` e `mhl.mcp` em 1.0.0-beta.1, junto com os
  pacotes `data`/`state` em 1.0.0-beta.3. O `release.json` registra a v2.4.0 como o runtime
  testado. No `packages.yml`, os smokes dos dois rodaram de fato contra a v2.4.0 publicada, em
  vez de sair com 77.
- **`packages-v1.1.0`** (2026-12-05) traz os oito pacotes em 1.0.0, fora do beta, sem mudança
  de código.
- **Lista oficial.** `src/mhl-runtime/internal/extension/official/extensions.json` (antes
  `src/mhl-runtime/bundled-extensions.json`) aponta para `mhl-a2a.tar.gz` e `mhl-mcp.tar.gz` da
  `packages-v1.1.0`, cada um com o `#sha256=` do `SHA256SUMS`, conferido também contra o
  `release.json`. Com ela:
  - `mhl extension install mhl.mcp` (ou `mhl.a2a`) baixa o arquivo listado, confere o hash e
    trava o pacote no projeto, que passa a usá-lo no lugar do built-in;
  - `make bundle` baixa os dois e monta `dist/extensions`, que o `dist/mhl` ao lado carrega
    com origem `bundled`;
  - `make test` e `make functional-test` rodam com esses pacotes (antes da fase 4 isso era o
    `make test-bundled`, com um workflow próprio, `official-extensions.yml`; os dois saíram).
- **Versões.** A versão do bundle é só a tag. `src/mhl-packages/release.sh --bump` mexe apenas
  no `CHANGELOG.md`, e cada pacote mantém a sua versão no `extension.mh` e no `src/main.go`
  (ou `Cargo.toml`). Para sair do beta, as versões subiram à mão para 1.0.0, e a
  `packages-v1.1.0` foi publicada com elas. A lista aponta então para `mhl.a2a`/`mhl.mcp`
  1.0.0, que é o que `mhl extension list` mostra num projeto que os instalou.
- **Distribuição.** A ligação do pin com GoReleaser, instaladores, studio e VS Code chegou a
  ser feita e testada, e foi descartada pela decisão da seção 4. Dela ficaram correções que
  valem para qualquer extensão:
  - no Windows, a checagem do bit de execução rejeitava toda extensão externa, porque o
    Windows não reporta esse bit (`executableMode`);
  - o `package_sha256` do lock de um bundle passou a ser `HashPackageContent`, sem bits de
    permissão, que mudam entre máquinas. O lock do projeto continua com `HashPackage`;
  - a pasta gerada por `mhl extension bundle` passou de 0700 para 0755;
  - um `--out` que já é o bundle do pin para o alvo não é baixado de novo.

# Avaliação do `docs/site` e proposta do `docs/sitev2`

Data: 2026-12-08 · Runtime de referência: mhl 3.5.1 (compilado do `main` atual)

## Veredito

O site atual é **correto e honesto**, e algumas peças são excelentes. Mas ele **não
apresenta a linguagem**: apresenta caminhos de uso. Quem chega pela home sai sem ter visto
uma linha de `.mh`, sem saber o que significa "meta-harness" e sem conhecer o que a MHL tem
de diferente. O conteúdo completo existe, mas está concentrado numa referência de 334 KB
e em guias avançados, sem o caminho intermediário que transforma um visitante em alguém que
entende o modelo da linguagem.

## O que o site atual faz bem

- **Precisão.** Os exemplos são verificados por testes (`language-docs.test.cjs`,
  `home.test.cjs`, `playground.test.cjs`) contra o runtime real.
- **Playground.** O runtime compilado para WebAssembly, com 18 lições, rascunhos e desafios,
  é o melhor recurso de aprendizado do site.
- **Exemplos executáveis no navegador**, com saída esperada.
- **Referência canônica exaustiva**: gramática formal, regras de execução, stdlib.
- **Guias profundos** de servidores (MCP/A2A), studio e extensões, com traces.
- **"Why MHL" honesto**, com uma coluna explícita de "escopo e limites".
- **Benchmark** com metodologia, dados brutos e ressalvas publicadas.
- Páginas de entrada bilíngues e tema claro/escuro.

## Problemas, por impacto

1. **A home não mostra a linguagem.** Não há código. Metade do hero é uma ilustração
   abstrata, e o resto são três casos de uso genéricos ("revisar código", "refinar um
   rascunho", "compartilhar uma automação"). Sites de linguagens (Go, Rust, Gleam, Elixir)
   mostram código na primeira tela: é a forma mais rápida de dizer o que a linguagem é.
2. **A proposta de valor fica escondida.** O que diferencia a MHL não aparece na home:
   checkpoint automático a cada step e `--resume`; gates humanos tipados
   (`pause(..., decision: T)`); workflows servidos como ferramentas MCP e skills A2A sem
   código de servidor, com schemas derivados dos tipos; testes herméticos e `eval` na própria
   linguagem; guardrails; sandbox por chamada; engines intercambiáveis (CLI, Ollama, APIs com
   tools); observabilidade. O termo "Meta-Harness" nunca é explicado na home; só aparece,
   de forma densa, no `why-mhl.html`.
3. **Falta um modelo mental.** Nenhuma página mostra as 14 declarações como um sistema, nem
   o modelo de execução: o step como unidade de progresso, timeout e retomada; execução
   at-least-once; os quatro estados finais (`completed`, `paused`, `broke`, `failed`); onde
   o estado vive (`input`, `var`, `mem`, `memory`, extensões); semântica de valor vs `ref`.
   O diagrama de `docs.html` descreve as ferramentas (CLI, studio, VS Code), não a linguagem.
4. **Falta o meio da trilha de aprendizado.** O caminho é: `start.html` (hello com `echo`)
   → seis exemplos isolados → referência de 334 KB. Não há um tour sequencial e legível. O
   playground cobre parte disso, mas é um aplicativo, não documentação, e não cobre model
   engines, `guard`, `eval`, `serve`, `sandbox`, stages ou lifecycle hooks.
5. **A referência é monolítica.** Um único HTML de 334 KB (`Docs-Reference.dc.html`), que
   carrega o runtime de "design canvas" (`support.js`, 69 KB, gerado). O nome do arquivo
   expõe uma ferramenta interna. Não existe uma visão compacta ("cheat sheet") para consulta
   rápida.
6. **Arquitetura de informação.** O menu (Começar, Exemplos, Playground, Documentação,
   Download) não tem "Por que MHL", "Tour/Linguagem" nem "Ecossistema". O "Why" é um link de
   texto; o benchmark, a evidência mais forte, fica em "Avançado".
7. **Ecossistema fragmentado.** Não há uma página com os 12 pacotes oficiais (eles aparecem
   espalhados pelos guias). As skills para agentes de código, um diferencial "AI-native",
   aparecem como um item de lista no `start.html`. Studio e VS Code só aparecem no download
   e no guia do studio.
8. **Consistência de idioma.** As páginas de entrada são bilíngues; a referência e os
   guias são só em inglês (os `data-pt` da referência cobrem apenas o cabeçalho).
9. **Manutenção.** `styles.css` (40 KB) e `docs-modern.css` (11 KB) não são referenciados
   por nenhuma página. `mhl-one-page.html` (deck executivo) não consta no README, e o README
   cita um `Docs-Proposta.html` que não existe.

## Discrepâncias encontradas de passagem (fora do site)

Verificadas com o runtime compilado do `main`:

- `skills/mhl-language/SKILL.md` diz que `mhl run` executa o primeiro pipeline e que "não há
  flag para escolher outro"; `mhl run --workflow <name>` existe.
- `skills/mhl-testing/SKILL.md`, tabela "Reading failures": sugere que `o.a = v` falha com
  "assignment target must be a plain variable or an array index". Hoje atribuição a campo
  funciona (`b.tags = b.tags.append("y")` passa em `mhl test`).
- `CLAUDE.md` descreve o bloco `checkpoint { ... }` como opcional para sobrescrever `ttl` ou
  desligar (`enabled: false`). O lint diz o contrário: o bloco está deprecated e é ignorado,
  inclusive `enabled: false`. A skill `mhl-workflows` está correta; o `CLAUDE.md` está
  desatualizado.
- `CLAUDE.md` diz que o lease de execução (`runLockTTL`) é de 30s; em
  `internal/mcpserver/runlock.go` ele é de 45s.
- `internal/lsp/signatures.go`: a assinatura de `run(inputs?)` de pipeline/workflow omite
  `decisions:`, e um comentário aponta para `docs/site/stdlib.html`, que não existe
  (relatado pelo agente da referência).

Comportamentos do runtime que parecem bugs (reproduzidos com programas mínimos):

- **Métodos em variável `mem`.** `mem feedback = ""` seguido de `feedback.is_empty()` (ou
  `.size()`) passa no `mhl lint` e falha na execução: `mem "feedback" has no method
  "is_empty"`.
- **Campo opcional ausente.** A skill `mhl-language` ensina que um campo opcional ausente é
  lido como `null` (`item.line ?? 0`). Na prática, `item.line ?? 0` num método de tool que
  recebe `{}` falha com `field "line" not found`, e o mesmo acontece com uma decisão de gate
  `{ok: true}` para `type D = { ok: bool, note?: string }`. Só funciona no parâmetro de uma
  assinatura tipada de workflow. Contornos: `item?.line ?? 0` ou `item.get("line", 0)`.
- **Método de tool chamado `run`.** `tool Shell { run(x: string): string -> x }` passa no
  lint, mas `Shell.run("a")` falha com `undefined variable "Shell"` (colide com o `.run` de
  agentes e workflows).
- **Lint de extensões sem o pacote instalado.** Sem `mhl.mcp`/`mhl.data.sqlite` instalados,
  propriedades e nomes de método errados numa `extension` passam no lint (relatado pelo
  agente do tour).
- Relatados pelo agente que escreveu os exemplos, não reproduzidos por mim: um erro dentro de
  um arquivo importado por um `eval` é atribuído ao arquivo do `eval`; sob
  `Name.run(decisions: [...])`, o step do gate aparece duas vezes em `executed`.

## O que o `sitev2` propõe

| Página | Objetivo |
| --- | --- |
| `index.html` | Mostrar a linguagem na primeira tela (código, execução com pausa e retomada, o schema MCP gerado), explicar "meta-harness" com um diagrama de camadas, a anatomia de um arquivo `.mh`, sete recursos com código, o ciclo `init → lint → test → run → eval → serve`, a evidência do benchmark com ressalvas, o ecossistema e as trilhas de aprendizado. |
| `why.html` | O problema (fluxo em prompt, em framework, em scripts), a aposta, comparação neutra com as alternativas, MHL e harnesses, quando serve e quando não serve, o que a MHL não é, maturidade e limites conhecidos. |
| `concepts.html` | O modelo mental: mapa das declarações, execução, estados finais, recuperação, estado, o que acontece dentro de uma chamada de agente (ordem verificada no código), a fronteira de determinismo, os chamadores, a arquitetura e os princípios de design. |
| `tour.html` | A linguagem inteira, capítulo por capítulo, com programas verificados e links para as lições do playground e a referência canônica. |
| `examples.html` | Programas completos e realistas, com comandos e saída real. |
| `reference.html` | A linguagem num relance: tabelas compactas de tudo, verificadas no código-fonte. |
| `ecosystem.html` | Instalação, CLI, studio, VS Code, playground, skills, os 12 pacotes, deploy em container, canais de release. |

Princípios aplicados:

- **Código primeiro.** Todo conceito aparece com um programa.
- **Tudo verificado.** Cada programa completo passa por `mhl lint` e, quando tem `test`, por
  `mhl test` (`examples.test.cjs`). As saídas de terminal foram capturadas de execuções
  reais.
- **Honestidade.** Limites conhecidos, quando não usar e as ressalvas do benchmark estão nas
  páginas, não em notas de rodapé.
- **Mesma marca.** Tokens de cor e fontes do v1, para a comparação ser de conteúdo e
  estrutura, não de estilo.

## O que o v2 deliberadamente não faz

- Não substitui a especificação canônica, o playground, os guias, o benchmark ou a página de
  download: aponta para eles em `../site/`.
- É só em inglês. O mecanismo `data-pt` do v1 pode ser portado se o v2 for adotado.
- Não é publicado: o workflow do GitHub Pages continua publicando apenas `docs/site`.

## Como comparar

```sh
python3 -m http.server 8000 --directory docs
# v1: http://localhost:8000/site/      v2: http://localhost:8000/sitev2/
```

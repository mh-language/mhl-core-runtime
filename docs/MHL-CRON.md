# `mhl cron`: agendar workflows no sistema operacional

_Design, 2026-12-10, sobre a `main` (3.6.0 + `limits`, ainda sem release). A v1 está implementada: `internal/features/cron` e `internal/cli/cron.go`. As questões que estavam em aberto foram decididas pelas recomendações; veja [Decisões da v1](#decisões-da-v1)._

## Resumo

`mhl cron` agenda a execução de um workflow no sistema operacional da máquina, com a mesma sintaxe do `mhl run`:

```sh
mhl cron add "0 5 * * *" daily.mh --workflow Daily --input dias=7
mhl cron list
mhl cron remove a1b2c3
```

O comando é simples. O difícil é que o agendador do sistema roda o job num ambiente muito diferente do terminal: outro diretório, outro `PATH`, sem o `.env`, sem ninguém olhando a saída. O desenho gira em torno de cinco decisões:

1. **O job roda como se você tivesse digitado `mhl run` no diretório onde fez o `add`.** O `cron run` entra nesse diretório e restaura o `PATH`. Com isso, o `.env`, o lock de extensões e os caminhos relativos do programa resolvem como no terminal.
2. **Um despachante, não uma entrada por job.** O sistema operacional chama `mhl cron tick` a cada minuto, e o mhl decide quais jobs estão no horário. A semântica fica igual no Linux e no macOS, e quase tudo pode ser testado no CI.
3. **Validar antes de agendar.** O `add` faz a mesma validação do `--dry-run` e mostra a expressão em linguagem natural, com as próximas execuções. Um job quebrado nunca chega a ser agendado.
4. **Cada disparo deixa um rastro.** O stream `--format jsonl` de cada execução vai para um arquivo, e `list` mostra o último resultado.
5. **Fora da linguagem.** Quando rodar é decisão de operação, não do programa. Não há `schedule` em `.mh`.

A v1 cobre Linux (crontab) e macOS (launchd). O Windows recusa com uma mensagem clara.

## Objetivo e fora de escopo

**Objetivo.** Numa máquina de desenvolvimento ou num servidor de um só host, rodar um workflow num horário, sem supervisão, com o mesmo comportamento do `mhl run` e com um jeito de ver depois o que aconteceu.

**Fora de escopo:**

- **Produção e réplicas.** Em produção o mhl roda como `mhl serve`, e o container de `deploy/container` não tem cron. Ali o agendamento cabe a um scheduler externo (um CronJob do Kubernetes chamando `mhl run` ou `run/start`) ou a um scheduler dentro do `serve`. Isso é outro design.
- **Sintaxe na linguagem.** Nada de `workflow X schedule "..."`. É o mesmo argumento que manteve `env()` fora dos cabeçalhos e levou à declaração `limits`.
- **Crontab do sistema e root.** O `mhl cron` só mexe no agendador do próprio usuário e nunca usa `sudo`.
- **Windows na v1.** O motivo está em [Backends do sistema](#backends-do-sistema).

## Uso

```sh
mhl cron add <expr> <file.mh> [--workflow <name>] [--input key=value ...] [--env-file <path> ...]
             [--name <id>] [--replace] [--state-dir <dir>] [--catch-up once|skip] [--pin] [--no-install]
mhl cron list [--format text|json]            # apelido: ls
mhl cron run <id>          # roda o job agora, como o agendador faria
mhl cron logs <id> [--format text|jsonl]
mhl cron remove <id>       # apelidos: rm, del
mhl cron tick              # chamado pelo sistema a cada minuto, não pelo usuário
```

A saída do `add` sempre traduz a expressão e mostra as próximas três execuções:

```
$ mhl cron add "0 5 * * *" daily.mh --workflow Daily --input dias=7
scheduled a1b2c3: Daily from /Users/me/proj/daily.mh
  when:   at 05:00, every day (local time)
  next:   2026-12-11 05:00, 2026-12-12 05:00, 2026-12-13 05:00
  runs in /Users/me/proj, state in /Users/me/.mhl/cron/a1b2c3/state
the scheduler is installed (launchd)
try it now: mhl cron run a1b2c3
```

Isso pega o erro mais comum com cron. `"* * * 5 *"` não quer dizer "às 5h", e sim "a cada minuto, durante maio":

```
$ mhl cron add "* * * 5 *" daily.mh
warning: the minute field is "*": this runs every minute while the other fields match
scheduled f9e8d7: Daily from /Users/me/proj/daily.mh
  when:   every minute, in May (local time)
  next:   2027-05-01 00:00, 2027-05-01 00:01, 2027-05-01 00:02
  …
```

`list` mostra o estado de cada job e a saúde do despachante:

```
$ mhl cron list
ID       WORKFLOW           WHEN         NEXT              LAST
a1b2c3   daily.mh:Daily     0 5 * * *    2026-12-11 05:00  ok 2026-12-10 05:00 (42s)
polling  poll.mh:PollBuild  */5 * * * *  2026-12-10 14:35  failed 2026-12-10 14:30 (Deploy: step_timeout)
scheduler: launchd, last tick 18s ago
```

## Decisão principal: um despachante, não uma entrada por job

**Desenho.** O sistema operacional tem uma única entrada, que chama `mhl cron tick` a cada minuto. O `tick` lê o registro em `~/.mhl/cron/`, decide quais jobs estão no horário e dispara um `mhl cron run <id>` destacado para cada um. A entrada é instalada no primeiro `add` e removida quando o último job sai.

**Alternativa considerada: uma entrada por job.** Por exemplo, `0 5 * * * mhl cron run a1b2c3  # mhl-cron:a1b2c3` no crontab, ou um plist por job no launchd. Foi descartada por três motivos:

- **Seriam três traduções da mesma expressão.** O crontab aceita a expressão como está. O launchd só aceita `StartCalendarInterval`: dicionários de valores exatos, sem faixas nem passos. `*/5 9-17 * * 1-5` viraria 540 dicionários, e a regra de cron que combina dia do mês **ou** dia da semana teria de ser montada à mão. O Agendador de Tarefas do Windows não tem nada equivalente.
- **Execuções perdidas teriam semânticas diferentes.** O cron perde o disparo se a máquina estava dormindo. O launchd roda uma vez ao acordar. Com o despachante, a regra é do mhl e é a mesma em todo lugar (`--catch-up`).
- **Testabilidade e risco.** O mhl já precisa avaliar expressões cron para traduzi-las e calcular as próximas execuções. Com o despachante, essa mesma lógica decide os disparos. Ela é pura e testável com um relógio falso. O crontab do usuário só é editado na instalação e na remoção, não a cada `add`.

**Custo.** Um processo curto por minuto, mesmo sem nada a fazer. Todos os jobs também passam a depender de uma entrada só: se o binário mudar de lugar, todos param. Para isso, `list` mostra quando foi o último tick e avisa se passou de cinco minutos.

## O job

O registro fica em `~/.mhl/cron/`, ao lado do `~/.mhl/extensions` que o runtime já usa. O diretório tem modo `0700` e cada arquivo `0600`.

```
~/.mhl/cron/
  tick.lock                trava contra dois ticks ao mesmo tempo
  tick.json                quando foi o último tick (para o list)
  tick.log                 saída do próprio despachante
  a1b2c3/
    job.json               a definição; escrita só pelo add
    sched.json             a última ocorrência tratada; escrita só pelo tick
    run.lock               trava contra execuções sobrepostas
    runs/20261210T050000.000Z-000-4242.jsonl   um arquivo por disparo (início, sequência, pid)
    cron.log               a saída do próprio `cron run` disparado pelo tick
    state/                 o .mhl/state do job (padrão)
```

O `job.json` guarda o que o `add` capturou:

| Campo | Exemplo | Por quê |
| --- | --- | --- |
| `schedule` | `"0 5 * * *"` | a expressão, como foi dada |
| `file` | `/Users/me/proj/daily.mh` | caminho absoluto |
| `workflow` | `"Daily"` | o nome **resolvido**: sem `--workflow`, o primeiro ponto de entrada no momento do `add`, para que um workflow novo acima dele no arquivo não troque o que roda |
| `inputs` | `["dias=7"]` | os `key=value` crus, convertidos para o tipo declarado a cada execução, como no `mhl run` |
| `dir` | `/Users/me/proj` | o diretório atual no `add` |
| `env_files` | `[]` | caminhos absolutos; vazio quer dizer o `.env` de `dir`, como no terminal |
| `state_dir` | `~/.mhl/cron/a1b2c3/state` | veja [Execução](#execução-cron-run) |
| `path` | `/opt/homebrew/bin:/usr/bin:…` | o `PATH` do `add` |
| `digest` | `e22c19…` | `runtime.DefinitionDigest` do workflow |
| `pin`, `catch_up` | `false`, `"once"` | as políticas do job |
| `mhl_version` | `3.7.0` | para mostrar quando o runtime mudou desde o `add` |

O id é o `--name`, quando dado (`[a-z0-9-]+`, até 32 caracteres), ou seis dígitos hexadecimais aleatórios. `--name x --replace` revalida e substitui a definição de um job existente, sem perder o histórico. É assim que um job volta a ser fixado depois de uma mudança no programa.

**Do ambiente, só o `PATH` é capturado.** Capturar o ambiente inteiro gravaria em disco qualquer segredo exportado no shell. O resto, inclusive `MHL_TELEMETRY` e `MHL_SANDBOX_RUNTIME`, vai no env-file, que é onde já fica para o `mhl run`.

## `add`: validar antes de agendar

O `add` não executa nada. Ele recusa o job quando:

- **A expressão é inválida ou nunca dispara.** Por exemplo, `0 0 30 2 *` (30 de fevereiro).
- **O programa não passa na validação do `--dry-run`.** O `add` chama `execsvc.Inspect` com o workflow e os inputs: parse, imports, findings de erro do lint e contrato de inputs (presença e tipos declarados). Os avisos são mostrados, mas não recusam.
- **O lock de extensões do projeto não resolve.** É a mesma verificação de `mhl extension list` (`external.Inspect(dir)`), sem iniciar nenhum processo.
- **O workflow pode pausar.** `Pipeline.CanPause()` detecta um step que chama `pause(...)` ou um input de stage sem valor padrão. Sem ninguém para retomar, cada disparo deixaria mais um run parado. Veja [Pausa, falhas e retomada](#pausa-falhas-e-retomada).

E ele avisa quando:

- **O campo do minuto é `*`**, como no exemplo de maio acima.
- **O nome de um input parece de segredo** (`auth.LooksSecretName`). Inputs ficam em texto no `job.json`, então segredos devem ir no env-file.
- **No macOS, `dir` está numa pasta protegida** (Desktop, Documents, Downloads, iCloud Drive). Veja [Backends do sistema](#backends-do-sistema).

Por fim, o `add` sugere `mhl cron run <id>` para testar o job de verdade na hora.

## Execução (`cron run`)

`mhl cron run <id>` é o que o despachante chama, e também o que você usa para testar. Ele:

1. Lê o `job.json` e tenta pegar o `run.lock` sem bloquear. Se a execução anterior ainda roda, grava um disparo `skipped` e sai.
2. Entra em `dir` (`os.Chdir`) e troca o `PATH` pelo do job. A partir daqui:
   - o `.env` padrão (`dotenv.DefaultFile`);
   - o lock de extensões (`external.Discover(".")`, em `loadSessionExtensions`);
   - os caminhos relativos do programa (`fs.read`, memórias em arquivo, imports)

   resolvem como no terminal. Hoje todos eles dependem do diretório atual.
3. Recalcula o `DefinitionDigest`. Se mudou desde o `add`, o padrão é rodar e marcar o disparo como `changed`. Com `--pin`, o disparo é recusado. É o mesmo digest que o `--resume` usa: editar um teste ou outro workflow do arquivo não conta como mudança.
4. Chama o mesmo caminho do `mhl run` (`runPipeline`) com `--workflow`, os `--input`, os `--env-file`, `--state-dir` e `--format jsonl`. A saída vai para um novo arquivo em `runs/`. Reusar o caminho inteiro do CLI garante o mesmo comportamento, inclusive o cancelamento por SIGTERM, que salva o checkpoint.

**O estado fica, por padrão, em `~/.mhl/cron/<id>/state`, não em `dir`.** O `mhl run` aponta o `.latest` de cada pipeline para o run mais novo (`runtime.ResolveSession`). Se o job dividisse o `.mhl/state` do projeto com o terminal, um `--resume` digitado depois retomaria o run do cron, e um `context: latest` veria as variáveis do run errado. Com um estado por job, `context: latest` passa a querer dizer "o disparo anterior deste job", o que é útil para jobs incrementais. `--state-dir` muda isso quando é o que se quer.

**Um job sem teto pode bloquear todos os disparos seguintes:** com a trava, um run preso faz cada novo disparo virar `skipped`. `list` mostra `running 3h` nesse caso. O remédio está no programa: `timeout` nos steps ou uma declaração `limits` cujos valores vêm do env-file do job.

## Despacho (`cron tick`)

O `tick` pega o `tick.lock` sem bloquear e sai se outro tick estiver rodando. Para cada job:

```
devida  := sched.Next(job.lastScheduled)     // primeira ocorrência depois da última tratada
se devida > agora: pula
última  := a ocorrência mais recente ≤ agora  // várias perdidas viram um disparo
grava lastScheduled = última                  // antes de disparar: no máximo uma vez
se agora − última > 5min e catch_up = skip: registra "missed" e pula
dispara `mhl cron run <id>` destacado
```

- **Um job novo** começa com `lastScheduled` igual ao momento do `add`. Um `0 5 * * *` adicionado às 4h59 roda às 5h.
- **Execuções perdidas** (máquina desligada ou dormindo) viram um único disparo no próximo tick quando `catch_up = once`, o padrão. Com `skip`, são descartadas. O disparo registra a hora prevista e a real.
- **Os horários seguem a hora local, como no cronie.** Uma ocorrência que cai no buraco do horário de verão roda no primeiro instante depois dele. Uma hora repetida no fim do horário de verão dispara uma vez só.
- **O despachante não espera os jobs.** O filho é iniciado numa sessão própria (`setsid`), com stdin em `/dev/null` e stdout/stderr no `cron.log` do job, nunca herdados. Assim, um job longo não segura o tick seguinte. Isso importa no launchd, que não inicia uma nova instância enquanto a anterior roda, e no cron, que espera a saída herdada fechar para mandar e-mail.

## Backends do sistema

O backend só sabe três coisas: instalar a entrada do despachante, removê-la e dizer se ela está instalada.

| Sistema | Backend | Entrada |
| --- | --- | --- |
| Linux | crontab do usuário | `* * * * * '/usr/local/bin/mhl' cron tick >>'/home/me/.mhl/cron/tick.log' 2>&1  # mhl-cron` |
| macOS | LaunchAgent | `~/Library/LaunchAgents/io.github.mh-language.mhl.cron.plist` |
| Windows | nenhum na v1 | `mhl cron` recusa com uma mensagem |

**Linux.** A edição é `crontab -l`, depois a troca só da linha marcada com `# mhl-cron`, depois `crontab -`. As outras linhas ficam intactas. "No crontab for user" conta como crontab vazio. Na linha, `%` precisa ser escapado (no crontab, ele vira quebra de linha) e os caminhos vão entre aspas. Sem `crontab` instalado (Arch e imagens mínimas não trazem), o `add` falha e indica `--no-install`. Um backend de timers de usuário do systemd fica para a v2. Ele exigiria `loginctl enable-linger` para rodar sem sessão aberta.

**macOS.** O cron existe, mas o LaunchAgent roda na sessão do usuário. Essa diferença importa por dois motivos:

- **Keychain.** Agentes `cli/*` como o `claude` guardam o login no keychain, que em geral não está acessível a partir do cron.
- **TCC.** Sob o cron, pastas protegidas exigem dar acesso total ao disco para o `/usr/sbin/cron`.

O plist usa:
- `ProgramArguments`: `[mhl, cron, tick]`;
- `StartInterval`: 60;
- `RunAtLoad`: true, para recuperar disparos perdidos logo depois do login;
- `AbandonProcessGroup`: true, para que o launchd não mate os jobs quando o tick termina;
- `StandardOutPath` e `StandardErrorPath`: `tick.log`.

A instalação é `launchctl bootstrap gui/<uid> <plist>` e a remoção, `launchctl bootout gui/<uid>/<label>`. **A confirmar no protótipo:** o acesso ao keychain e o comportamento do TCC para um binário iniciado pelo launchd em pastas protegidas (aviso na tela ou negação silenciosa).

**Windows.** O Agendador de Tarefas repete uma tarefa a cada minuto, mas há dois obstáculos:
- um programa de console iniciado por uma tarefa do usuário logado abre uma janela a cada execução;
- rodar escondido exige guardar a senha do usuário ("executar estando o usuário conectado ou não") ou um executável auxiliar sem console.

A trava também precisaria de `LockFileEx`. Fica para depois da v1.

**O caminho do binário.** O tick roda o `mhl` que o instalou. Se o `mhl` encontrado no `PATH` resolve para o mesmo arquivo que `os.Executable()`, a entrada usa o caminho do `PATH`. Esse caminho continua válido depois de uma atualização: por exemplo, `/opt/homebrew/bin/mhl`, e não o caminho versionado do Cellar. Uma atualização do mhl muda o runtime de todos os jobs. O digest não detecta isso, mas cada disparo registra a versão, que o `logs` mostra.

`--no-install` registra o job sem tocar no sistema e imprime a entrada, para quem gerencia o crontab à mão (num repositório de dotfiles, por exemplo).

## Expressões cron

O parser é do próprio mhl. O runtime depende só do participle e do `golang.org/x`, e um parser de cinco campos não justifica mais uma dependência.

- **Campos:**
  - minuto `0-59`;
  - hora `0-23`;
  - dia do mês `1-31`;
  - mês `1-12` ou `jan-dec`;
  - dia da semana `0-7` ou `sun-sat`, em que 0 e 7 são domingo.
- **Formas:** `*`, `a-b`, listas com vírgula, passos `*/n` e `a-b/n`. Um passo depois de um valor só (`5/10`) é recusado, como no cron clássico.
- **Atalhos:** `@hourly`, `@daily` (ou `@midnight`), `@weekly`, `@monthly`, `@yearly` (ou `@annually`). `@reboot` é recusado, porque não há tick no boot com essa semântica.
- **Dia do mês e dia da semana:** quando os dois são restritos, basta um coincidir, como no cron clássico. Seguindo o cronie, um campo que começa com `*`, inclusive `*/2`, conta como livre para essa regra.
- **Descrição:** é gerada em inglês, como o resto do CLI, para as formas comuns, com uma descrição campo a campo como alternativa. As próximas execuções aparecem sempre, porque são a prova real.

## Pausa, falhas e retomada

**Falha.** O disparo fica `failed`, com o tipo do erro (`StepError.Kind`) e o step. Com o checkpoint ligado (o padrão), o run pode ser retomado. `mhl cron logs <id>` termina com o comando exato:

```
resume: cd /Users/me/proj && mhl run daily.mh --workflow Daily --resume --session 7f3a… --state-dir ~/.mhl/cron/a1b2c3/state
```

**Pausa.** A v1 recusa workflows que podem pausar (veja o `add`). Ainda assim, um job noturno que pede aprovação quando algo foge do normal é um caso legítimo, e a linguagem já tem as peças: o gate tipado e `--resume --decision`. Por isso a v2 pode trazer:
- `--allow-pause` no `add`;
- `mhl cron resume <id> [--decision <json>]`, que retoma o run parado no ambiente do job;
- em `list`, o estado `paused` com o motivo do `pause(...)`.

## Observabilidade

Cada disparo é um arquivo `runs/<início>-<sequência>-<pid>.jsonl`:
- uma primeira linha `{"type":"cron","job","scheduled","started","mhl_version","changed"}`;
- depois o stream do `--format jsonl` (`run_start`, `step_*`, `guard`, `log` e o `result` final).

A saída já vem redigida (`auth.Redact`). O resultado de um disparo é a última linha do arquivo, então não há outro arquivo de estado para manter em dia:

| Arquivo | Estado |
| --- | --- |
| termina em `result` | `ok`, `failed` ou `paused` |
| sem `result`, `run.lock` preso | `running` |
| sem `result`, `run.lock` livre | `crashed` |
| uma linha `cron_skip` | `skipped`, `missed` ou `refused`, com o motivo |

O tick mantém os 50 arquivos mais recentes por job e não apaga nada de um job enquanto um run dele está em andamento. `mhl cron logs <id>` mostra o último disparo em texto, ou cru com `--format jsonl`. `list --format json` serve para scripts.

## Segurança

- **Privilégios.** Os jobs rodam com os privilégios do usuário. Nada de crontab do sistema nem `sudo`.
- **Registro.** Modo `0700` para o diretório e `0600` para os arquivos. Segredos não entram: do ambiente, só o `PATH`; inputs com nome de segredo geram aviso.
- **Crontab do usuário.** Só a linha marcada é tocada.
- **Logs.** Saem redigidos como os da execução normal.

## Onde fica no código

- **`internal/features/cron`** (novo) não conhece `.mh`:
  - o parser de expressões (`Parse`, `Schedule.Next`, `Describe`);
  - o registro (layout, escrita atômica com rename, travas com `flock`);
  - a decisão de despacho, uma função pura de `(job, agora)`;
  - a interface `Backend`, com crontab e launchd (a implementação falsa fica nos testes do CLI).

  O Windows compila com uma trava e um backend que respondem "não suportado".
- **`internal/cli/cron.go` e `cron_list.go`** (novos) cuidam dos verbos:
  - o `add` usa `execsvc.Inspect`, `runtime.DefinitionDigest`, `Pipeline.CanPause` e `auth.LooksSecretName`;
  - o `run` faz o `Chdir`, troca o `PATH` e chama `runPipeline`;
  - o `tick` dispara `os.Executable() cron run <id>`.
- **Sem mudanças** na linguagem, no LSP, no `mhl graph` ou no studio.

## Testes

**No CI:**
- **parser, próximas execuções e descrição:** tabelas, incluindo a regra do "ou", o caso `*/2`, 29 de fevereiro, uma expressão que nunca dispara e as duas viradas do horário de verão em `America/New_York`;
- **despacho com relógio falso:** no horário, atrasado com `once` e `skip`, várias perdidas viram uma, job novo;
- **travas:** disputa entre dois descritores abertos;
- **plist e `launchctl`:** o plist gerado e as chamadas a um `launchctl` falso;
- **edição do crontab** contra um `crontab` falso no `PATH` (um script que guarda a entrada): preserva as outras linhas, é idempotente, escapa `%`, trata "no crontab";
- **CLI de ponta a ponta,** com `HOME` temporário e backend falso:
  - recusas do `add`;
  - `run` dentro de `dir`: um `fs.write` relativo cai em `dir` e o `.env` de `dir` é carregado;
  - estado em `~/.mhl/cron/<id>/state`;
  - digest mudado com e sem `--pin`;
  - sobreposição com a trava presa;
  - `list --format json`.

**Só local:** `make cron-test` (`MHL_TEST_CRON=1`), como o `sandbox-test`. Ele instala o despachante de verdade no crontab ou no launchd, com um job `* * * * *` que escreve um arquivo, espera até 150 segundos e remove tudo. Usa o `~/.mhl/cron` real, porque o sistema inicia o tick com o `HOME` do usuário, e por isso é pulado quando já há jobs ou o despachante instalado na máquina.

## Documentação e release

- **Ajuda e guias de projeto:** `mhl help cron` e a lista de comandos do `CLAUDE.md`.
- **Site:** a seção de CLI em `docs/site/Docs-Reference.dc.html` e o resumo em `reference.html`.
- **Skills:** nenhuma mudança na v1; as skills ensinam a escrever `.mh`, e o `mhl cron` não muda a linguagem.
- **Changelog:** uma entrada no `CHANGELOG.md`. É uma mudança só do runtime (release `vX.Y.Z`). Extensão, studio e pacotes não mudam.

## Fases

- **v1 (implementada).** Linux (crontab) e macOS (launchd), com:
  - os verbos `add`, `list`, `run`, `logs`, `remove` e `tick`;
  - estado por job;
  - workflows que pausam recusados;
  - digest com aviso e `--pin`;
  - `--catch-up once|skip`;
  - sobreposição ignorada.
- **v2:**
  - `--allow-pause` e `mhl cron resume`;
  - teto de duração do run inteiro (`--max-duration`), que hoje não existe nem no `mhl run`;
  - fuso por job (`--tz`);
  - timers de usuário do systemd;
  - aviso de falha, por exemplo um workflow chamado quando um disparo falha.
- **Depois:** Windows, agendamento pelo studio e um scheduler dentro do `mhl serve` para produção (design próprio).

## Decisões da v1

As questões que este design deixava em aberto foram decididas pelas recomendações:

1. **Despachante, não uma entrada por job.** A entrada por job seria mais transparente em `crontab -l`, mas multiplicaria as traduções e as semânticas.
2. **Estado por job**, em `~/.mhl/cron/<id>/state`, para não misturar `.latest` com os runs do terminal.
3. **Pausa recusada na v1.** `--allow-pause` e `cron resume` ficam para a v2.
4. **Programa mudado: avisar e rodar** por padrão; `--pin` recusa.
5. **Execução perdida: `once`** por padrão, como o launchd e o anacron; `--catch-up skip` descarta.
6. **`remove`**, como em `mhl extension`, com `rm` e `del` (o verbo da proposta original) como apelidos.

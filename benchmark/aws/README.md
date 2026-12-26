# Benchmark na AWS

Estes scripts rodam o benchmark em máquinas EC2 limpas, uma por arquitetura: x86 (`c7i`) e Graviton (`c7g`). Cada máquina mede o `mhl` de uma release oficial, conferido pelo `checksums.txt` da release, guarda os resultados num bucket S3 e se encerra sozinha. O `run.sh` acompanha a rodada daqui e, no fim, traz os resultados para `benchmark/runs/`.

A máquina não tem porta de entrada nem chave SSH. Ela é operada pelo SSM Run Command e só faz conexões de saída.

| Arquivo | Papel |
| --- | --- |
| `run.sh` | Roda aqui: confere o repositório e a release, cria o que falta na AWS, lança as máquinas, acompanha e coleta. |
| `bootstrap.sh` | Roda na máquina: instala uv, Python e o `mhl`, roda o `benchmark.py` e sobe os resultados. |
| `cleanup.sh` | Apaga o que o `run.sh` criou, uma opção por recurso. |
| `iam/trust-ec2.json`, `iam/instance-policy.json` | A role da máquina e a policy mínima dela, um template com `${BUCKET}`, `${REGION}` e `${ACCOUNT}`. |

## Pré-requisitos

- **AWS CLI v2** com credenciais que possam criar instâncias EC2, roles IAM, um bucket S3 e usar o SSM. A região padrão é `sa-east-1`. `AWS_REGION` ou `--region` escolhem outra.
- **Este clone do repositório.** `benchmark/` precisa estar commitado e sem alterações, porque só os arquivos versionados vão para a máquina. A tag da release também precisa existir no clone (`git fetch --tags`).
- **`curl`**, para conferir o `checksums.txt` da release antes de lançar.
- **Para as suítes `quality` e `live`, o acesso ao Claude Haiku 5.5 no Bedrock** (o padrão): a conta aceita uma vez a oferta do modelo no Marketplace, pelo console do Bedrock ou com `aws bedrock list-foundation-model-agreement-offers` e `create-foundation-model-agreement --model-id anthropic.claude-haiku-5-5`. A máquina chama o Bedrock com a role dela, sem chave nenhuma. A cota do modelo é por região, e pode ser zero numa região e alta em outra: o `run.sh` lê a cota de tokens por minuto do perfil global na região da rodada e não lança se ela for zero.
- **A chave do Gemini**, só para as suítes `quality` e `live` com `--model gemini-*`. Ela fica no SSM Parameter Store, cifrada, e nunca passa pelos scripts. Use uma chave dedicada, com cota limitada, e rotacione-a depois da rodada:

  ```sh
  read -rs GEMINI_API_KEY
  aws ssm put-parameter --name /mhl-bench/gemini-api-key --type SecureString \
    --value "$GEMINI_API_KEY" --tags Key=Project,Value=mhl-bench
  unset GEMINI_API_KEY
  ```

  Para trocar a chave depois, use `--overwrite` no lugar de `--tags`.

Na primeira rodada, o `run.sh` cria, se ainda não existirem:

- o bucket `mhl-bench-<conta>-<região>`, com Block Public Access, SSE-S3, uma policy que recusa acesso sem TLS e expiração de `mhl-bench/` em 90 dias;
- a role e o instance profile `mhl-bench-<região>`;
- o security group `mhl-bench-egress-only` na VPC padrão, sem regra de entrada.

## Smoke

Rode o smoke antes da rodada completa, nas duas arquiteturas:

```sh
benchmark/aws/run.sh --arch both --smoke
```

O smoke roda as quatro suítes simuladas (`offline`) com poucas repetições (`--runs 3 --scaling-reps 1 --steps 1,128 --resume-reps 1 --warmup 1`; na `concurrency`, `--concurrency 1,16 --concurrency-reps 1 --concurrency-window 5 --concurrency-warmup 2`). Ele não usa o Gemini. Confira no resultado:

- `environment.mhl` é a 3.5.1, e o `run.sh` mostra "conferido" para o sha256 do binário;
- a memória vem do cgroup (o harness aborta se o cgroup falhar);
- nenhuma execução tem erro de orquestrador, e K = 128 roda;
- a falha `kill` volta com exit -9 e a retomada funciona;
- os servidores MCP de todos os motores sobem nos dois níveis da `concurrency`, sem requisições com falha;
- a instância termina sozinha (o `run.sh` espera por isso).

## Rodada completa

```sh
benchmark/aws/run.sh --arch both --publish
```

| | x86_64 | arm64 |
| --- | --- | --- |
| Máquina | `c7i.2xlarge`, 4 núcleos sem SMT | `c7g.2xlarge`, 8 núcleos |
| Suítes | `all`, com `--quality-cases 400` | `offline` |
| Repetições | `--runs 30 --scaling-reps 20 --resume-reps 10 --warmup 5` | igual |
| Cadeias | `--steps 1,2,4,8,16,32,64,128` | igual |
| Concorrência | `--concurrency 1,4,16,64 --concurrency-reps 3 --concurrency-window 30 --concurrency-warmup 5` | igual |

A qualidade roda só na x86, porque a acurácia não depende da máquina. A concorrência completa são 48 níveis (4 N × 3 repetições × 4 variantes) de uns 37 s cada, cerca de 30 min por máquina; com ela, a x86 leva perto de 2 h e a arm64 perto de 40 min, dentro do watchdog de 180 min. `--publish` exige que o HEAD já esteja em `origin/main` e que o sha256 do `checksums.txt` esteja fixado. Para a v3.5.1 ele já vem fixado no `run.sh`: `eefc016543fed0cc059278d5fdab25eccdd9884200a87fdfc37b88de6c3094b9`. Para outra release, anote o valor e passe-o com `--checksums-sha256`.

| Opção | Padrão | Efeito |
| --- | --- | --- |
| `--arch` | — | `x86_64`, `arm64` ou `both`. |
| `--smoke` | — | A rodada curta descrita acima. |
| `--suites` | `all` na x86, `offline` na arm64 | Troca as suítes nas duas máquinas. `live` só roda quando nomeada. |
| `--engines` | `mhl,langgraph` | Motores a comparar, ou `all`. Com o Agent Framework, a máquina instala também o SDK do .NET e o clang, e compila os programas antes de medir. |
| `--instance-type` | `c7i.2xlarge` / `c7g.2xlarge` | Também aceita `.4xlarge`. Só vale com uma arquitetura. |
| `--max-minutes` | 180 | O watchdog: a máquina se desliga esse tempo depois do boot. O teto é 360. |
| `--release` | `v3.5.1` | A release do `mhl` a medir. |
| `--checksums-sha256` | fixado para a v3.5.1 | O sha256 esperado do `checksums.txt`. Sem ele, o `run.sh` fixa o que baixar agora e avisa. |
| `--quality-cases` | 400 (10 no smoke) | Frases do MASSIVE na suíte `quality`. |
| `--model` | `claude-haiku-5-5` | Modelo real das suítes `quality` e `live`: o Claude Haiku 5.5 no Bedrock, o Claude Haiku 4.5 no Bedrock (`claude-haiku-4-5`, US$ 1 e US$ 5 por milhão de tokens, para contas sem cota para o 5.5), ou `gemini-3.5-flash-lite` / `gemini-3.1-flash-lite` com a chave do SSM. |
| `--max-calls` | 2 × motores × `--quality-cases`; com `live`, o que o `benchmark.py` calcula para os níveis dela | Teto de chamadas ao modelo. Quando acaba, a suíte para. |
| `--order-seed` | sorteada | Semente da ordem embaralhada. Ela fica gravada no manifest. |
| `--publish` | — | Rodada para publicação. Ver acima. |
| `-- <flags>` | — | Flags extras para o `benchmark.py`, depois das do `bootstrap.sh`. |

### Com o modelo real sob concorrência

A suíte `live` põe os servidores MCP sob N clientes com o modelo real atrás deles (o método está no `README.md` do benchmark). Ela só roda quando nomeada, e basta uma máquina:

```sh
benchmark/aws/run.sh --arch x86_64 --region us-east-1 --suites live --engines all --smoke \
  --release v3.14.0 --max-calls 6000
benchmark/aws/run.sh --arch x86_64 --region us-east-1 --suites live --engines all \
  --release v3.14.0 --max-calls 300000 --max-minutes 150 -- --live-warmup 10
```

Os níveis são os da `concurrency`: N = 1, 4, 16 e 64, 3 repetições, 30 s medidos depois de 5 s de aquecimento (no smoke, N = 1 e 16, uma repetição, 5 s). Com os seis motores são 72 níveis, cerca de 50 min de medida. Antes de medir, o harness faz uma chamada por schema e grava no log quantos tokens ela usou e quanto o teto de `--max-calls` custaria. O aquecimento de 10 s dá tempo ao JIT do .NET. O relatório traz os tokens e o custo de fato. Confira no smoke, antes da rodada completa:

- os tokens por chamada e a latência do modelo, que definem o custo;
- `harness_cpu` em N = 16: perto de 100%, o gateway e os clientes disputam a CPU do harness, e N = 64 não deve rodar;
- as chamadas repetidas pelo gateway (`model_retries`): muitas indicam que a cota da conta é o gargalo.

A linha de custo usa US$ 0,10 e US$ 0,50 por milhão de tokens. Se o preço do Bedrock na sua região for outro, passe `-- --model-price entrada,saída`.

### Com todos os motores

```sh
benchmark/aws/run.sh --arch both --engines all --suites offline --release v3.8.0 \
  --checksums-sha256 7de9fa7e71733025dbfbcd4bc69e6090494d51b4d7252ba8795b15fcdbdf3ce4 \
  --max-minutes 240 -- --concurrency-warmup 10
```

Com cinco motores, a concorrência passou a 120 níveis, cerca de 85 min, e a rodada inteira levou perto de 2 h por máquina. Com os seis, são 144 níveis: conte cerca de 20% a mais, e uns 15 min além disso, porque com 64 clientes os processos frios do CrewAI esticam a janela (a regra está no `README.md` do benchmark). O aquecimento de 10 s dá tempo ao JIT do .NET. Faça antes o smoke com o mesmo `--engines` e a mesma release.

## Acompanhar

O `run.sh` mostra as linhas novas do log da máquina a cada 30 s, com o prefixo da arquitetura. Ctrl-C pergunta se as máquinas devem ser encerradas. Se a resposta for não, elas continuam e se desligam sozinhas no fim. Para voltar a acompanhar:

```sh
benchmark/aws/run.sh --attach 20261209-140000
```

O identificador da rodada é a data e a hora UTC do lançamento, e o `run.sh` o mostra no início.

## Resultados

Quando a máquina grava `DONE` ou `FAILED`, o `run.sh` copia:

- os resultados para `benchmark/runs/aws-<arch>-<rodada>/`: `manifest.json`, `results.jsonl`, `report.html` e `workflows/`;
- os logs da máquina para `benchmark/aws/.state/<rodada>/<arch>/`.

Os logs não são publicados. Os dois diretórios são ignorados pelo git. Depois da cópia, o `run.sh` baixa o `checksums.txt` de novo e confere se o manifest registra a release e o sha256 do binário esperados. Para refazer um relatório sem rodar nada:

```sh
cd benchmark && .venv/bin/python report.py runs/aws-x86_64-<rodada>
```

Um `DONE` com "parcial" no detalhe quer dizer que o watchdog chegou antes do fim. Nesse caso, o harness recebeu SIGINT 15 min antes do desligamento e gravou o relatório com as execuções concluídas.

No S3, cada máquina usa `s3://mhl-bench-<conta>-<região>/mhl-bench/<rodada>/<arch>/`:

| Prefixo | Conteúdo |
| --- | --- |
| `inputs/` | O que o `run.sh` enviou: `benchmark.tar.gz` (`git archive HEAD benchmark/`), `extensions.json` (a lista oficial da tag), `bootstrap.sh` e `config.env`. |
| `results/` | A saída do harness. O `results.jsonl` parcial sobe a cada 60 s. |
| `logs/` | `progress.log`, a cada 60 s, e `bootstrap.log` no fim. |
| `status` | `RUNNING`, `DONE` ou `FAILED` na primeira linha, e os detalhes nas seguintes. |

## Como a máquina roda

1. O `run.sh` lança a instância com a AMI do Amazon Linux 2023 (`resolve:ssm:/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-<arch>`). O user-data só agenda `shutdown -h +<max-minutes>`. Com `instance-initiated-shutdown-behavior=terminate`, o desligamento encerra a instância e apaga o volume, mesmo se o SSM nunca conectar.
2. Quando o agente SSM fica Online, um `AWS-RunShellScript` baixa o `bootstrap.sh`, confere o sha256 dele e o inicia com `systemd-run --unit=mhl-bench -p Delegate=yes -p MemoryAccounting=yes`. O comando volta na hora. A unit delegada dá ao harness um cgroup v2 próprio, onde ele mede a memória e a CPU de toda a árvore de cada execução.
3. O `bootstrap.sh` confere o sha256 de cada entrada contra o `config.env`. Depois, silencia o `dnf-makecache.timer` e instala o uv 0.9.8, conferindo o sha256 fixado no script e o `.sha256` da release do uv. Em seguida, instala o CPython 3.13.9 do uv (a variante base, a mesma em qualquer x86) e as dependências do `requirements.lock` com `--require-hashes --only-binary :all: --compile-bytecode`.
4. Se algum motor é o Agent Framework, instala o clang e o SDK do .NET 11.0.100, conferindo o sha512 fixado no script. Os pacotes do NuGet vêm com os hashes dos `packages*.lock.json`. É o harness que compila os programas, com todas as CPUs e antes de qualquer medida.
5. Ele baixa `mhl-<versão>-linux-<amd64|arm64>.tar.gz` e o `checksums.txt`. Primeiro confere o sha256 do `checksums.txt` contra o valor fixado, depois o do arquivo contra o `checksums.txt`, como o `install.sh` faz.
6. Por fim, roda o harness sob `timeout --signal=INT`:

   ```sh
   .venv/bin/python benchmark.py \
     --suites <suítes> --engines <motores> --mhl /opt/mhl/<versão>/mhl --expect-mhl-version <versão> \
     --official-list /var/lib/mhl-bench/inputs/extensions.json --extensions-dir /var/lib/mhl-bench/ext \
     --provenance /var/lib/mhl-bench/provenance.json --source-commit <commit> \
     --work-dir /var/lib/mhl-bench/work --output-dir /var/lib/mhl-bench/runs/aws-<arch>-<rodada> \
     --memory cgroup --cgroup-root /sys/fs/cgroup/system.slice/mhl-bench.service \
     --cpus-harness 0 --cpus-workload 1-3 \
     --order shuffle --order-seed <semente> --seed 42 \
     --runs N --scaling-reps N --resume-reps N --steps … --warmup N \
     [--quality-cases N] [--live-concurrency … --live-reps N --live-window N --live-warmup N] [--max-calls N] --archive /var/lib/mhl-bench/massive-1.1.tar.gz
   ```

   Nas `.4xlarge`, `--cpus-workload` vai do CPU 1 ao último. O trabalho fica no volume EBS, não em tmpfs. O `provenance.json` vai para o manifest com a release, o nome e o sha256 do arquivo, o sha256 do `checksums.txt` e as versões do uv e do Python.
7. Termine como terminar, o `bootstrap.sh` sobe os resultados e os logs, grava o `status` por último e desliga a máquina 1 minuto depois.

## Custos e limites

- **Tipos.** Só `c7i` e `c7g`, `.2xlarge` ou `.4xlarge`, on-demand. Para o preço por hora, consulte a página de preços do EC2 na sua região.
- **Uma rodada por vez.** O `run.sh` recusa lançar se já houver uma instância `Project=mhl-bench` pendente ou rodando.
- **Tempo.** O watchdog desliga a máquina `--max-minutes` depois do boot, 180 por padrão e 360 no máximo, mesmo se o `run.sh` daqui tiver parado. Quando o harness termina antes, a máquina se desliga 1 minuto depois.
- **Modelo.** `--max-calls` limita as chamadas da suíte `quality`. Com o Haiku 5.5 (US$ 0,10 por milhão de tokens de entrada e US$ 0,50 de saída), as 1.600 chamadas de uma rodada com `--quality-cases 400` custam em torno de US$ 0,10. A suíte `live` faz muito mais chamadas: com os seis motores e os níveis completos, estime de 70 mil a 270 mil, de US$ 3 a US$ 18, conforme a latência do modelo; `--max-calls` é o teto.
- **Ctrl-C.** No `run.sh`, ele oferece encerrar as máquinas na hora.
- **Armazenamento.** O volume gp3 de 20 GB é apagado com a instância. O bucket expira `mhl-bench/` em 90 dias.

## Limpeza

```sh
benchmark/aws/cleanup.sh --instances              # encerra máquinas que sobraram
benchmark/aws/cleanup.sh --prefix 20261209-140000 # apaga uma rodada do S3
benchmark/aws/cleanup.sh --all                    # máquinas, security group, role, mhl-bench/ e o bucket
benchmark/aws/cleanup.sh --param                  # a chave do Gemini, só quando pedida
```

Cada passo pede confirmação, salvo com `--yes`. O `--all` não apaga a chave do Gemini: ela só sai com `--param`. Depois de apagá-la, revogue-a também no Google AI Studio. Para conferir que não sobrou nada:

```sh
aws ec2 describe-instances --filters Name=tag:Project,Values=mhl-bench \
  --query 'Reservations[].Instances[].[InstanceId,State.Name]' --output text
aws ec2 describe-volumes --filters Name=tag:Project,Values=mhl-bench --query 'Volumes[].VolumeId' --output text
```

## Segurança

- **Sem entrada.** O security group não tem regra de entrada, não há key pair e não há SSH. O acesso é só pelo SSM.
- **IMDSv2 obrigatório**, com hop limit 1.
- **A role da instância** lê e grava só em `mhl-bench/*` do bucket, lê só o parâmetro `/mhl-bench/gemini-api-key`, com `kms:Decrypt` restrito ao SSM, e só pode invocar o Claude Haiku 5.5 e o 4.5 no Bedrock (`bedrock:InvokeModel` no perfil global e no modelo). Para o agente SSM, ela tem uma policy mínima (`ssm:UpdateInstanceInformation`, `ssmmessages:*Channel`, `ec2messages:*`) no lugar da `AmazonSSMManagedInstanceCore`, que libera `ssm:GetParameter*` em qualquer parâmetro.
- **A chave do Gemini** fica só no Parameter Store. A máquina só a lê quando a suíte `quality` ou a `live` roda, e a exporta só para o processo do harness, que a tira do ambiente dos orquestradores. Ela nunca vai nos parâmetros do Run Command, na linha de comando nem nos logs.
- **O bucket** é privado, com Block Public Access, SSE-S3 e TLS obrigatório.
- **Nada identifica a conta nos resultados.** O manifest não grava instance-id, conta, IP nem hostname. O nome do bucket contém o número da conta, e os logs em `.state/` contêm o instance-id. Por isso, nunca publique uma URL do S3 nem os logs, só o que está em `benchmark/runs/`.

### Se o Run Command falhar

A policy mínima do agente SSM ainda não foi validada em produção. Se o agente nunca ficar Online, ou se o Run Command falhar por permissão, a alternativa é anexar a policy gerenciada, de preferência numa conta dedicada ao benchmark, porque ela libera a leitura de qualquer parâmetro do SSM:

```sh
aws iam attach-role-policy --role-name mhl-bench-sa-east-1 \
  --policy-arn arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore
```

O `cleanup.sh --iam` a desanexa antes de apagar a role.

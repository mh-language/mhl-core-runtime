#!/usr/bin/env bash
# Roda o benchmark do MHL contra outros orquestradores em instâncias EC2 limpas (x86 e/ou Graviton),
# operadas pelo SSM, com os resultados no S3 trazidos para benchmark/runs/.
# Veja benchmark/aws/README.md.
#
# Escrito para o bash 3.2 do macOS: sem arrays associativos, e
# ${a[@]+"${a[@]}"} para expandir um array que pode estar vazio sob set -u.
set -euo pipefail
export AWS_PAGER=""

usage() {
  cat <<'EOF'
Uso:
  benchmark/aws/run.sh --arch x86_64|arm64|both [opções] [-- <flags extras do benchmark.py>]
  benchmark/aws/run.sh --attach <run-id> [--region R]

Opções:
  --arch A               x86_64 (c7i), arm64 (c7g) ou both
  --smoke                rodada curta: overhead, scaling, resume e concurrency com poucas repetições
                         (com --suites live: N = 1 e 16, uma repetição, 5 s por nível)
  --suites S             all, offline ou lista de overhead,scaling,resume,concurrency,quality,live
                         (padrão: all na x86_64, offline na arm64; offline no --smoke); live, os
                         servidores MCP sob concorrência com o modelo real, só roda quando nomeada
  --engines E            all ou lista de mhl,langgraph,crewai,python,agent-framework,agent-framework-aot
                         (padrão mhl,langgraph)
  --instance-type T      c7i.2xlarge|c7i.4xlarge (x86_64), c7g.2xlarge|c7g.4xlarge (arm64)
  --max-minutes N        watchdog: a instância se desliga N min depois do boot (padrão 180, teto 360)
  --release vX.Y.Z       release do mhl a medir (padrão v3.5.1)
  --checksums-sha256 H   sha256 esperado do checksums.txt da release (fixado para a v3.5.1)
  --quality-cases N      frases do MASSIVE na suíte quality (padrão 400; 10 no --smoke)
  --model M              modelo real das suítes quality e live: claude-haiku-5-5 (Amazon Bedrock,
                         padrão), claude-haiku-4-5 (Amazon Bedrock), gemini-3.5-flash-lite ou
                         gemini-3.1-flash-lite (chave do Gemini no SSM)
  --max-calls N          teto de chamadas ao modelo (padrão 2 × motores × quality-cases; com live,
                         o que o benchmark.py calcula para os níveis dela)
  --order-seed N         semente da ordem embaralhada (padrão: sorteada e gravada no config)
  --region R             região (padrão: AWS_REGION, AWS_DEFAULT_REGION, aws configure, sa-east-1)
  --publish              rodada para publicação: exige HEAD em origin/main e sha256 fixado
  --attach ID            volta a acompanhar uma rodada já lançada
  -h, --help             esta ajuda
EOF
}

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(git -C "$HERE" rev-parse --show-toplevel)
BENCH=$REPO/benchmark
STATE_DIR=$HERE/.state

PROJECT=mhl-bench
PREFIX=mhl-bench
SG_NAME=mhl-bench-egress-only
PARAM_NAME=/mhl-bench/gemini-api-key
RELEASES_URL=https://github.com/mh-language/mhl-core-runtime/releases/download
OFFICIAL_LIST_PATH=src/mhl-runtime/internal/extension/official/extensions.json
# Nada na release é assinado: o sha256 do próprio checksums.txt fica fixado aqui.
DEFAULT_RELEASE=v3.5.1
DEFAULT_CHECKSUMS_SHA256=eefc016543fed0cc059278d5fdab25eccdd9884200a87fdfc37b88de6c3094b9
MAX_MINUTES_CAP=360
MIN_MINUTES=30
POLL_SECONDS=30
SSM_ONLINE_TIMEOUT=600

info() { printf 'run.sh: %s\n' "$*" >&2; }
warn() { printf 'run.sh: aviso: %s\n' "$*" >&2; }
die() {
  printf 'run.sh: erro: %s\n' "$*" >&2
  exit 1
}
need_value() { [ $# -ge 2 ] && [ -n "$2" ] || die "$1 precisa de um valor"; }
is_uint() { case $1 in '' | *[!0-9]*) return 1 ;; *) return 0 ;; esac }
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | awk '{print $1}'
}
fetch() { curl -fsSL --proto '=https' --proto-redir '=https' -o "$2" "$1"; }

# Toda chamada à AWS passa pela região escolhida.
aws() { command aws --region "$REGION" "$@"; }

# probe <texto de "não existe"> <args do aws…>: 0 se existe, 1 se não existe,
# encerra o script para qualquer outro erro (credencial, permissão, rede).
probe() {
  local missing=$1 err
  shift
  if err=$(aws "$@" 2>&1 >/dev/null); then return 0; fi
  case $err in *"$missing"*) return 1 ;; esac
  die "aws $1 $2 falhou: $err"
}

# --- opções ------------------------------------------------------------------------------

ARCH="" SMOKE=0 SUITES_OPT="" ENGINES=mhl,langgraph TYPE_OPT="" MAX_MINUTES=180 RELEASE=$DEFAULT_RELEASE
CHECKSUMS_SHA256="" QUALITY_CASES_OPT="" MAX_CALLS_OPT="" ORDER_SEED="" REGION_OPT=""
MODEL=claude-haiku-5-5
PUBLISH=0 ATTACH=""
EXTRA_ARGS=()
while [ $# -gt 0 ]; do
  case $1 in
    --arch) need_value "$@"; ARCH=$2; shift 2 ;;
    --smoke) SMOKE=1; shift ;;
    --suites) need_value "$@"; SUITES_OPT=$2; shift 2 ;;
    --engines) need_value "$@"; ENGINES=$2; shift 2 ;;
    --instance-type) need_value "$@"; TYPE_OPT=$2; shift 2 ;;
    --max-minutes) need_value "$@"; MAX_MINUTES=$2; shift 2 ;;
    --release) need_value "$@"; RELEASE=$2; shift 2 ;;
    --checksums-sha256) need_value "$@"; CHECKSUMS_SHA256=$2; shift 2 ;;
    --quality-cases) need_value "$@"; QUALITY_CASES_OPT=$2; shift 2 ;;
    --max-calls) need_value "$@"; MAX_CALLS_OPT=$2; shift 2 ;;
    --model) need_value "$@"; MODEL=$2; shift 2 ;;
    --order-seed) need_value "$@"; ORDER_SEED=$2; shift 2 ;;
    --region) need_value "$@"; REGION_OPT=$2; shift 2 ;;
    --publish) PUBLISH=1; shift ;;
    --attach) need_value "$@"; ATTACH=$2; shift 2 ;;
    -h | --help) usage; exit 0 ;;
    --) shift; EXTRA_ARGS=("$@"); break ;;
    *) die "opção desconhecida: $1 (veja --help)" ;;
  esac
done

# Estado por arquitetura, em arrays paralelos (o bash 3.2 não tem arrays associativos).
ARCHES=() TYPES=() IIDS=() CFG_SHA256=() OFFSETS=() SKIP_FIRST=() FINISHED=() FINAL=()
add_arch() { # add_arch <arch> <tipo> <instance-id>
  local n=${#ARCHES[@]}
  ARCHES[n]=$1 TYPES[n]=$2 IIDS[n]=$3 CFG_SHA256[n]="" OFFSETS[n]=0 SKIP_FIRST[n]=0 FINISHED[n]=0 FINAL[n]=""
}

RUN_ID="" STAGE="" BUCKET="" ACCOUNT="" REGION="" ROLE="" VPC="" SG="" SOURCE_COMMIT=""
TARBALL_SHA256="" LIST_SHA256="" BOOT_SHA256="" VERIFY_FAILED=0

# --- tipos de máquina e flags do harness -------------------------------------------------

default_type() { case $1 in x86_64) echo c7i.2xlarge ;; arm64) echo c7g.2xlarge ;; esac }

check_type() { # check_type <arch> <tipo>: só on-demand c7i/c7g .2xlarge/.4xlarge
  case "$1:$2" in
    x86_64:c7i.2xlarge | x86_64:c7i.4xlarge | arm64:c7g.2xlarge | arm64:c7g.4xlarge) ;;
    *) die "tipo $2 não permitido para $1: use c7i.2xlarge/c7i.4xlarge (x86_64) ou c7g.2xlarge/c7g.4xlarge (arm64)" ;;
  esac
}

# A c7i tem SMT: desligado (ThreadsPerCore=1) com todos os núcleos físicos. A c7g não tem SMT.
cpu_options_of() {
  case $1 in
    c7i.2xlarge) echo CoreCount=4,ThreadsPerCore=1 ;;
    c7i.4xlarge) echo CoreCount=8,ThreadsPerCore=1 ;;
    *) echo "" ;;
  esac
}

# vCPUs visíveis depois do cpu-options; o harness fica no CPU 0.
cpus_workload_of() {
  case $1 in
    *.2xlarge) echo 1-3 ;;
    c7i.4xlarge) echo 1-7 ;;
    c7g.4xlarge) echo 1-15 ;;
  esac
}

valid_suites() {
  local IFS=, s
  case $1 in all | offline) return 0 ;; '') return 1 ;; esac
  for s in $1; do
    case $s in overhead | scaling | resume | concurrency | quality | live) ;; *) return 1 ;; esac
  done
}

# Os motores de engines.py; o mhl sempre roda.
engine_list() {
  local IFS=, e list=mhl
  if [ "$ENGINES" = all ]; then echo "mhl langgraph crewai python agent-framework agent-framework-aot"; return 0; fi
  for e in $ENGINES; do
    case $e in
      mhl) ;;
      langgraph | crewai | python | agent-framework | agent-framework-aot) list="$list $e" ;;
      *) return 1 ;;
    esac
  done
  echo "$list"
}

suites_for() {
  if [ -n "$SUITES_OPT" ]; then echo "$SUITES_OPT"
  elif [ "$SMOKE" = 1 ]; then echo offline
  elif [ "$1" = x86_64 ]; then echo all
  else echo offline
  fi
}

has_quality() { case ",$1," in *,all,* | *,quality,*) return 0 ;; *) return 1 ;; esac }
has_live() { case ",$1," in *,live,*) return 0 ;; *) return 1 ;; esac }
uses_model() { has_quality "$1" || has_live "$1"; }

kv() { printf '%s=%q\n' "$1" "$2"; }

# config.env: lido pelo bootstrap.sh com ".", por isso cada valor sai com printf %q.
write_config() { # write_config <índice> <arquivo>
  local file=$2 arch=${ARCHES[$1]} type=${TYPES[$1]} suites runs scaling resume steps warmup cases a
  local levels creps cwindow cwarmup max_calls
  suites=$(suites_for "$arch")
  if [ "$SMOKE" = 1 ]; then
    runs=3 scaling=1 resume=1 steps=1,128 warmup=1 cases=10
    levels=1,16 creps=1 cwindow=5 cwarmup=2
  else
    runs=30 scaling=20 resume=10 steps=1,2,4,8,16,32,64,128 warmup=5 cases=400
    levels=1,4,16,64 creps=3 cwindow=30 cwarmup=5
  fi
  cases=${QUALITY_CASES_OPT:-$cases}
  # Com a suíte live, o teto padrão é o do benchmark.py (0), que soma os níveis dela.
  if has_live "$suites"; then max_calls=${MAX_CALLS_OPT:-0}
  else max_calls=${MAX_CALLS_OPT:-$((2 * $(engine_list | wc -w) * cases))}
  fi
  {
    printf '# config.env do mhl-bench, gerado pelo run.sh em %s\n' "$(date -u +%FT%TZ)"
    kv BENCH_RUN_ID "$RUN_ID"
    kv BENCH_ARCH "$arch"
    kv BENCH_INSTANCE_TYPE "$type"
    kv BENCH_RELEASE "$RELEASE"
    kv BENCH_CHECKSUMS_SHA256 "$CHECKSUMS_SHA256"
    kv BENCH_SOURCE_COMMIT "$SOURCE_COMMIT"
    kv BENCH_PUBLISH "$PUBLISH"
    kv BENCH_MAX_MINUTES "$MAX_MINUTES"
    kv BENCH_TARBALL_SHA256 "$TARBALL_SHA256"
    kv BENCH_OFFICIAL_LIST_SHA256 "$LIST_SHA256"
    kv BENCH_CPUS_WORKLOAD "$(cpus_workload_of "$type")"
    kv BENCH_SUITES "$suites"
    kv BENCH_ENGINES "$ENGINES"
    kv BENCH_RUNS "$runs"
    kv BENCH_SCALING_REPS "$scaling"
    kv BENCH_RESUME_REPS "$resume"
    kv BENCH_STEPS "$steps"
    kv BENCH_WARMUP "$warmup"
    kv BENCH_CONCURRENCY "$levels"
    kv BENCH_CONCURRENCY_REPS "$creps"
    kv BENCH_CONCURRENCY_WINDOW "$cwindow"
    kv BENCH_CONCURRENCY_WARMUP "$cwarmup"
    kv BENCH_QUALITY_CASES "$cases"
    kv BENCH_QUALITY_MODEL "$MODEL"
    kv BENCH_MAX_CALLS "$max_calls"
    kv BENCH_LIVE_CONCURRENCY "$levels"
    kv BENCH_LIVE_REPS "$creps"
    kv BENCH_LIVE_WINDOW "$cwindow"
    kv BENCH_LIVE_WARMUP "$cwarmup"
    kv BENCH_ORDER shuffle
    kv BENCH_ORDER_SEED "$ORDER_SEED"
    kv BENCH_SEED 42
    printf 'BENCH_EXTRA_ARGS=('
    for a in ${EXTRA_ARGS[@]+"${EXTRA_ARGS[@]}"}; do printf ' %q' "$a"; done
    printf ' )\n'
  } >"$file"
}

s3_prefix() { printf 's3://%s/%s/%s/%s' "$BUCKET" "$PREFIX" "$RUN_ID" "$1"; }

# --- validação e preflight ---------------------------------------------------------------

validate_launch_options() {
  case $ARCH in
    x86_64 | arm64) add_arch "$ARCH" "${TYPE_OPT:-$(default_type "$ARCH")}" "" ;;
    both)
      [ -z "$TYPE_OPT" ] || die "--instance-type vale para uma arquitetura só: use --arch x86_64 ou arm64"
      add_arch x86_64 "$(default_type x86_64)" ""
      add_arch arm64 "$(default_type arm64)" ""
      ;;
    '') die "falta --arch x86_64|arm64|both (ou --attach <run-id>)" ;;
    *) die "--arch inválido: $ARCH" ;;
  esac
  local i=0
  while [ $i -lt ${#ARCHES[@]} ]; do
    check_type "${ARCHES[i]}" "${TYPES[i]}"
    i=$((i + 1))
  done
  is_uint "$MAX_MINUTES" || die "--max-minutes precisa ser um inteiro"
  [ "$MAX_MINUTES" -le "$MAX_MINUTES_CAP" ] || die "--max-minutes passa do teto de $MAX_MINUTES_CAP"
  [ "$MAX_MINUTES" -ge "$MIN_MINUTES" ] || die "--max-minutes precisa ser ao menos $MIN_MINUTES (o preparo e a margem do watchdog levam ~25 min)"
  [ -z "$SUITES_OPT" ] || valid_suites "$SUITES_OPT" || die "--suites inválido: $SUITES_OPT"
  engine_list >/dev/null || die "--engines inválido: $ENGINES"
  case $MODEL in
    claude-haiku-5-5 | claude-haiku-4-5 | gemini-3.5-flash-lite | gemini-3.1-flash-lite) ;;
    *) die "--model inválido: $MODEL" ;;
  esac
  [ -z "$QUALITY_CASES_OPT" ] || { is_uint "$QUALITY_CASES_OPT" && [ "$QUALITY_CASES_OPT" -ge 1 ]; } ||
    die "--quality-cases precisa ser um inteiro ≥ 1"
  [ -z "$MAX_CALLS_OPT" ] || { is_uint "$MAX_CALLS_OPT" && [ "$MAX_CALLS_OPT" -ge 1 ]; } ||
    die "--max-calls precisa ser um inteiro ≥ 1"
  [[ $RELEASE =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.]+)?$ ]] || die "--release inválida: $RELEASE"
  if [ -n "$CHECKSUMS_SHA256" ]; then
    [[ $CHECKSUMS_SHA256 =~ ^[0-9a-f]{64}$ ]] || die "--checksums-sha256 precisa de 64 dígitos hex minúsculos"
  elif [ "$RELEASE" = "$DEFAULT_RELEASE" ]; then
    CHECKSUMS_SHA256=$DEFAULT_CHECKSUMS_SHA256
  fi
  if [ -n "$ORDER_SEED" ]; then
    is_uint "$ORDER_SEED" || die "--order-seed precisa ser um inteiro"
  else
    ORDER_SEED=$(((RANDOM << 15) | RANDOM))
  fi
  if [ "$PUBLISH" = 1 ]; then
    [ "$SMOKE" = 0 ] || die "--publish não combina com --smoke"
    [ -n "$CHECKSUMS_SHA256" ] || die "--publish exige o sha256 do checksums.txt (--checksums-sha256)"
  fi
}

setup_aws() {
  local cmd
  for cmd in aws git curl; do
    command -v "$cmd" >/dev/null 2>&1 || die "falta o comando $cmd"
  done
  case $(command aws --version 2>&1) in aws-cli/2.*) ;; *) die "precisa do AWS CLI v2" ;; esac
  REGION=${REGION_OPT:-${AWS_REGION:-${AWS_DEFAULT_REGION:-}}}
  [ -n "$REGION" ] || REGION=$(command aws configure get region 2>/dev/null || true)
  REGION=${REGION:-sa-east-1}
  [[ $REGION =~ ^[a-z]{2}(-[a-z]+)+-[0-9]+$ ]] || die "região inválida: $REGION"
  ACCOUNT=$(aws sts get-caller-identity --query Account --output text) ||
    die "sem credenciais AWS válidas (aws sts get-caller-identity falhou)"
  [[ $ACCOUNT =~ ^[0-9]{12}$ ]] || die "conta inesperada: $ACCOUNT"
  BUCKET=mhl-bench-$ACCOUNT-$REGION
  # Uma role por região: a policy cita o bucket e o parâmetro daquela região.
  ROLE=mhl-bench-$REGION
}

preflight_git() {
  local dirty f
  dirty=$(git -C "$REPO" status --porcelain --untracked-files=all -- benchmark ':(exclude)benchmark/aws/.state')
  [ -z "$dirty" ] || die "benchmark/ tem alterações fora do HEAD; só arquivos commitados vão para a máquina:
$dirty"
  for f in benchmark/benchmark.py benchmark/requirements.lock benchmark/aws/bootstrap.sh; do
    git -C "$REPO" cat-file -e "HEAD:$f" 2>/dev/null || die "$f não está no HEAD: faça o commit antes"
  done
  git -C "$REPO" rev-parse -q --verify "refs/tags/$RELEASE" >/dev/null ||
    die "a tag $RELEASE não existe neste clone: rode git fetch --tags"
  git -C "$REPO" cat-file -e "$RELEASE:$OFFICIAL_LIST_PATH" 2>/dev/null ||
    die "a tag $RELEASE não tem $OFFICIAL_LIST_PATH"
  SOURCE_COMMIT=$(git -C "$REPO" rev-parse HEAD)
  if [ "$PUBLISH" = 1 ]; then
    git -C "$REPO" fetch --quiet origin main || die "git fetch origin main falhou"
    git -C "$REPO" merge-base --is-ancestor HEAD origin/main ||
      die "--publish: o HEAD ($SOURCE_COMMIT) não está em origin/main; faça o push antes"
  fi
}

# Baixa o checksums.txt daqui também: um sha256 errado falha antes de pagar por máquina.
preflight_release() {
  local sums=$STAGE/checksums.txt got i goarch archive
  fetch "$RELEASES_URL/$RELEASE/checksums.txt" "$sums" ||
    die "não consegui baixar o checksums.txt da $RELEASE (a release já foi publicada?)"
  got=$(sha256_of "$sums")
  if [ -z "$CHECKSUMS_SHA256" ]; then
    warn "sem sha256 fixado para o checksums.txt da $RELEASE: fixo o baixado agora ($got)"
    warn "confira esse valor e passe --checksums-sha256 numa rodada para publicação"
    CHECKSUMS_SHA256=$got
  elif [ "$got" != "$CHECKSUMS_SHA256" ]; then
    die "o checksums.txt da $RELEASE tem sha256 $got, não $CHECKSUMS_SHA256"
  fi
  i=0
  while [ $i -lt ${#ARCHES[@]} ]; do
    case ${ARCHES[i]} in x86_64) goarch=amd64 ;; *) goarch=arm64 ;; esac
    archive=mhl-${RELEASE#v}-linux-$goarch.tar.gz
    awk -v f="$archive" '$2 == f {found = 1} END {exit !found}' "$sums" ||
      die "o checksums.txt da $RELEASE não lista $archive"
    i=$((i + 1))
  done
}

preflight_instances() {
  local busy
  busy=$(aws ec2 describe-instances \
    --filters "Name=tag:Project,Values=$PROJECT" "Name=instance-state-name,Values=pending,running" \
    --query 'Reservations[].Instances[].[InstanceId,State.Name,Tags[?Key==`RunId`]|[0].Value,Tags[?Key==`Arch`]|[0].Value]' \
    --output text)
  [ -z "$busy" ] || die "já há instância $PROJECT ativa (acompanhe com --attach <run-id> ou encerre com cleanup.sh --instances):
$busy"
}

preflight_key() {
  local i=0 needs=0 found
  while [ $i -lt ${#ARCHES[@]} ]; do
    if uses_model "$(suites_for "${ARCHES[i]}")"; then needs=1; fi
    i=$((i + 1))
  done
  [ "$needs" = 1 ] || return 0
  case $MODEL in gemini-*) ;; *) preflight_bedrock; return 0 ;; esac  # a role da instância, sem chave
  # describe-parameters não devolve o valor: só confere que a chave existe.
  found=$(aws ssm describe-parameters --parameter-filters "Key=Name,Values=$PARAM_NAME" \
    --query 'length(Parameters)' --output text)
  [ "$found" = 1 ] || die "o modelo real $MODEL precisa da chave do Gemini em $PARAM_NAME (veja README.md)"
}

# A cota de tokens por minuto do perfil global do modelo, na região da rodada: uma região pode
# ter cota zero para um modelo que a conta usa em outra. Só avisa quando não consegue ler.
preflight_bedrock() {
  local quota name
  case $MODEL in claude-haiku-4-5) name="Claude Haiku 4.5" ;; *) name="Claude Haiku 5.5" ;; esac
  # A consulta vale por página da resposta: fica o único número entre as linhas vazias.
  quota=$(aws service-quotas list-service-quotas --service-code bedrock --output text \
    --query "Quotas[?QuotaName=='Global cross-region model inference tokens per minute for Anthropic $name'].Value" \
    2>/dev/null | tr '\t' '\n' | grep -E '^[0-9.]+$' | head -n 1) || quota=""
  case $quota in
    '') warn "não consegui ler a cota do Bedrock para o $MODEL em $REGION (service-quotas): siga se ela existir" ;;
    0 | 0.0) die "a cota do Bedrock para o $MODEL em $REGION é zero tokens por minuto: use --region com uma região onde a conta tem cota (ex.: us-east-1)" ;;
    *) info "Bedrock em $REGION: cota de ${quota%.*} tokens por minuto para o $MODEL" ;;
  esac
}

# --- recursos (descreve; cria só o que falta) --------------------------------------------

tls_only_policy() {
  printf '{"Version":"2012-10-17","Statement":[{"Sid":"DenyInsecureTransport","Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::%s","arn:aws:s3:::%s/*"],"Condition":{"Bool":{"aws:SecureTransport":"false"}}}]}' "$BUCKET" "$BUCKET"
}

ensure_bucket() {
  local err bpa enc pol lc
  if err=$(aws s3api head-bucket --bucket "$BUCKET" --expected-bucket-owner "$ACCOUNT" 2>&1 >/dev/null); then
    :
  else
    case $err in
      *404* | *"Not Found"*)
        info "criando o bucket s3://$BUCKET …"
        if [ "$REGION" = us-east-1 ]; then
          aws s3api create-bucket --bucket "$BUCKET" --object-ownership BucketOwnerEnforced >/dev/null
        else
          aws s3api create-bucket --bucket "$BUCKET" --object-ownership BucketOwnerEnforced \
            --create-bucket-configuration "LocationConstraint=$REGION" >/dev/null
        fi
        aws s3api wait bucket-exists --bucket "$BUCKET"
        aws s3api put-bucket-tagging --bucket "$BUCKET" --tagging "TagSet=[{Key=Project,Value=$PROJECT}]"
        ;;
      *403* | *Forbidden*) die "o bucket $BUCKET existe, mas não é desta conta (ou falta permissão)" ;;
      *) die "head-bucket falhou: $err" ;;
    esac
  fi
  bpa=$(aws s3api get-public-access-block --bucket "$BUCKET" --output text \
    --query 'PublicAccessBlockConfiguration.[BlockPublicAcls,IgnorePublicAcls,BlockPublicPolicy,RestrictPublicBuckets]' \
    2>/dev/null | tr '\t' ' ' || true)
  if [ "$bpa" != "True True True True" ]; then
    info "bucket: ligando o Block Public Access"
    aws s3api put-public-access-block --bucket "$BUCKET" --public-access-block-configuration \
      BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true
  fi
  enc=$(aws s3api get-bucket-encryption --bucket "$BUCKET" --output text \
    --query 'ServerSideEncryptionConfiguration.Rules[0].ApplyServerSideEncryptionByDefault.SSEAlgorithm' \
    2>/dev/null || true)
  if [ "$enc" != AES256 ]; then
    info "bucket: ligando SSE-S3"
    aws s3api put-bucket-encryption --bucket "$BUCKET" --server-side-encryption-configuration \
      '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'
  fi
  pol=$(aws s3api get-bucket-policy --bucket "$BUCKET" --query Policy --output text 2>/dev/null || true)
  case $pol in
    *aws:SecureTransport*) ;;
    *)
      info "bucket: policy que recusa acesso sem TLS"
      aws s3api put-bucket-policy --bucket "$BUCKET" --policy "$(tls_only_policy)"
      ;;
  esac
  lc=$(aws s3api get-bucket-lifecycle-configuration --bucket "$BUCKET" --output text \
    --query "Rules[?ID=='mhl-bench-expire-90d'].ID" 2>/dev/null || true)
  if [ "$lc" != mhl-bench-expire-90d ]; then
    info "bucket: $PREFIX/ expira em 90 dias"
    aws s3api put-bucket-lifecycle-configuration --bucket "$BUCKET" --lifecycle-configuration \
      '{"Rules":[{"ID":"mhl-bench-expire-90d","Status":"Enabled","Filter":{"Prefix":"mhl-bench/"},"Expiration":{"Days":90},"AbortIncompleteMultipartUpload":{"DaysAfterInitiation":7}}]}'
  fi
}

ensure_iam() {
  local policy=$STAGE/instance-policy.json roles
  # shellcheck disable=SC2016 # os ${...} são os marcadores do template, não variáveis do shell
  sed -e 's/[$]{BUCKET}/'"$BUCKET"'/g' -e 's/[$]{REGION}/'"$REGION"'/g' -e 's/[$]{ACCOUNT}/'"$ACCOUNT"'/g' \
    "$HERE/iam/instance-policy.json" >"$policy"
  ! grep -q '[$]{' "$policy" || die "iam/instance-policy.json tem um marcador sem valor"
  if ! probe NoSuchEntity iam get-role --role-name "$ROLE"; then
    info "criando a role IAM $ROLE …"
    aws iam create-role --role-name "$ROLE" --assume-role-policy-document "file://$HERE/iam/trust-ec2.json" \
      --description "mhl-bench instance role ($REGION)" --tags "Key=Project,Value=$PROJECT" >/dev/null
  fi
  # Sempre regravada (é idempotente): a policy acompanha o template do commit.
  aws iam put-role-policy --role-name "$ROLE" --policy-name "$ROLE" --policy-document "file://$policy"
  if ! probe NoSuchEntity iam get-instance-profile --instance-profile-name "$ROLE"; then
    info "criando o instance profile $ROLE …"
    aws iam create-instance-profile --instance-profile-name "$ROLE" --tags "Key=Project,Value=$PROJECT" >/dev/null
  fi
  roles=$(aws iam get-instance-profile --instance-profile-name "$ROLE" \
    --query 'InstanceProfile.Roles[].RoleName' --output text)
  case " $(printf '%s' "$roles" | tr '\t' ' ') " in
    *" $ROLE "*) ;;
    *) aws iam add-role-to-instance-profile --instance-profile-name "$ROLE" --role-name "$ROLE" ;;
  esac
  aws iam wait instance-profile-exists --instance-profile-name "$ROLE"
}

ensure_sg() {
  local ingress
  VPC=$(aws ec2 describe-vpcs --filters Name=is-default,Values=true --query 'Vpcs[0].VpcId' --output text)
  [ -n "$VPC" ] && [ "$VPC" != None ] || die "não há VPC padrão em $REGION"
  SG=$(aws ec2 describe-security-groups --filters "Name=vpc-id,Values=$VPC" "Name=group-name,Values=$SG_NAME" \
    --query 'SecurityGroups[0].GroupId' --output text)
  if [ -z "$SG" ] || [ "$SG" = None ]; then
    info "criando o security group $SG_NAME (sem regras de entrada) …"
    SG=$(aws ec2 create-security-group --group-name "$SG_NAME" --vpc-id "$VPC" \
      --description "mhl-bench: no inbound rules, egress only" \
      --tag-specifications "ResourceType=security-group,Tags=[{Key=Project,Value=$PROJECT}]" \
      --query GroupId --output text)
  fi
  ingress=$(aws ec2 describe-security-groups --group-ids "$SG" \
    --query 'length(SecurityGroups[0].IpPermissions)' --output text)
  [ "$ingress" = 0 ] || die "o security group $SG_NAME ($SG) ganhou regras de entrada; remova-as antes de rodar"
}

# Subnet padrão numa AZ que oferece o tipo (nem toda AZ tem c7i/c7g).
pick_subnet() {
  local type=$1 azs list az subnet
  azs=$(aws ec2 describe-instance-type-offerings --location-type availability-zone \
    --filters "Name=instance-type,Values=$type" --query 'InstanceTypeOfferings[].Location' --output text | tr '\t' ' ')
  list=$(aws ec2 describe-subnets --filters "Name=vpc-id,Values=$VPC" Name=default-for-az,Values=true \
    --query 'Subnets[].[AvailabilityZone,SubnetId]' --output text | sort)
  while read -r az subnet; do
    case " $azs " in *" $az "*) echo "$subnet"; return 0 ;; esac
  done <<EOF
$list
EOF
  return 1
}

# --- entradas, lançamento e disparo ------------------------------------------------------

build_inputs() {
  info "empacotando os arquivos versionados de benchmark/ em $(git -C "$REPO" rev-parse --short HEAD) …"
  git -C "$REPO" archive --format=tar.gz -o "$STAGE/benchmark.tar.gz" HEAD benchmark
  git -C "$REPO" show "$RELEASE:$OFFICIAL_LIST_PATH" >"$STAGE/extensions.json"
  git -C "$REPO" show HEAD:benchmark/aws/bootstrap.sh >"$STAGE/bootstrap.sh"
  TARBALL_SHA256=$(sha256_of "$STAGE/benchmark.tar.gz")
  LIST_SHA256=$(sha256_of "$STAGE/extensions.json")
  BOOT_SHA256=$(sha256_of "$STAGE/bootstrap.sh")
  cat >"$STAGE/user-data.sh" <<EOF
#!/bin/bash
# Watchdog do mhl-bench: desliga a máquina $MAX_MINUTES min depois do boot, mesmo se o
# SSM nunca conectar. Com instance-initiated-shutdown-behavior=terminate, o EC2 então
# encerra a instância e apaga o volume.
shutdown -h +$MAX_MINUTES
EOF
}

upload_inputs() { # upload_inputs <índice>
  local i=$1 arch=${ARCHES[$1]} p f
  p=$(s3_prefix "$arch")
  write_config "$i" "$STAGE/config-$arch.env"
  CFG_SHA256[i]=$(sha256_of "$STAGE/config-$arch.env")
  for f in benchmark.tar.gz extensions.json bootstrap.sh; do
    aws s3 cp --only-show-errors "$STAGE/$f" "$p/inputs/$f"
  done
  aws s3 cp --only-show-errors "$STAGE/config-$arch.env" "$p/inputs/config.env"
}

terminate() { # terminate <instance-id…>
  [ $# -gt 0 ] || return 0
  if aws ec2 terminate-instances --instance-ids "$@" >/dev/null; then
    info "encerramento pedido: $*"
  else
    warn "terminate-instances falhou; use benchmark/aws/cleanup.sh --instances"
  fi
}

fail_arch() { # fail_arch <índice> <motivo>: encerra a instância, a outra arquitetura segue
  local i=$1
  warn "[${ARCHES[i]}] $2"
  if [ -n "${IIDS[i]}" ]; then terminate "${IIDS[i]}"; fi
  FINISHED[i]=1
  FINAL[i]=LAUNCH_FAILED
}

# launch <índice>: preenche IIDS, ou devolve 1 com o motivo em LAUNCH_ERR. Chamada
# numa lista ||, onde o set -e não vale: cada falha é tratada à mão.
LAUNCH_ERR=""
launch() {
  local i=$1 arch=${ARCHES[$1]} type=${TYPES[$1]} subnet cpu ami image root tags attempt=0 out err
  if ! subnet=$(pick_subnet "$type"); then
    LAUNCH_ERR="nenhuma subnet padrão de $VPC fica numa AZ que oferece $type"
    return 1
  fi
  ami=/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-$arch
  # O volume raiz só é redimensionado se o nome do dispositivo bater com o da AMI.
  image=$(aws ssm get-parameter --name "$ami" --query Parameter.Value --output text 2>/dev/null) || image=""
  root=$(aws ec2 describe-images --image-ids "$image" --query 'Images[0].RootDeviceName' --output text 2>/dev/null) ||
    root=""
  case $root in /dev/*) ;; *)
    LAUNCH_ERR="não consegui ler a AMI de $ami"
    return 1
    ;;
  esac
  tags="{Key=Project,Value=$PROJECT},{Key=RunId,Value=$RUN_ID},{Key=Arch,Value=$arch},{Key=Name,Value=mhl-bench-$RUN_ID-$arch}"
  local args=(ec2 run-instances
    --image-id "resolve:ssm:$ami"
    --instance-type "$type"
    --count 1
    --iam-instance-profile "Name=$ROLE"
    --network-interfaces "DeviceIndex=0,SubnetId=$subnet,Groups=$SG,AssociatePublicIpAddress=true,DeleteOnTermination=true"
    --metadata-options HttpTokens=required,HttpPutResponseHopLimit=1,HttpEndpoint=enabled
    --instance-initiated-shutdown-behavior terminate
    --block-device-mappings "DeviceName=$root,Ebs={VolumeSize=20,VolumeType=gp3,Encrypted=true,DeleteOnTermination=true}"
    --user-data "file://$STAGE/user-data.sh"
    --client-token "$RUN_ID-$arch"
    --tag-specifications "ResourceType=instance,Tags=[$tags]" "ResourceType=volume,Tags=[$tags]"
    --query 'Instances[0].InstanceId' --output text)
  cpu=$(cpu_options_of "$type")
  if [ -n "$cpu" ]; then args+=(--cpu-options "$cpu"); fi
  info "[$arch] lançando $type (on-demand) …"
  # Um instance profile recém-criado leva alguns segundos para o EC2 enxergar. O
  # client-token torna a repetição segura: nunca sobem duas máquinas.
  while :; do
    if out=$(aws "${args[@]}" 2>"$STAGE/launch-err"); then break; fi
    err=$(cat "$STAGE/launch-err")
    case $err in
      *"Invalid IAM Instance Profile"* | *iamInstanceProfile*)
        attempt=$((attempt + 1))
        if [ $attempt -ge 12 ]; then
          LAUNCH_ERR="o instance profile $ROLE não propagou em 2 min: $err"
          return 1
        fi
        info "[$arch] aguardando o instance profile propagar ($attempt/12) …"
        sleep 10
        ;;
      *)
        LAUNCH_ERR="run-instances falhou: $err"
        return 1
        ;;
    esac
  done
  if ! [[ $out =~ ^i-[0-9a-f]+$ ]]; then
    LAUNCH_ERR="run-instances devolveu algo inesperado: $out"
    return 1
  fi
  IIDS[i]=$out
  info "[$arch] instância $out"
}

instance_state() { # instance_state <id>: o estado, "gone" se a AWS já esqueceu a instância
  local out
  [ -n "$1" ] || { echo gone; return 0; }
  if out=$(aws ec2 describe-instances --instance-ids "$1" \
    --query 'Reservations[0].Instances[0].State.Name' --output text 2>&1); then
    echo "$out"
  else
    case $out in *InvalidInstanceID.NotFound*) echo gone ;; *) echo unknown ;; esac
  fi
}

wait_ssm() { # wait_ssm <índice>
  local i=$1 arch=${ARCHES[$1]} iid=${IIDS[$1]} deadline ping
  deadline=$(($(date +%s) + SSM_ONLINE_TIMEOUT))
  info "[$arch] aguardando o agente SSM ficar Online (até $((SSM_ONLINE_TIMEOUT / 60)) min) …"
  # Logo depois do run-instances a instância ainda pode não aparecer no describe.
  aws ec2 wait instance-exists --instance-ids "$iid" 2>/dev/null || true
  while :; do
    ping=$(aws ssm describe-instance-information --filters "Key=InstanceIds,Values=$iid" \
      --query 'InstanceInformationList[0].PingStatus' --output text 2>/dev/null || true)
    [ "$ping" != Online ] || return 0
    case $(instance_state "$iid") in
      shutting-down | terminated | stopping | stopped)
        fail_arch "$i" "a instância parou antes de o SSM conectar"
        return 0
        ;;
    esac
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail_arch "$i" "o agente SSM não ficou Online em $((SSM_ONLINE_TIMEOUT / 60)) min (veja 'Se o Run Command falhar' no README.md)"
      return 0
    fi
    sleep 10
  done
}

# O Run Command só baixa o bootstrap.sh (conferindo o sha256) e o inicia numa unit
# transitória: o send-command volta na hora, longe do limite de 3600 s do documento,
# e a unit com Delegate=yes dá ao harness o cgroup para medir a memória da árvore.
# A chave do Gemini nunca passa por aqui.
start_bootstrap() { # start_bootstrap <índice>
  local i=$1 arch=${ARCHES[$1]} iid=${IIDS[$1]} p params cmd status deadline err
  p=$(s3_prefix "$arch")
  params=$STAGE/ssm-$arch.json
  cat >"$params" <<EOF
{
  "commands": [
    "set -eu",
    "install -d -m 0700 /var/lib/mhl-bench",
    "aws s3 cp --only-show-errors --region $REGION $p/inputs/bootstrap.sh /var/lib/mhl-bench/bootstrap.sh",
    "echo '$BOOT_SHA256  /var/lib/mhl-bench/bootstrap.sh' | sha256sum --check --quiet -",
    "systemd-run --unit=mhl-bench --description='mhl-bench $RUN_ID $arch' -p Delegate=yes -p MemoryAccounting=yes -p StandardOutput=append:/var/log/mhl-bench.log -p StandardError=append:/var/log/mhl-bench.log --setenv=AWS_REGION=$REGION --setenv=AWS_DEFAULT_REGION=$REGION --setenv=BENCH_S3=$p --setenv=BENCH_CONFIG_SHA256=${CFG_SHA256[i]} /bin/bash /var/lib/mhl-bench/bootstrap.sh"
  ],
  "executionTimeout": ["300"]
}
EOF
  if ! cmd=$(aws ssm send-command --instance-ids "$iid" --document-name AWS-RunShellScript \
    --comment "mhl-bench $RUN_ID $arch" --timeout-seconds 600 --parameters "file://$params" \
    --query Command.CommandId --output text 2>"$STAGE/ssm-err"); then
    fail_arch "$i" "send-command falhou: $(cat "$STAGE/ssm-err")"
    return 0
  fi
  deadline=$(($(date +%s) + 300))
  while :; do
    status=$(aws ssm get-command-invocation --command-id "$cmd" --instance-id "$iid" \
      --query Status --output text 2>/dev/null || echo Pending)
    case $status in
      Success)
        info "[$arch] bootstrap iniciado (unit mhl-bench.service)"
        return 0
        ;;
      Pending | InProgress | Delayed) ;;
      *)
        err=$(aws ssm get-command-invocation --command-id "$cmd" --instance-id "$iid" \
          --query StandardErrorContent --output text 2>/dev/null || true)
        fail_arch "$i" "o Run Command terminou em $status: $err"
        return 0
        ;;
    esac
    if [ "$(date +%s)" -ge "$deadline" ]; then
      fail_arch "$i" "o Run Command não terminou em 5 min"
      return 0
    fi
    sleep 5
  done
}

# --- acompanhamento ----------------------------------------------------------------------

# Mostra só as linhas novas do progress.log, lendo do S3 a partir do último byte
# visto (GetObject com Range), e nunca uma linha pela metade.
show_progress() { # show_progress <índice>
  local i=$1 arch=${ARCHES[$1]} key size off part len partial
  key=$PREFIX/$RUN_ID/$arch/logs/progress.log
  size=$(aws s3api head-object --bucket "$BUCKET" --key "$key" --query ContentLength --output text 2>/dev/null) ||
    return 0
  is_uint "$size" || return 0
  off=${OFFSETS[i]}
  if [ "$off" -lt 0 ]; then # --attach: começa perto do fim
    off=$((size > 4000 ? size - 4000 : 0))
    [ "$off" -eq 0 ] || SKIP_FIRST[i]=1
  fi
  [ "$size" -ge "$off" ] || off=0
  if [ "$size" -eq "$off" ]; then
    OFFSETS[i]=$off
    return 0
  fi
  part=$STAGE/progress-$arch
  aws s3api get-object --bucket "$BUCKET" --key "$key" --range "bytes=$off-$((size - 1))" "$part" \
    >/dev/null 2>&1 || return 0
  len=$(($(wc -c <"$part")))
  if [ $(($(tail -c 1 "$part" | wc -l))) -eq 1 ]; then partial=0; else partial=$(($(tail -n 1 "$part" | wc -c))); fi
  [ "$partial" -lt "$len" ] || return 0
  head -c $((len - partial)) "$part" | if [ "${SKIP_FIRST[i]}" = 1 ]; then sed 1d; else cat; fi |
    sed "s/^/[$arch] /" >&2
  SKIP_FIRST[i]=0
  OFFSETS[i]=$((off + len - partial))
}

read_status() { # read_status <arch>: a primeira linha do status, vazia se ainda não há
  aws s3 cp --only-show-errors "$(s3_prefix "$1")/status" - 2>/dev/null | head -n 1 || true
}

# Confere, daqui e com um checksums.txt baixado de novo, que o manifest registra a
# release e o sha256 do binário esperados.
verify_run() { # verify_run <arch> <dir>
  local arch=$1 dir=$2 sums=$STAGE/checksums-verify.txt goarch archive expected ok=1
  [ -f "$dir/manifest.json" ] || { warn "[$arch] sem manifest.json para conferir"; return 1; }
  if [ ! -f "$sums" ]; then
    fetch "$RELEASES_URL/$RELEASE/checksums.txt" "$sums" || { warn "não consegui baixar o checksums.txt"; return 1; }
  fi
  if [ -n "$CHECKSUMS_SHA256" ] && [ "$(sha256_of "$sums")" != "$CHECKSUMS_SHA256" ]; then
    warn "o checksums.txt da $RELEASE mudou desde a rodada"
    return 1
  fi
  case $arch in x86_64) goarch=amd64 ;; *) goarch=arm64 ;; esac
  archive=mhl-${RELEASE#v}-linux-$goarch.tar.gz
  expected=$(awk -v f="$archive" '$2 == f {print $1}' "$sums")
  grep -q "\"release\": *\"$RELEASE\"" "$dir/manifest.json" ||
    { warn "[$arch] o manifest não registra a release $RELEASE"; ok=0; }
  grep -q "\"asset_sha256\": *\"$expected\"" "$dir/manifest.json" ||
    { warn "[$arch] o manifest não registra o sha256 de $archive ($expected)"; ok=0; }
  [ "$ok" = 1 ] || return 1
  info "[$arch] conferido: $RELEASE, $archive com o sha256 do checksums.txt"
}

collect() { # collect <índice> <estado final>
  local i=$1 arch=${ARCHES[$1]} p dest logs
  p=$(s3_prefix "$arch")
  dest=$BENCH/runs/aws-$arch-$RUN_ID
  logs=$STATE_DIR/$RUN_ID/$arch
  show_progress "$i"
  mkdir -p "$dest" "$logs"
  aws s3 sync --only-show-errors "$p/results/" "$dest/" || warn "[$arch] falhou a cópia dos resultados"
  aws s3 sync --only-show-errors "$p/logs/" "$logs/" || warn "[$arch] falhou a cópia dos logs"
  aws s3 cp --only-show-errors "$p/status" "$logs/status" 2>/dev/null || true
  rmdir "$dest" 2>/dev/null || true # vazio: a rodada não chegou a produzir nada
  FINISHED[i]=1
  FINAL[i]=$2
  info "[$arch] fim: $2"
  if [ -f "$logs/status" ]; then sed "s/^/[$arch]   /" "$logs/status" >&2; fi
  if [ -d "$dest" ]; then info "[$arch] resultados em ${dest#"$REPO"/}"; fi
  info "[$arch] logs (não publicar) em ${logs#"$REPO"/}"
  if [ "$2" = DONE ]; then verify_run "$arch" "$dest" || VERIFY_FAILED=1; fi
}

poll_one() { # poll_one <índice>
  local i=$1 arch=${ARCHES[$1]} status
  show_progress "$i"
  status=$(read_status "$arch")
  case $status in
    DONE | FAILED)
      collect "$i" "$status"
      return 0
      ;;
  esac
  case $(instance_state "${IIDS[i]}") in
    shutting-down | terminated | stopping | stopped | gone)
      warn "[$arch] a instância parou sem status final (watchdog, ou falha antes do bootstrap)"
      collect "$i" LOST
      ;;
  esac
}

poll() {
  local i pending
  info "acompanhando a rodada $RUN_ID a cada ${POLL_SECONDS}s (Ctrl-C para sair ou encerrar as máquinas) …"
  while :; do
    pending=0
    i=0
    while [ $i -lt ${#ARCHES[@]} ]; do
      if [ "${FINISHED[i]}" = 0 ]; then
        poll_one "$i"
        [ "${FINISHED[i]}" = 1 ] || pending=1
      fi
      i=$((i + 1))
    done
    [ "$pending" = 1 ] || break
    sleep "$POLL_SECONDS"
  done
}

live_ids() { # os instance-ids conhecidos desta rodada, um por linha
  local i=0
  while [ $i -lt ${#ARCHES[@]} ]; do
    if [ -n "${IIDS[i]}" ]; then echo "${IIDS[i]}"; fi
    i=$((i + 1))
  done
}

finish_up() {
  local ids=() id i=0 rc=0
  while read -r id; do
    [ -n "$id" ] || continue
    case $(instance_state "$id") in terminated | gone) ;; *) ids+=("$id") ;; esac
  done <<EOF
$(live_ids)
EOF
  if [ ${#ids[@]} -gt 0 ]; then
    info "aguardando as instâncias terminarem …"
    aws ec2 wait instance-terminated --instance-ids "${ids[@]}" ||
      warn "ainda há instância desta rodada viva; confira com benchmark/aws/cleanup.sh --instances"
  fi
  while [ $i -lt ${#ARCHES[@]} ]; do
    info "${ARCHES[i]}: ${FINAL[i]:-?}"
    if [ "${FINAL[i]}" != DONE ]; then rc=1; fi
    i=$((i + 1))
  done
  [ "$VERIFY_FAILED" = 0 ] || rc=1
  if [ "$rc" = 0 ]; then
    info "pronto. Para refazer um relatório: (cd benchmark && .venv/bin/python report.py runs/aws-<arch>-$RUN_ID)"
  fi
  return "$rc"
}

on_interrupt() {
  trap - INT
  local ids=() id answer=""
  printf '\n' >&2
  while read -r id; do
    if [ -n "$id" ]; then ids+=("$id"); fi
  done <<EOF
$(live_ids)
EOF
  if [ ${#ids[@]} -eq 0 ]; then exit 130; fi
  printf 'run.sh: encerrar agora as instâncias desta rodada (%s)? [s/N] ' "${ids[*]}" >&2
  read -r answer 2>/dev/null </dev/tty || answer=""
  case $answer in
    s | S | sim | y | Y | yes) terminate "${ids[@]}" ;;
    *) info "as instâncias seguem e se desligam sozinhas (watchdog: $MAX_MINUTES min após o boot). Acompanhe com: benchmark/aws/run.sh --attach $RUN_ID" ;;
  esac
  exit 130
}

# --- modos -------------------------------------------------------------------------------

main_launch() {
  local i
  validate_launch_options
  setup_aws
  preflight_git
  preflight_release
  preflight_instances
  preflight_key
  ensure_bucket
  ensure_iam
  ensure_sg
  RUN_ID=$(date -u +%Y%m%d-%H%M%S)
  build_inputs
  info "rodada $RUN_ID · $REGION · mhl $RELEASE · commit ${SOURCE_COMMIT:0:12} · watchdog $MAX_MINUTES min · ordem $ORDER_SEED"
  # Todas as entradas sobem antes da primeira máquina: uma falha aqui não deixa
  # nenhuma instância ociosa esperando o watchdog.
  i=0
  while [ $i -lt ${#ARCHES[@]} ]; do
    info "[${ARCHES[i]}] ${TYPES[i]} · suítes $(suites_for "${ARCHES[i]}")$([ "$SMOKE" = 1 ] && echo ' · smoke')"
    upload_inputs "$i"
    i=$((i + 1))
  done
  trap on_interrupt INT
  i=0
  while [ $i -lt ${#ARCHES[@]} ]; do
    launch "$i" || fail_arch "$i" "$LAUNCH_ERR"
    i=$((i + 1))
  done
  [ -n "$(live_ids)" ] || die "nenhuma instância foi lançada"
  i=0
  while [ $i -lt ${#ARCHES[@]} ]; do
    if [ "${FINISHED[i]}" = 0 ]; then wait_ssm "$i"; fi
    if [ "${FINISHED[i]}" = 0 ]; then start_bootstrap "$i"; fi
    i=$((i + 1))
  done
  poll
  POLL_DONE=1
  finish_up
}

main_attach() {
  local listing arch ids cfg
  RUN_ID=$ATTACH
  [[ $RUN_ID =~ ^[0-9A-Za-z._-]+$ ]] || die "run-id inválido: $RUN_ID"
  setup_aws
  listing=$(aws s3 ls "s3://$BUCKET/$PREFIX/$RUN_ID/" 2>/dev/null || true)
  for arch in x86_64 arm64; do
    case $listing in *"PRE $arch/"*) ;; *) continue ;; esac
    ids=$(aws ec2 describe-instances --output text --query 'Reservations[].Instances[].InstanceId' \
      --filters "Name=tag:Project,Values=$PROJECT" "Name=tag:RunId,Values=$RUN_ID" "Name=tag:Arch,Values=$arch")
    add_arch "$arch" "" "${ids##*[[:space:]]}"
    OFFSETS[${#ARCHES[@]} - 1]=-1
  done
  [ ${#ARCHES[@]} -gt 0 ] || die "a rodada $RUN_ID não existe em s3://$BUCKET/$PREFIX/"
  # A release e o sha256 fixado vêm do config.env da própria rodada.
  cfg=$(aws s3 cp --only-show-errors "$(s3_prefix "${ARCHES[0]}")/inputs/config.env" - 2>/dev/null || true)
  RELEASE=$(printf '%s\n' "$cfg" | sed -n 's/^BENCH_RELEASE=//p')
  CHECKSUMS_SHA256=$(printf '%s\n' "$cfg" | sed -n 's/^BENCH_CHECKSUMS_SHA256=//p')
  [ "$CHECKSUMS_SHA256" != "''" ] || CHECKSUMS_SHA256=""
  RELEASE=${RELEASE:-$DEFAULT_RELEASE}
  MAX_MINUTES=$(printf '%s\n' "$cfg" | sed -n 's/^BENCH_MAX_MINUTES=//p')
  MAX_MINUTES=${MAX_MINUTES:-?}
  trap on_interrupt INT
  poll
  POLL_DONE=1
  finish_up
}

POLL_DONE=0
on_exit() {
  local rc=$?
  rm -rf "$STAGE"
  if [ "$rc" -ne 0 ] && [ "$rc" -ne 130 ] && [ "$POLL_DONE" = 0 ] && [ -n "$RUN_ID" ] && [ -n "$(live_ids)" ]; then
    warn "o run.sh parou com instâncias desta rodada no ar: acompanhe com benchmark/aws/run.sh --attach $RUN_ID ou encerre com benchmark/aws/cleanup.sh --instances"
  fi
}

STAGE=$(mktemp -d "${TMPDIR:-/tmp}/mhl-bench.XXXXXX")
trap on_exit EXIT
if [ -n "$ATTACH" ]; then
  [ -z "$ARCH" ] || die "--attach não combina com --arch"
  main_attach
else
  main_launch
fi

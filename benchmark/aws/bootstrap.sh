#!/bin/bash
# Roda na instância EC2 do mhl-bench, como root, dentro da unit transitória
# mhl-bench.service que o run.sh cria via SSM Run Command:
#
#   systemd-run --unit=mhl-bench -p Delegate=yes -p MemoryAccounting=yes \
#     --setenv=BENCH_S3=s3://<bucket>/mhl-bench/<run-id>/<arch> \
#     --setenv=BENCH_CONFIG_SHA256=<sha256 do config.env> ... bootstrap.sh
#
# Prepara a máquina (uv e Python fixados, dependências com hash, mhl da release
# conferido pelo checksums.txt), roda o harness e sobe os resultados para o S3.
# Termine como terminar, a saída (trap EXIT) sobe os logs, grava o status
# (DONE ou FAILED) e desliga a máquina, que o EC2 então encerra
# (instance-initiated-shutdown-behavior=terminate).
#
# Layout no S3, sob $BENCH_S3:
#   inputs/   o que o run.sh enviou (bootstrap.sh, benchmark.tar.gz, extensions.json, config.env)
#   results/  a saída do harness: só isso pode ser publicado
#   logs/     progress.log (atualizado a cada 60 s) e bootstrap.log: nunca publicar
#   status    RUNNING, DONE ou FAILED na primeira linha; detalhes nas seguintes
set -Eeuo pipefail
umask 022

: "${BENCH_S3:?defina BENCH_S3=s3://<bucket>/mhl-bench/<run-id>/<arch>}"
: "${BENCH_CONFIG_SHA256:?defina BENCH_CONFIG_SHA256 (sha256 do config.env)}"

# O SSM e o systemd não definem HOME. O Python do uv traz o próprio OpenSSL, que
# não acha sozinho o repositório de certificados do sistema.
export HOME=/root
export SSL_CERT_FILE=/etc/pki/tls/certs/ca-bundle.crt
export LANG=C.UTF-8
export AWS_PAGER=""
export PYTHONUNBUFFERED=1
# A chave do Gemini só entra pelo SSM, e só quando a suíte quality ou a live roda com um modelo
# gemini-* (run_harness). Com o Bedrock (o padrão), o harness usa a role da instância.
unset GEMINI_API_KEY GOOGLE_API_KEY

readonly UV_VERSION=0.9.8
readonly PYTHON_VERSION=3.13.9
# O SDK que gerou workflows/agent_framework/*/packages*.lock.json: outro escolheria outra versão do
# runtime e do compilador nativo, e o restore travado falharia.
readonly DOTNET_SDK_VERSION=11.0.100
readonly BASE=/var/lib/mhl-bench
readonly INPUTS=$BASE/inputs
readonly DL=$BASE/downloads
readonly SRC=$BASE/src
readonly OPT=/opt/mhl-bench
readonly LOG=/var/log/mhl-bench.log
readonly RELEASES_URL=https://github.com/mh-language/mhl-core-runtime/releases/download
readonly DOTNET_URL=https://builds.dotnet.microsoft.com/dotnet/Sdk
# O harness recebe SIGINT esta margem antes do watchdog desligar a máquina: dá
# tempo de gravar o relatório parcial (até 5 min, depois SIGKILL) e de subir tudo.
readonly MARGIN_MINUTES=15
# Gateway e harness no CPU 0; os orquestradores ficam com BENCH_CPUS_WORKLOAD do
# config.env (1-3 nas .2xlarge, 1 até o último nas .4xlarge).
readonly CPUS_HARNESS=0

# O cgroup delegado da unit (systemd-run -p Delegate=yes), lido antes de o harness
# mover os processos para a folha harness/. O harness é o único que escreve nele.
CGROUP_ROOT=/sys/fs/cgroup$(sed -n 's/^0:://p' /proc/self/cgroup)
readonly CGROUP_ROOT

STATE=FAILED
DETAIL="o bootstrap parou antes do fim do harness"
HARNESS_RC=""
OUT=""
UPLOADER_PID=""

# --- utilitários -------------------------------------------------------------------------

log() { printf '%s bootstrap: %s\n' "$(date -u +%H:%M:%SZ)" "$*"; }
die() {
  log "erro: $*"
  exit 1
}

sha256_of() { sha256sum "$1" | awk '{print $1}'; }

wants_dotnet() {
  case ",${BENCH_ENGINES:-}," in
    *,all,* | *,agent-framework,* | *,agent-framework-aot,*) return 0 ;;
    *) return 1 ;;
  esac
}

wants_crewai() {
  case ",${BENCH_ENGINES:-}," in
    *,all,* | *,crewai,*) return 0 ;;
    *) return 1 ;;
  esac
}

check_sha() { # check_sha <arquivo> <sha256 esperado>
  local actual
  actual=$(sha256_of "$1")
  [ "$actual" = "$2" ] || die "sha256 de $1 não confere (esperado $2, obtido $actual)"
}

fetch() { # fetch <url> <destino>: só https, inclusive nos redirecionamentos
  curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 \
    --retry 5 --retry-delay 5 --retry-connrefused -o "$2" "$1"
}

s3() { aws s3 "$@" --only-show-errors; }

write_status() { # write_status <estado> [detalhe ...]
  printf '%s\n' "$@" "updated_at=$(date -u +%FT%TZ)" | s3 cp - "$BENCH_S3/status"
}

# --- saída -------------------------------------------------------------------------------

finish() {
  local rc=$?
  trap - EXIT ERR INT TERM
  set +e
  stop_uploader
  if [ -n "$OUT" ] && [ -d "$OUT" ]; then
    # cp, não sync: sobrescreve o results.jsonl parcial que o laço de 60 s subiu.
    s3 cp --recursive "$OUT/" "$BENCH_S3/results/"
  fi
  [ "$STATE" = DONE ] || log "falhou: $DETAIL (exit $rc)"
  log "status final: $STATE; a máquina desliga em 1 minuto"
  s3 cp "$LOG" "$BENCH_S3/logs/progress.log"
  s3 cp "$LOG" "$BENCH_S3/logs/bootstrap.log"
  # O status vai por último: quando o run.sh lê DONE ou FAILED, o resto já está lá.
  write_status "$STATE" "detail=$DETAIL" "harness_exit=$HARNESS_RC" "bootstrap_exit=$rc"
  shutdown -h +1 # no systemd, -h desliga (poweroff); o EC2 então encerra a instância
  exit "$rc"
}

# --- laço de progresso -------------------------------------------------------------------

# Sobe o log e o results.jsonl parcial a cada 60 s. Confere um arquivo de parada a
# cada 5 s para que stop_uploader espere o fim de um upload em curso: um upload
# atrasado não pode sobrescrever o results.jsonl final.
uploader() {
  local cpus=$CPUS_HARNESS last n tick=0
  # Longe dos CPUs do workload: o aws CLI é um processo Python pesado. Usa os CPUs
  # que sobram depois do workload (4-7 na c7g.2xlarge) ou, sem sobra, o do harness.
  last=${BENCH_CPUS_WORKLOAD##*-}
  n=$(nproc)
  if [ "$n" -gt $((last + 1)) ]; then cpus="$((last + 1))-$((n - 1))"; fi
  taskset -cp "$cpus" "$BASHPID" >/dev/null 2>&1 || true
  while [ ! -e "$BASE/.stop-uploader" ]; do
    if [ $((tick % 12)) -eq 0 ]; then
      s3 cp "$LOG" "$BENCH_S3/logs/progress.log" || true
      if [ -n "$OUT" ] && [ -f "$OUT/results.jsonl" ]; then
        s3 cp "$OUT/results.jsonl" "$BENCH_S3/results/results.jsonl" || true
      fi
    fi
    tick=$((tick + 1))
    sleep 5
  done
}

start_uploader() {
  rm -f "$BASE/.stop-uploader"
  uploader &
  UPLOADER_PID=$!
}

stop_uploader() {
  [ -n "$UPLOADER_PID" ] || return 0
  touch "$BASE/.stop-uploader"
  wait "$UPLOADER_PID" 2>/dev/null || true
  UPLOADER_PID=""
}

# --- passos ------------------------------------------------------------------------------

detect_arch() {
  # sha256 dos tarballs do uv, iguais aos arquivos .sha256 da release oficial
  # (github.com/astral-sh/uv/releases/tag/0.9.8). Os sha512 do SDK do .NET são os do
  # releases.json oficial (builds.dotnet.microsoft.com/dotnet/release-metadata/11.0).
  case $(uname -m) in
    x86_64)
      GOARCH=amd64
      UV_TARGET=x86_64-unknown-linux-gnu
      UV_SHA256=950bad4899800ab158db97081b30a601a3ff4237d705756fda8695342cfcc20a
      # A variante base, não a x86_64_v3/v4 que o uv escolheria pela CPU: o mesmo
      # build em qualquer x86.
      PY_KEY=cpython-$PYTHON_VERSION-linux-x86_64-gnu
      DOTNET_RID=linux-x64
      DOTNET_SHA512=1bec9cca2ec689b1e80245b84f2b53c9441d1aa6daccf2ceb27490768bffa95954fa585bd275def31069d874d543d9ba9e6591fe9ade2dbd9f34ec5c0fd0050c
      ;;
    aarch64)
      GOARCH=arm64
      UV_TARGET=aarch64-unknown-linux-gnu
      UV_SHA256=8dc203a27c99f721545adc531279f0486ea3deb77c951a051e6bb9ea1d588a71
      PY_KEY=cpython-$PYTHON_VERSION-linux-aarch64-gnu
      DOTNET_RID=linux-arm64
      DOTNET_SHA512=cfa248bb1377606e868602fb5b4d66fa16b7546156593937d1982f7f2142e6ded76d71c4a26efdab99f87c46ab40c3c672ab1b57ef7fa25449efe5b140a55af4
      ;;
    *) die "arquitetura não suportada: $(uname -m)" ;;
  esac
}

# Com Delegate=yes o harness move todos os processos da unit para a folha
# harness/, liga memory e pids e cria um cgroup exec-* por execução. Aqui só se
# confere que o bootstrap está mesmo na unit e que o controlador foi delegado.
check_cgroup() {
  case $CGROUP_ROOT in
    */mhl-bench.service) ;;
    *) die "o bootstrap precisa rodar na unit mhl-bench.service (systemd-run -p Delegate=yes); cgroup atual: $CGROUP_ROOT" ;;
  esac
  grep -qw memory "$CGROUP_ROOT/cgroup.controllers" ||
    die "o controlador memory não está delegado a $CGROUP_ROOT"
}

# Sem favordynmods, pôr um processo num cgroup espera um período de graça do RCU:
# de 25 a 100 ms a mais em quase toda partida, iguais para todos os motores.
fast_cgroup_moves() {
  mount -o remount,favordynmods /sys/fs/cgroup
  grep -Eq '^[^ ]+ /sys/fs/cgroup cgroup2 [^ ]*favordynmods' /proc/mounts ||
    die "o cgroup2 não aceitou a opção favordynmods (precisa do Linux 6.0 ou mais novo)"
}

load_inputs() {
  mkdir -p "$INPUTS"
  s3 cp --recursive "$BENCH_S3/inputs/" "$INPUTS/"
  check_sha "$INPUTS/config.env" "$BENCH_CONFIG_SHA256"
  # shellcheck source=/dev/null
  . "$INPUTS/config.env"
  check_sha "$INPUTS/benchmark.tar.gz" "$BENCH_TARBALL_SHA256"
  check_sha "$INPUTS/extensions.json" "$BENCH_OFFICIAL_LIST_SHA256"
  case "$BENCH_ARCH:$(uname -m)" in
    x86_64:x86_64 | arm64:aarch64) ;;
    *) die "config.env é para $BENCH_ARCH, mas a máquina é $(uname -m)" ;;
  esac
  [[ $BENCH_RELEASE =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.]+)?$ ]] ||
    die "release inválida: $BENCH_RELEASE"
  [[ $BENCH_CPUS_WORKLOAD =~ ^[0-9]+-[0-9]+$ ]] && [ "${BENCH_CPUS_WORKLOAD##*-}" -lt "$(nproc)" ] ||
    die "BENCH_CPUS_WORKLOAD=$BENCH_CPUS_WORKLOAD não cabe nos $(nproc) CPUs desta máquina"
  OUT=$BASE/runs/aws-$BENCH_ARCH-$BENCH_RUN_ID
}

quiet_system() {
  # O dnf-makecache roda de hora em hora e disputa CPU e disco com as medidas.
  systemctl mask --now dnf-makecache.timer || log "aviso: não consegui silenciar o dnf-makecache.timer"
  systemctl stop dnf-makecache.service 2>/dev/null || true
}

install_packages() {
  # A AMI já traz quase tudo; o harness precisa do taskset, os passos abaixo do resto.
  local missing=() cmd package
  for cmd in git tar gzip taskset find ps; do
    case $cmd in
      taskset) package=util-linux ;;
      find) package=findutils ;;
      ps) package=procps-ng ;;
      *) package=$cmd ;;
    esac
    command -v "$cmd" >/dev/null 2>&1 || missing+=("$package")
  done
  if [ ${#missing[@]} -gt 0 ]; then
    log "instalando ${missing[*]} …"
    dnf install -y -q "${missing[@]}"
  fi
}

install_uv() {
  local url=https://github.com/astral-sh/uv/releases/download/$UV_VERSION/uv-$UV_TARGET.tar.gz
  local published version
  log "instalando uv $UV_VERSION …"
  mkdir -p "$DL" "$OPT/uv"
  fetch "$url" "$DL/uv.tar.gz"
  fetch "$url.sha256" "$DL/uv.tar.gz.sha256"
  published=$(awk '{print $1}' "$DL/uv.tar.gz.sha256")
  [ "$published" = "$UV_SHA256" ] ||
    die "o .sha256 publicado do uv ($published) difere do fixado neste script ($UV_SHA256)"
  check_sha "$DL/uv.tar.gz" "$UV_SHA256"
  tar -xzf "$DL/uv.tar.gz" -C "$OPT/uv" --strip-components=1
  UV=$OPT/uv/uv
  version=$("$UV" --version)
  case $version in "uv $UV_VERSION"*) ;; *) die "uv inesperado: $version" ;; esac

  export UV_PYTHON_INSTALL_DIR=$OPT/python
  export UV_CACHE_DIR=$BASE/uv-cache
  export UV_MANAGED_PYTHON=1
  export UV_NO_PROGRESS=1
  export UV_NO_CONFIG=1
}

install_python() {
  local base
  log "instalando $PY_KEY e as dependências do requirements.lock …"
  # O uv confere o sha256 do build do Python contra a lista embutida nele.
  "$UV" python install --no-bin "$PY_KEY"
  rm -rf "$SRC"
  mkdir -p "$SRC"
  tar -xzf "$INPUTS/benchmark.tar.gz" -C "$SRC"
  cd "$SRC/benchmark"
  "$UV" venv --python "$PY_KEY" .venv
  # sync instala exatamente o lock. --compile-bytecode: a compilação dos .pyc não
  # cai nas primeiras medidas. --only-binary: faltar uma wheel para a arquitetura
  # falha aqui, não no meio.
  "$UV" pip sync --python .venv/bin/python --require-hashes --only-binary :all: \
    --compile-bytecode requirements.lock
  base=$(.venv/bin/python -c 'import sys; print(sys.base_prefix)')
  case $base in
    */"$PY_KEY") ;;
    *) die "o venv usa $base, não $PY_KEY" ;;
  esac
  # O CrewAI exige mcp<2, e o resto do harness usa o mcp 2: um ambiente só para ele.
  if wants_crewai; then
    "$UV" venv --python "$PY_KEY" .venv-crewai
    "$UV" pip sync --python .venv-crewai/bin/python --require-hashes --only-binary :all: \
      --compile-bytecode requirements-crewai.lock
  fi
  log "python: $(.venv/bin/python -VV)"
}

install_mhl() {
  local version=${BENCH_RELEASE#v} expected
  ARCHIVE=mhl-$version-linux-$GOARCH.tar.gz
  MHL_DIR=/opt/mhl/$version
  log "baixando $ARCHIVE ($BENCH_RELEASE) …"
  mkdir -p "$DL"
  fetch "$RELEASES_URL/$BENCH_RELEASE/$ARCHIVE" "$DL/$ARCHIVE"
  fetch "$RELEASES_URL/$BENCH_RELEASE/checksums.txt" "$DL/checksums.txt"

  # Nada na release é assinado: o sha256 do próprio checksums.txt, fixado pelo
  # run.sh, é o que amarra o binário a um valor conhecido.
  CHECKSUMS_SHA256=$(sha256_of "$DL/checksums.txt")
  if [ -n "${BENCH_CHECKSUMS_SHA256:-}" ]; then
    [ "$CHECKSUMS_SHA256" = "$BENCH_CHECKSUMS_SHA256" ] ||
      die "sha256 do checksums.txt não confere (esperado $BENCH_CHECKSUMS_SHA256, obtido $CHECKSUMS_SHA256)"
  else
    log "aviso: nenhum sha256 fixado para o checksums.txt; confiro o binário só contra o arquivo baixado agora"
  fi

  # Como o install.sh, mas com o nome comparado por igualdade (no grep do
  # install.sh o '.' é curinga).
  expected=$(awk -v f="$ARCHIVE" '$2 == f {print $1}' "$DL/checksums.txt")
  [ -n "$expected" ] || die "o checksums.txt não lista $ARCHIVE"
  [ "$(printf '%s\n' "$expected" | wc -l)" -eq 1 ] || die "o checksums.txt lista $ARCHIVE mais de uma vez"
  check_sha "$DL/$ARCHIVE" "$expected"
  ARCHIVE_SHA256=$expected

  rm -rf "$DL/mhl-extract" "$MHL_DIR"
  mkdir -p "$DL/mhl-extract" "$MHL_DIR"
  tar -xzf "$DL/$ARCHIVE" -C "$DL/mhl-extract"
  install -m 0755 "$DL/mhl-extract/mhl" "$MHL_DIR/mhl"
  cp "$DL/mhl-extract/"*.md "$MHL_DIR/" 2>/dev/null || true
  log "mhl: $("$MHL_DIR/mhl" version)"
}

# Só para os motores do Agent Framework. O harness compila os programas antes de medir
# (engines.py); o NativeAOT liga com o clang e tira os símbolos com o
# objcopy do binutils.
install_dotnet() {
  local archive=dotnet-sdk-$DOTNET_SDK_VERSION-$DOTNET_RID.tar.gz actual
  wants_dotnet || return 0
  log "instalando o SDK do .NET $DOTNET_SDK_VERSION e o clang …"
  dnf install -y -q clang binutils zlib-devel
  fetch "$DOTNET_URL/$DOTNET_SDK_VERSION/$archive" "$DL/$archive"
  actual=$(sha512sum "$DL/$archive" | awk '{print $1}')
  [ "$actual" = "$DOTNET_SHA512" ] || die "sha512 de $archive não confere (esperado $DOTNET_SHA512, obtido $actual)"
  mkdir -p "$OPT/dotnet"
  tar -xzf "$DL/$archive" -C "$OPT/dotnet"
  rm -f "$DL/$archive"
  export PATH=$OPT/dotnet:$PATH
  log "dotnet: $(DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1 DOTNET_CLI_TELEMETRY_OPTOUT=1 DOTNET_NOLOGO=1 dotnet --version); $(clang --version | head -n 1)"
}

write_provenance() {
  local dotnet=""
  if wants_dotnet; then dotnet=",
  \"dotnet_sdk\": \"$DOTNET_SDK_VERSION\""; fi
  # Vai para environment.provenance no manifest. Todos os valores são hex ou nomes já
  # validados: JSON à mão, sem jq. Nada de instance-id, conta, IP ou hostname.
  cat >"$BASE/provenance.json" <<EOF
{
  "release": "$BENCH_RELEASE",
  "asset": "$ARCHIVE",
  "asset_sha256": "$ARCHIVE_SHA256",
  "checksums_sha256": "$CHECKSUMS_SHA256",
  "uv": "$UV_VERSION",
  "python": "$PYTHON_VERSION"$dotnet
}
EOF
}

wants_quality() {
  case ",$BENCH_SUITES," in
    *,all,* | *,quality,*) return 0 ;;
    *) return 1 ;;
  esac
}

wants_live() {
  case ",$BENCH_SUITES," in
    *,live,*) return 0 ;;
    *) return 1 ;;
  esac
}

# Subshell: a chave do Gemini só existe aqui e no ambiente do harness (que a tira
# do ambiente dos orquestradores). Nunca entra em argv, no log nem no laço de upload,
# que já rodava antes de ela ser lida.
# Chamada numa lista ||, onde o set -e não vale: cada falha aqui é tratada à mão.
run_harness() (
  local seconds=$1
  local args=(
    --suites "$BENCH_SUITES"
    --engines "${BENCH_ENGINES:-mhl,langgraph}"
    --mhl "$MHL_DIR/mhl"
    --expect-mhl-version "${BENCH_RELEASE#v}"
    --official-list "$INPUTS/extensions.json"
    --extensions-dir "$BASE/ext"
    --provenance "$BASE/provenance.json"
    --source-commit "$BENCH_SOURCE_COMMIT"
    --work-dir "$BASE/work"
    --output-dir "$OUT"
    --memory cgroup
    --cgroup-root "$CGROUP_ROOT"
    --cpus-harness "$CPUS_HARNESS"
    --cpus-workload "$BENCH_CPUS_WORKLOAD"
    --order "$BENCH_ORDER"
    --order-seed "$BENCH_ORDER_SEED"
    --seed "$BENCH_SEED"
    --runs "$BENCH_RUNS"
    --scaling-reps "$BENCH_SCALING_REPS"
    --resume-reps "$BENCH_RESUME_REPS"
    --steps "$BENCH_STEPS"
    --warmup "$BENCH_WARMUP"
    --concurrency "${BENCH_CONCURRENCY:-1,4,16}"
    --concurrency-reps "${BENCH_CONCURRENCY_REPS:-2}"
    --concurrency-window "${BENCH_CONCURRENCY_WINDOW:-10}"
    --concurrency-warmup "${BENCH_CONCURRENCY_WARMUP:-3}"
    --archive "$BASE/massive-1.1.tar.gz"
  )
  local model=${BENCH_QUALITY_MODEL:-claude-haiku-5-5}
  args+=(--model "$model")
  if wants_quality; then
    args+=(--quality-cases "$BENCH_QUALITY_CASES")
  fi
  if wants_live; then
    args+=(--live-concurrency "${BENCH_LIVE_CONCURRENCY:-1,4,16}" --live-reps "${BENCH_LIVE_REPS:-2}"
      --live-window "${BENCH_LIVE_WINDOW:-20}" --live-warmup "${BENCH_LIVE_WARMUP:-3}")
  fi
  if wants_quality || wants_live; then
    args+=(--max-calls "$BENCH_MAX_CALLS")
  fi
  args+=(${BENCH_EXTRA_ARGS[@]+"${BENCH_EXTRA_ARGS[@]}"})
  log "benchmark.py ${args[*]}"
  if { wants_quality || wants_live; } && [[ $model == gemini-* ]]; then
    GEMINI_API_KEY=$(aws ssm get-parameter --name /mhl-bench/gemini-api-key \
      --with-decryption --query Parameter.Value --output text) ||
      die "não consegui ler /mhl-bench/gemini-api-key no SSM Parameter Store"
    [ -n "$GEMINI_API_KEY" ] && [ "$GEMINI_API_KEY" != None ] ||
      die "/mhl-bench/gemini-api-key está vazio"
    export GEMINI_API_KEY
  fi
  cd "$SRC/benchmark" || die "não achei $SRC/benchmark"
  # SIGINT faz o harness gravar o relatório parcial; SIGKILL 5 min depois se não sair.
  exec timeout --signal=INT --kill-after=5m "${seconds}s" .venv/bin/python benchmark.py "${args[@]}"
)

# --- principal ---------------------------------------------------------------------------

mkdir -p "$BASE"
# noclobber torna a criação do marcador atômica: um segundo disparo não refaz nada
# (nem mexe no status ou no desligamento da execução que já aconteceu).
if ! (set -o noclobber; date -u +%FT%TZ >"$BASE/.bootstrap-started") 2>/dev/null; then
  log "o bootstrap já rodou nesta instância (início: $(cat "$BASE/.bootstrap-started")); nada a fazer"
  exit 0
fi
trap finish EXIT
trap 'log "falhou na linha $LINENO (exit $?): $BASH_COMMAND"' ERR
trap 'exit 143' TERM
trap 'exit 130' INT

log "início ($BENCH_S3)"
detect_arch
check_cgroup
fast_cgroup_moves
load_inputs
write_status RUNNING "detail=preparando a máquina" "run_id=$BENCH_RUN_ID" "arch=$BENCH_ARCH"
start_uploader
quiet_system
install_packages
install_uv
install_python
install_mhl
install_dotnet
write_provenance
mkdir -p "$BASE/ext" "$BASE/work" "$OUT"

# O watchdog do user-data desliga a máquina BENCH_MAX_MINUTES depois do boot;
# /proc/uptime diz quanto disso já passou.
uptime_s=$(cut -d. -f1 /proc/uptime)
budget=$((BENCH_MAX_MINUTES * 60 - uptime_s - MARGIN_MINUTES * 60))
[ "$budget" -ge 300 ] ||
  die "sobram só ${budget}s para o harness antes do watchdog; aumente --max-minutes"
log "harness com até $((budget / 60)) min; o watchdog desliga a máquina em $(((BENCH_MAX_MINUTES * 60 - uptime_s) / 60)) min"
write_status RUNNING "detail=harness em execução" "run_id=$BENCH_RUN_ID" "arch=$BENCH_ARCH"

# Numa lista ||, a saída não-zero não dispara o trap ERR nem o set -e.
HARNESS_RC=0
run_harness "$budget" || HARNESS_RC=$?

case $HARNESS_RC in
  0)
    STATE=DONE
    DETAIL="harness concluído"
    ;;
  124 | 130)
    # 124: o timeout mandou SIGINT; 130: outro SIGINT. O harness grava o relatório
    # com as execuções concluídas antes de sair.
    if [ -f "$OUT/report.html" ]; then
      STATE=DONE
      DETAIL="parcial: harness interrompido (exit $HARNESS_RC); o relatório usa as execuções concluídas"
    else
      DETAIL="harness interrompido (exit $HARNESS_RC) sem gravar relatório"
      exit 1
    fi
    ;;
  *)
    DETAIL="harness falhou (exit $HARNESS_RC)"
    exit 1
    ;;
esac
log "$DETAIL"
exit 0

#!/usr/bin/env bash
# Apaga na AWS o que o run.sh criou. Nada é apagado sem uma opção explícita, e cada
# passo destrutivo pede confirmação, salvo com --yes. A chave do Gemini só sai com
# --param, que o --all não inclui. Veja benchmark/aws/README.md.
#
# Escrito para o bash 3.2 do macOS.
set -euo pipefail
export AWS_PAGER=""

usage() {
  cat <<'EOF'
Uso: benchmark/aws/cleanup.sh [opções]

  --instances      encerra as instâncias Project=mhl-bench que ainda não terminaram
  --sg             apaga o security group mhl-bench-egress-only da VPC padrão
  --iam            apaga a role e o instance profile mhl-bench-<região>
  --prefix ID|all  apaga s3://<bucket>/mhl-bench/<ID>/ (all: todo o mhl-bench/)
  --bucket         apaga o bucket mhl-bench-<conta>-<região>, se já estiver vazio
  --all            --instances --sg --iam --prefix all --bucket (não inclui --param)
  --param          apaga a chave do Gemini (/mhl-bench/gemini-api-key) no SSM
  --region R       região (padrão: AWS_REGION, AWS_DEFAULT_REGION, aws configure, sa-east-1)
  --yes            não pede confirmação
  -h, --help       esta ajuda
EOF
}

PROJECT=mhl-bench
PREFIX=mhl-bench
SG_NAME=mhl-bench-egress-only
PARAM_NAME=/mhl-bench/gemini-api-key

info() { printf 'cleanup.sh: %s\n' "$*" >&2; }
warn() { printf 'cleanup.sh: aviso: %s\n' "$*" >&2; }
die() {
  printf 'cleanup.sh: erro: %s\n' "$*" >&2
  exit 1
}
need_value() { [ $# -ge 2 ] && [ -n "$2" ] || die "$1 precisa de um valor"; }
aws() { command aws --region "$REGION" "$@"; }

# probe <texto de "não existe"> <args do aws…>: 0 se existe, 1 se não existe,
# encerra o script para qualquer outro erro.
probe() {
  local missing=$1 err
  shift
  if err=$(aws "$@" 2>&1 >/dev/null); then return 0; fi
  case $err in *"$missing"*) return 1 ;; esac
  die "aws $1 $2 falhou: $err"
}

confirm() {
  local answer=""
  [ "$YES" = 0 ] || return 0
  printf 'cleanup.sh: %s [s/N] ' "$1" >&2
  read -r answer 2>/dev/null </dev/tty || answer=""
  case $answer in
    s | S | sim | y | Y | yes) return 0 ;;
    *)
      info "pulado"
      return 1
      ;;
  esac
}

DO_INSTANCES=0 DO_SG=0 DO_IAM=0 DO_BUCKET=0 DO_PARAM=0 PREFIX_ARG="" REGION_OPT="" YES=0
while [ $# -gt 0 ]; do
  case $1 in
    --instances) DO_INSTANCES=1; shift ;;
    --sg) DO_SG=1; shift ;;
    --iam) DO_IAM=1; shift ;;
    --prefix) need_value "$@"; PREFIX_ARG=$2; shift 2 ;;
    --bucket) DO_BUCKET=1; shift ;;
    --all) DO_INSTANCES=1 DO_SG=1 DO_IAM=1 DO_BUCKET=1 PREFIX_ARG=all; shift ;;
    --param) DO_PARAM=1; shift ;;
    --region) need_value "$@"; REGION_OPT=$2; shift 2 ;;
    --yes) YES=1; shift ;;
    -h | --help) usage; exit 0 ;;
    *) die "opção desconhecida: $1 (veja --help)" ;;
  esac
done
[ $((DO_INSTANCES + DO_SG + DO_IAM + DO_BUCKET + DO_PARAM)) -gt 0 ] || [ -n "$PREFIX_ARG" ] ||
  { usage >&2; exit 2; }
case $PREFIX_ARG in
  '' | all) ;;
  *) [[ $PREFIX_ARG =~ ^[0-9A-Za-z._-]+$ ]] || die "--prefix inválido: $PREFIX_ARG" ;;
esac

command -v aws >/dev/null 2>&1 || die "falta o AWS CLI v2"
REGION=${REGION_OPT:-${AWS_REGION:-${AWS_DEFAULT_REGION:-}}}
[ -n "$REGION" ] || REGION=$(command aws configure get region 2>/dev/null || true)
REGION=${REGION:-sa-east-1}
ACCOUNT=$(aws sts get-caller-identity --query Account --output text) ||
  die "sem credenciais AWS válidas (aws sts get-caller-identity falhou)"
BUCKET=mhl-bench-$ACCOUNT-$REGION
ROLE=mhl-bench-$REGION
info "região $REGION"

active_instances() { # id, estado, RunId e Arch das instâncias que não terminaram
  aws ec2 describe-instances --output text \
    --filters "Name=tag:Project,Values=$PROJECT" \
    "Name=instance-state-name,Values=pending,running,stopping,stopped,shutting-down" \
    --query 'Reservations[].Instances[].[InstanceId,State.Name,Tags[?Key==`RunId`]|[0].Value,Tags[?Key==`Arch`]|[0].Value]'
}

bucket_exists() {
  probe 404 s3api head-bucket --bucket "$BUCKET" --expected-bucket-owner "$ACCOUNT"
}

do_instances() {
  local rows id ids=()
  rows=$(active_instances)
  if [ -z "$rows" ]; then
    info "nenhuma instância $PROJECT ativa"
    return 0
  fi
  printf '%s\n' "$rows" >&2
  while read -r id _; do
    if [ -n "$id" ]; then ids+=("$id"); fi
  done <<EOF
$rows
EOF
  confirm "encerrar essas ${#ids[@]} instância(s)?" || return 0
  aws ec2 terminate-instances --instance-ids "${ids[@]}" >/dev/null
  info "aguardando terminarem (o volume é apagado junto) …"
  aws ec2 wait instance-terminated --instance-ids "${ids[@]}" ||
    warn "ainda não terminaram; confira de novo em alguns minutos"
}

do_sg() {
  local vpc sg enis
  vpc=$(aws ec2 describe-vpcs --filters Name=is-default,Values=true --query 'Vpcs[0].VpcId' --output text)
  if [ -z "$vpc" ] || [ "$vpc" = None ]; then
    info "sem VPC padrão em $REGION: nada a fazer no security group"
    return 0
  fi
  sg=$(aws ec2 describe-security-groups --filters "Name=vpc-id,Values=$vpc" "Name=group-name,Values=$SG_NAME" \
    --query 'SecurityGroups[0].GroupId' --output text)
  if [ -z "$sg" ] || [ "$sg" = None ]; then
    info "o security group $SG_NAME não existe"
    return 0
  fi
  enis=$(aws ec2 describe-network-interfaces --filters "Name=group-id,Values=$sg" \
    --query 'length(NetworkInterfaces)' --output text)
  if [ "$enis" != 0 ]; then
    warn "$SG_NAME ($sg) ainda está em $enis interface(s) de rede; rode de novo quando as instâncias terminarem"
    return 0
  fi
  confirm "apagar o security group $SG_NAME ($sg)?" || return 0
  aws ec2 delete-security-group --group-id "$sg"
  info "security group apagado"
}

do_iam() {
  local has_profile=0 has_role=0 name arn
  if [ -n "$(active_instances)" ]; then
    warn "há instâncias $PROJECT ativas usando a role; encerre-as antes (--instances)"
    return 0
  fi
  if probe NoSuchEntity iam get-instance-profile --instance-profile-name "$ROLE"; then has_profile=1; fi
  if probe NoSuchEntity iam get-role --role-name "$ROLE"; then has_role=1; fi
  if [ "$has_profile" = 0 ] && [ "$has_role" = 0 ]; then
    info "a role e o instance profile $ROLE não existem"
    return 0
  fi
  confirm "apagar a role e o instance profile $ROLE (com as policies dela)?" || return 0
  if [ "$has_profile" = 1 ]; then
    for name in $(aws iam get-instance-profile --instance-profile-name "$ROLE" \
      --query 'InstanceProfile.Roles[].RoleName' --output text); do
      aws iam remove-role-from-instance-profile --instance-profile-name "$ROLE" --role-name "$name"
    done
    aws iam delete-instance-profile --instance-profile-name "$ROLE"
  fi
  if [ "$has_role" = 1 ]; then
    for name in $(aws iam list-role-policies --role-name "$ROLE" --query PolicyNames --output text); do
      aws iam delete-role-policy --role-name "$ROLE" --policy-name "$name"
    done
    # Inclui a AmazonSSMManagedInstanceCore, se ela foi anexada como alternativa (README).
    for arn in $(aws iam list-attached-role-policies --role-name "$ROLE" \
      --query 'AttachedPolicies[].PolicyArn' --output text); do
      aws iam detach-role-policy --role-name "$ROLE" --policy-arn "$arn"
    done
    aws iam delete-role --role-name "$ROLE"
  fi
  info "role e instance profile apagados"
}

do_prefix() {
  local target count
  if ! bucket_exists; then
    info "o bucket $BUCKET não existe"
    return 0
  fi
  if [ "$PREFIX_ARG" = all ]; then
    target=s3://$BUCKET/$PREFIX/
  else
    target=s3://$BUCKET/$PREFIX/$PREFIX_ARG/
  fi
  count=$( (aws s3 ls --recursive "$target" 2>/dev/null || true) | wc -l | tr -d ' ')
  if [ "$count" = 0 ]; then
    info "nada em $target"
    return 0
  fi
  confirm "apagar $count objeto(s) em $target?" || return 0
  aws s3 rm --recursive --only-show-errors "$target"
  info "apagado: $target"
}

do_bucket() {
  local first
  if ! bucket_exists; then
    info "o bucket $BUCKET não existe"
    return 0
  fi
  first=$( (aws s3 ls --recursive "s3://$BUCKET/" 2>/dev/null || true) | head -n 1)
  if [ -n "$first" ]; then
    warn "o bucket $BUCKET ainda tem objetos (apague-os com --prefix all); não apago"
    return 0
  fi
  confirm "apagar o bucket vazio $BUCKET?" || return 0
  aws s3api delete-bucket --bucket "$BUCKET" --expected-bucket-owner "$ACCOUNT"
  info "bucket apagado"
}

do_param() {
  local found
  found=$(aws ssm describe-parameters --parameter-filters "Key=Name,Values=$PARAM_NAME" \
    --query 'length(Parameters)' --output text)
  if [ "$found" != 1 ]; then
    info "o parâmetro $PARAM_NAME não existe"
    return 0
  fi
  confirm "apagar a chave do Gemini em $PARAM_NAME?" || return 0
  aws ssm delete-parameter --name "$PARAM_NAME"
  info "parâmetro apagado; revogue também a chave no Google AI Studio"
}

# A ordem importa: o security group e a role só saem depois das instâncias, e o
# bucket só depois dos objetos.
if [ "$DO_INSTANCES" = 1 ]; then do_instances; fi
if [ "$DO_SG" = 1 ]; then do_sg; fi
if [ "$DO_IAM" = 1 ]; then do_iam; fi
if [ -n "$PREFIX_ARG" ]; then do_prefix; fi
if [ "$DO_BUCKET" = 1 ]; then do_bucket; fi
if [ "$DO_PARAM" = 1 ]; then do_param; fi

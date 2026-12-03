#!/usr/bin/env bash
# Deploy the staging portal end to end: the images, the Cloud Run revisions and the
# site (scripts/deploy-portal.sh), then the services Terraform at the same tag, so
# its next apply does not put the previous images back.
#
# Usage: scripts/deploy-staging.sh [--tfvars <path>] [--seed-operations <address>]
#                                  [--plan-only]
#
#   --tfvars <path>      the services root's variable file (default:
#                        ~/fugaro-staging-services.tfvars).
#   --seed-operations <address>
#                        passed to deploy-portal.sh: seed the operations
#                        organisation once per installation.
#   --plan-only          deploy, then plan and stop; the apply is yours.
#
# OWNER-RUN, from a clean checkout of main. The Terraform step applies only a plan
# that adds and destroys nothing (images and settings, in place); any other plan is
# printed and left for you.
set -euo pipefail

PROJECT=fugaro-staging
REGION=us-east5
REGISTRY=$REGION-docker.pkg.dev/$PROJECT/fugaro-portal

usage() {
  awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "$0"
}

die() {
  echo "deploy-staging: $*" >&2
  exit 1
}

for name in CLAUDECODE CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_REMOTE CURSOR_AGENT AI_AGENT; do
  [[ -z ${!name:-} ]] || die "refusing to run in a coding agent's session ($name is set): deploy from your own shell."
done

tfvars=$HOME/fugaro-staging-services.tfvars
seed_address=
plan_only=false
while [[ $# -gt 0 ]]; do
  case $1 in
    --tfvars)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "--tfvars needs a path"
      tfvars=$2
      shift 2
      ;;
    --seed-operations)
      [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "--seed-operations needs the address to invite"
      seed_address=$2
      shift 2
      ;;
    --plan-only)
      plan_only=true
      shift
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      usage >&2
      die "unknown argument: $1"
      ;;
  esac
done

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$root"

for tool in terraform git; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is not installed or not on PATH"
done
[[ -f $tfvars ]] || die "the variable file is missing: $tfvars (--tfvars)"
[[ $(git rev-parse --abbrev-ref HEAD) == main ]] || die "not on main"
[[ -z $(git status --porcelain) ]] || die "the working tree has uncommitted changes"

tag=$(git rev-parse --short HEAD)
api_image=$REGISTRY/fugaro-portal-api:$tag
minter_image=$REGISTRY/fugaro-key-minter:$tag

deploy=(scripts/deploy-portal.sh --project "$PROJECT")
[[ -z $seed_address ]] || deploy+=(--seed-operations "$seed_address")
echo "deploy-staging: deploying $tag"
"${deploy[@]}"

# The plan lives outside the tree: deploy-portal.sh refuses a dirty one.
plan=$(mktemp "${TMPDIR:-/tmp}/fugaro-staging.XXXXXX")
trap 'rm -f "$plan" "$plan.txt"' EXIT
tf=(terraform -chdir=ee/keyservice/terraform/services)

echo "deploy-staging: planning the services root at $tag"
"${tf[@]}" plan -input=false -no-color -var-file="$tfvars" \
  -var "api_image=$api_image" -var "minter_image=$minter_image" -out="$plan" | tee "$plan.txt"

summary=$(grep -E '^Plan:|^No changes' "$plan.txt" || true)
if [[ $plan_only == true ]]; then
  echo "deploy-staging: --plan-only: $summary"
  exit 0
fi
if [[ $summary == No\ changes* ]]; then
  echo "deploy-staging: done, nothing to apply"
  exit 0
fi
if [[ $summary != "Plan: 0 to add, "*", 0 to destroy." ]]; then
  die "$summary Not applied: this plan is more than an image change. Run it by hand: terraform -chdir=ee/keyservice/terraform/services plan -var-file=$tfvars -var api_image=$api_image -var minter_image=$minter_image"
fi

echo "deploy-staging: applying: $summary"
"${tf[@]}" apply -input=false "$plan"
echo "deploy-staging: done: $PROJECT runs $tag"

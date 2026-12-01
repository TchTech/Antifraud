#!/usr/bin/env bash
# Run from the repository root. The target is the team's backend SSH alias.
set -euo pipefail
revision=$(git rev-parse --verify "${1:?usage: deploy-stand.sh REV [SSH_HOST]}^{commit}")
tooling=$(git rev-parse --verify "${DEPLOY_REF:-HEAD}^{commit}")
git cat-file -e "$tooling:deploy/refresh.sql"
host=${2:-ib-antifraud-backend}
ssh_opts=()
if [[ -n ${STAND_SSH_CONFIG:-} ]]; then ssh_opts+=(-F "$STAND_SSH_CONFIG"); fi
connect() { ssh ${ssh_opts[@]+"${ssh_opts[@]}"} "$@"; }

# Each invocation uploads its own immutable source snapshot.
stage=$(connect "$host" 'umask 077; mkdir -p "$HOME/alexander/antifraud/runs" && mktemp -d "$HOME/alexander/antifraud/runs/deploy.XXXXXXXX"')
[[ "$stage" =~ ^/home/antifraud/alexander/antifraud/runs/deploy\.[A-Za-z0-9]+$ ]]
printf 'Deployment %s, application %s\n' "$stage" "$revision"
git archive "$revision" Dockerfile .dockerignore go.mod go.sum cmd internal db scripts docs/load | connect "$host" "mkdir '$stage/source' && tar -xf - -C '$stage/source'"
git archive "$tooling" deploy/compose.yaml deploy/activate.sh deploy/refresh.sql | connect "$host" "tar -xf - -C '$stage'"
connect -t "$host" "sudo bash '$stage/deploy/activate.sh' '$stage' '$revision' '$tooling'"

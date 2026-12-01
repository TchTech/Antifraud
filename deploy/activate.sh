#!/usr/bin/env bash
set -euo pipefail
stage=${1:?}
revision=${2:?}
[[ $(hostname -s) == antifraud-backend && "$revision" =~ ^[0-9a-f]{40}$ ]]
export STAND_DIR=/home/antifraud/alexander/antifraud
export STAND_IMAGE="antifraud-stand:$revision"
STAND_UID=$(stat -c %u "$STAND_DIR/postgres.crt")
STAND_GID=$(stat -c %g "$STAND_DIR/postgres.crt")
export STAND_UID STAND_GID
exec 9>"$STAND_DIR/deploy.lock"
flock -n 9 || { echo 'Another deployment is running' >&2; exit 1; }
exec > >(tee "$stage/deploy.log") 2>&1
date -u
echo "Deploying $STAND_IMAGE"
password() {
  awk -F: -v role="$1" '$1=="antifraud-postgresql" && $2=="5432" && $3=="antifraud" && $4==role {print $5}' "$STAND_DIR/postgres.pgpass"
}
APP_PASSWORD=$(password antifraud_app)
MIGRATION_PASSWORD=$(password antifraud_migrate)
export APP_PASSWORD MIGRATION_PASSWORD
compose=(docker compose -f "$stage/deploy/compose.yaml")
docker build --label "org.opencontainers.image.revision=$revision" -t "$STAND_IMAGE" "$stage/source"
docker image inspect --format 'Image {{.Id}}' "$STAND_IMAGE"
"${compose[@]}" run --rm --no-deps migrate
"${compose[@]}" up -d --wait --wait-timeout 90
"${compose[@]}" ps
python3 "$stage/source/scripts/demo.py" --url http://127.0.0.1:18080
printf '%s\n' "$revision" > "$STAND_DIR/last-verified.new"
mv "$STAND_DIR/last-verified.new" "$STAND_DIR/last-verified"
echo "Verified $revision"

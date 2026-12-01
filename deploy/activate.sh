#!/usr/bin/env bash
set -euo pipefail
stage=${1:?}
revision=${2:?}
tooling=${3:?}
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
echo "Deploying $STAND_IMAGE with tooling $tooling"
export PASS_DIR=/etc/antifraud-stand/pgpass
install -d -m 0700 "$PASS_DIR"
for role in app migrate; do
  tmp=$(mktemp "$PASS_DIR/.pgpass.XXXXXXXX")
  awk -F: -v role="antifraud_$role" '$1=="antifraud-postgresql" && $2=="5432" && $3=="antifraud" && $4==role && length($5)>0 {print; n++} END {exit n!=1}' "$STAND_DIR/postgres.pgpass" > "$tmp" || { unlink "$tmp"; exit 1; }
  chown "$STAND_UID:$STAND_GID" "$tmp"
  mv -f "$tmp" "$PASS_DIR/$role"
done
compose=(docker compose -f "$stage/deploy/compose.yaml")
docker build --label "org.opencontainers.image.revision=$revision" -t "$STAND_IMAGE" "$stage/source"
docker image inspect --format 'Image {{.Id}}' "$STAND_IMAGE"
"${compose[@]}" run --rm --no-deps migrate
"${compose[@]}" run --rm --no-deps network-collector /app/network-collector -once
PGPASSFILE="$PASS_DIR/app" psql -XwqAt -v ON_ERROR_STOP=1 \
  "host=antifraud-postgresql hostaddr=192.168.100.21 dbname=antifraud user=antifraud_app sslmode=verify-full sslrootcert=$STAND_DIR/postgres.crt" \
  -f "$stage/deploy/refresh.sql" > "$stage/fixtures.json"
if [[ $(cat "$stage/fixtures.json") != '[]' ]]; then
  "${compose[@]}" run -T --rm --no-deps network-collector /app/network-collector -file /dev/stdin < "$stage/fixtures.json"
fi
if "${compose[@]}" up -d --wait --wait-timeout 90 && python3 "$stage/source/scripts/demo.py" --url http://127.0.0.1:18080; then
  docker image inspect --format '{{.Id}}' "$STAND_IMAGE" > "$stage/image-id"
  printf '%s\n' "$stage" > "$STAND_DIR/last-verified-run.new"
  mv "$STAND_DIR/last-verified-run.new" "$STAND_DIR/last-verified-run"
else
  if [[ -s "$STAND_DIR/last-verified-run" ]]; then
    prev=$(cat "$STAND_DIR/last-verified-run")
    if diff -qr "$prev/source/db/migrations" "$stage/source/db/migrations"; then
      export STAND_IMAGE=$(cat "$prev/image-id")
      docker compose -f "$prev/deploy/compose.yaml" up -d --wait --wait-timeout 90
      python3 "$prev/source/scripts/demo.py" --url http://127.0.0.1:18080
      echo "Restored verified run $prev"
    else
      echo 'Migration files differ; check schema compatibility before recovery' >&2
    fi
  fi
  exit 1
fi
printf '%s\n' "$revision" > "$STAND_DIR/last-verified.new"
mv "$STAND_DIR/last-verified.new" "$STAND_DIR/last-verified"
echo "Verified $revision"

#!/usr/bin/env bash
# Run with Docker access on the team's backend; never activates the shared stand.
set -euo pipefail
[[ $(hostname -s) == antifraud-backend ]] || { echo 'Run on antifraud-backend' >&2; exit 1; }
base=$(git rev-parse --verify "${1:?usage: measure-isolated-stand.sh BASE_SHA}^{commit}")
candidate=$(git rev-parse HEAD)
git diff --quiet -- cmd internal db go.mod go.sum scripts/load.py || { echo 'Commit runtime changes first' >&2; exit 1; }
root=${ISOLATED_RESULTS_ROOT:-/home/antifraud/codex-e2e-20261201/benchmark}
[[ "$root" == /home/antifraud/codex-e2e-20261201/* && ! -e "$root" ]] || { echo 'Use a fresh task-owned results directory' >&2; exit 1; }
mkdir -p "$root"/{baseline,candidate,bin-base,bin-candidate,results}
git archive "$base" | tar -xf - -C "$root/baseline"
git archive "$candidate" | tar -xf - -C "$root/candidate"
runner=golang:1.26.11-bookworm@sha256:dc40a13b61304647ed7e5d581d246b86413dfc29d63c6d018310feb93cd98fc0
runtime=debian:bookworm-slim@sha256:734a72b3d6142a71993b4bc580ca01d8ca687f77a2c422d96a961d3376b179bc
network=codex-e2e-20261201
postgres=codex-e2e-20261201-postgres
[[ $(docker inspect --format '{{index .Config.Labels "owner"}}' "$postgres") == codex-e2e-20261201 ]]
docker inspect "$postgres" --format '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}' > "$root/results/postgres-limits.txt"
cp "$root/candidate/docs/load/gateway-profile.json" "$root/results/profile.json"
lscpu --json > "$root/results/cpu.json"
free -b > "$root/results/memory.txt"
docker exec "$postgres" psql -U demo -d antifraud_test -Atc 'select version(); show shared_buffers; show max_connections; show fsync; show synchronous_commit;' > "$root/results/postgres-settings.txt"
printf 'baseline=%s\ncandidate=%s\ngo_image=%s\nruntime_image=%s\ngenerator_host=backend\npostgres_host=backend-isolated-container\n' "$base" "$candidate" "$runner" "$runtime" > "$root/results/manifest.txt"
for variant in base candidate; do
 source="$root/$variant"
 [[ "$variant" == base ]] && source="$root/baseline"
 docker run --rm --cpus=2 --memory=2g -e GOMAXPROCS=2 -e CGO_ENABLED=0 -v "$source:/src:ro" -v "$root/bin-$variant:/out" -v codex-e2e-20261201-gomod:/go/pkg/mod -v codex-e2e-20261201-gocache:/root/.cache/go-build -w /src "$runner" bash -c 'go build -buildvcs=false -o /out/risk ./cmd/risk && go build -buildvcs=false -o /out/gateway ./cmd/gateway && go build -buildvcs=false -o /out/network-collector ./cmd/network-collector'
done
cleanup() {
 for name in codex-bench-gateway codex-bench-risk; do
  if docker container inspect "$name" >/dev/null 2>&1; then
   [[ $(docker inspect --format '{{index .Config.Labels "owner"}}' "$name") == codex-e2e-20261201 ]] || return 1
   docker rm -f "$name" >/dev/null
  fi
 done
}
trap cleanup EXIT
run_id=$(date +%s)
failed=0
for repeat in 1 2 3; do
 for variant in base candidate; do
  revision=$candidate
  source="$root/candidate"
  [[ "$variant" == base ]] && revision=$base && source="$root/baseline"
  database="codex_load_${run_id}_${variant}_${repeat}"
  directory="$root/results/$variant-$repeat"
  mkdir "$directory"
  docker exec "$postgres" psql -U demo -d antifraud_test -v ON_ERROR_STOP=1 -c "CREATE DATABASE $database"
  db="postgres://demo:synthetic-local-only@postgres:5432/$database?sslmode=disable"
  common=(--rm --network "$network" --cpus=1 --memory=512m --label owner=codex-e2e-20261201 -e GOMAXPROCS=1 -e "DATABASE_URL=$db" -v "$root/bin-$variant:/candidate:ro" -v "$source/db/migrations:/app/db/migrations:ro" -w /app)
  docker run "${common[@]}" "$runtime" /candidate/risk -migrate up > "$directory/migrate.log" 2>&1
  docker run "${common[@]}" "$runtime" /candidate/network-collector -once > "$directory/collector.log" 2>&1
  docker run -d "${common[@]}" --name codex-bench-risk --network-alias codex-bench-risk -e LISTEN_ADDR=0.0.0.0:8081 "$runtime" /candidate/risk > /dev/null
  docker run -d --rm --name codex-bench-gateway --label owner=codex-e2e-20261201 --network "$network" --cpus=1 --memory=256m -e GOMAXPROCS=1 -e RISK_URL=http://codex-bench-risk:8081 -e LISTEN_ADDR=0.0.0.0:8080 -v "$root/bin-$variant:/candidate:ro" -p 127.0.0.1:18091:8080 "$runtime" /candidate/gateway > /dev/null
  for i in $(seq 1 30); do
   if curl -fsS --max-time 2 http://127.0.0.1:18091/readyz >/dev/null; then break; fi
   sleep 1
  done
  curl -fsS --max-time 2 http://127.0.0.1:18091/readyz >/dev/null
  status=0
  python3 "$root/candidate/scripts/load.py" --port 18091 --profile "$root/results/profile.json" --server-ref "$revision" --output "$directory" --check || status=$?
  printf '%s\n' "$status" > "$directory/load-exit-status"
  [[ "$status" == 0 ]] || failed=1
  docker logs codex-bench-risk > "$directory/risk.log" 2>&1
  docker logs codex-bench-gateway > "$directory/gateway.log" 2>&1
  docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' codex-bench-risk codex-bench-gateway "$postgres" > "$directory/resources-after.txt"
  if [[ "$repeat" == 3 ]]; then
   docker exec "$postgres" psql -U demo -d "$database" -v ON_ERROR_STOP=1 -c "INSERT INTO audit_event(account_id,operation_id,action,details) SELECT 'demo-clean','','large-history',jsonb_build_object('padding',repeat('x',4096)) FROM generate_series(1,800)" > /dev/null
   python3 - "$directory" <<'PY'
import json,sys,time,urllib.request,urllib.error
from pathlib import Path
rows=[]
for path in ['/readyz','/v1/state/demo-clean']:
    start=time.perf_counter()
    try:
        response=urllib.request.urlopen('http://127.0.0.1:18091'+path,timeout=5)
    except urllib.error.HTTPError as error:
        response=error
    with response:
        body=response.read(); status=response.status
    rows.append(dict(path=path,status=status,bytes=len(body),elapsed_ms=(time.perf_counter()-start)*1000))
Path(sys.argv[1],'large-history.json').write_text(json.dumps(rows,indent=2)+'\n')
print(rows)
PY
  fi
  cleanup
 done
done
echo "Evidence: $root/results"
exit "$failed"

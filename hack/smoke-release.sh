#!/usr/bin/env bash
set -euo pipefail

launcher=${1:?Pass the path to inference-lab}
log_dir=$(mktemp -d)
pid=
export NO_PROXY=127.0.0.1,localhost
export no_proxy=$NO_PROXY

cleanup() {
  if [[ -n $pid ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  cat "$log_dir"/*.log 2>/dev/null || true
}
trap cleanup EXIT

start_lab() {
  local log=$1
  "$launcher" up --port 18081 >"$log" 2>&1 &
  pid=$!
  for ((attempt = 0; attempt < 540; attempt++)); do
    if grep -q 'Playground ready' "$log"; then
      return
    fi
    kill -0 "$pid" || return 1
    sleep 5
  done
  return 1
}

api=http://127.0.0.1:18081
start_lab "$log_dir/first.log"
report=$(curl --fail-with-body --silent --show-error --max-time 120 \
  -H 'Content-Type: application/json' \
  --data '{"model":"qwen-demo","prompt":"Say hello.","requests":1,"concurrency":1,"maxTokens":16}' \
  "$api/api/admin/benchmarks")
run_id=$(jq -er 'select(.successes == 1) | .id' <<<"$report")
artifact_key=$(curl -fsS "$api/api/admin/models" | jq -er '.[] | select(.model.id == "qwen-demo" and .artifactStatus == "READY") | [.artifact.startedAt, .artifact.sha256, .artifact.job] | join("/")')
kill "$pid"
wait "$pid"
pid=
"$launcher" stop

start_lab "$log_dir/restart.log"
curl -fsS "$api/api/admin/benchmarks" | jq -e --arg id "$run_id" 'any(.[]; .id == $id)'
restarted_key=$(curl -fsS "$api/api/admin/models" | jq -er '.[] | select(.model.id == "qwen-demo" and .artifactStatus == "READY") | [.artifact.startedAt, .artifact.sha256, .artifact.job] | join("/")')
[[ "$artifact_key" == "$restarted_key" ]]

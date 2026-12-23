#!/usr/bin/env bash
set -euo pipefail

launcher=${1:?Usage: smoke-release.sh PATH_TO_LAUNCHER}
port=${SMOKE_PORT:-8081}
base_url="http://127.0.0.1:$port"
cluster=inference-lab-local
existing=$(docker ps -a --filter "label=io.x-k8s.kind.cluster=$cluster" --format '{{.Names}}')
if [[ -n $existing ]]; then
  echo "Smoke test requires a fresh $cluster cluster" >&2
  exit 1
fi

scratch=$(mktemp -d)
export XDG_CONFIG_HOME="$scratch/config"
launcher_pid=

stop_forward() {
  if [[ -n $launcher_pid ]]; then
    kill -TERM "$launcher_pid" 2>/dev/null || true
    wait "$launcher_pid" || true
    launcher_pid=
  fi
}

cleanup() {
  local status=$?
  stop_forward
  if (( status != 0 )); then
    cat "$scratch/launcher.log" >&2
    "$launcher" status >&2 || true
  fi
  "$launcher" reset --yes || true
  rm -rf "$scratch"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

start_launcher() {
  "$launcher" up --port "$port" >"$scratch/launcher.log" 2>&1 &
  launcher_pid=$!
  local deadline=$((SECONDS + 1500))
  until grep -Fxq "Playground ready at $base_url (Ctrl+C closes the port forward)" "$scratch/launcher.log"; do
    if ! kill -0 "$launcher_pid" 2>/dev/null || (( SECONDS >= deadline )); then
      echo 'Launcher failed to become ready' >&2
      return 1
    fi
    sleep 2
  done
}

api() {
  curl --fail-with-body --silent --show-error --max-time 120 "$@"
}

check_model() {
  api "$base_url/api/admin/models" | jq -er '.[] | select(.model.id == "qwen-demo" and .artifactStatus == "READY" and .status == "READY") | .model.id' >/dev/null
}

chat_payload='{"model":"qwen-demo","messages":[{"role":"user","content":"Say hello."}],"max_tokens":16,"stream":true}'

check_chat() {
  api --no-buffer -H "Authorization: Bearer $key" -H 'Content-Type: application/json' \
    --data "$chat_payload" "$base_url/v1/chat/completions" >"$scratch/chat.sse"
  local events
  events=$(sed -n 's/^data:[[:space:]]*//p' "$scratch/chat.sse" | tr -d '\r')
  [[ $(tail -n 1 <<<"$events") == '[DONE]' ]]
  sed '$d' <<<"$events" | jq -es 'any(.[] | .choices[]?; (.delta.content // "") != "")' >/dev/null
}

start_launcher
check_model
api "$base_url/api/admin/gateway/clients" | jq -e 'length == 0' >/dev/null

status=$(curl --silent --show-error --max-time 15 --output /dev/null --write-out '%{http_code}' \
  -H 'Content-Type: application/json' --data "$chat_payload" "$base_url/v1/chat/completions")
[[ $status == 401 ]]

key=$(api -H 'Content-Type: application/json' --data '{"id":"release-smoke","models":["qwen-demo"],"requestsPerMinute":60,"estimatedTokensPerMinute":10000,"maxInputBytes":1024,"maxOutputTokens":16,"maxConcurrent":1,"timeoutSeconds":90}' \
  "$base_url/api/admin/gateway/clients" | jq -er '.apiKey | select(type == "string" and length > 0)')
check_chat

run_id=$(printf '%s' "$key" | jq -Rs '{model:"qwen-demo",route:"gateway",gatewayKey:.,requests:1,concurrency:1,maxTokens:16,prompt:"Say hello."}' |
  api -H 'Content-Type: application/json' --data-binary @- "$base_url/api/admin/benchmarks" |
  jq -er 'select(.successes == 1 and .errors == 0) | .id')

echo 'Fresh install returned an authenticated stream and saved a benchmark'
stop_forward
"$launcher" stop
start_launcher
check_model
api "$base_url/api/admin/gateway/clients" | jq -e 'map(.id) == ["release-smoke"]' >/dev/null
check_chat
api "$base_url/api/admin/benchmarks" | jq -e --arg id "$run_id" 'any(.[]; .id == $id and .successes == 1)' >/dev/null
echo 'Restart preserved the model, gateway client, and benchmark'

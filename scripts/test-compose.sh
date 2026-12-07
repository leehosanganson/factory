#!/usr/bin/env bash
# Disposable integration tests; never build, pull, or publish implicitly.
set -euo pipefail
mode=${1:-}
case "$mode" in persistence|schedule-retry|smoke|journey|schedule) ;; *) echo 'Usage: test-compose.sh persistence|schedule-retry|smoke|journey|schedule' >&2; exit 2;; esac
for tool in docker jq curl openssl git timeout; do command -v "$tool" >/dev/null; done
if [[ $mode != persistence ]]; then
  : "${FACTORY_TEST_PI_DIR:?Set a Pi directory containing auth.json and models.json}"
  : "${FACTORY_TEST_PROVIDER:?Set the provider ID}"
  : "${FACTORY_TEST_MODEL:?Set the model ID}"
  test -f "$FACTORY_TEST_PI_DIR/auth.json"
  test -f "$FACTORY_TEST_PI_DIR/models.json"
  echo 'Real-model test: provider charges apply; five-minute Worker limit per job (journey submits two jobs).'
fi
if [[ $mode != smoke ]]; then
  : "${FACTORY_TEST_BROWSER_SECCOMP:?Set the browser-compatible seccomp profile path}"
  test -f "$FACTORY_TEST_BROWSER_SECCOMP"
  persistence_spec=${FACTORY_TEST_PERSISTENCE_SPEC:-persistence-qa.spec.ts}
  case "$persistence_spec" in persistence-qa.spec.ts|persistence-uat.spec.ts|setup.spec.ts) ;; *) echo 'Select a supported persistence or setup spec' >&2; exit 2;; esac
  if [[ $persistence_spec == setup.spec.ts ]]; then
    [[ $mode == persistence ]] || exit 2
    case "${FACTORY_TEST_NEGATIVE_CREDENTIALS:-}" in absent|malformed) ;; *) echo 'Select absent or malformed synthetic credentials' >&2; exit 2;; esac
  fi
fi
if [[ $mode == schedule || $mode == schedule-retry ]]; then
  [[ ${FACTORY_TEST_LIVE_AUTHORIZATION:-} == approved ]] || { echo 'Schedule recovery requires live authorization' >&2; exit 2; }
fi
cd "$(dirname "$0")/.."
umask 077
root=$(mktemp -d /tmp/factory-compose-test.XXXXXXXX)
project="factory-test-$(openssl rand -hex 8)"
export FACTORY_RUNTIME_DIR=$root POSTGRES_PASSWORD=$(openssl rand -hex 32)
export POSTGRES_USER=factory POSTGRES_DB=factory
compose=(docker compose --env-file /dev/null -p "$project" -f "$PWD/docker-compose.yaml" -f "$root/overlay.yaml")
cleanup() {
  local result=$?
  trap - EXIT
  if [[ -n ${browser_pid:-} ]]; then
    kill -TERM "$browser_pid" 2>/dev/null || true
    wait "$browser_pid" 2>/dev/null || true
    browser_pid=
  fi
  # Application output may contain model output: retain it only in private evidence.
  if ! timeout 20 "${compose[@]}" logs --no-color --timestamps > "$root/application.log" 2>&1; then
    echo 'Could not collect application logs' >&2
    result=1
  fi
  if ! timeout 90 "${compose[@]}" down --volumes --timeout 10 > "$root/cleanup.log" 2>&1; then
    echo "Cleanup failed; inspect $root/cleanup.log" >&2
    result=1
  fi
  rm -f "$root/pi/auth.json" "$root/pi/models.json" "$root/curl.conf"
  for resource in container network volume; do
    local remaining
    if ! remaining=$(timeout 10 docker "$resource" ls -q --filter "label=com.docker.compose.project=$project"); then
      result=1
      continue
    fi
    if [[ -n $remaining ]]; then
      echo "Owned $resource remains: $project" >&2
      result=1
    fi
  done
  echo "Private test evidence: $root (exit $result)"
  exit "$result"
}
mkdir "$root"/{controller,worker,shared,setup,checkout,state,pi,input,handoff,evidence}
printf %s "$(openssl rand -hex 32)" > "$root/controller/api-key"
printf %s "$(openssl rand -hex 32)" > "$root/shared/remote-worker-secret"
printf %s "$(openssl rand -hex 32)" > "$root/setup/setup-token"
token=$(openssl rand -hex 32)
hash=$(printf %s "$token" | openssl dgst -sha256 | awk '{print $NF}')
jq -n --arg hash "$hash" '{version:1,principals:[{id:"local-operator",token_sha256:$hash}]}' > "$root/controller/operator-verifier.json"
printf 'header = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\n' "$token" > "$root/curl.conf"
unset token
jq --arg dsn "postgres://factory:$POSTGRES_PASSWORD@postgres:5432/factory?sslmode=disable" --arg mode "$mode" '.persistence.dsn=$dsn | if $mode == "schedule" then .limits.max_records=3 | .limits.queue_capacity=3 else . end' examples/compose/server.json > "$root/controller/server.json"
cp examples/compose/remote-worker.json "$root/worker/remote-worker.json"
printf 'draft\n' > "$root/checkout/label.txt"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
 git -C "$root/checkout" -c init.defaultBranch=main init -q
 git -C "$root/checkout" add label.txt
 git -C "$root/checkout" -c core.hooksPath=/dev/null -c user.name='Test Operator' -c user.email=test@example.invalid -c commit.gpgsign=false commit -qm 'Test fixture'
fixture_commit=$(git -C "$root/checkout" rev-parse HEAD)
jq -n --arg setup "$(cat "$root/setup/setup-token")" --arg password "$(openssl rand -hex 24)" '{setup:$setup,password:$password}' > "$root/input/account.json"
cat > "$root/overlay.yaml" <<EOF
services:
  postgres:
    image: ${FACTORY_TEST_POSTGRES_IMAGE:-postgres:18}
    restart: "no"
  controller:
    image: ${FACTORY_TEST_CONTROLLER_IMAGE:-factory-controller:local}
    user: "$(id -u):$(id -g)"
    restart: "no"
    ports: ["127.0.0.1::8080"]
  worker:
    image: ${FACTORY_TEST_WORKER_IMAGE:-factory-pi-worker:local}
    user: "$(id -u):$(id -g)"
    restart: "no"
  ui:
    image: ${FACTORY_TEST_UI_IMAGE:-factory-static-web:local}
    restart: "no"
    ports: !reset []
EOF
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM HUP
if [[ ${persistence_spec:-} == setup.spec.ts ]]; then
  jq -e '.require_pi_credentials == true' "$root/worker/remote-worker.json" >/dev/null
  if [[ $FACTORY_TEST_NEGATIVE_CREDENTIALS == malformed ]]; then
    printf 'not-json\n' > "$root/pi/auth.json"
    chmod 600 "$root/pi/auth.json"
  fi
fi
if [[ $mode != persistence ]]; then
  # Copy only after cleanup is armed; never mount the source credentials.
  cp "$FACTORY_TEST_PI_DIR/"{auth.json,models.json} "$root/pi/"
  chmod 600 "$root/pi/"{auth.json,models.json}
  jq -n --arg password "$(jq -r .password "$root/input/account.json")" '{services:{controller:{environment:{ADMIN_USERNAME:"test-operator",ADMIN_PASSWORD:$password}}}}' > "$root/account.json"
  compose+=(-f "$root/account.json")
fi
if [[ $mode != smoke ]]; then
  cat >> "$root/overlay.yaml" <<EOF
  browser:
    image: ${FACTORY_TEST_BROWSER_IMAGE:-factory-browser:local}
    profiles: [test]
    network_mode: service:ui
    user: "$(id -u):$(id -g)"
    init: true
    cap_drop: [ALL]
    security_opt:
      - no-new-privileges:true
      - seccomp=$FACTORY_TEST_BROWSER_SECCOMP
    read_only: true
    shm_size: 256m
    mem_limit: 1g
    pids_limit: 256
    tmpfs: ["/tmp:rw,nosuid,nodev,size=256m,mode=1777"]
    environment:
      HOME: /tmp/browser-home
      FACTORY_TEST_LIVE_AUTHORIZATION: ${FACTORY_TEST_LIVE_AUTHORIZATION:-}
      FACTORY_TEST_EVIDENCE: /evidence/\${FACTORY_PERSISTENCE_PHASE:-before}
      FACTORY_PERSISTENCE_PHASE: \${FACTORY_PERSISTENCE_PHASE:-before}
    volumes:
      - $root/input:/run/browser-input:ro
      - $root/handoff:/run/browser-state
      - $root/evidence:/evidence
      - $PWD/frontend/live/setup.spec.ts:/app/live/setup.spec.ts:ro
    command: [$([[ $mode == journey ]] && echo journey.spec.ts || echo "$persistence_spec")]
EOF
fi
if [[ $mode == persistence ]]; then
  cat > "$root/isolation.yaml" <<EOF
services:
  controller:
    ports: !reset []
networks:
  default:
    internal: true
EOF
  compose+=(-f "$root/isolation.yaml")
fi
runtime_receipt() {
  local phase=$1 service id network image_ref image_id
  : > "$root/runtime-$phase.jsonl"
  for service in postgres controller worker ui; do
    id=$(timeout 10 "${compose[@]}" ps -q "$service")
    [[ -n $id ]]
    timeout 10 docker inspect "$id" | jq -ce '.[0] | {id:.Id,image:.Image,reference:.Config.Image,service:.Config.Labels["com.docker.compose.service"],project:.Config.Labels["com.docker.compose.project"],ports:.HostConfig.PortBindings,networks:(.NetworkSettings.Networks|to_entries|map({name:.key,id:.value.NetworkID})),started:.State.StartedAt,running:.State.Running}' >> "$root/runtime-$phase.jsonl"
  done
  if [[ $mode == persistence ]]; then
    jq -se --arg project "$project" 'length==4 and all(.[]; .project==$project and .running and ((.ports // {})|length)==0 and (.networks|length)==1 and .networks[0].name==($project+"_default"))' "$root/runtime-$phase.jsonl" >/dev/null
    network=$(timeout 10 docker network inspect "${project}_default" --format '{{.Id}} {{.Internal}}')
    [[ $network == *' true' ]]
    printf '%s\n' "$network" > "$root/network-$phase.txt"
    while read -r image_ref image_id; do
      [[ $(timeout 10 docker image inspect "$image_ref" --format '{{.Id}}') == "$image_id" ]]
    done < <(jq -r '[.reference,.image]|@tsv' "$root/runtime-$phase.jsonl")
  fi
}
timeout 120 "${compose[@]}" up -d --no-build --pull never --wait --wait-timeout 90 > "$root/start.log" 2>&1
if [[ $mode == persistence ]]; then runtime_receipt before; fi
sql() { timeout 15 "${compose[@]}" exec -T postgres psql -X -v ON_ERROR_STOP=1 -U factory -d factory -Atc "$1"; }
counts='SELECT (SELECT count(*) FROM factory_jobs),(SELECT count(*) FROM factory_job_provider_attempts),(SELECT count(*) FROM factory_rest_attempt_history);'
sql "$counts" > "$root/db-before.txt"
[[ $(cat "$root/db-before.txt") == '0|0|0' ]]
if [[ $mode == persistence ]]; then
  FACTORY_PERSISTENCE_PHASE=before timeout 110 "${compose[@]}" run --rm --no-deps --pull never browser > "$root/before.log" 2>&1
  if [[ $persistence_spec != setup.spec.ts ]]; then
  timeout 30 "${compose[@]}" restart controller > "$root/restart.log" 2>&1
  timeout 90 "${compose[@]}" up -d --no-build --pull never --wait --wait-timeout 60 > "$root/ready.log" 2>&1
  runtime_receipt after
  diff <(jq -s 'sort_by(.service)|map({id,image,service,networks})' "$root/runtime-before.jsonl") <(jq -s 'sort_by(.service)|map({id,image,service,networks})' "$root/runtime-after.jsonl")
  [[ $(jq -r 'select(.service=="controller")|.started' "$root/runtime-before.jsonl") != $(jq -r 'select(.service=="controller")|.started' "$root/runtime-after.jsonl") ]]
  FACTORY_PERSISTENCE_PHASE=after timeout 110 "${compose[@]}" run --rm --no-deps --pull never browser > "$root/after.log" 2>&1
  fi
else
  origin="http://$("${compose[@]}" port controller 8080)"
  api() { curl --silent --show-error --fail-with-body --max-time 10 --config "$root/curl.conf" "$origin/v1/$1" "${@:2}"; }
  jq -n --arg provider "$FACTORY_TEST_PROVIDER" --arg model "$FACTORY_TEST_MODEL" '{action:"save",revision:0,provider:$provider,model:$model}' | api harness --data-binary @- > "$root/settings.json"
  jq '{action:"validate",revision}' "$root/settings.json" | api harness --data-binary @- > "$root/validation.json"
  for ((i=0;i<60;i++)); do
    api harness > "$root/settings.json"
    status=$(jq -r .settings.status "$root/settings.json")
    [[ $status != failed ]] || exit 1
    [[ $status != passed ]] || break
    sleep 1
  done
  [[ $status == passed ]]
  jq '.settings | {action:"confirm",revision,validation}' "$root/settings.json" | api harness --data-binary @- > "$root/confirmation.json"
  if [[ $mode == schedule-retry ]]; then
    timeout -k 15 110 "${compose[@]}" run --rm --no-deps --pull never browser schedule-retry.spec.ts --global-timeout=90000 > "$root/schedule-retry.log" 2>&1
    [[ $(sql 'SELECT count(*) FROM factory_schedules;') == 1 ]]
  elif [[ $mode == schedule ]]; then
    [[ $(jq -r .limits.max_records "$root/controller/server.json") == 3 ]]
    timeout -k 15 600 "${compose[@]}" run --rm --no-deps --pull never browser schedule.spec.ts --global-timeout=570000 > "$root/schedule.log" 2>&1 &
    browser_pid=$!
    deadline=$((SECONDS+610))
    for phase in idle interrupt; do
      until [[ -f "$root/handoff/$phase" ]]; do
        kill -0 "$browser_pid" 2>/dev/null || { wait "$browser_pid"; exit 1; }
        ((SECONDS<deadline)) || exit 1
        sleep 1
      done
      if [[ $phase == interrupt ]]; then
        timeout -k 5 20 "${compose[@]}" kill -s SIGKILL worker > "$root/$phase-stop.log" 2>&1
      else
        timeout -k 5 20 "${compose[@]}" stop -t 2 worker > "$root/$phase-stop.log" 2>&1
      fi
      worker_id=$("${compose[@]}" ps -a -q worker)
      [[ $(docker inspect -f '{{.State.Running}}' "$worker_id") == false ]]
      sleep 20
      touch "$root/handoff/$phase-stopped"
      until [[ -f "$root/handoff/$phase-observed" ]]; do
        kill -0 "$browser_pid" 2>/dev/null || { wait "$browser_pid"; exit 1; }
        ((SECONDS<deadline)) || exit 1
        sleep 1
      done
      timeout -k 5 60 "${compose[@]}" start worker > "$root/$phase-start.log" 2>&1
      touch "$root/handoff/$phase-restored"
    done
    wait "$browser_pid"
    browser_pid=
    first_job=$(cat "$root/handoff/first-job")
    [[ $first_job =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]
    mapfile -t files < <(find "$root/state" -path "*/tasks/$first_job/worktree/label.txt" -type f)
    [[ ${#files[@]} == 1 ]]
    cmp "${files[0]}" <(printf 'ready\n')
    [[ $(git -C "$(dirname "${files[0]}")" diff --name-only "$fixture_commit") == label.txt ]]
    [[ -z $(git -C "$(dirname "${files[0]}")" ls-files --others --exclude-standard) ]]
    interrupted_job=$(cat "$root/handoff/interrupted-job")
    [[ $interrupted_job =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]
    [[ $(sql "SELECT count(*) FROM factory_rest_attempt_history WHERE job_id='$interrupted_job';") == 1 ]]
    sql 'SELECT job_id,generation,status FROM factory_rest_attempt_history ORDER BY claimed_at;' > "$root/schedule-attempts.txt"
  elif [[ $mode == journey ]]; then
    [[ ${FACTORY_TEST_LIVE_AUTHORIZATION:-} == approved ]]
    timeout 450 "${compose[@]}" run --rm --no-deps --pull never browser journey.spec.ts --global-timeout=420000 > "$root/journey.log" 2>&1
    thread=$(jq -er .thread "$root/evidence/journey/journey.json")
    workspace_path="*/threads/$thread/worktree/label.txt"
    expected=verified
  else
  expected=ready
  api jobs -H "Idempotency-Key: $(openssl rand -hex 16)" -d '{"repository":"local","task":"Change label.txt from draft to ready. Change no other files. Verify it contains exactly ready followed by a newline. Do not access network or publish anything."}' > "$root/admission.json"
  job=$(jq -er '.job.id' "$root/admission.json")
  deadline=$((SECONDS+300))
  while ((SECONDS<deadline)); do
    api "jobs/$job" > "$root/result.json"
    status=$(jq -r .status "$root/result.json")
    case "$status" in succeeded|failed|canceled) break;; esac
    sleep 2
  done
  [[ $status == succeeded ]]
  workspace_path="*/tasks/$job/worktree/label.txt"
  fi
  if [[ $mode != schedule && $mode != schedule-retry ]]; then
  mapfile -t files < <(find "$root/state" -path "$workspace_path" -type f)
  [[ ${#files[@]} == 1 ]]
  cmp "${files[0]}" <(printf '%s\n' "$expected")
  [[ $(git -C "$(dirname "${files[0]}")" diff --name-only "$fixture_commit") == label.txt ]]
  [[ -z $(git -C "$(dirname "${files[0]}")" ls-files --others --exclude-standard) ]]
  fi
fi
sql "$counts" > "$root/db-after.txt"
if [[ $mode == persistence || $mode == schedule-retry ]]; then
  [[ $(cat "$root/db-after.txt") == '0|0|0' ]]
else
  IFS='|' read -r jobs publications attempts < "$root/db-after.txt"
  expected_jobs=1
  [[ $mode != journey ]] || expected_jobs=2
  if [[ $mode == schedule ]]; then
    [[ $jobs -ge 2 && $jobs -le 3 && $publications == 0 && $attempts -le 3 ]]
  else
    [[ $jobs == "$expected_jobs" && $publications == 0 && $attempts == "$expected_jobs" ]]
  fi
fi
echo "$mode integration test passed"

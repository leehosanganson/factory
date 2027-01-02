#!/usr/bin/env bash
set -euo pipefail

: "${EVENT_NAME:?EVENT_NAME is required}"
: "${BUILD:?BUILD is required}"
: "${SERVER:?SERVER is required}"
: "${WEB:?WEB is required}"

for flag in "$BUILD" "$SERVER" "$WEB"; do
  case $flag in true | false) ;; *) echo "not a group flag: $flag" >&2; exit 1 ;; esac
done
# Main checks everything.
if [[ $EVENT_NAME == push && $BUILD$SERVER$WEB != truetruetrue ]]; then
  echo 'a run on main must not skip a group' >&2
  exit 1
fi

either=false
[[ $SERVER == false && $WEB == false ]] || either=true
server_only=false
[[ $SERVER == false || $WEB == true ]] || server_only=true
# Runs on main skip the repeated tests: the pull request already ran them.
changed=$WEB
[[ $EVENT_NAME != push ]] || changed=false

# A job must succeed when its group runs, and be skipped when it does not. Any other result fails, also a missing one.
expect() {
  local runs=$1 name=$2 wanted=skipped
  [[ $runs == false ]] || wanted=success
  if [[ ${!name:-missing} != "$wanted" ]]; then
    echo "$name is ${!name:-missing}, expected $wanted" >&2
    exit 1
  fi
}
expect true CLASSIFY_RESULT
expect true QUICK_RESULT
# The quick answer decides by itself what to run. It must not skip its checks when the change needs them.
if [[ $BUILD == true && ${QUICK_CHECKED:-} != true ]]; then
  echo 'the quick answer skipped its checks' >&2
  exit 1
fi
expect true ATTRIBUTION_RESULT
expect true VULNERABILITY_RESULT
expect "$BUILD" BUILD_RESULT
expect "$SERVER" GO_TESTS_RESULT
expect "$SERVER" POSTGRES_RESULT
expect "$SERVER" SANDBOX_RESULT
expect "$SERVER" E2E_SANDBOX_RESULT
expect "$either" E2E_RESULT
expect "$either" JOURNEYS_RESULT
expect "$WEB" DASHBOARD_E2E_RESULT
expect "$server_only" REAL_SERVER_RESULT
expect "$changed" CHANGED_TESTS_RESULT

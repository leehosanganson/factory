#!/usr/bin/env bash
set -euo pipefail

: "${EVENT_NAME:?EVENT_NAME is required}"
: "${CLASSIFY_RESULT:?CLASSIFY_RESULT is required}"
: "${RUN_FULL:?RUN_FULL is required}"
: "${ATTRIBUTION_RESULT:?ATTRIBUTION_RESULT is required}"
: "${VULNERABILITY_RESULT:?VULNERABILITY_RESULT is required}"
: "${BUILD_RESULT:?BUILD_RESULT is required}"
: "${GO_TESTS_RESULT:?GO_TESTS_RESULT is required}"
: "${IMAGE_RESULT:?IMAGE_RESULT is required}"
: "${POSTGRES_RESULT:?POSTGRES_RESULT is required}"
: "${DASHBOARD_E2E_RESULT:?DASHBOARD_E2E_RESULT is required}"
: "${CHANGED_TESTS_RESULT:?CHANGED_TESTS_RESULT is required}"
: "${SANDBOX_RESULT:?SANDBOX_RESULT is required}"

test "$CLASSIFY_RESULT" = success
test "$ATTRIBUTION_RESULT" = success
test "$VULNERABILITY_RESULT" = success
case $RUN_FULL in true|false) ;; *) exit 1 ;; esac

if [[ $RUN_FULL == false ]]; then
  test "$BUILD_RESULT" = skipped
  test "$GO_TESTS_RESULT" = skipped
  test "$IMAGE_RESULT" = skipped
  test "$POSTGRES_RESULT" = skipped
  test "$DASHBOARD_E2E_RESULT" = skipped
  test "$CHANGED_TESTS_RESULT" = skipped
  test "$SANDBOX_RESULT" = skipped
else
  test "$BUILD_RESULT" = success
  test "$GO_TESTS_RESULT" = success
  test "$IMAGE_RESULT" = success
  test "$POSTGRES_RESULT" = success
  test "$DASHBOARD_E2E_RESULT" = success
  # Runs on main skip the repeated tests: the pull request already ran them.
  if [[ $EVENT_NAME == push ]]; then
    test "$CHANGED_TESTS_RESULT" = skipped
  else
    test "$CHANGED_TESTS_RESULT" = success
  fi
  test "$SANDBOX_RESULT" = success
fi

#!/usr/bin/env bash
# Runs the unit tests nearest to a pull request's change, for at most QUICK_TESTS_SECONDS.
# The full tests run all of them again. So running out of time is no failure, but a failure seen before then is one.
set -euo pipefail

base_sha=${1:?usage: quick-tests.sh <base-sha> <head-sha>}
head_sha=${2:?usage: quick-tests.sh <base-sha> <head-sha>}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git diff --no-renames --name-only -z "$base_sha...$head_sha" > "$work/files"

code=0
# test-changed makes the folder "skipped" when no unit test belongs to the change.
FACTORY_CHANGED_FILES="$work/files" FACTORY_CHECK_SKIPPED="$work/skipped" \
  timeout --kill-after=10 "${QUICK_TESTS_SECONDS:-60}" make --no-print-directory test-changed > "$work/log" 2>&1 || code=$?
cat "$work/log"

case $code in
  124 | 137)
    if grep -q '^Failed: ' "$work/log"; then exit 1; fi
    echo 'Time is up and nothing failed so far. The full tests run the rest.'
    ;;
  *)
    [[ $code == 0 ]] || echo 'To repeat this on your computer: make test-changed' >&2
    exit "$code"
    ;;
esac

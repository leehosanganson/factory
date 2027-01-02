#!/usr/bin/env bash
# Runs the unit tests nearest to a pull request's change, for at most QUICK_TESTS_SECONDS.
# The full tests run all of them again. So running out of time is no failure, but a failure seen before then is one.
set -euo pipefail

base_sha=${1:?usage: quick-tests.sh <base-sha> <head-sha>}
head_sha=${2:?usage: quick-tests.sh <base-sha> <head-sha>}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git diff --no-renames --name-only -z "$base_sha...$head_sha" > "$work/files"

limit=${QUICK_TESTS_SECONDS:-60}
grace=${QUICK_TESTS_GRACE:-10} # for tests that do not stop when asked
code=0
SECONDS=0
# test-changed makes the folder "skipped" when no unit test belongs to the change.
FACTORY_CHANGED_FILES="$work/files" FACTORY_CHECK_SKIPPED="$work/skipped" \
  timeout --kill-after="$grace" "$limit" make --no-print-directory test-changed > "$work/log" 2>&1 || code=$?
took=$SECONDS
cat "$work/log"

# timeout ends with 124 at the limit, and with 137 when it had to kill after the grace time. A 137 before then is
# something else, such as a computer without memory.
if [[ $code == 124 || $code == 137 && $took -ge $((limit + grace)) ]]; then
  code=0
  if grep -q '^Failed: ' "$work/log"; then code=1; else echo 'Time is up and nothing failed so far. The full tests run the rest.'; fi
fi
if [[ $code != 0 ]]; then
  echo "The quick tests failed (exit $code). To repeat them on your computer: make test-changed" >&2
  exit "$code"
fi

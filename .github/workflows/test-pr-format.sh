#!/usr/bin/env bash
set -euo pipefail

check="$(git rev-parse --show-toplevel)/.github/workflows/check-pr-format.sh"
body=$'## What changed\nA.\n\n## Why\nB.\n\n## GitHub Issue\nNone.\n\n## How to verify\nmake test\n\n## End-to-end test evidence\nNone ran.\n'

passes() { PR_TITLE=$1 PR_BODY=$2 PR_NUMBER=42 PR_AUTHOR=${3:-someone} "$check" >/dev/null 2>&1 || { echo "FAIL: rejected: $1" >&2; exit 1; }; }
fails() { if PR_TITLE=$1 PR_BODY=$2 PR_NUMBER=42 PR_AUTHOR=${3:-someone} "$check" >/dev/null 2>&1; then echo "FAIL: accepted: $1" >&2; exit 1; fi; }

passes 'feat(rest-client): support job cancellation #42' "$body"
passes 'fix(security)!: update Go #42' "$body"
passes 'docs(notebooks): explain keep #42' "${body//\#\# /\#\#\# }"
fails 'feat(rest-client): support job cancellation' "$body"
fails 'feat(rest-client): support job cancellation #43' "$body"
fails 'test(worker): make tests reliable #42' "$body"
fails 'Make tests reliable #42' "$body"
fails 'feat: no slice #42' "$body"
fails 'feat(Rest): upper-case slice #42' "$body"
fails 'feat(rest-client): support job cancellation #42' "${body/\#\# Why/\#\# Reason}"
fails 'feat(rest-client): support job cancellation #42' "${body/\#\# End-to-end test evidence/}"
fails 'feat(rest-client): support job cancellation #42' ''
for section in 'What changed' 'Why' 'GitHub Issue' 'How to verify' 'End-to-end test evidence'; do
  fails 'feat(rest-client): support job cancellation #42' "${body/\#\# $section$'\n'/}"
done
passes 'fix(ui): keep $(id) and `id` as text #42' "$body"
passes 'fix(ui): handle .* and [a] in titles #42' "${body//$'\n'/$'\r\n'}"
fails 'fix(ui): wrong #4.' "$body"
fails 'fix(ui): two lines #42'$'\n''more' "$body"
passes 'build(deps): bump golang.org/x/sys from 0.47.0 to 0.48.0' 'Bumps x.' 'dependabot[bot]'
fails 'Bump golang.org/x/sys from 0.47.0 to 0.48.0' 'Bumps x.' 'dependabot[bot]'
fails 'build(deps): bump something' 'Bumps x.' 'someone'
echo 'All pull request format tests passed.'

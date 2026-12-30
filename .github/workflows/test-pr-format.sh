#!/usr/bin/env bash
set -euo pipefail

check="$(git rev-parse --show-toplevel)/.github/workflows/check-pr-format.sh"
body=$'## What changed\nA.\n\n## Why\nB.\n\n## GitHub Issue\nNone.\n\n## How to verify\nmake test\n\n## End-to-end test evidence\nNo picture: only a server rule.\n'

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
for proof in '![Board](https://example.org/a)' '| Board | opened | <img width="300" src="x"> |' 'https://github.com/user-attachments/assets/1-2' '[clip](https://example.org/a.webm)' '[Recording](https://example.org/share/abc)' '[Demo](https://example.org/share/abc)' '[Clip](https://example.org/share/abc)' $'### Board\n![Board](https://example.org/a)' $'```\n# a comment\n```\n![Board](https://example.org/a)' '- No picture: only documents'; do
  passes 'fix(ui): show proof #42' "${body/No picture: only a server rule./$proof}"
done
for proof in 'All tests pass.' '[Test run](https://example.org/run/1)' $'\n## Design notes\n![Mock-up](https://example.org/a)' 'No picture:' 'No picture: <reason>' '<!-- ![Board](https://example.org/a) -->' ''; do
  fails 'fix(ui): show proof #42' "${body/No picture: only a server rule./$proof}"
done
fails 'fix(ui): proof in another section #42' "${body/No picture: only a server rule./}"$'\n<!--\nNo picture: hidden\n-->\n'
fails 'fix(ui): template left empty #42' "$(cat "$(git rev-parse --show-toplevel)/.github/PULL_REQUEST_TEMPLATE.md")"
echo 'All pull request format tests passed.'

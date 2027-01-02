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
title='feat(worker): show the limit #42'
linked=${body/None./Part of #1139}
header=$'| Requirement | How it was tried | What was seen | Result | Test that keeps it true |\n| --- | --- | --- | --- | --- |\n'
first='| The Worker page names its limit | Opened at 390 and 1440 | ![Up to 3](https://example.org/a) | Done | limit.spec.ts |'
second='| The limit survives a restart | Restarted | `limit: 3`<br>before \| after | DONE | TestRestart |'
example="$linked$header$first"$'\n'"$second"$'\n'
closed=${example/Part of/cLoSeS}
fails "$title" "$linked"
fails "$title" "$linked$header"
fails "$title" "${body/None./}"
fails "$title" "${body/A./}"
passes "$title" "${closed//$'\n'/$'\r\n'}"
passes "$title" "${closed/No picture: only a server rule./}"
passes "$title" "${example/Part of/No written requirements. Part of}"
fails "$title" "$linked<!--$header$first-->"
fails "$title" "$linked"$'```\n'"$header$first"$'\n```'
fails "$title" "${linked/Part of #1139/https:\/\/github.com\/org\/repo\/issues\/1}"
for result in 'Not done' 'Not checked' 'Not in this pull request'; do
  gap="| Reasons why nothing starts | – | Part 3 | $result | – |"
  passes "$title" "$example$gap"
  fails "$title" "$closed$gap"
  fails "$title" "$example$gap"$'\n\nFixes org/repo#2'
done
for result in '**Done**' 'Done.' '✅ Done' '<br>Done'; do
  passes "$title" "${closed/| Done |/| $result |}"
done
gap='| Later part | – | – | **Not  done** | – |'
passes "$title" "$example$gap"
fails "$title" "$closed$gap"
passes "$title" "$example$gap"$'\n\nDo not write `Closes #123` yet.\n\n```text\nFixes #7\n```'
fails "$title" "$example$gap"$'\n\nCloses GH-7'
passes "$title" "$body"$'\n\nThe colour is #333.\n\n```text\n43e3575 feat (#1306)\n```'
passes "$title" "${closed/A./A sign such as \`<!--\` stays text.}"
passes "$title" "${closed/A./\`\`\`x\`\`\` is code.}"
for cell in '' '<!-- hidden -->' '<br>' 'works' 'Tests pass.' '–'; do
  fails "$title" "$linked$header| X | Tried | $cell | Done | TestX |"
  fails "$title" "$linked$header| X | Tried | output: 3 | Done | $cell |"
done
fails "$title" "$linked$header| X | | Output | Done | Test |"
fails "$title" "$linked$header| X | Tried | Output | Maybe | Test |"
if message=$(PR_TITLE=$title PR_BODY="${closed/TestRestart/}" PR_NUMBER=42 "$check" 2>&1) || ! grep -iq 'row 2' <<<"$message"; then
  echo 'FAIL: expected the missing test to name row 2' >&2; exit 1
fi

# A changed screen is compared with its agreed design.
export PR_SCREENS=$'frontend/src/board.tsx\nfrontend/src/styles/board.css'
commit=0123456789abcdef0123456789abcdef01234567
attached=https://github.com/user-attachments/assets/1-2
agreed="![Agreed](https://raw.githubusercontent.com/org/repo/$commit/7/phone.png)"
built='![Built](https://example.org/b.png)'
table=$'\n\n## Design compared\n\n| Screen and state | Agreed | Built | What differs and why |\n| --- | --- | --- | --- |\n'
checked=$'\n\nDesign check: https://github.com/org/repo/issues/7#issuecomment-12\n'
fails "$title" "$closed"
passes "$title" "$closed$table| Phone, failed | $agreed | $built | none |$checked"
passes "$title" "$closed$table| Phone, failed | $agreed | $built | Answer is grey: see the decision in #7 |"$'\n\nDesign check: [passed](https://github.com/org/repo/issues/7#issuecomment-12)'
passes "$title" "$closed"$'\n\n## Design compared\n\nNo design: a repair, the screen looks as before.'
for reason in '<reason>' 'TBD' 'N/A' ''; do
  fails "$title" "$closed"$'\n\n## Design compared\n\nNo design: '"$reason"
done
passes "$title" "$closed$table| Label | ![New label]($attached) | ![Label]($attached) | none |"$'\n\nDesign check: https://github.com/org/repo/pull/42#issuecomment-12'
fails "$title" "$closed$table| Phone | $agreed | $built | none |"$'\n\nNo design: a repair'"$checked"
fails "$title" "$closed${table/| --- | --- | --- | --- |/not a table}| Phone | $agreed | $built | none |$checked"
fails "$title" "$closed$table| Phone | $agreed | $built | none |$table| Computer | | | |$checked"
fails "$title" "$closed$table| Phone | $agreed | $built | none |"$'\n\n'"${table##*compared}| Computer | | | |$checked"
fails "$title" "$closed$table| Phone | $agreed | $built | none |${table/| --- | --- | --- | --- |/not a table}| Computer | $agreed | $built | none |$checked"
for picture in '<img width="300">' '![Built](x)' '![Built](https://example.org/README.md)' '[Demo](https://example.org/)'; do
  fails "$title" "$closed$table| Phone | $agreed | $picture | none |$checked"
done
fails "$title" "$closed$table| Phone | https://github.com/org/repo/blob/$commit/README.md | $built | none |$checked"
fails "$title" "$linked$header$first$(sed -n '/^## Design compared/,/^## End/p' "$(git rev-parse --show-toplevel)/.github/PULL_REQUEST_TEMPLATE.md" | sed '$d')"
fails "$title" "$closed"$'\n\n## Design compared\n\nLooks the same.'
fails "$title" "$closed$table$checked"
fails "$title" "$closed$table| Phone, failed | $agreed | $built | none |"
fails "$title" "$closed$table| Phone, failed | $agreed | $built | |$checked"
fails "$title" "$closed$table| | $agreed | $built | none |$checked"
fails "$title" "$closed$table| Phone, failed | $agreed | as agreed | none |$checked"
fails "$title" "$closed$table| Phone, failed | ${agreed/$commit/mock-ups} | $built | none |$checked"
fails "$title" "$closed$table| Phone, failed | $agreed | none |$checked"
fails "$title" "$closed$table| Phone, failed | $agreed | $built | none |"$'\n'"| Phone, empty | | $built | none |$checked"
for title in 'refactor(web): split the board #42' 'docs(web): describe the board #42'; do
  passes "$title" "$closed"
done
passes 'build(deps): bump something' 'Bumps x.' 'dependabot[bot]'
unset PR_SCREENS
echo 'All pull request format tests passed.'

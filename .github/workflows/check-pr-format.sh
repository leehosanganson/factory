#!/usr/bin/env bash
# Checks a pull request title and description against the rules in CONTRIBUTING.md.
# Inputs come from the environment so the text is never interpreted by the shell.
set -euo pipefail

: "${PR_TITLE?PR_TITLE is required}"
: "${PR_BODY?PR_BODY is required}"
: "${PR_NUMBER:?PR_NUMBER is required}"
PR_AUTHOR=${PR_AUTHOR:-}

types='feat|fix|docs|refactor|perf|build|ci|chore|style|revert'
problems=()

if [[ $PR_AUTHOR == 'dependabot[bot]' ]]; then
  # Dependabot writes its own description and cannot know the number; its title still names a type and slice.
  if ! [[ $PR_TITLE =~ ^($types)\([a-z0-9][a-z0-9._/-]*\):\ .+ ]]; then
    problems+=("The title must look like 'build(deps): bump example from 1.0 to 1.1'.")
  fi
else
  if ! [[ $PR_TITLE =~ ^($types)\([a-z0-9][a-z0-9._/-]*\)!?:\ [^[:space:]].*\ \#$PR_NUMBER$ ]]; then
    problems+=("The title must be 'type(slice): description #$PR_NUMBER', with type one of ${types//|/, } (not test), a lower-case slice, and this pull request's number at the end.")
  fi
  for section in 'What changed' 'Why' 'GitHub Issue' 'How to verify' 'End-to-end test evidence'; do
    if ! grep -Eiq "^#{1,6}[[:space:]]+$section[[:space:]]*$" <<<"$PR_BODY"; then
      problems+=("The description needs a '## $section' section.")
    fi
  done
  # Comments come from the template and prove nothing.
  evidence=$(perl -0pe 's/<!--.*?-->//gs' <<<"${PR_BODY//$'\r'/}" | awk '
    /^[ \t]*(```|~~~)/ {fenced = !fenced}
    !fenced && /^#+[ \t]/ {
      match($0, /^#+/)
      if (tolower($0) ~ /^#+[ \t]+end-to-end test evidence[ \t]*$/) {level = RLENGTH; next}
      if (RLENGTH <= level) level = 0
    }
    level')
  if ! grep -Eiq '!\[[^]]*\]\([^)]+\)|<(img|video)[[:space:]]|https://github\.com/user-attachments/assets/|https://[^[:space:]]+\.(png|jpe?g|gif|webp|mp4|webm|mov)|\[[^]]*(video|recording|film|clip|demo|walkthrough|screencast|screenshot|picture)[^]]*\]\(https://[^)]+\)|^([-*][[:space:]]+)?No picture:[[:space:]]*[^[:space:]<]' <<<"$evidence"; then
    problems+=("'End-to-end test evidence' needs a screenshot or a short video of each finished requirement. If there is nothing to see, add the line 'No picture: <reason>'.")
  fi
fi

if ((${#problems[@]})); then
  printf 'Pull request format does not follow CONTRIBUTING.md:\n' >&2
  printf -- '- %s\n' "${problems[@]}" >&2
  exit 1
fi
echo 'Pull request title and description follow CONTRIBUTING.md.'

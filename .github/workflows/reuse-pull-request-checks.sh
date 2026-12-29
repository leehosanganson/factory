#!/usr/bin/env bash
# Prints run_full=false for a push to main whose files are exactly those a pull request already passed every check with,
# so main publishes at once instead of testing the same files again. The CI result job of that pull request left an
# artifact named after the files it tested. This prints nothing when anything is unsure: main then runs every check.
# Needs GH_TOKEN with read access to actions.
set -uo pipefail

usage='usage: reuse-pull-request-checks.sh <owner/name> <commit before the push> <commit>'
repository=${1:?$usage}
before=${2:?$usage}
commit=${3:?$usage}

full() {
  echo "Running every check: $1" >&2
  exit 0
}

# The checks on main also fill the package caches that pull requests read, so new packages get a full run.
changed=$(git diff --no-renames --name-only "$before" "$commit") || full 'the previous commit could not be read'
if grep -Eq '(^|/)(go\.(mod|sum)|package-lock\.json)$' <<< "$changed"; then
  full 'the packages changed'
fi

tree=$(git rev-parse "$commit^{tree}") || full 'the files of this commit could not be read'
# Only this repository's own branches count: a fork could name an artifact as it likes. Whoever may push a branch here
# is trusted, as for CI result itself, which a branch could also change.
runs=$(gh api "repos/$repository/actions/artifacts?name=tested-$tree&per_page=20" \
  --jq '.artifacts[] | select(.workflow_run.repository_id != null and .workflow_run.head_repository_id == .workflow_run.repository_id) | .workflow_run.id') ||
  full 'the tested files could not be read'

for run in $runs; do
  passed=$(gh api "repos/$repository/actions/runs/$run" \
    --jq '.event == "pull_request" and .conclusion == "success" and .path == ".github/workflows/ci.yml"') || continue
  if [[ $passed == true ]]; then
    echo "Pull request run $run passed with the same files" >&2
    echo 'run_full=false'
    exit 0
  fi
done
full 'no passed pull request tested these files'

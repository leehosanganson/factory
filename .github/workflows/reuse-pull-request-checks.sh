#!/usr/bin/env bash
# Prints run_full=false for a push to main whose files are exactly those a passed pull request already tested, so main
# publishes at once instead of testing the same files again. It prints nothing when anything is unsure: main then runs
# every check. Needs GH_TOKEN with read access to pull requests and actions.
set -uo pipefail

repository=${1:?usage: reuse-pull-request-checks.sh <owner/name> <commit>}
commit=${2:?usage: reuse-pull-request-checks.sh <owner/name> <commit>}

full() {
  echo "Running every check: $1" >&2
  exit 0
}

# The checks on main also fill the package caches that pull requests read, so new packages get a full run.
changed=$(git diff --no-renames --name-only "$commit^" "$commit") || full 'the previous commit could not be read'
if grep -Eq '(^|/)(go\.(mod|sum)|package-lock\.json)$' <<< "$changed"; then
  full 'the packages changed'
fi

heads=$(gh api "repos/$repository/commits/$commit/pulls" \
  --jq ".[] | select(.merge_commit_sha == \"$commit\" and .merged_at != null and .base.ref == \"main\") | .head.sha") ||
  full 'the pull request could not be read'
[[ $heads =~ ^[0-9a-f]{40}$ ]] || full 'no single merged pull request belongs to this commit'

# A pull request that was behind main has other files than the merged result, so its checks do not count.
tested=$(gh api "repos/$repository/git/commits/$heads" --jq .tree.sha) || full 'the files of the pull request could not be read'
merged=$(git rev-parse "$commit^{tree}") || full 'the files of this commit could not be read'
[[ $tested == "$merged" ]] || full 'main moved on after the pull request was tested'

passed=$(gh api "repos/$repository/actions/workflows/ci.yml/runs?event=pull_request&status=success&head_sha=$heads" --jq .total_count) ||
  full 'the checks of the pull request could not be read'
[[ $passed =~ ^[1-9][0-9]*$ ]] || full 'the pull request has no passed run'

echo "The pull request at $heads passed with the same files" >&2
echo 'run_full=false'

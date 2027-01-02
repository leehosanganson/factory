#!/usr/bin/env bash
# Prints the newest commit of main before or at <head-sha> whose CI run passed. Every later commit still needs a look:
# its run failed, was cancelled, or was replaced by a newer one while it waited. Without a passed run it prints the first
# commit, so that the whole history is checked: stopping here would keep main red for ever.
set -euo pipefail

head_sha=${1:?usage: last-checked-main.sh <head-sha>}
runs="repos/${GITHUB_REPOSITORY:?}/actions/workflows/ci.yml/runs?branch=main&event=push&status=success&per_page=100"

page=1
while :; do
  passed=$(gh api "$runs&page=$page" --jq '.workflow_runs[].head_sha') || {
    echo 'GitHub did not give the list of passed runs of main. Run this job again.' >&2
    exit 1
  }
  [[ -n $passed ]] || break
  # A run that is started again can belong to an older commit than the newest passed one.
  for commit in $passed; do
    if git merge-base --is-ancestor "$commit" "$head_sha" 2>/dev/null; then
      echo "$commit"
      exit 0
    fi
  done
  page=$((page + 1))
done
echo "No passed run of main belongs to $head_sha or a commit before it. The whole history is checked." >&2
git rev-list --max-parents=0 "$head_sha" | tail -n 1

#!/usr/bin/env bash
set -euo pipefail

output=${GITHUB_OUTPUT:?GITHUB_OUTPUT must name the workflow output file}
event_name=${1:?usage: classify-ci-changes.sh <event-name> <base-sha> <head-sha>}
base_sha=${2:-}
head_sha=${3:-}

# Three groups of checks. Each stays on unless a verified pull request diff proves it is safe to skip.
#   build:  build, lint and vet
#   server: Go tests, PostgreSQL and the Docker sandbox
#   web:    browser tests with a stand-in server
# User journeys and the end-to-end suite run when either server or web does.
printf '%s=true\n' build server web >> "$output"

case $event_name in
  push)
    exit 0
    ;;
  pull_request)
    ;;
  *)
    echo "unsupported event for CI classification: $event_name" >&2
    exit 1
    ;;
esac

if [[ -z $base_sha || -z $head_sha ]]; then
  echo 'pull request base and head SHAs are required' >&2
  exit 1
fi

changed_paths=$(mktemp)
trap 'rm -f "$changed_paths"' EXIT
if ! git diff --no-renames --name-only -z "$base_sha...$head_sha" > "$changed_paths"; then
  echo 'could not read pull request base-to-head diff; running full CI' >&2
  exit 1
fi

has_changes=false
build=false
server=false
web=false
while IFS= read -r -d '' path; do
  has_changes=true
  case $path in
    # Documents that tests read. The classifier's own test finds a missing one.
    docs/openapi/* | docs/roadmap/live-editing-fixtures/*) build=true server=true web=true ;;
    docs/features/kubernetes.md | docs/features/docker-compose.md) build=true server=true ;;
    docs/ux/taste.md) build=true ;;

    docs/* | README.md | AGENTS.md | CONTRIBUTING.md | LICENSE | .agents/* | .github/ISSUE_TEMPLATE/*) ;;

    # Parts of the web app that Go tests read.
    frontend/src/notebook-api.ts | frontend/src/limitation-words.ts) build=true server=true web=true ;;
    frontend/src/* | frontend/e2e/* | frontend/unit/* | frontend/journeys/* | frontend/media/*) build=true web=true ;;

    # Server files that the browser tests read, and the package that serves the web app.
    internal/web/* | internal/projectsfolder/testdata/*) build=true server=true web=true ;;
    internal/* | cmd/*) build=true server=true ;;

    # Everything else can change any check: modules, images, Compose, the Makefile, workflows and new places.
    *) build=true server=true web=true ;;
  esac
done < "$changed_paths"

# An empty diff is not evidence that the checks can be skipped.
if [[ $has_changes == true ]]; then
  printf '%s\n' "build=$build" "server=$server" "web=$web" >> "$output"
fi

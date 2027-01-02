#!/usr/bin/env bash
set -euo pipefail

classify_path() {
  local path=$1
  case $path in
    # Documents that tests read. The classifier's own test finds a missing one.
    docs/openapi/*)
      build=true server=true web=true
      consumers='internal/api/openapi_core_test.go internal/api/remote_worker_schema_test.go internal/api/project_groups_test.go' ;;
    docs/roadmap/live-editing-fixtures/*)
      build=true server=true web=true
      consumers='internal/livepage/contract_test.go internal/api/livepages_test.go internal/api/livedelegations_test.go' ;;
    docs/guides/kubernetes.md | docs/guides/kubernetes-options.md | docs/guides/docker-compose.md) build=true server=true consumers=internal/localstack/prepare_test.go ;;
    docs/ux/taste.md) build=true ;;
    # Their commands have one quick test, which runs with the build.
    README.md | docs/guides/start.md) build=true consumers=internal/localstack/prepare_test.go ;;

    # What a Worker is said to hold, which factory worker check reads too. One quick test compares it with the files, and the server checks with the real images.
    workers/*.json | workers/*.go) build=true server=true consumers=internal/workerfolder/workers_test.go ;;
    workers/*) build=true consumers=internal/workerfolder/workers_test.go ;;

    # These Markdown files are embedded in the binaries, not just documentation.
    internal/workflow/prompts/*.md | internal/projectsfolder/templates/*.md) build=true server=true ;;
    internal/web/assets/*.md) build=true server=true web=true ;;
    *.md | docs/* | LICENSE | .agents/* | .github/ISSUE_TEMPLATE/*) ;;

    # Parts of the web app that Go tests read.
    frontend/src/notebook-api.ts) build=true server=true web=true consumers=internal/jobs/notebook_limitation_test.go ;;
    frontend/src/limitation-words.ts) build=true server=true web=true consumers=internal/jobs/sandbox_limitation_test.go ;;
    frontend/src/* | frontend/e2e/* | frontend/unit/* | frontend/journeys/* | frontend/media/*) build=true web=true ;;

    # Server files that the browser tests read, and the package that serves the web app.
    internal/web/* | internal/projectsfolder/testdata/*) build=true server=true web=true ;;
    internal/* | cmd/*) build=true server=true ;;

    # Everything else can change any check: modules, images, Compose, the Makefile, workflows and new places.
    *) build=true server=true web=true ;;
  esac
}

# Local checks need the same decisions per file, without Git or GitHub.
if [[ ${1:-} == local ]]; then
  while IFS= read -r -d '' path; do
    build=false server=false web=false consumers=
    classify_path "$path"
    printf 'build=%s server=%s web=%s\t%s\n' "$build" "$server" "$web" "$consumers"
  done
  exit 0
fi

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
  classify_path "$path"
done < "$changed_paths"

# An empty diff is not evidence that the checks can be skipped.
if [[ $has_changes == true ]]; then
  printf '%s\n' "build=$build" "server=$server" "web=$web" >> "$output"
fi

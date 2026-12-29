#!/usr/bin/env bash
set -euo pipefail

repo_root=$(git rev-parse --show-toplevel)
classifier="$repo_root/.github/workflows/classify-ci-changes.sh"
validator="$repo_root/.github/workflows/validate-ci-results.sh"
workflow="$repo_root/.github/workflows/ci.yml"
tmp_root=$(mktemp -d)
trap 'rm -rf "$tmp_root"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

new_repo() {
  local name=$1
  TEST_REPO="$tmp_root/$name"
  mkdir -p "$TEST_REPO"
  git -C "$TEST_REPO" init -q
  git -C "$TEST_REPO" config user.name 'CI test'
  git -C "$TEST_REPO" config user.email 'ci-test@example.invalid'
  printf 'baseline\n' > "$TEST_REPO/README.md"
  git -C "$TEST_REPO" add README.md
  git -C "$TEST_REPO" commit -qm baseline
  BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
}

classify() {
  local full=$1 head=${2:-$(git -C "$TEST_REPO" rev-parse HEAD)}
  local should_fail=${3:-false} event_name=${4:-pull_request}
  local output="$TEST_REPO/github-output"
  : > "$output"
  if (cd "$TEST_REPO" && GITHUB_OUTPUT="$output" "$classifier" "$event_name" "$BASE" "$head" 2>"$TEST_REPO/classifier-error.log"); then
    [[ $should_fail == false ]] || fail 'classifier unexpectedly succeeded'
  else
    [[ $should_fail == true ]] || fail 'classifier unexpectedly failed'
  fi
  [[ $(grep '^run_full=' "$output" | tail -n1) == "run_full=$full" ]] || fail "expected run_full=$full, got: $(<"$output")"
  if [[ $should_fail == true ]]; then
    [[ $(grep '^run_full=' "$output" | tail -n1) == 'run_full=true' ]] || fail 'classification failure did not default to full CI'
  fi
}

add_and_commit() {
  local path=$1 content=${2:-content}
  mkdir -p "$(dirname "$TEST_REPO/$path")"
  printf '%s\n' "$content" > "$TEST_REPO/$path"
  git -C "$TEST_REPO" add --all
  git -C "$TEST_REPO" commit -qm change
}

assert_path() {
  local name=$1 path=$2 full=$3
  new_repo "$name"
  add_and_commit "$path"
  classify "$full"
}

assert_path docs-only docs/guide/topic.md false
assert_path readme-only README.md false
assert_path dockerfile-only Dockerfile true
assert_path compose-production docker-compose.yaml true
assert_path compose-development docker-compose.dev.yaml true
assert_path unknown-compose docker-compose.custom.yaml true
assert_path retired-compose docker-compose.custom.yml true
assert_path go-source internal/factory/change.go true
assert_path go-test internal/factory/change_test.go true
assert_path module-change go.mod true
assert_path workflow-change .github/workflows/ci.yml true
assert_path classifier-change .github/workflows/classify-ci-changes.sh true
assert_path classifier-test-change .github/workflows/test-ci-change-classifier.sh true
assert_path validator-change .github/workflows/validate-ci-results.sh true
assert_path makefile-change Makefile true
assert_path unknown-path new-tool-config true

new_repo all-ci-helpers
for path in \
  .github/workflows/ci.yml \
  .github/workflows/classify-ci-changes.sh \
  .github/workflows/test-ci-change-classifier.sh \
  .github/workflows/validate-ci-results.sh; do
  mkdir -p "$(dirname "$TEST_REPO/$path")"
  printf 'change\n' > "$TEST_REPO/$path"
done
git -C "$TEST_REPO" add --all
git -C "$TEST_REPO" commit -qm 'change approved CI helpers'
classify true

new_repo ci-helper-plus-readme
add_and_commit .github/workflows/ci.yml
printf 'documentation change\n' >> "$TEST_REPO/README.md"
git -C "$TEST_REPO" add README.md
git -C "$TEST_REPO" commit -qm 'mix CI helper and README'
classify true

new_repo ci-helper-plus-docs
add_and_commit .github/workflows/ci.yml
mkdir -p "$TEST_REPO/docs"
printf 'documentation change\n' > "$TEST_REPO/docs/guide.md"
git -C "$TEST_REPO" add docs/guide.md
git -C "$TEST_REPO" commit -qm 'mix CI helper and docs'
classify true

new_repo ci-helper-plus-go
add_and_commit .github/workflows/ci.yml
mkdir -p "$TEST_REPO/internal"
printf 'code change\n' > "$TEST_REPO/internal/change.go"
git -C "$TEST_REPO" add internal/change.go
git -C "$TEST_REPO" commit -qm 'mix CI helper and Go'
classify true

assert_path other-workflow .github/workflows/release.yml true
assert_path other-script .github/workflows/new-helper.sh true
assert_path ci-test-doc .github/workflows/README.md true

new_repo mixed-docker-and-go
add_and_commit Dockerfile
mkdir -p "$TEST_REPO/cmd"
printf 'code\n' > "$TEST_REPO/cmd/change.go"
git -C "$TEST_REPO" add cmd/change.go
git -C "$TEST_REPO" commit -qm 'add code beside Dockerfile'
classify true

new_repo mixed-docs-and-docker
add_and_commit Dockerfile
mkdir -p "$TEST_REPO/docs"
printf 'docs\n' > "$TEST_REPO/docs/update.md"
git -C "$TEST_REPO" add docs/update.md
git -C "$TEST_REPO" commit -qm 'add docs beside Dockerfile'
classify true

new_repo docs-deletion
mkdir -p "$TEST_REPO/docs"
printf 'old\n' > "$TEST_REPO/docs/removed.md"
git -C "$TEST_REPO" add docs/removed.md
git -C "$TEST_REPO" commit -qm 'add docs file'
BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
rm "$TEST_REPO/docs/removed.md"
git -C "$TEST_REPO" add -u
git -C "$TEST_REPO" commit -qm 'delete docs file'
classify false

new_repo docker-rename
add_and_commit docker-compose.yaml
BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
git -C "$TEST_REPO" mv docker-compose.yaml docker-compose.dev.yaml
git -C "$TEST_REPO" commit -qm 'rename compose file'
classify true

new_repo docker-delete
add_and_commit Dockerfile
BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
rm "$TEST_REPO/Dockerfile"
git -C "$TEST_REPO" add -u
git -C "$TEST_REPO" commit -qm 'delete Dockerfile'
classify true

new_repo unusual-docker-path
add_and_commit $'docker-compose.local\n.yml'
classify true

new_repo unusual-doc-paths
mkdir -p "$TEST_REPO/docs"
printf 'line break\n' > "$TEST_REPO/docs/line\nbreak.md"
printf 'tab\n' > "$TEST_REPO/docs/tab\tname.md"
git -C "$TEST_REPO" add --all
git -C "$TEST_REPO" commit -qm 'add unusual docs paths'
classify false

new_repo unusual-code-path
add_and_commit $'cmd/unusual\nname.go'
classify true

new_repo empty-diff
classify true "$BASE"
classify true "$BASE" false push

new_repo classifier-error
classify true not-a-commit true
classify true "$BASE" true invalid-event
missing_sha_output="$TEST_REPO/missing-sha-output"
if GITHUB_OUTPUT="$missing_sha_output" "$classifier" pull_request '' "$BASE" 2>"$TEST_REPO/missing-sha-error.log"; then
  fail 'classifier unexpectedly accepted a missing pull request SHA'
fi
grep -Fxq 'run_full=true' "$missing_sha_output" || fail 'missing SHA did not default to full CI'

validator_succeeds() {
  local full=$1 build=$2 image=$3 postgres=$4 browser=${5:-$4} sandbox=${6:-$4} changed=${7:-$4} go_tests=${8:-$2}
  EVENT_NAME=${EVENT_NAME:-pull_request} RUN_FULL=$full CLASSIFY_RESULT=success ATTRIBUTION_RESULT=success VULNERABILITY_RESULT=${VULNERABILITY_RESULT:-success} \
    BUILD_RESULT=$build GO_TESTS_RESULT=$go_tests IMAGE_RESULT=$image POSTGRES_RESULT=$postgres DASHBOARD_E2E_RESULT=$browser CHANGED_TESTS_RESULT=$changed SANDBOX_RESULT=$sandbox \
    "$validator"
}
validator_fails() {
  if validator_succeeds "$@" >/dev/null 2>&1; then
    fail "aggregate accepted invalid job results: $*"
  fi
}
validator_succeeds false skipped skipped skipped
validator_succeeds true success success success
validator_fails true cancelled success success
validator_fails true success abandoned success
validator_fails true success success missing
validator_fails true success success success failure
validator_fails true success success success success failure
EVENT_NAME=push validator_succeeds true success success success success success skipped
validator_fails true success success success success success skipped
validator_fails true success success success success success failure
validator_fails true success success success success success cancelled
validator_fails false skipped skipped skipped skipped success
validator_fails false skipped skipped skipped skipped skipped success
validator_fails false success skipped skipped
validator_fails true success success success success success success failure
validator_fails true success success success success success success skipped
validator_fails false skipped skipped skipped skipped skipped skipped success
validator_fails invalid success success success
validator_fails true failure success success
validator_fails true success failure success
if EVENT_NAME=pull_request RUN_FULL=false CLASSIFY_RESULT=failure ATTRIBUTION_RESULT=success VULNERABILITY_RESULT=success \
  BUILD_RESULT=skipped GO_TESTS_RESULT=skipped IMAGE_RESULT=skipped POSTGRES_RESULT=skipped DASHBOARD_E2E_RESULT=skipped CHANGED_TESTS_RESULT=skipped SANDBOX_RESULT=skipped "$validator" >/dev/null 2>&1; then
  fail 'aggregate accepted classifier failure'
fi
if EVENT_NAME=pull_request RUN_FULL=false CLASSIFY_RESULT=success ATTRIBUTION_RESULT=failure VULNERABILITY_RESULT=success \
  BUILD_RESULT=skipped GO_TESTS_RESULT=skipped IMAGE_RESULT=skipped POSTGRES_RESULT=skipped DASHBOARD_E2E_RESULT=skipped CHANGED_TESTS_RESULT=skipped SANDBOX_RESULT=skipped "$validator" >/dev/null 2>&1; then
  fail 'aggregate accepted attribution failure'
fi
for vulnerability in failure skipped cancelled; do
  if VULNERABILITY_RESULT=$vulnerability validator_succeeds false skipped skipped skipped >/dev/null 2>&1; then
    fail "aggregate accepted a dependency vulnerability scan result of $vulnerability"
  fi
done

# Main skips its checks only for files that a passed pull request of this repository tested. A stand-in gh gives each answer.
new_repo reuse
add_and_commit cmd/change.go
mkdir -p "$tmp_root/bin"
cat > "$tmp_root/bin/gh" <<'GH'
#!/usr/bin/env bash
case $2 in
  *"/artifacts?name=tested-$FAKE_TREE&"*) answer=$FAKE_ARTIFACTS ;;
  */artifacts*) answer='{"artifacts":[]}' ;;
  */runs/7) answer=$FAKE_RUN ;;
  */runs/8) answer='{"event":"pull_request","conclusion":"failure","path":".github/workflows/ci.yml"}' ;;
  *) answer=error ;;
esac
[[ $answer != error ]] || { echo '{"message":"no"}'; exit 1; }
jq -r "$4" <<< "$answer"
GH
chmod +x "$tmp_root/bin/gh"
artifact() {
  printf '{"workflow_run":{"id":%s,"repository_id":1,"head_repository_id":%s}}' "$1" "${2:-1}"
}
ci_run() {
  printf '{"event":"%s","conclusion":"%s","path":".github/workflows/%s"}' "${1:-pull_request}" "${2:-success}" "${3:-ci.yml}"
}
reuse() {
  local want=$1 name=$2 artifacts=$3 run=$4 tree=${5:-} before=${6:-$BASE} head got
  head=$(git -C "$TEST_REPO" rev-parse HEAD)
  tree=${tree:-$(git -C "$TEST_REPO" rev-parse 'HEAD^{tree}')}
  [[ $artifacts == error ]] || artifacts="{\"artifacts\":[$artifacts]}"
  got=$(cd "$TEST_REPO" && PATH="$tmp_root/bin:$PATH" FAKE_ARTIFACTS=$artifacts FAKE_RUN=$run FAKE_TREE=$tree \
    "$repo_root/.github/workflows/reuse-pull-request-checks.sh" owner/name "$before" "$head" 2>/dev/null) || fail "reuse failed: $name"
  [[ $got == "$want" ]] || fail "reuse, $name: expected '$want', got '$got'"
}
reuse run_full=false 'the same files passed' "$(artifact 7)" "$(ci_run)"
reuse run_full=false 'passed after a failed run' "$(artifact 8),$(artifact 7)" "$(ci_run)"
reuse '' 'other files were tested' "$(artifact 7)" "$(ci_run)" 2222222222222222222222222222222222222222
reuse '' 'nothing was tested' '' "$(ci_run)"
reuse '' 'only a failed run' "$(artifact 8)" "$(ci_run)"
reuse '' 'the run still goes on' "$(artifact 7)" "$(ci_run pull_request null)"
reuse '' 'a fork' "$(artifact 7 2)" "$(ci_run)"
reuse '' 'an unknown repository' '{"workflow_run":{"id":7}}' "$(ci_run)"
reuse '' 'another workflow' "$(artifact 7)" "$(ci_run pull_request success other.yml)"
reuse '' 'not a pull request' "$(artifact 7)" "$(ci_run push)"
reuse '' 'artifacts unreadable' error "$(ci_run)"
reuse '' 'run unreadable' "$(artifact 7)" error
reuse '' 'unknown earlier commit' "$(artifact 7)" "$(ci_run)" '' 0000000000000000000000000000000000000000
for packages in go.sum frontend/package-lock.json; do
  BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
  add_and_commit "$packages"
  add_and_commit "cmd/after-${packages##*/}.go"
  reuse '' "$packages changed" "$(artifact 7)" "$(ci_run)"
done

git ls-files --error-unmatch .github/workflows/validate-ci-results.sh >/dev/null || fail 'aggregate validator is not tracked'
if ! awk '/^  ci-result:/{in_ci_result=1} in_ci_result && /uses: actions\/checkout@v4/{found=1} END{exit !found}' "$workflow"; then
  fail 'aggregate validation job must check out the repository'
fi

for required in \
  '  pull_request:' \
  '    branches: [main]' \
  '      run_full: ${{ steps.reuse.outputs.run_full || steps.changes.outputs.run_full }}' \
  "if: \"!cancelled() && needs.classify.outputs.run_full != 'false'\"" \
  '  linux-build:' \
  '  go-tests:' \
  '      - go-tests' \
  '      - name: Test coverage gate' \
  '        run: make test-coverage' \
  '        run: make lint' \
  '  dashboard-browser-e2e:' \
  'run: make test-dashboard-e2e' \
  '  changed-browser-tests:' \
  '  sandbox-docker:' \
  'run: make test-sandbox-docker' \
  'run: .github/workflows/test-ci-change-classifier.sh' \
  '  dependency-vulnerabilities:' \
  '        run: make vulncheck' \
  '  ci-result:' \
  '    name: CI result' \
  '    if: always()' \
  '          name: tested-${{ steps.tested.outputs.tree }}' \
  "needs.ci-result.outputs.newest == 'true'" \
  'run: .github/workflows/validate-ci-results.sh'; do
  grep -Fq -- "$required" "$workflow" || fail "workflow is missing required CI contract: $required"
done
if grep -Fq 'if: always() &&' "$workflow"; then
  fail 'a job with always() ignores a cancel, so an old run would hold back the newer one'
fi
if grep -Fq 'macos' "$workflow"; then
  fail 'pull request CI must not run macOS; the release workflow tests macOS'
fi
if grep -A4 '^  commit-attribution:' "$workflow" | grep -Fq 'if:'; then
  fail 'commit attribution must run unconditionally'
fi
if grep -A4 '^  dependency-vulnerabilities:' "$workflow" | grep -Fq 'if:'; then
  fail 'the dependency vulnerability scan must run unconditionally'
fi
for required in \
  'test "$CLASSIFY_RESULT" = success' \
  'test "$ATTRIBUTION_RESULT" = success' \
  'test "$BUILD_RESULT" = skipped' \
  'test "$BUILD_RESULT" = success' \
  'test "$GO_TESTS_RESULT" = success' \
  'test "$IMAGE_RESULT" = success' \
  'test "$POSTGRES_RESULT" = success' \
  'test "$DASHBOARD_E2E_RESULT" = skipped' \
  'test "$DASHBOARD_E2E_RESULT" = success' \
  'test "$SANDBOX_RESULT" = skipped' \
  'test "$SANDBOX_RESULT" = success'; do
  grep -Fq -- "$required" "$validator" || fail "aggregate validator is missing contract: $required"
done

echo 'All CI change classifier and workflow contract tests passed.'

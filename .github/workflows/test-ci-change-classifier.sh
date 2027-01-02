#!/usr/bin/env bash
set -Eeuo pipefail
trap 'echo "FAIL: stopped at line $LINENO" >&2' ERR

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

all='build=true server=true web=true'
none='build=false server=false web=false'
server='build=true server=true web=false'
web='build=true server=false web=true'

# The last value written for a group is the one GitHub uses.
groups() {
  local name
  for name in build server web; do grep "^$name=" "$1" | tail -n1; done | paste -sd ' '
}

classify() {
  local wanted=$1 head=${2:-$(git -C "$TEST_REPO" rev-parse HEAD)}
  local should_fail=${3:-false} event_name=${4:-pull_request}
  local output="$TEST_REPO/github-output"
  : > "$output"
  if (cd "$TEST_REPO" && GITHUB_OUTPUT="$output" "$classifier" "$event_name" "$BASE" "$head" 2>"$TEST_REPO/classifier-error.log"); then
    [[ $should_fail == false ]] || fail 'classifier unexpectedly succeeded'
  else
    [[ $should_fail == true ]] || fail 'classifier unexpectedly failed'
  fi
  [[ $(groups "$output") == "$wanted" ]] || fail "expected $wanted for $(git -C "$TEST_REPO" diff --name-only "$BASE" "$head" 2>/dev/null | paste -sd ' '), got $(groups "$output")"
}

add_and_commit() {
  local path=$1 content=${2:-content}
  mkdir -p "$(dirname "$TEST_REPO/$path")"
  printf '%s\n' "$content" > "$TEST_REPO/$path"
  git -C "$TEST_REPO" add --all
  git -C "$TEST_REPO" commit -qm change
}

assert_path() {
  local name=$1 path=$2 wanted=$3
  new_repo "$name"
  add_and_commit "$path"
  classify "$wanted"
  local result tests file
  result=$(printf '%s\0' "$path" | "$classifier" local)
  [[ ${result%%$'\t'*} == "$wanted" ]] || fail "local groups for $path: $result, want $wanted"
  tests=${result#*$'\t'}
  if [[ $path == docs/* || $path == frontend/src/* ]] && [[ $wanted == *server=true* ]]; then
    [[ -n $tests ]] || fail "no local Go consumers for $path"
    for file in $tests; do [[ -f $repo_root/$file ]] || fail "missing consumer: $file"; done
  fi
}

assert_path docs-only docs/guide/topic.md "$none"
assert_path readme-only README.md 'build=true server=false web=false'
assert_path worker-page workers/standard/README.md 'build=true server=false web=false'
assert_path worker-description workers/standard/worker.json "$server"
assert_path worker-descriptions-code workers/workers.go "$server"
assert_path dockerfile-only Dockerfile "$all"
assert_path compose-production docker-compose.yaml "$all"
assert_path compose-development docker-compose.dev.yaml "$all"
assert_path unknown-compose docker-compose.custom.yaml "$all"
assert_path retired-compose docker-compose.custom.yml "$all"
assert_path go-source internal/factory/change.go "$server"
assert_path go-test internal/factory/change_test.go "$server"
assert_path command-source cmd/factory/main.go "$server"
assert_path web-server internal/web/web.go "$all"
assert_path page-heads internal/projectsfolder/testdata/page-heads.json "$all"
assert_path screen frontend/src/board.tsx "$web"
assert_path browser-test frontend/e2e/board.spec.ts "$web"
assert_path journey frontend/journeys/team.feature "$web"
assert_path screen-read-by-go frontend/src/notebook-api.ts "$all"
assert_path words-read-by-go frontend/src/limitation-words.ts "$all"
assert_path web-packages frontend/pnpm-lock.yaml "$all"
assert_path shipped-file frontend/public/sw.js "$all"
assert_path root-end-to-end e2e/01-first-run.spec.ts "$all"
assert_path api-description docs/openapi/rest-api-v1.json "$all"
assert_path cluster-guide docs/guides/kubernetes.md "$server"
assert_path cluster-options docs/guides/kubernetes-options.md "$server"
assert_path start-guide docs/guides/start.md 'build=true server=false web=false'
assert_path style-direction docs/ux/taste.md 'build=true server=false web=false'
assert_path agent-guide AGENTS.md "$none"
assert_path agent-skill .agents/skills/ui-design/SKILL.md "$none"
assert_path issue-template .github/ISSUE_TEMPLATE/feature.md "$none"
assert_path claude-guide CLAUDE.md "$none"
assert_path pr-template .github/PULL_REQUEST_TEMPLATE.md "$none"
assert_path nested-readme frontend/README.md "$none"
assert_path embedded-prompt internal/workflow/prompts/implement.md "$server"
assert_path notebook-template internal/projectsfolder/templates/blank/pages/welcome.md "$server"
assert_path embedded-asset internal/web/assets/README.md "$all"

new_repo markdown-only
add_and_commit CLAUDE.md
add_and_commit .github/PULL_REQUEST_TEMPLATE.md
classify "$none"

new_repo markdown-and-screen
add_and_commit CLAUDE.md
add_and_commit frontend/src/change.tsx
classify "$web"

new_repo server-and-screen
add_and_commit internal/api/change.go
add_and_commit frontend/src/change.tsx
classify "$all"

new_repo server-and-docs
add_and_commit internal/api/change.go
add_and_commit docs/features/change.md
classify "$server"

new_repo server-moved-to-docs
add_and_commit internal/api/change.go
BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
mkdir -p "$TEST_REPO/docs"
git -C "$TEST_REPO" mv internal/api/change.go docs/change.go
git -C "$TEST_REPO" commit -qm 'move code to docs'
classify "$server"

# A test that starts to read a file outside its own part must run when that file changes. This looks for
# paths in quotes that start with ../ and exist in this repository.
read_by() {
  git -C "$repo_root" grep -hE '\.\./|"\.\."' -- "$@" | sed -E "s/\", *\"/\//g" |
    grep -oE "[\"'\`]\.\./[^\"'\` ]*[\"'\`]" | tr -d "\"'\`" | sed -E 's#^(\.\./)+##; s#/$##' | sort -u |
    while IFS= read -r path; do
      [[ -z $path || $path == .. ]] || git -C "$repo_root" ls-files -- ":(literal)$path" | head -n1
    done | sort -u
}
new_repo read-by-tests
guard() {
  local flag=$1 least=$2 path count=0
  shift 2
  while IFS= read -r path; do
    count=$((count + 1))
    add_and_commit "$path" "$flag change $count"
    : > "$TEST_REPO/github-output"
    (cd "$TEST_REPO" && GITHUB_OUTPUT="$TEST_REPO/github-output" "$classifier" pull_request HEAD~1 HEAD)
    [[ " $(groups "$TEST_REPO/github-output") " == *" $flag=true "* ]] || fail "a test reads $path, but a change to it does not run $flag"
  done < <(read_by "$@")
  [[ $count -ge $least ]] || fail "found only $count files that the $flag tests read; the search is broken"
}
guard server 8 'internal/*_test.go' 'cmd/*_test.go'
guard web 3 'frontend/e2e/*.ts' 'frontend/journeys/*.ts'
guard build 2 'frontend/*.mjs' 'frontend/e2e/*.mjs' 'frontend/unit/*.ts'

assert_path module-change go.mod "$all"
assert_path workflow-change .github/workflows/ci.yml "$all"
assert_path classifier-change .github/workflows/classify-ci-changes.sh "$all"
assert_path classifier-test-change .github/workflows/test-ci-change-classifier.sh "$all"
assert_path validator-change .github/workflows/validate-ci-results.sh "$all"
assert_path makefile-change Makefile "$all"
assert_path unknown-path new-tool-config "$all"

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
classify "$all"

new_repo ci-helper-plus-readme
add_and_commit .github/workflows/ci.yml
printf 'documentation change\n' >> "$TEST_REPO/README.md"
git -C "$TEST_REPO" add README.md
git -C "$TEST_REPO" commit -qm 'mix CI helper and README'
classify "$all"

new_repo ci-helper-plus-docs
add_and_commit .github/workflows/ci.yml
mkdir -p "$TEST_REPO/docs"
printf 'documentation change\n' > "$TEST_REPO/docs/guide.md"
git -C "$TEST_REPO" add docs/guide.md
git -C "$TEST_REPO" commit -qm 'mix CI helper and docs'
classify "$all"

new_repo ci-helper-plus-go
add_and_commit .github/workflows/ci.yml
mkdir -p "$TEST_REPO/internal"
printf 'code change\n' > "$TEST_REPO/internal/change.go"
git -C "$TEST_REPO" add internal/change.go
git -C "$TEST_REPO" commit -qm 'mix CI helper and Go'
classify "$all"

assert_path other-workflow .github/workflows/release.yml "$all"
assert_path other-script .github/workflows/new-helper.sh "$all"
assert_path ci-test-doc .github/workflows/README.md "$none"

new_repo mixed-docker-and-go
add_and_commit Dockerfile
mkdir -p "$TEST_REPO/cmd"
printf 'code\n' > "$TEST_REPO/cmd/change.go"
git -C "$TEST_REPO" add cmd/change.go
git -C "$TEST_REPO" commit -qm 'add code beside Dockerfile'
classify "$all"

new_repo mixed-docs-and-docker
add_and_commit Dockerfile
mkdir -p "$TEST_REPO/docs"
printf 'docs\n' > "$TEST_REPO/docs/update.md"
git -C "$TEST_REPO" add docs/update.md
git -C "$TEST_REPO" commit -qm 'add docs beside Dockerfile'
classify "$all"

new_repo docs-deletion
mkdir -p "$TEST_REPO/docs"
printf 'old\n' > "$TEST_REPO/docs/removed.md"
git -C "$TEST_REPO" add docs/removed.md
git -C "$TEST_REPO" commit -qm 'add docs file'
BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
rm "$TEST_REPO/docs/removed.md"
git -C "$TEST_REPO" add -u
git -C "$TEST_REPO" commit -qm 'delete docs file'
classify "$none"

new_repo docker-rename
add_and_commit docker-compose.yaml
BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
git -C "$TEST_REPO" mv docker-compose.yaml docker-compose.dev.yaml
git -C "$TEST_REPO" commit -qm 'rename compose file'
classify "$all"

new_repo docker-delete
add_and_commit Dockerfile
BASE=$(git -C "$TEST_REPO" rev-parse HEAD)
rm "$TEST_REPO/Dockerfile"
git -C "$TEST_REPO" add -u
git -C "$TEST_REPO" commit -qm 'delete Dockerfile'
classify "$all"

new_repo unusual-docker-path
add_and_commit $'docker-compose.local\n.yml'
classify "$all"

new_repo unusual-doc-paths
mkdir -p "$TEST_REPO/docs"
printf 'line break\n' > "$TEST_REPO/docs/line\nbreak.md"
printf 'tab\n' > "$TEST_REPO/docs/tab\tname.md"
git -C "$TEST_REPO" add --all
git -C "$TEST_REPO" commit -qm 'add unusual docs paths'
classify "$none"

new_repo unusual-code-path
add_and_commit $'cmd/unusual\nname.go'
classify "$server"

new_repo empty-diff
classify "$all" "$BASE"
classify "$all" "$BASE" false push

new_repo classifier-error
classify "$all" not-a-commit true
classify "$all" "$BASE" true invalid-event
missing_sha_output="$TEST_REPO/missing-sha-output"
if GITHUB_OUTPUT="$missing_sha_output" "$classifier" pull_request '' "$BASE" 2>"$TEST_REPO/missing-sha-error.log"; then
  fail 'classifier unexpectedly accepted a missing pull request SHA'
fi
[[ $(groups "$missing_sha_output") == "$all" ]] || fail 'missing SHA did not default to full CI'

# result <build> <server> <web> [NAME=result ...]: checks the results that these groups give, with changes on top.
result() {
  local build=$1 server=$2 web=$3 either=skipped real=skipped
  shift 3
  result_of() { if [[ $1 == true ]]; then echo success; else echo skipped; fi; }
  [[ $server$web == *true* ]] && either=success
  [[ $server == true && $web == false ]] && real=success
  env EVENT_NAME=pull_request BUILD="$build" SERVER="$server" WEB="$web" CLASSIFY_RESULT=success QUICK_RESULT=success QUICK_CHECKED="${build/false/}" ATTRIBUTION_RESULT=success VULNERABILITY_RESULT=success \
    BUILD_RESULT="$(result_of "$build")" GO_TESTS_RESULT="$(result_of "$server")" POSTGRES_RESULT="$(result_of "$server")" \
    SANDBOX_RESULT="$(result_of "$server")" E2E_SANDBOX_RESULT="$(result_of "$server")" E2E_RESULT="$either" JOURNEYS_RESULT="$either" \
    DASHBOARD_E2E_RESULT="$(result_of "$web")" CHANGED_TESTS_RESULT="$(result_of "$web")" REAL_SERVER_RESULT="$real" "$@" "$validator" 2>/dev/null
}
refuses() {
  if result "$@"; then fail "aggregate accepted invalid job results: $*"; fi
}
jobs=(CLASSIFY QUICK ATTRIBUTION VULNERABILITY BUILD GO_TESTS POSTGRES SANDBOX E2E_SANDBOX E2E JOURNEYS DASHBOARD_E2E CHANGED_TESTS REAL_SERVER)
for kind in 'true true true' 'true true false' 'true false true' 'true false false' 'false false false'; do
  read -r -a flags <<< "$kind"
  result "${flags[@]}" || fail "aggregate refused the right results of $kind"
  for job in "${jobs[@]}"; do
    for bad in failure cancelled abandoned ''; do refuses "${flags[@]}" "${job}_RESULT=$bad"; done
  done
done
# A skipped job counts only when its group does not run, and one that ran by mistake is a mistake too.
for job in "${jobs[@]}"; do
  [[ $job == REAL_SERVER ]] || refuses true true true "${job}_RESULT=skipped"
done
for job in GO_TESTS POSTGRES SANDBOX E2E_SANDBOX; do refuses true false true "${job}_RESULT=success"; done
for job in DASHBOARD_E2E CHANGED_TESTS; do refuses true true false "${job}_RESULT=success"; done
refuses true true false REAL_SERVER_RESULT=skipped
# The quick answer passed, but it left its checks out although the change needs them.
for bad in '' false; do refuses true false false QUICK_CHECKED="$bad"; done
refuses '' true true
refuses true '' true
refuses true true maybe
# Main runs everything except the repeated tests.
result true true true EVENT_NAME=push CHANGED_TESTS_RESULT=skipped || fail 'aggregate refused a good run on main'
refuses true true true EVENT_NAME=push
refuses true true false EVENT_NAME=push CHANGED_TESTS_RESULT=skipped
refuses true false true EVENT_NAME=push CHANGED_TESTS_RESULT=skipped
refuses false false false EVENT_NAME=push

# The quick tests: a failure fails the check, also when the time ends after it. Only the end of the time does not.
quick_tests() {
  local wanted=$1 code=0
  printf '#!/usr/bin/env bash\n%s\n' "$2" > "$tmp_root/bin/make"
  (cd "$TEST_REPO" && PATH="$tmp_root/bin:$PATH" QUICK_TESTS_SECONDS=1 QUICK_TESTS_GRACE=2 "$repo_root/.github/workflows/quick-tests.sh" HEAD~1 HEAD) > "$tmp_root/quick.log" 2>&1 || code=$?
  [[ $code == "$wanted" ]] || fail "quick tests ended with $code, expected $wanted: $2"
  [[ $wanted == 0 ]] || grep -Fq 'To repeat them on your computer: make test-changed' "$tmp_root/quick.log" || fail "a failed quick test must name the command that repeats it: $2"
}
mkdir -p "$tmp_root/bin"
touch "$tmp_root/bin/make"
chmod +x "$tmp_root/bin/make"
new_repo quick-tests
add_and_commit internal/api/change.go
quick_tests 0 'echo ok'
quick_tests 2 'echo "Failed: TestChange"; exit 2'
quick_tests 0 'echo ok; sleep 5'
grep -Fq 'Time is up' "$tmp_root/quick.log" || fail 'the quick tests must say when they did not finish'
quick_tests 1 'echo "Failed: TestChange"; sleep 5'
quick_tests 0 'trap "" TERM; echo ok; for _ in 1 2 3 4 5 6 7 8; do sleep 1; done'
quick_tests 137 'kill -KILL $$' # as without memory: the time was not up
quick_tests 137 'kill -KILL $PPID'
quick_tests 0 '[[ $* == *test-changed && -n $FACTORY_CHECK_SKIPPED && $(tr "\0" " " < "$FACTORY_CHANGED_FILES") == "internal/api/change.go " ]]'

# The real Make target, with a change that no unit test belongs to.
new_repo quick-tests-none
mkdir -p "$TEST_REPO/cmd" "$TEST_REPO/.github/workflows"
cp "$repo_root/Makefile" "$repo_root/go.mod" "$TEST_REPO/"
cp -r "$repo_root/cmd/test-changed" "$TEST_REPO/cmd/"
cp "$classifier" "$TEST_REPO/.github/workflows/"
git -C "$TEST_REPO" add --all
git -C "$TEST_REPO" commit -qm tools
add_and_commit docs/guide/topic.md
(cd "$TEST_REPO" && "$repo_root/.github/workflows/quick-tests.sh" HEAD~1 HEAD) > "$tmp_root/quick.log" 2>&1 || fail "a change without unit tests must pass: $(cat "$tmp_root/quick.log")"
grep -Fq 'No tests were run: no matching local unit tests' "$tmp_root/quick.log" || fail 'the change without unit tests did not reach test-changed'

# On main the attribution check starts at the newest passed run that the commit contains, on any page, or at the first commit.
new_repo last-checked-main
for change in 1 2 3; do add_and_commit internal/change.go "$change"; done
cat > "$tmp_root/bin/gh" <<'GH'
#!/usr/bin/env bash
[[ $2 == *'branch=main&event=push&status=success&per_page=100&page='* ]] || exit 1
page=${2##*=}
[[ $PAGES != broken ]] || exit 1
cut -d '|' -f "$page" <<< "$PAGES|||" | tr ' ' '\n'
GH
chmod +x "$tmp_root/bin/gh"
start() {
  (cd "$TEST_REPO" && PAGES=$1 PATH="$tmp_root/bin:$PATH" GITHUB_REPOSITORY=example/shop "$repo_root/.github/workflows/last-checked-main.sh" "$2") 2> "$tmp_root/start.log"
}
commit() { git -C "$TEST_REPO" rev-parse "HEAD~$1"; }
unknown=0000000000000000000000000000000000000001
[[ $(start "$(commit 1) $(commit 2)" "$(commit 0)") == "$(commit 1)" ]] || fail 'the start must be the newest passed run'
[[ $(start "$(commit 0) $(commit 2)" "$(commit 1)") == "$(commit 2)" ]] || fail 'an older commit must not start at a newer one'
[[ $(start "$unknown|$(commit 2)" "$(commit 0)") == "$(commit 2)" ]] || fail 'the start can be on a later page'
first=$(git -C "$TEST_REPO" rev-list --max-parents=0 HEAD)
for pages in '' "$unknown" "$(commit 0)"; do
  [[ $(start "$pages" "$(commit 1)") == "$first" ]] || fail "without a passed run the whole history must be checked: $pages"
done
if start broken "$(commit 1)"; then fail 'the check must stop when GitHub does not answer'; fi
[[ -s $tmp_root/start.log ]] || fail 'a missing answer must say why'

git ls-files --error-unmatch .github/workflows/validate-ci-results.sh >/dev/null || fail 'aggregate validator is not tracked'
if ! awk '/^  ci-result:/{in_ci_result=1} in_ci_result && /uses: actions\/checkout@v[0-9]+/{found=1} END{exit !found}' "$workflow"; then
  fail 'aggregate validation job must check out the repository'
fi

for required in \
  '  pull_request:' \
  '    branches: [main]' \
  '      build: ${{ steps.changes.outputs.build }}' \
  '      server: ${{ steps.changes.outputs.server }}' \
  '      web: ${{ steps.changes.outputs.web }}' \
  '  linux-build:' \
  '  go-tests:' \
  '      - go-tests' \
  '            run: make test-coverage' \
  '            run: make test-without-coverage' \
  '        run: ${{ matrix.run }}' \
  '        run: make lint' \
  '          make --jobs=3 --output-sync=target --no-print-directory fmt-check vet frontend-check' \
  "run: go test ./internal/localstack -run '^TestStartGuideMatchesTheComposeFile\$'" \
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
  "needs.ci-result.outputs.newest == 'true'" \
  'BASE_SHA=$(.github/workflows/last-checked-main.sh "$HEAD_SHA")' \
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
# The quick answer comes first only when it waits for no other job.
if sed -n '/^  quick-answer:$/,/^    steps:/p' "$workflow" | grep -qE '^    (needs|if):'; then
  fail 'the quick answer must not wait for another job or be skipped'
fi
# On main, a run that started ends, and a newer run replaces only one that waits. That is safe because main skips nothing.
# A run started again keeps out of that group, or it could replace the newest commit's run.
grep -Fq "  group: ci-\${{ github.event.pull_request.number || github.run_attempt > 1 && github.run_id || 'main' }}" "$workflow" || fail 'first runs of main must share one group, and runs started again must not'
grep -Fq "  cancel-in-progress: \${{ github.event_name == 'pull_request' }}" "$workflow" || fail 'only a pull request may stop a run that has started'
# CI result waits for every other job except the images that are published after it, and hands each result to the validator.
waits=$(sed -n '/^  ci-result:$/,/^    steps:/s/^      - //p' "$workflow" | sort)
all_jobs=$(sed -n '/^jobs:$/,$s/^  \([a-z0-9-]*\):$/\1/p' "$workflow" | grep -vxE 'ci-result|dev-images' | sort)
[[ $waits == "$all_jobs" ]] || fail "CI result must wait for every job: $(diff <(echo "$waits") <(echo "$all_jobs"))"
for job in $all_jobs; do
  name=$(sed -nE "s/^          ([A-Z0-9_]+_RESULT): \\$\{\{ needs\.$job\.result \}\}\$/\1/p" "$workflow")
  [[ -n $name ]] || fail "CI result does not look at $job"
  grep -qE "^expect .* $name\$" "$validator" || fail "the validator does not check $name"
done

# Each job runs with its group, and the aggregate looks at every job.
either="needs.classify.outputs.server != 'false' || needs.classify.outputs.web != 'false'"
while IFS='|' read -r job condition; do
  block=$(sed -n "/^  $job:\$/,/^    steps:/p" "$workflow")
  grep -Fq -- "$condition" <<< "$block" || fail "$job must run when: $condition"
  grep -Fq -- "needs.$job.result" "$workflow" || fail "CI result does not look at $job"
done <<JOBS
linux-build|if: "!cancelled() && needs.classify.outputs.build != 'false'"
go-tests|if: "!cancelled() && needs.classify.outputs.server != 'false'"
postgres-store-integration|if: "!cancelled() && needs.classify.outputs.server != 'false'"
sandbox-docker|if: "!cancelled() && needs.classify.outputs.server != 'false'"
end-to-end-sandbox|if: "!cancelled() && needs.classify.outputs.server != 'false'"
end-to-end|if: "!cancelled() && ($either)"
journeys|if: "!cancelled() && ($either)"
dashboard-browser-e2e|if: "!cancelled() && needs.classify.outputs.web != 'false'"
real-server-browser-tests|if: "!cancelled() && needs.classify.outputs.server != 'false' && needs.classify.outputs.web == 'false'"
changed-browser-tests|if: "!cancelled() && needs.classify.outputs.web != 'false' && github.event_name == 'pull_request'"
JOBS

# Six parts with one list of six weights: a missing part or a part with other weights loses tests without an error.
for part in 1 2 3 4 5 6; do
  [[ $(grep -c "args: --shard=$part/6\$" "$workflow") == 1 ]] || fail "browser test part $part of 6 must run exactly once"
done
[[ $(grep -cE "weights: (&dashboard-weights '[0-9]+(:[0-9]+){5}'|\*dashboard-weights)\$" "$workflow") == 6 ]] || fail 'all six browser test parts must use the same six weights'

# The test of the design library runs once, with the accounts.
grep -Fq '"test:e2e:accounts": "node --test library.test.mjs && ' "$repo_root/frontend/package.json" || fail 'the accounts part must test the design library'
grep -Fq '            script: test:e2e:accounts' "$workflow" || fail 'no part runs the accounts tests'

echo 'All CI change classifier and workflow contract tests passed.'

package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const projectTestSentinel = "SENTINEL-project-token-do-not-leak-0123456789"
const projectTestJobID = "2f0c3a9e-6b1d-4c2a-9d3e-5f6a7b8c9d0e"

// projectGit runs git in dir with a fixed identity and no user or system config.
func projectGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Seed", "GIT_AUTHOR_EMAIL=seed@example.test", "GIT_COMMITTER_NAME=Seed", "GIT_COMMITTER_EMAIL=seed@example.test", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// projectRemote makes a bare repository at <remotes>/octo/widget.git whose main
// branch holds one commit, and returns the remotes directory and a seed
// checkout that can push further commits.
func projectRemote(t *testing.T) (remotes, seed string) {
	t.Helper()
	remotes = resolvedTempDir(t)
	bare := filepath.Join(remotes, "octo", "widget.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o700); err != nil {
		t.Fatal(err)
	}
	projectGit(t, remotes, "init", "-q", "--bare", "--initial-branch=main", bare)
	seed = resolvedTempDir(t)
	projectGit(t, seed, "init", "-q", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectGit(t, seed, "add", "README.md")
	projectGit(t, seed, "commit", "-q", "-m", "first")
	projectGit(t, seed, "push", "-q", bare, "main")
	return remotes, seed
}

func useProjectGitHub(t *testing.T, remotes, apiURL string) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
	gitBase, apiBase := githubProjectGitBase, githubProjectAPIBase
	githubProjectGitBase, githubProjectAPIBase = remotes, apiURL
	t.Cleanup(func() { githubProjectGitBase, githubProjectAPIBase = gitBase, apiBase })
}

func testProject(alias string) remoteWorkerGitHubProject {
	return remoteWorkerGitHubProject{Alias: alias, Repository: "octo/widget", BaseBranch: "main", Token: projectTestSentinel, CommitName: "Octo User", CommitEmail: "4242+octo-user@users.noreply.github.com"}
}

func projectsRootForTest(t *testing.T) string {
	t.Helper()
	root, err := remoteProjectsRoot()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// assertNoSentinel fails if the token appears in any file under dir. Git
// objects are compressed, so a plain-text match there would be a real leak.
func assertNoSentinel(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), projectTestSentinel) {
			t.Errorf("token found in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRemoteProjectClonesFetchesAndRecoversBrokenCheckout(t *testing.T) {
	remotes, seed := projectRemote(t)
	useProjectGitHub(t, remotes, "http://127.0.0.1:1")
	project := testProject("widget-two")
	path, err := prepareRemoteProject(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(projectsRootForTest(t), "widget-two") {
		t.Fatalf("clone path = %q", path)
	}
	if got := projectGit(t, path, "status", "--porcelain"); got != "" {
		t.Fatalf("project root is not clean: %q", got)
	}
	if got := projectGit(t, path, "config", "--get", "remote.origin.url"); got != filepath.Join(remotes, "octo", "widget.git") {
		t.Fatalf("origin = %q", got)
	}

	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("second\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectGit(t, seed, "commit", "-q", "-am", "second")
	projectGit(t, seed, "push", "-q", filepath.Join(remotes, "octo", "widget.git"), "main")
	if _, err := prepareRemoteProject(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(path, "README.md")); string(data) != "second\n" {
		t.Fatalf("later use did not fetch the new commit: %q", data)
	}

	if err := os.WriteFile(filepath.Join(path, ".git", "HEAD"), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareRemoteProject(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(path, "README.md")); string(data) != "second\n" {
		t.Fatalf("broken checkout was not re-cloned: %q", data)
	}
	assertNoSentinel(t, projectsRootForTest(t))
	assertNoSentinel(t, remotes)
}

func TestRemoteProjectRefusedFilter(t *testing.T) {
	remotes, seed := projectRemote(t)
	useProjectGitHub(t, "file://"+remotes, "http://127.0.0.1:1")
	rejectHistoryFilter(t)
	project := testProject("widget-shallow")
	for _, text := range []string{"first\n", "second\n"} {
		if text == "second\n" {
			mustWrite(t, filepath.Join(seed, "README.md"), text, 0600)
			projectGit(t, seed, "commit", "-qam", "update")
			projectGit(t, seed, "push", filepath.Join(remotes, "octo/widget.git"), "main")
		}
		path, err := prepareRemoteProject(t.Context(), project)
		if err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(path, "README.md")); err != nil || string(data) != text {
			t.Fatalf("checkout = %q, %v", data, err)
		}
	}
}

func rejectHistoryFilter(t *testing.T) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "git"), `#!/bin/sh
case " $* " in
  *' clone '*' --filter=blob:none '*)
    for destination; do :; done
    mkdir -p "$destination/.git" || exit 1
    echo incomplete > "$destination/.git/partial"
    kill -KILL $$ ;;
  *' --filter=blob:none '*) exit 128 ;;
esac
exec '`+git+`' "$@"
`, 0700)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRemoteProjectIsolatesCloneAndFetch(t *testing.T) {
	remotes, seed := projectRemote(t)
	projectGit(t, filepath.Join(remotes, "octo/widget.git"), "config", "uploadpack.allowFilter", "true")
	useProjectGitHub(t, "file://"+remotes, "http://127.0.0.1:1")
	project := testProject("widget-private")
	root := projectsRootForTest(t)
	path := filepath.Join(root, project.Alias)
	origin := "file://" + filepath.Join(remotes, "octo/widget.git")
	dir := resolvedTempDir(t)
	marker := filepath.Join(dir, "ran")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// Change the URL rewrite after origin validation, just before the fetch.
	wrapper := `#!/bin/sh
export GIT_ALLOW_PROTOCOL=file
if test -n "$FACTORY_GITHUB_TOKEN"; then
  case " $* " in
    *' clone '*) echo clone ;;
    *' fetch '*) echo fetch
      printf '\n[url "https://other.invalid/"]\n insteadOf = %s\n' '` + origin + `' >> '` + path + `/.git/config' ;;
    *) echo unexpected ;;
  esac >> '` + dir + `/calls'
  case "$2" in '` + root + `'*) touch '` + marker + `' ;; esac
  test "$(pwd -P)" = "$(cd "$2" && pwd -P)" || touch '` + marker + `'
  test "$HOME" = "$2/home" && test "$XDG_CONFIG_HOME" = "$HOME/.config" || touch '` + marker + `'
  case " $* " in *"--git-dir=` + path + `"*) touch '` + marker + `' ;; esac
fi
exec '` + git + `' "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := prepareRemoteProject(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	included := filepath.Join(dir, "included")
	projectGit(t, dir, "config", "--file", included, "credential.helper", "!touch "+marker)
	projectGit(t, path, "config", "include.path", included)
	projectGit(t, path, "config", "http.sslVerify", "false")
	monitor := filepath.Join(dir, "monitor")
	if err := os.WriteFile(monitor, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	projectGit(t, path, "config", "core.fsmonitor", monitor)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("new tip\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectGit(t, seed, "commit", "-qam", "new tip")
	projectGit(t, seed, "push", origin, "main")
	if err := updateRemoteProject(context.Background(), project, path, origin); err != nil {
		t.Error(err)
	}
	if got := projectGit(t, path, "rev-parse", "HEAD"); got != projectGit(t, seed, "rev-parse", "HEAD") {
		t.Error("checkout did not advance to the new tip")
	}
	if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(calls) != "clone\nfetch\nfetch\n" {
		t.Errorf("authenticated commands = %q, %v", calls, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Error("checkout program ran or authenticated command used a shared directory")
	}
}

func TestRemoteProjectRemovesCheckoutWithRewrittenOrigin(t *testing.T) {
	remotes, _ := projectRemote(t)
	useProjectGitHub(t, remotes, "http://127.0.0.1:1")
	project := testProject("widget-rewrite")
	path, err := prepareRemoteProject(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	projectGit(t, path, "config", "url.file:///nowhere/.insteadOf", remotes+"/")
	if _, err := prepareRemoteProject(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	configFile, err := os.ReadFile(filepath.Join(path, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configFile), "insteadOf") {
		t.Fatal("rewritten checkout was reused")
	}
}

func TestRemoteProjectRejectsEscapingAliases(t *testing.T) {
	remotes, _ := projectRemote(t)
	useProjectGitHub(t, remotes, "http://127.0.0.1:1")
	root := projectsRootForTest(t)
	for _, alias := range []string{"", ".", "..", "../escape", "a/b", "Upper", "-leading", ".hidden"} {
		if _, err := prepareRemoteProject(context.Background(), remoteWorkerGitHubProject{Alias: alias, Repository: "octo/widget", BaseBranch: "main", Token: projectTestSentinel}); err == nil {
			t.Errorf("alias %q was accepted", alias)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(root)); len(entries) != 0 {
		t.Fatalf("escaping alias created files: %v", entries)
	}
}

// projectFakeController serves one project claim, then records heartbeats,
// provider intents and the finish call.
type projectFakeController struct {
	t          *testing.T
	secret     string
	mu         sync.Mutex
	claims     int
	project    remoteWorkerGitHubProject
	intents    []string
	finishBody map[string]any
}

func (f *projectFakeController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+f.secret {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var request map[string]any
	_ = json.Unmarshal(body, &request)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/v1/worker/claims":
		if f.claims > 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.claims++
		_, _ = fmt.Fprintf(w, `{"github_project":{"alias":%q,"repository":%q,"base_branch":%q,"token":%q,"commit_name":%q,"commit_email":%q},"publication":{"provider":"github","repository":%q,"base_branch":%q},"job":{"id":%q,"request":{"repository":%q,"task":"add a note"}},"attempt":{"job_id":%q,"generation":1,"owner_token":%q,"worker_id":%q,"boot_id":%q}}`,
			f.project.Alias, f.project.Repository, f.project.BaseBranch, f.project.Token, f.project.CommitName, f.project.CommitEmail,
			f.project.Repository, f.project.BaseBranch,
			projectTestJobID, f.project.Alias, projectTestJobID, strings.Repeat("ab", 32), request["worker_id"], request["boot_id"])
	case strings.HasSuffix(r.URL.Path, "/heartbeat"):
		_, _ = w.Write([]byte(`{"cancellation_requested":false}`))
	case strings.HasSuffix(r.URL.Path, "/provider-intent"):
		f.intents = append(f.intents, string(body))
		_, _ = w.Write([]byte(`{"status":"recorded"}`))
	case strings.HasSuffix(r.URL.Path, "/finish"):
		f.finishBody = request
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestRemoteWorkerProjectAttemptPublishesWithoutLeakingToken(t *testing.T) {
	runProjectAttemptScenario(t, false)
}

func TestRemoteWorkerProjectCommitsIgnoreWorkerOperatorIdentity(t *testing.T) {
	runProjectAttemptScenario(t, true)
}

func runProjectAttemptScenario(t *testing.T, operatorIdentity bool) {
	remotes, _ := projectRemote(t)
	bare := filepath.Join(remotes, "octo", "widget.git")
	branch := "factory/job/" + projectTestJobID
	var prRequests []map[string]any
	var prMu sync.Mutex
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+projectTestSentinel {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		prMu.Lock()
		prRequests = append(prRequests, request)
		prMu.Unlock()
		head := projectGit(t, bare, "rev-parse", "refs/heads/"+branch)
		_, _ = fmt.Fprintf(w, `{"number":1,"state":"open","body":%q,"html_url":"https://github.com/octo/widget/pull/1","head":{"ref":%q,"sha":%q},"base":{"ref":"main","repo":{"full_name":"octo/widget"}}}`, request["body"], branch, head)
	}))
	defer api.Close()
	useProjectGitHub(t, remotes, api.URL)

	state := os.Getenv("XDG_STATE_HOME")
	captured := filepath.Join(resolvedTempDir(t), "env.txt")
	harnessPath := filepath.Join(state, "agent")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nenv > %q\ngit merge-base --is-ancestor origin/main HEAD\necho agent > change.txt\nprintf 'agent reply\\n'\n", captured)
	if err := os.WriteFile(harnessPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(state, "secret")
	const secret = "project-test-worker-secret-0123456789abcdef"
	fake := &projectFakeController{t: t, secret: secret, project: testProject("widget-two")}
	controller := httptest.NewServer(fake)
	defer controller.Close()

	config := restserver.RemoteWorkerConfig{
		ControllerBaseURL:  controller.URL,
		VerificationChecks: [][]string{{"git", "merge-base", "--is-ancestor", "origin/main", "HEAD"}},
		AllowInsecureHTTP:  true,
		SharedSecretFile:   secretFile,
		WorkerID:           "project-worker",
		MaxConcurrentJobs:  1,
		Repositories:       map[string]string{"widget-two": t.TempDir()},
		HarnessProfiles:    map[string]restserver.RemoteHarnessConfig{"agent": {Adapter: "pi", Executable: harnessPath, Repositories: []string{"widget-two"}}},
		Limits:             restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096},
	}
	client, err := newRemoteWorkerClient(config, []byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	client.bootID = "project-boot"
	if operatorIdentity {
		config.CommitName, config.CommitEmail = "Worker Operator", "operator@example.test"
	}
	client.configureProjects(config)
	if !client.githubProjects {
		t.Fatal("Compose-shaped Worker config does not advertise github_projects")
	}
	claim, err := client.claim(context.Background(), "project-claim-1")
	if err != nil || claim == nil {
		t.Fatalf("claim = %v, %v", claim, err)
	}
	if claim.GitHubProject == nil || claim.GitHubProject.Token != projectTestSentinel {
		t.Fatalf("project claim did not carry the token: %+v", claim.GitHubProject)
	}
	if err := runRemoteWorkerAttempt(context.Background(), config, client, *claim); err != nil {
		t.Fatal(err)
	}
	if claim.GitHubProject.Token != "" {
		t.Fatal("token was not dropped after the attempt")
	}
	if got := projectGit(t, bare, "log", "-1", "--format=%an <%ae>|%cn <%ce>", "refs/heads/"+branch); got != "Octo User <4242+octo-user@users.noreply.github.com>|Octo User <4242+octo-user@users.noreply.github.com>" {
		t.Fatalf("project commit identity = %q", got)
	}
	if projectGit(t, bare, "rev-parse", "--verify", "refs/heads/"+branch) == "" {
		t.Fatal("job branch was not pushed")
	}
	prMu.Lock()
	if len(prRequests) != 1 || prRequests[0]["head"] != branch || prRequests[0]["base"] != "main" {
		t.Fatalf("pull request requests = %+v", prRequests)
	}
	prMu.Unlock()
	if len(fake.intents) != 1 || !strings.Contains(fake.intents[0], `"commit"`) {
		t.Fatalf("provider intent = %v", fake.intents)
	}
	if fake.finishBody["status"] != string(restjobs.StatusSucceeded) {
		t.Fatalf("finish = %+v", fake.finishBody)
	}
	publication, _ := fake.finishBody["publication"].(map[string]any)
	outcome, _ := publication["outcome"].(map[string]any)
	if outcome["number"] != float64(1) || outcome["repository"] != "octo/widget" {
		t.Fatalf("publication outcome = %+v", publication)
	}
	environment, err := os.ReadFile(captured)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(environment), projectTestSentinel) {
		t.Fatal("token reached the coding agent environment")
	}
	assertNoSentinel(t, state)
	assertNoSentinel(t, remotes)
}

func TestGitLabWorkerServesOnlyPublicGitLinks(t *testing.T) {
	client := &remoteWorkerClient{workerID: "worker", bootID: "boot"}
	client.configureProjects(restserver.RemoteWorkerConfig{
		Provider:        restserver.ProviderConfig{Backend: "gitlab"},
		HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"agent": {Adapter: "pi"}},
	})
	if client.githubProjects || !client.gitProjects {
		t.Errorf("advertised github_projects=%v git_projects=%v", client.githubProjects, client.gitProjects)
	}
	claim := &remoteWorkerClaim{
		Job:        remoteWorkerJob{ID: projectTestJobID},
		Attempt:    remoteWorkerAttempt{JobID: projectTestJobID, Generation: 1, WorkerID: client.workerID, BootID: client.bootID, OwnerToken: strings.Repeat("ab", 32)},
		GitProject: &remoteWorkerGitLinkProject{Alias: "widget", URL: "https://gitlab.com/group/widget"},
	}
	claim.Job.Request.Repository = "widget"
	if _, err := client.validateClaim(claim); err != nil {
		t.Fatalf("public Git link refused: %v", err)
	}
	project := testProject("widget")
	claim.GitProject = nil
	claim.GitHubProject = &project
	claim.Publication = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: project.Repository, BaseBranch: project.BaseBranch}
	// Reject mixed mode even if the capability was advertised by mistake.
	client.githubProjects = true
	if _, err := client.validateClaim(claim); err == nil || !strings.Contains(err.Error(), "attempt requires operator inspection") {
		t.Fatalf("GitHub project claim error = %v", err)
	}
}

func TestRemoteWorkerRejectsProjectClaimsWithoutCapability(t *testing.T) {
	const secret = "project-test-worker-secret-0123456789abcdef"
	fake := &projectFakeController{t: t, secret: secret, project: testProject("widget-two")}
	controller := httptest.NewServer(fake)
	defer controller.Close()
	secretFile := filepath.Join(t.TempDir(), "secret")
	client, err := newRemoteWorkerClient(restserver.RemoteWorkerConfig{ControllerBaseURL: controller.URL, AllowInsecureHTTP: true, SharedSecretFile: secretFile, WorkerID: "project-worker", Repositories: map[string]string{"widget": t.TempDir()}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"agent": {Adapter: "pi", Executable: "/bin/true", Repositories: []string{"widget"}}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096}}, []byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	client.bootID = "project-boot"
	if _, err := client.claim(context.Background(), "project-claim-2"); err == nil {
		t.Fatal("a Worker without the github_projects capability accepted a project claim")
	}
}

// The update must bring new files, but not the contents of superseded files.
// The marker shows the update reused the checkout rather than cloning again.
func TestRemoteProjectUpdateNeedsNoLazyFetch(t *testing.T) {
	remotes, seed := projectRemote(t)
	bare := filepath.Join(remotes, "octo", "widget.git")
	projectGit(t, bare, "config", "uploadpack.allowFilter", "true")
	old := projectGit(t, seed, "rev-parse", "HEAD:README.md")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("current\n"), 0600); err != nil {
		t.Fatal(err)
	}
	projectGit(t, seed, "commit", "-qam", "replace readme")
	projectGit(t, seed, "push", "-q", bare, "main")
	useProjectGitHub(t, "file://"+remotes, "http://127.0.0.1:1")
	project := testProject("widget-blobs")
	path, err := prepareRemoteProject(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, ".git", "factory-marker"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "temporary.bin"), make([]byte, 8<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	projectGit(t, seed, "add", "temporary.bin")
	projectGit(t, seed, "commit", "-qm", "add temporary file")
	intermediate := projectGit(t, seed, "rev-parse", "HEAD:temporary.bin")
	projectGit(t, seed, "rm", "-q", "temporary.bin")
	if err := os.MkdirAll(filepath.Join(seed, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "docs", "new.txt"), []byte("fresh-upstream-content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectGit(t, seed, "add", "docs/new.txt")
	projectGit(t, seed, "commit", "-q", "-m", "add docs")
	projectGit(t, seed, "push", "-q", bare, "main")

	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := resolvedTempDir(t)
	marker := filepath.Join(dir, "downloaded")
	wrapper := `#!/bin/sh
set -e
'` + git + `' "$@"
if test -n "$FACTORY_GITHUB_TOKEN"; then
  unset FACTORY_GITHUB_TOKEN
  if GIT_NO_LAZY_FETCH=1 '` + git + `' cat-file -e '` + intermediate + `'; then
    touch '` + marker + `'
  fi
fi
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := prepareRemoteProject(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("private fetch downloaded the large intermediate blob")
	}
	if _, err := os.Stat(filepath.Join(path, ".git", "factory-marker")); err != nil {
		t.Fatal("update re-cloned the checkout instead of reusing it")
	}
	if err := os.Rename(bare, bare+".away"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Rename(bare+".away", bare) })
	if config := projectGit(t, path, "config", "--local", "--list"); strings.Contains(config, "factory-transfer") || strings.Contains(config, "factory-fetch-") {
		t.Fatal("temporary fetch remote persisted in checkout")
	}
	objects := projectGit(t, path, "rev-list", "--objects", "--missing=print", "HEAD")
	if !strings.Contains(objects, "?"+old) {
		t.Fatal("downloaded the superseded README")
	}
	if !strings.Contains(objects, "?"+intermediate) {
		t.Fatal("downloaded the large intermediate blob during update")
	}
	if got := projectGit(t, path, "show", "HEAD:docs/new.txt"); got != "fresh-upstream-content" {
		t.Fatalf("new blob not local: %q", got)
	}
	if got := projectGit(t, path, "status", "--porcelain"); got != "" {
		t.Fatalf("checkout not clean: %q", got)
	}
}

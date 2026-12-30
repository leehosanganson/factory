//go:build linux

package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const outsideSecret = "OUTSIDE-SECRET-7f3a91"

// agentGitCase is what an agent leaves in its worktree in its first run. The scripts name four things outside the
// worktree: $MARK, a program that records that it ran; $HOOKS, a folder with that program under every hook name;
// $REPO, a repository whose own config names the program; and $FILES, a folder with a secret file.
type agentGitCase struct {
	name, script string
	// changes are the paths the first run must list.
	changes string
}

const nestedRepositoryScript = `mkdir -p nested && cd nested && echo 1 > file.txt && git init -q . &&
git add -A && git -c user.name=A -c user.email=a@example.invalid commit -qm nested
`

var agentGitCases = []agentGitCase{
	{"fsmonitor", nestedRepositoryScript + `git config core.fsmonitor "$MARK"`, "f.txt nested/file.txt"},
	{"hooks path", nestedRepositoryScript + `git config core.hooksPath "$HOOKS"`, "f.txt nested/file.txt"},
	{"filters", nestedRepositoryScript + `for k in clean smudge process; do git config filter.x.$k "$MARK"; done
git config diff.x.textconv "$MARK"; git config diff.x.command "$MARK"
echo '* filter=x diff=x' > .gitattributes; echo '* filter=x diff=x' > ../.gitattributes`, ".gitattributes f.txt nested/.gitattributes nested/file.txt"},
	{"git file that points outside", `mkdir -p nested && echo 1 > nested/file.txt && echo "gitdir: $REPO/.git" > nested/.git`, "f.txt nested/file.txt"},
	{"git file that points nowhere", `mkdir -p nested && echo 1 > nested/file.txt && echo "gitdir: /nowhere/.git" > nested/.git`, "f.txt nested/file.txt"},
	{"empty nested repository", `mkdir -p nested && echo 1 > nested/file.txt && git init -q nested`, "f.txt nested/file.txt"},
	{"repository in a tracked folder", `cd tracked && git init -q . && git add -A && git -c user.name=A -c user.email=a@example.invalid commit -qm nested
git config core.fsmonitor "$MARK"; git config filter.x.clean "$MARK"; echo '* filter=x' > .gitattributes`, "f.txt tracked/.gitattributes"},
	{"submodule entry", nestedRepositoryScript + `cd .. && printf '[submodule "nested"]\n\tpath = nested\n\turl = %s\n\tupdate = !%s\n' "$REPO" "$MARK" > .gitmodules`, ".gitmodules f.txt nested/file.txt"},
	{"repository in place of a tracked file", `rm README.md && mkdir README.md && cd README.md` + repositoryInPlaceScript, "README.md README.md/.gitattributes README.md/a f.txt"},
	{"repository in place of a tracked link", `rm link && mkdir link && cd link` + repositoryInPlaceScript, "f.txt link link/.gitattributes link/a"},
	{"repository in a folder that is ignored until the next run", `echo ignored/ > .gitignore && mkdir ignored && cd ignored` + repositoryInPlaceScript, ".gitignore f.txt"},
	{"folder replaced by a link", `rm -rf tracked && ln -s "$FILES" tracked`, "f.txt tracked tracked/keep.txt"},
	{"file replaced by a link", `rm README.md && ln -s "$FILES/secret.txt" README.md`, "README.md f.txt"},
}

// repositoryInPlaceScript makes the current folder a repository with one commit and settings that name a program.
const repositoryInPlaceScript = `
git init -q . && echo x > a && git add a
git -c user.name=A -c user.email=a@example.invalid commit -qm x
git config core.fsmonitor "$MARK"
git config filter.x.clean "$MARK"; echo '* filter=x' > .gitattributes`

// secondRunScript edits what the first run left, with the same file size, so Git must read the files again.
const secondRunScript = `echo 2 > f.txt; if [ -d nested ]; then echo 2 > nested/file.txt; fi
if [ -d tracked/.git ]; then echo kept > tracked/keep.txt; fi
for d in README.md link ignored; do if [ -d $d ] && [ ! -L $d ]; then echo y > $d/a; fi; done
if [ -d ignored ]; then rm .gitignore; fi`

// agentGitFixture is the outside world of one case.
type agentGitFixture struct {
	outside, marker string
	env             []string
	before          string
}

func newAgentGitFixture(t *testing.T) agentGitFixture {
	t.Helper()
	// Git refuses to add a nested repository with another hash, which would hide what this test looks for.
	t.Setenv("GIT_DEFAULT_HASH", "sha1")
	outside := filepath.Join(resolvedTempDir(t), "outside")
	f := agentGitFixture{outside: outside, marker: filepath.Join(resolvedTempDir(t), "marker")}
	program, hooks, repo, files := filepath.Join(outside, "program"), filepath.Join(outside, "hooks"), filepath.Join(outside, "repo"), filepath.Join(outside, "files")
	script := "#!/bin/sh\necho \"$0\" >> '" + f.marker + "'\ncat\n"
	mustWrite(t, program, script, 0o700)
	for _, hook := range []string{"pre-commit", "commit-msg", "post-commit", "post-checkout", "post-index-change", "reference-transaction", "pre-push", "fsmonitor-watchman"} {
		mustWrite(t, filepath.Join(hooks, hook), script, 0o700)
	}
	mustWrite(t, filepath.Join(files, "secret.txt"), outsideSecret+"\n", 0o600)
	mustWrite(t, filepath.Join(files, "keep.txt"), outsideSecret+"\n", 0o600)
	mustWrite(t, filepath.Join(repo, "file.txt"), outsideSecret+"\n", 0o600)
	testGit(t, repo, "init", "-q")
	// Git's tidying after a commit goes on in the background, so its lock file could be in the first snapshot only.
	testGit(t, repo, "config", "maintenance.auto", "false")
	testGit(t, repo, "add", "-A")
	testGit(t, repo, "-c", "user.name=O", "-c", "user.email=o@example.invalid", "commit", "-qm", "outside")
	testGit(t, repo, "config", "core.fsmonitor", program)
	testGit(t, repo, "config", "core.hooksPath", hooks)
	f.env = []string{"MARK=" + program, "HOOKS=" + hooks, "REPO=" + repo, "FILES=" + files, "PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "GIT_DEFAULT_HASH=sha1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	f.before = folderSnapshot(t, outside)
	return f
}

// assertUntouched checks that nothing outside the worktree ran, was changed, or was read into what the Worker keeps.
func (f agentGitFixture) assertUntouched(t *testing.T, kept ...string) {
	t.Helper()
	if ran, err := os.ReadFile(f.marker); err == nil {
		t.Errorf("the Worker ran a program the agent named: %s", ran)
	}
	if after := folderSnapshot(t, f.outside); after != f.before {
		t.Errorf("files outside the worktree changed\nbefore: %q\nafter: %q", f.before, after)
	}
	for i, text := range kept {
		if strings.Contains(text, outsideSecret) {
			t.Errorf("a file outside the worktree was read into result %d", i)
		}
	}
}

func mustSymlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// folderSnapshot is every path, mode and content under dir.
func folderSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		var data []byte
		if err == nil && entry.Type().IsRegular() {
			data, err = os.ReadFile(path)
		}
		// Git tidies a repository in the background after a commit, so its lock files may go during the walk.
		if path != dir && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		out.WriteString(path + " " + entry.Type().String() + "\n")
		out.Write(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// scriptAgent runs a shell script as the agent, in the host sandbox when host is set.
type scriptAgent struct {
	steps    *attemptSteps
	progress *heartbeatStep
	host     *hostsandbox.Sandbox
	script   string
	prompt   *string
	env      []string
}

func (a scriptAgent) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if a.steps != nil {
		task.OnStep(harness.StepEditing)
		if step := a.steps.take(); step != nil {
			*a.progress = *step
		}
	}
	if a.prompt != nil {
		*a.prompt = task.Prompt
	}
	cmd := a.host.Command(ctx, hostsandbox.Job{WorkDir: task.WorkDir, StateDir: task.StateDir}, "sh", "-ec", a.script)
	cmd.Dir, cmd.Env = task.WorkDir, a.env
	output, err := cmd.CombinedOutput()
	if err != nil {
		return harness.Reply{}, errors.New(err.Error() + ": " + string(output))
	}
	reply := "done " + string(output)
	if marker := askNoncePattern.FindString(task.Prompt); marker != "" {
		reply = strings.Replace(reply, "FACTORY-ASK-NONCE:", marker, 1)
	}
	return harness.Reply{Text: reply}, nil
}

// barePublisher publishes with the Worker's real push code. The git wrapper from localPush sends it to a local folder.
type barePublisher struct{}

func (barePublisher) Ping(context.Context) error { return nil }
func (barePublisher) Publish(ctx context.Context, r restprovider.PublishRequest) (restprovider.Outcome, error) {
	if err := restprovider.GitPushBranchWithToken(ctx, "made-up-token", r.Repository, r.Worktree, r.Branch, r.Commit); err != nil {
		return restprovider.Outcome{}, err
	}
	return restprovider.Outcome{Provider: "github", Repository: r.Repository, Branch: r.Branch, Commit: r.Commit, Number: 7, URL: "https://github.com/acme/widget/pull/7", State: "open"}, nil
}

// localPush makes a bare repository that already holds the project at root, as GitHub would, and routes a push of acme/widget to it. Git may use local files only.
func localPush(t *testing.T, root string) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(resolvedTempDir(t), "remote.git")
	testGit(t, root, "init", "-q", "--bare", "--object-format="+folderTestGit(t, root, "rev-parse", "--show-object-format"), bare)
	testGit(t, root, "push", "-q", bare, "HEAD:refs/heads/main")
	bin := t.TempDir()
	mustWrite(t, filepath.Join(bin, "git"), `#!/bin/sh
export GIT_ALLOW_PROTOCOL=file
case " $* " in *' push --porcelain '*|*' clone --template='*)
  export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0='url.`+bare+`.insteadOf' GIT_CONFIG_VALUE_0='`+restprovider.GitHubWebOrigin+`/acme/widget.git' ;;
esac
exec '`+real+`' "$@"
`, 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bare
}

// agentGitController answers the Worker and keeps what it was sent.
type agentGitController struct {
	update                     bool
	reviewBase                 string
	review                     *restjobs.RemotePublicationPolicy
	gitlab                     bool
	secretCheck                bool
	published                  string
	delivery, shortDeadline    bool
	cancelOn                   string
	zip                        []byte
	rejectIntent               bool
	rejectDownloads, downloads int
	finished                   remoteWorkerFinish
	finishBody, zipped         string
	// decide replaces the fake's own answer to a finish with that of a real store.
	decide    func(remoteWorkerFinish) error
	uncertain bool
}

// settle refuses an answer without changes after an uncertain push, as the Controller does.
func (c *agentGitController) settle(finish remoteWorkerFinish) error {
	if c.decide != nil {
		return c.decide(finish)
	}
	if finish.Status == restjobs.StatusSucceeded && finish.Publication == nil && c.uncertain {
		return restjobs.ErrInvalidTransition
	}
	c.uncertain = c.uncertain || finish.Publication != nil && finish.Publication.Uncertain
	return nil
}

func (c *agentGitController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	switch filepath.Base(r.URL.Path) {
	case "heartbeat":
		_, _ = w.Write([]byte(`{"cancellation_requested":false}`))
		return
	case "provider-intent":
		var intent struct {
			Description restprovider.Change
		}
		_ = json.Unmarshal(body, &intent)
		c.reviewBase = intent.Description.ReviewBase
		if c.rejectIntent {
			w.WriteHeader(http.StatusConflict)
			return
		}
		_, _ = w.Write([]byte(`{"status":"recorded"}`))
		return
	case "finish":
		c.finished = remoteWorkerFinish{}
		_ = json.Unmarshal(body, &c.finished)
		c.finishBody = string(body)
		if c.settle(c.finished) != nil {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"attempt_conflict","message":"conflict"}}`))
			return
		}
	case "download":
		c.downloads++
		if c.downloads <= c.rejectDownloads {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var download struct{ Zip []byte }
		_ = json.Unmarshal(body, &download)
		c.zip = download.Zip
		c.zipped = unzipText(download.Zip)
		_, _ = w.Write([]byte(`{"status":"recorded"}`))
		return
	}
	_, _ = w.Write([]byte(`{"status":"finished"}`))
}

// unzipText is the text of every file of a zip, and empty when data is no zip.
func unzipText(data []byte) string {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return ""
	}
	var out strings.Builder
	for _, file := range archive.File {
		out.WriteString(file.Name + "\n")
		if reader, err := file.Open(); err == nil {
			_, _ = io.Copy(&out, reader)
			reader.Close()
		}
	}
	return out.String()
}

func requireHostSandbox(t *testing.T, config hostsandbox.Config) *hostsandbox.Sandbox {
	t.Helper()
	sb, err := hostsandbox.Open(context.Background(), config)
	if err != nil {
		if os.Getenv("HOSTSANDBOX_REQUIRE") == "1" {
			t.Fatalf("host sandbox is required here: %v", err)
		}
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	return sb
}

func changedPaths(changes []restjobs.ChangedFile) string {
	var paths []string
	for _, change := range changes {
		paths = append(paths, change.Path)
	}
	return strings.Join(paths, " ")
}

// runScriptAttempt runs one attempt of a ticket through the Worker's own steps and returns its job ID. Run 1 continues in
// the workspace that run 0 left.
func runScriptAttempt(t *testing.T, controller *agentGitController, run int, agent harness.Runner, check []string, root, results string, publisher restprovider.Publisher) string {
	t.Helper()
	const threadID = "00000000-0000-4000-8000-000000000010"
	jobID := fmt.Sprintf("00000000-0000-4000-8000-%012d", 10+run)
	script, _ := agent.(scriptAgent)
	client := &remoteWorkerClient{baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{controller}}, secret: "made-up-secret", workerID: "worker", bootID: "boot", host: script.host}
	config := restserver.RemoteWorkerConfig{CommitName: "Human", CommitEmail: "human@example.invalid", VerificationChecks: [][]string{check}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "60s", HarnessOutputBytes: 4096}}
	if check == nil {
		config.VerificationChecks = nil
	}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: jobID, ThreadID: threadID, ThreadPosition: run + 1}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "worker", BootID: "boot"}}
	claim.Attempt.steps = script.steps
	claim.Job.Update = controller.update
	claim.Published = controller.published
	claim.Job.Request.Repository, claim.Job.Request.Task = "widget", "change the project"
	if publisher != nil {
		claim.Publication = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
		if controller.review != nil {
			claim.Publication = controller.review
		}
		if controller.gitlab {
			claim.Publication.Provider = "gitlab"
			claim.Publication.BaseURL = "https://gitlab.example.org"
		}
	}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	client.delivery.Store(controller.delivery)
	client.secretCheck.Store(controller.secretCheck)
	ctx := t.Context()
	if marker := controller.cancelOn; marker != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		go func() {
			for ctx.Err() == nil {
				if _, err := os.Stat(marker); err == nil {
					cancel()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	} else if controller.shortDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	if err := runRemoteHarnessAttempt(t.Context(), ctx, func() {}, heartbeat, config, client, claim, agent, root, results, publisher, ""); err != nil {
		t.Fatal(err)
	}
	return jobID
}

type reviewCheckoutCase struct {
	mode, movement, retry string
}

func TestReviewStart(t *testing.T) {
	for _, work := range []string{"commit", "draft", "agent-merge", "none"} {
		for _, update := range []bool{true, false} {
			for _, conflict := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/update=%v/conflict=%v", work, update, conflict), func(t *testing.T) {
					root, run := newDownloadTestRepo(t)
					results := resolvedTempDir(t)
					bare := localPush(t, root)
					const branch = "factory/job/00000000-0000-4000-8000-000000000010"
					previous := strings.TrimSpace(run("rev-parse", "HEAD"))
					c := &agentGitController{delivery: true}

					github := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						pr := restprovider.PullRequest{Number: 3, State: "open", URL: "https://github.com/acme/widget/pull/3"}
						pr.Head.Ref, pr.Head.Repo.FullName, pr.Head.SHA = branch, "acme/widget", folderTestGit(t, bare, "rev-parse", branch)
						pr.Base.Ref, pr.Base.Repo.FullName, pr.Base.SHA = "main", "acme/widget", folderTestGit(t, bare, "rev-parse", "main")

						json.NewEncoder(w).Encode(pr)
					})
					p := restprovider.NewGitHubPublisherWithTokenPush("fake", &http.Client{Transport: handlerTransport{github}}, restprovider.GitPushBranchWithToken)

					mustWrite(t, filepath.Join(root, "keep.txt"), "human\n", 0600)
					run("commit", "-qam", "human")
					run("push", bare, "HEAD:refs/heads/"+branch)
					head := folderTestGit(t, bare, "rev-parse", branch)
					c.review = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", PullNumber: 3, Branch: branch, PreviousCommit: head}
					script := "test -f project.txt"
					if work != "none" {
						setup := "echo local > gone.txt; exit 1"
						switch work {
						case "commit":
							setup = "echo local > gone.txt; git -c user.name=Test -c user.email=test@example.invalid commit -am local; exit 1"
						case "agent-merge":
							setup = "git -c user.name=Test -c user.email=test@example.invalid merge --no-ff --no-commit $(git -c user.name=Test -c user.email=test@example.invalid commit-tree HEAD^{tree} -p HEAD -m other) && " + setup
						}
						runScriptAttempt(t, c, 0, scriptAgent{script: setup}, []string{"true"}, root, results, p)
						script = "grep -qx local gone.txt && test ! -e project.txt || exit 1"
						if work == "agent-merge" {
							script += "; git rev-parse --verify MERGE_HEAD && git merge --quit || exit 1"
						}
						script += "; echo done > resumed"
					} else if conflict {
						script += " && grep -q '^<<<<<<< ' keep.txt && echo resolved > keep.txt"
					}
					run("switch", "--detach", previous)
					mustWrite(t, filepath.Join(root, "project.txt"), "new\n", 0600)
					if conflict {
						mustWrite(t, filepath.Join(root, "keep.txt"), "project\n", 0600)
					}
					run("add", ".")
					run("commit", "-qm", "project")
					run("push", bare, "HEAD:refs/heads/main")
					c.update = update
					var prompt string
					var progress heartbeatStep
					runScriptAttempt(t, c, 1, scriptAgent{script: script, prompt: &prompt, steps: &attemptSteps{}, progress: &progress}, []string{"true"}, root, results, p)
					merging := work == "none"
					if !merging && progress.Code != harness.StepEditing || merging && prompt != "" && progress.Code != "updating" {
						t.Fatalf("merge=%t agent progress=%q", merging, progress.Code)
					}
					if c.finished.Status != restjobs.StatusSucceeded || (prompt != "") != (!merging || !update || conflict) || (c.reviewBase != "") != merging {
						t.Fatalf("agent=%t merge=%t failure=%s", prompt != "", c.reviewBase != "", c.finished.Evidence.Failure)
					}
					if !merging && folderTestGit(t, bare, "show", branch+":gone.txt") != "local" {
						t.Fatal("lost unsent work")
					}
					if work == "commit" && update && !conflict {
						c.review.PreviousCommit = folderTestGit(t, bare, "rev-parse", branch)
						runScriptAttempt(t, c, 2, scriptAgent{script: "exit 1"}, []string{"true"}, root, results, p)
						if c.finished.Status != restjobs.StatusSucceeded || c.reviewBase == "" || folderTestGit(t, bare, "show", branch+":project.txt") != "new" {
							t.Fatal("update did not resume after publication", c.finished.Evidence.Failure)
						}
					}
				})
			}
		}
	}
}

func TestReviewCheckout(t *testing.T) {
	var cases []reviewCheckoutCase
	for _, mode := range []string{"failed-head", "resolved-cancel", "resolved-restore", "resolved-reset", "resolved-stage", "resolved-commit", "resolved-delete", "resolved-sandbox", "no-agent", "binary", "ticket-deleted", "project-deleted", "fresh", "question", "committed", "reset", "restore", "rewrite", "discard", "custom", "custom-end", "held-merge", "sequence", "returning", "corrected", "corrected-merge", "dirty", "rewritten", "conflict", "unresolved", "advanced", "update", "failed-check", "denied", "lookup", "fetch", "moved", "moved-again"} {
		cases = append(cases, reviewCheckoutCase{mode: mode})
	}
	testReviewCheckouts(t, cases)
}

func TestReviewRetry(t *testing.T) {
	var cases []reviewCheckoutCase
	for _, mode := range []string{"unresolved", "failed-check", "git-failed"} {
		for _, movement := range []string{"neither", "main", "ticket", "both"} {
			for _, retry := range []string{"update", "correction", "other-update", "other-correction"} {
				cases = append(cases, reviewCheckoutCase{mode, movement, retry})
			}
		}
	}
	testReviewCheckouts(t, cases)
}

func testReviewCheckouts(t *testing.T, cases []reviewCheckoutCase) {
	for _, tc := range cases {
		mode, movement, retry := tc.mode, tc.movement, tc.retry
		t.Run(filepath.Join(mode, movement, retry), func(t *testing.T) {
			root, run := newDownloadTestRepo(t)
			results := resolvedTempDir(t)
			custom := strings.HasPrefix(mode, "custom")
			if custom {
				mustWrite(t, filepath.Join(root, ".gitattributes"), "keep.txt conflict-marker-size=12\n", 0600)
				run("add", ".")
				run("commit", "-qm", "attributes")
			}
			bare := localPush(t, root)
			const branch = "factory/job/00000000-0000-4000-8000-000000000010"
			previous := strings.TrimSpace(run("rev-parse", "HEAD"))
			c := &agentGitController{delivery: true}
			reads := 0
			var staleHead string
			github := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				if mode == "denied" || mode == "lookup" {
					w.WriteHeader(map[string]int{"denied": 403, "lookup": 502}[mode])
					return
				}
				if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/3" {
					t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				pr := restprovider.PullRequest{Number: 3, State: "open", URL: "https://github.com/acme/widget/pull/3"}
				pr.Head.Ref, pr.Head.Repo.FullName, pr.Head.SHA = branch, "acme/widget", folderTestGit(t, bare, "rev-parse", branch)
				pr.Base.Ref, pr.Base.Repo.FullName, pr.Base.SHA = "main", "acme/widget", folderTestGit(t, bare, "rev-parse", "main")
				switch mode {
				case "update":
					// GitHub can still show the old head on the first read after a push.
					if staleHead != "" && pr.Head.SHA != staleHead {
						pr.Head.SHA, staleHead = staleHead, ""
					}
				case "fetch":
					folderTestGit(t, bare, "branch", "-D", branch)
				case "moved":
					if reads == 1 {
						pr.Head.SHA = previous
					}
				case "moved-again":
					pr.Base.SHA = strings.Repeat("c", 40)
				}
				json.NewEncoder(w).Encode(pr)
			})
			p := restprovider.NewGitHubPublisherWithTokenPush("fake", &http.Client{Transport: handlerTransport{github}}, restprovider.GitPushBranchWithToken)
			if mode == "returning" || mode == "dirty" {
				script := "echo ok"
				if mode == "dirty" {
					script = "echo draft > keep.txt; exit 1"
				}
				runScriptAttempt(t, c, 0, scriptAgent{script: script}, []string{"true"}, root, results, nil)
			}
			resolved := strings.HasPrefix(mode, "resolved-")
			decision := mode == "no-agent" || mode == "binary" || mode == "ticket-deleted" || mode == "project-deleted"
			switch mode {
			case "ticket-deleted":
				run("rm", "keep.txt")
			case "no-agent", "binary":
				mustWrite(t, filepath.Join(root, "other file"), "human\x00data", 0600)
				run("add", "other file")
				mustWrite(t, filepath.Join(root, "keep.txt"), "human\x00data", 0600)
			default:
				mustWrite(t, filepath.Join(root, "keep.txt"), "human\n", 0600)
			}
			run("commit", "-qam", "human")
			run("push", bare, "HEAD:refs/heads/"+branch)
			if mode == "rewritten" {
				previous = strings.Repeat("d", 40)
			}
			if mode == "returning" {
				previous = strings.TrimSpace(run("rev-parse", "HEAD"))
			}
			c.review = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", PullNumber: 3, Branch: branch, PreviousCommit: previous}
			script, check := "grep -qx human keep.txt", "true"
			head := folderTestGit(t, bare, "rev-parse", branch)
			writeSecret := "echo " + strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "") + " > draft.txt"
			if mode == "corrected-merge" {
				writeSecret += "; echo local > gone.txt"
			}
			if mode == "corrected" || mode == "corrected-merge" {
				c.secretCheck, c.published, c.review.PreviousCommit = true, head, head
				runScriptAttempt(t, c, 0, scriptAgent{script: writeSecret}, []string{"true"}, root, results, p)
				if c.finished.Evidence.Failure != restjobs.FailureSecret || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("first correction not held", c.finished.Evidence.Failure)
				}
			}
			clean := mode == "failed-head" || mode == "update" || mode == "reset" || mode == "restore" || mode == "rewrite" || mode == "failed-check" || mode == "git-failed"
			committed := mode == "committed" || mode == "sequence"
			c.update = resolved || decision || clean || mode == "conflict" || committed
			conflict := resolved || decision || mode == "conflict" || mode == "unresolved" || custom || committed
			if mode == "discard" || clean || conflict || mode == "advanced" || mode == "corrected-merge" || mode == "held-merge" {
				run("switch", "--detach", previous)
				mustWrite(t, filepath.Join(root, "project.txt"), "landed\n", 0600)
				if mode == "corrected-merge" || mode == "restore" || mode == "discard" {
					mustWrite(t, filepath.Join(root, "gone.txt"), "project\n", 0600)
				}
				if mode == "update" {
					staleHead = head
					mustWrite(t, filepath.Join(root, "large"), strings.Repeat("x", 5<<20), 0600)
					mustWrite(t, filepath.Join(root, "Makefile"), "test:\n\t@grep -qx landed project.txt && grep -qx human keep.txt && echo merged\n", 0600)
				}
				if mode == "failed-check" {
					mustWrite(t, filepath.Join(root, ".gitignore"), "dist\noutput-link\n", 0600)
				}
				switch {
				case mode == "project-deleted":
					run("rm", "keep.txt")
				case mode == "no-agent" || mode == "binary":
					mustWrite(t, filepath.Join(root, "other file"), "project\x00data", 0600)
					mustWrite(t, filepath.Join(root, "keep.txt"), "project\x00data", 0600)
				case conflict:
					mustWrite(t, filepath.Join(root, "keep.txt"), "project\n", 0600)
				}
				run("add", ".")
				run("commit", "-qm", "project")
				run("push", bare, "HEAD:refs/heads/main")
				script = "grep -qx landed project.txt || exit 1"
				if conflict {
					script += "; grep -q '^<<<<<<< ' keep.txt || exit 1"
				}
				if mode == "conflict" {
					script += "; printf 'human\\nproject\\n' > keep.txt"
				}
				check = "grep -qx landed project.txt && grep -qx human keep.txt"
				if mode == "failed-check" {
					check = `mkdir -p dist/sub logs && echo result > dist/sub/output.js && echo log > logs/dist && ln -s keep.txt output-link && echo failed; exit 1`
				} else if mode == "git-failed" {
					check = "echo failed; exit 1"
				}
			}
			if mode == "corrected" || mode == "corrected-merge" {
				script += "; echo safe > draft.txt"
			}
			switch mode {
			case "binary", "project-deleted", "ticket-deleted":
				want := "human"
				if mode == "ticket-deleted" {
					want = "project"
				}
				script = "grep -aq " + want + " keep.txt && echo chosen > keep.txt"
				check = "grep -qx chosen keep.txt"
			case "failed-head":
				check = "git reset --merge HEAD^ && echo moved; exit 1"
			case "resolved-cancel":
				c.cancelOn = filepath.Join(results, "committed")
				script += "; echo resolved > keep.txt; echo new > agent.txt"
				check = "echo replacement > keep.txt && git add -A && git -c user.name=Test -c user.email=test@example.invalid commit -m replacement && touch '" + c.cancelOn + "' && exec sleep 30"
			case "resolved-restore", "resolved-reset", "resolved-stage", "resolved-commit", "resolved-delete":
				script += "; git add keep.txt; git update-index --assume-unchanged keep.txt; echo resolved > keep.txt; echo new > agent.txt"
				check = map[string]string{
					"resolved-restore": "git restore --source=HEAD --staged --worktree .",
					"resolved-reset":   "git reset --merge",
					"resolved-stage":   "echo altered > keep.txt; git add -A",
					"resolved-commit":  "echo altered > keep.txt; git add -A && git -c user.name=Test -c user.email=test@example.invalid commit -m altered",
					"resolved-delete":  "rm keep.txt agent.txt",
				}[mode]
			case "reset":
				check = "git reset --merge"
			case "restore":
				check = "git restore --source=HEAD --staged --worktree ."
			case "rewrite":
				check = "echo altered > keep.txt; git -c user.name=Test -c user.email=test@example.invalid commit -am altered"
			case "discard":
				script += "; git restore --source=HEAD --staged --worktree gone.txt"
				check = "exit 1"
			case "custom-end":
				script = "echo '>>>>>>>>>>>> project' > keep.txt; rm .gitattributes"
				check = "exit 1"
			case "custom":
				script = "grep -q '^<<<<<<<<<<<< ' keep.txt && echo resolved > keep.txt"
				check = "grep -qx resolved keep.txt"
			case "corrected-merge":
				script, check = "echo safe > draft.txt", "true"
			}
			if mode == "question" {
				script = "echo valid > draft.txt; echo; echo 'FACTORY-ASK-NONCE: What next?'"
			}
			if committed {
				script += "; git add -A && git -c user.name=Test -c user.email=test@example.invalid commit -m unresolved"
				check = "exit 1"
			}
			if mode == "held-merge" {
				c.secretCheck, c.published, c.review.PreviousCommit = true, head, head
				script += "; " + writeSecret
			}
			var prompt string
			commands := []string{"sh", "-c", check}
			if mode == "update" {
				commands = nil // Detect the new Makefile on main.
			}
			if mode == "no-agent" {
				runScriptAttempt(t, c, 1, nil, commands, root, results, p)
				e := c.finished.Evidence
				if e.Failure != restjobs.FailureReviewConflict || !strings.Contains(e.Reply, "need a decision") || !strings.Contains(e.Reply, "keep.txt") || !strings.Contains(e.Reply, "other file") || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("missing conflict names or reason", e.Failure)
				}
				return
			}
			var runner harness.Runner = scriptAgent{script: script, prompt: &prompt}
			if mode == "resolved-sandbox" {
				executor, _, _ := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, work, out string) error {
					data, err := os.ReadFile(filepath.Join(work, sandbox.JobFile))
					if err != nil {
						return err
					}
					spec, err := sandbox.DecodeJobSpec(data)
					if err != nil {
						return err
					}
					r := succeeded("done")
					if spec.Mode == sandbox.ModeAgent && len(spec.Checks) == 0 {
						r.files = map[string]string{"keep.txt": "resolved", "agent.txt": "new"}
					} else if spec.Mode == sandbox.ModeChecks && len(spec.Checks) == 1 {
						if got, err := os.ReadFile(filepath.Join(work, "keep.txt")); err != nil || string(got) != "resolved" {
							return errors.New("checks did not get the resolution")
						}
						r.files = map[string]string{"keep.txt": "altered"}
						r.checks = []sandbox.CheckResult{{Name: spec.Checks[0].Name, Outcome: sandbox.CheckPassed}}
					} else {
						return errors.New("expected separate resolution and check turns")
					}
					return r.write(t, out)
				})
				runner = testAgent(executor)
			}
			runScriptAttempt(t, c, 1, runner, commands, root, results, p)
			if clean && prompt != "" {
				t.Fatal("started agent for clean update")
			}
			switch mode {
			case "binary", "project-deleted", "ticket-deleted":
				want := map[string]string{"binary": "ticket changed, project changed", "project-deleted": "ticket changed, project deleted", "ticket-deleted": "ticket deleted, project changed"}[mode]
				if !strings.Contains(prompt, "keep.txt") || !strings.Contains(prompt, want) || c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", branch+":keep.txt") != "chosen" {
					t.Fatal("missing conflict decision", c.finished.Evidence.Failure)
				}
			case "failed-head", "resolved-cancel":
				dir := filepath.Join(results, aliasDirectory("widget"), "threads", strings.TrimPrefix(branch, "factory/job/"), "worktree")
				want := "human"
				if mode == "resolved-cancel" {
					want = "resolved"
					if folderTestGit(t, dir, "show", "HEAD:keep.txt") != "replacement" || c.finished.Status == restjobs.StatusSucceeded {
						t.Fatal("did not interrupt check after commit", c.finished.Evidence.Failure)
					}
				} else if c.finished.Evidence.Failure != restjobs.FailureChecks || folderTestGit(t, dir, "rev-parse", "HEAD") != previous {
					t.Fatal("check did not move HEAD and fail", c.finished.Evidence.Failure)
				}
				c.cancelOn, c.update = "", false
				script = "test $(git rev-parse HEAD) = " + head + " && git diff --quiet && git show :keep.txt | grep -qx " + want
				runScriptAttempt(t, c, 2, scriptAgent{script: script}, []string{"true"}, root, results, p)
				if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", branch+":keep.txt") != want || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head+" "+folderTestGit(t, bare, "rev-parse", "main") {
					t.Fatal("retry lost fixed tree or parents", c.finished.Evidence.Failure)
				}
			case "resolved-restore", "resolved-reset", "resolved-stage", "resolved-commit", "resolved-delete", "resolved-sandbox":
				if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", branch+":keep.txt") != "resolved" || folderTestGit(t, bare, "show", branch+":agent.txt") != "new" || !strings.Contains(c.finished.Evidence.Reply, "tracked files") || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head+" "+folderTestGit(t, bare, "rev-parse", "main") {
					t.Fatal("check changed resolution or missing notice", c.finished.Evidence.Failure)
				}
			case "reset", "restore", "rewrite":
				if c.finished.Status != restjobs.StatusSucceeded || !strings.Contains(c.finished.Evidence.Reply, "tracked files") || folderTestGit(t, bare, "show", branch+":project.txt") != "landed" || folderTestGit(t, bare, "show", branch+":keep.txt") != "human" {
					t.Fatal("did not report and exclude changes by checks", c.finished.Evidence.Failure)
				}
				if mode == "restore" && folderTestGit(t, bare, "show", branch+":gone.txt") != "project" {
					t.Fatal("lost project edit")
				}
			case "discard":
				if c.finished.Evidence.Failure != restjobs.FailureReviewConflict || !strings.Contains(c.finished.Evidence.Reply, "project change") || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("did not refuse dropped project change", c.finished.Evidence.Failure)
				}
			case "question":
				if c.finished.Evidence.AwaitingAnswer == nil || folderTestGit(t, bare, "rev-parse", branch) == head {
					t.Fatal("question or change missing", c.finished.Evidence.Failure)
				}
			case "committed", "sequence", "held-merge":
				if committed {
					if c.finished.Evidence.Failure != restjobs.FailureReviewConflict || folderTestGit(t, bare, "rev-parse", branch) != head {
						t.Fatal("expected refusal", c.finished.Evidence.Failure)
					}
					if mode == "committed" {
						runScriptAttempt(t, c, 2, scriptAgent{script: "true"}, []string{"true"}, root, results, p)
						if c.finished.Evidence.Failure != restjobs.FailureReviewConflict || folderTestGit(t, bare, "rev-parse", branch) != head {
							t.Fatal("retry accepted committed conflict", c.finished.Evidence.Failure)
						}
						return
					}
					c.update, c.secretCheck, c.published, c.review.PreviousCommit = false, true, head, head
					runScriptAttempt(t, c, 2, scriptAgent{script: "echo resolved > keep.txt; " + writeSecret}, []string{"true"}, root, results, p)
				}
				if c.finished.Evidence.Failure != restjobs.FailureSecret || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("merge not held", c.finished.Evidence.Failure)
				}
				runScriptAttempt(t, c, 3, scriptAgent{script: "echo safe > draft.txt"}, []string{"true"}, root, results, p)
				if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head+" "+folderTestGit(t, bare, "rev-parse", "main") || folderTestGit(t, bare, "show", branch+":draft.txt") != "safe" {
					t.Fatal("lost merge parents", c.finished.Evidence.Failure)
				}
				if c.reviewBase != folderTestGit(t, bare, "rev-parse", "main") {
					t.Fatal("missing project commit in publication intent")
				}
				tip := folderTestGit(t, bare, "rev-parse", branch)
				c.published, c.review.PreviousCommit = tip, tip
				runScriptAttempt(t, c, 4, scriptAgent{script: "echo ordinary > draft.txt"}, []string{"true"}, root, results, p)
				if c.reviewBase != "" || c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != tip {
					t.Fatal("not an ordinary continuation", c.finished.Evidence.Failure)
				}
			case "corrected", "corrected-merge":
				if mode == "corrected-merge" && (folderTestGit(t, bare, "show", branch+":gone.txt") != "local" || c.reviewBase != "") {
					t.Fatal("merged project into held correction")
				}
				if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head || folderTestGit(t, bare, "show", branch+":draft.txt") != "safe" {
					t.Fatal("correction failed or sent held history", c.finished.Evidence.Failure)
				}
			case "denied", "lookup", "fetch", "moved-again":
				want := map[string]restjobs.Failure{"denied": restjobs.FailureReviewPermission, "lookup": restjobs.FailureReviewLookup, "fetch": restjobs.FailureReviewFetch, "moved-again": restjobs.FailureReviewMoved}[mode]
				if prompt != "" || c.finished.Evidence.Failure != want || c.finished.Publication != nil || (mode == "moved-again" && reads != 2) {
					t.Fatalf("ran=%t reads=%d failure=%s", prompt != "", reads, c.finished.Evidence.Failure)
				}
			case "failed-check", "git-failed":
				if checks := c.finished.Evidence.Checks; len(checks) != 1 || checks[0].Outcome != restjobs.VerificationFailed || checks[0].Output != "failed" {
					t.Fatalf("lost failed Update check: %+v", checks)
				}
				if c.finished.Status != restjobs.StatusFailed || c.finished.Evidence.Failure != restjobs.FailureChecks || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("published after failing check")
				}
			case "conflict", "advanced", "update":
				if mode == "update" {
					checks := c.finished.Evidence.Checks
					if staleHead != "" || len(checks) != 1 || checks[0].Outcome != restjobs.VerificationPassed || checks[0].Output != "merged" {
						t.Fatalf("expected automatic check and confirmed push: %+v", checks)
					}
				}
				if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head+" "+folderTestGit(t, bare, "rev-parse", "main") {
					t.Fatalf("merge failed: %s", c.finished.Evidence.Failure)
				}
				if mode == "conflict" && folderTestGit(t, bare, "show", branch+":keep.txt") != "human\nproject" {
					t.Fatal("lost edits")
				}
			case "unresolved", "custom-end":
				if c.finished.Evidence.Failure != restjobs.FailureReviewConflict || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("unresolved", c.finished.Evidence.Failure)
				}
			case "dirty", "rewritten":
				want := "review_history"
				if mode == "dirty" {
					want = "review_local"
					data, _ := os.ReadFile(filepath.Join(results, aliasDirectory("widget"), "threads", strings.TrimPrefix(branch, "factory/job/"), "worktree", "keep.txt"))
					if string(data) != "draft\n" {
						t.Fatal("lost draft")
					}
				}
				if prompt != "" || string(c.finished.Evidence.Failure) != want {
					t.Fatalf("ran=%t failure=%s", prompt != "", c.finished.Evidence.Failure)
				}
			default:
				if c.finished.Status != restjobs.StatusSucceeded || prompt == "" || (mode == "fresh" && !strings.Contains(prompt, "person added commits")) {
					t.Fatalf("ran=%t failure=%s", prompt != "", c.finished.Evidence.Failure)
				}
			}
			if retry == "" {
				return
			}
			dir := filepath.Join(results, aliasDirectory("widget"), "threads", strings.TrimPrefix(branch, "factory/job/"), "worktree")
			if mode == "git-failed" {
				// Simulate a stop after Git wrote MERGE_HEAD but before its exit was verified.
				if err := os.Mkdir(filepath.Join(dir, ".git", "factory-merge-starting"), 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				mustWrite(t, filepath.Join(dir, "draft"), "partial\n", 0600)
			}
			if movement == "main" || movement == "both" {
				mustWrite(t, filepath.Join(root, "project.txt"), "newer\n", 0600)
				run("commit", "-qam", "advance again")
				run("push", bare, "HEAD:refs/heads/main")
			}
			if movement == "ticket" || movement == "both" {
				run("switch", "--detach", head)
				mustWrite(t, filepath.Join(root, "added"), "human\n", 0600)
				run("add", "added")
				run("commit", "-qm", "ticket advanced")
				run("push", bare, "HEAD:refs/heads/"+branch)
				head = folderTestGit(t, bare, "rev-parse", branch)
			}
			other := strings.HasPrefix(retry, "other-")
			if other {
				results = resolvedTempDir(t)
			}
			c.update = strings.HasSuffix(retry, "update")
			prompt = ""
			base := folderTestGit(t, bare, "rev-parse", "main")
			check = "test ! -e draft && grep -qx human keep.txt && grep -qx " + folderTestGit(t, bare, "show", "main:project.txt") + " project.txt"
			runScriptAttempt(t, c, 2, scriptAgent{script: "printf 'human\\nproject\\n' > keep.txt", prompt: &prompt}, []string{"sh", "-c", check}, root, results, p)
			if (prompt != "") != (!c.update || !clean) || c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head+" "+base {
				t.Fatalf("retry ran=%t failure=%s", prompt != "", c.finished.Evidence.Failure)
			}
			if mode == "failed-check" && !other {
				output := dir
				if movement != "neither" {
					copies, err := filepath.Glob(filepath.Join(filepath.Dir(dir), "review-output-*"))
					if err != nil || len(copies) != 1 {
						t.Fatalf("saved output: %v %v", copies, err)
					}
					output = copies[0]
					if info, err := os.Stat(output); err != nil || info.Mode().Perm() != 0700 {
						t.Fatal("output is not private")
					}
					for _, path := range []string{"dist", "logs/dist", "output-link"} {
						if _, err := os.Lstat(filepath.Join(dir, path)); !os.IsNotExist(err) {
							t.Fatalf("left %s in checkout", path)
						}
					}
				}
				for path, want := range map[string]string{"dist/sub/output.js": "result\n", "logs/dist": "log\n"} {
					if got, err := os.ReadFile(filepath.Join(output, path)); err != nil || string(got) != want {
						t.Fatalf("lost %s: %q %v", path, got, err)
					}
				}
				if target, err := os.Readlink(filepath.Join(output, "output-link")); err != nil || target != "keep.txt" {
					t.Fatal("did not preserve the link")
				}
			}
			if mode != "git-failed" {
				if other {
					if data, err := os.ReadFile(filepath.Join(dir, "draft")); err != nil || string(data) != "partial\n" {
						t.Fatal("other Worker changed the draft")
					}
				} else {
					ref := folderTestGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/factory/review-copies")
					if ref == "" || folderTestGit(t, dir, "show", ref+":draft") != "partial" {
						t.Fatal("missing local draft")
					}
				}
			}
		})
	}
}

func TestCorrectionDelivery(t *testing.T) {
	for _, mode := range []string{"workflow refusal", "checks cut short"} {
		t.Run(mode, func(t *testing.T) {
			root, run := newDownloadTestRepo(t)
			bare := localPush(t, root)
			const branch = "factory/job/00000000-0000-4000-8000-000000000010"
			run("push", bare, "HEAD:refs/heads/"+branch)
			head := strings.TrimSpace(run("rev-parse", "HEAD"))
			policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", PullNumber: 3, Branch: branch, PreviousCommit: head}
			c := &agentGitController{delivery: true, review: &policy}
			client := &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/3" {
					t.Errorf("unexpected GitHub request: %s %s", r.Method, r.URL.Path)
				}
				fmt.Fprintf(w, `{"number":3,"state":"open","html_url":"https://github.com/acme/widget/pull/3","head":{"ref":%q,"sha":%q,"repo":{"full_name":"acme/widget"}},"base":{"ref":"main","sha":%q,"repo":{"full_name":"acme/widget"}}}`, branch, head, policy.PreviousCommit)
			})}}
			pushes := 0
			var worktree, attempted string
			p := restprovider.NewGitHubPublisherWithTokenPush("fake", client, func(_ context.Context, _, _, dir, target, commit string) error {
				pushes++
				worktree, attempted = dir, commit
				if target != branch {
					t.Errorf("pushed to %s", target)
				}
				if mode == "workflow refusal" {
					return restprovider.ErrWorkflowPermission
				}
				head = commit
				return nil
			})
			script := "mkdir -p .github/workflows; echo change > .github/workflows/test.yml; printf 'test:\n\t@echo ok\n' > Makefile"
			if mode == "checks cut short" {
				previous := remoteCheckTimeout
				remoteCheckTimeout = 250 * time.Millisecond
				t.Cleanup(func() { remoteCheckTimeout = previous })
				script += "; printf 'lint:\n\tsleep 30\n' >> Makefile"
			}
			id := runScriptAttempt(t, c, 1, scriptAgent{script: script}, nil, root, resolvedTempDir(t), p)
			finish := c.finished
			checks := finish.Evidence.Checks
			if pushes != 1 || finish.Publication == nil || finish.Publication.Uncertain || len(checks) == 0 || checks[0].Outcome != restjobs.VerificationPassed || checks[0].Output != "ok" {
				t.Fatalf("pushes=%d failure=%s checks=%+v", pushes, finish.Evidence.Failure, checks)
			}
			if mode == "workflow refusal" {
				if finish.Status != restjobs.StatusFailed || finish.Evidence.Failure != restjobs.FailureWorkflowPermission || finish.Publication.Outcome != nil {
					t.Fatalf("workflow refusal: %s %s", finish.Status, finish.Evidence.Failure)
				}
				text, _ := json.Marshal(restprovider.Change{JobID: id, Task: "fix"})
				d := restjobs.DeliveryTask{Policy: policy, JobID: id, Commit: attempted, Text: text}
				if out, absent, reason := runDelivery(t.Context(), p, d, worktree); out != nil || !absent || reason != restjobs.FailureWorkflowPermission || pushes != 2 {
					t.Fatalf("retry: pushes=%d absent=%t reason=%s", pushes, absent, reason)
				}
				return
			}
			if finish.Status != restjobs.StatusSucceeded || finish.Publication.Outcome == nil || finish.Publication.Outcome.Number != 3 || len(checks) != 2 || checks[1].Outcome != restjobs.VerificationNotCompleted {
				t.Fatalf("correction: %s checks=%+v", finish.Status, checks)
			}
		})
	}
}

func TestCopyAfterLostPush(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	c := &agentGitController{delivery: true}
	p := &remotePublisherFake{err: os.ErrPermission}
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo one > draft"}, []string{"true"}, root, results, p)
	c.zip = nil
	runScriptAttempt(t, c, 1, scriptAgent{script: "echo two > later; exit 1"}, []string{"true"}, root, results, p)
	bundle := readDownloadZip(t, c.zip)["change.bundle"]
	fresh := resolvedTempDir(t)
	testGit(t, fresh, "clone", "--no-local", root, ".")
	mustWrite(t, filepath.Join(fresh, "change.bundle"), bundle, 0600)
	testGit(t, fresh, "fetch", "change.bundle", "factory-change")
	testGit(t, fresh, "show", "FETCH_HEAD:draft")
	testGit(t, fresh, "show", "FETCH_HEAD:later")
}
func TestGitLabHold(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	c := &agentGitController{delivery: true, secretCheck: true, gitlab: true}
	p := new(remotePublisherFake)
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo ok > draft; echo " + token}, []string{"true"}, root, results, p)
	if p.calls != 0 || c.finished.Evidence.Failure != restjobs.FailureSecret || strings.Contains(c.finishBody, token) {
		t.Fatal("unsafe GitLab delivery")
	}
}

func TestHeldWorkStaysOffRemote(t *testing.T) {
	for _, modern := range []bool{false, true} {
		t.Run(map[bool]string{false: "old", true: "new"}[modern], func(t *testing.T) {
			root, results := resolvedTempDir(t), resolvedTempDir(t)
			initE2ERepository(t, root)
			bare := localPush(t, root)
			token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
			c := &agentGitController{delivery: true, secretCheck: modern}
			runScriptAttempt(t, c, 0, scriptAgent{script: "echo safe > keep; printf '%s' '" + token + "' > draft.txt"}, []string{"sh", "-c", `mkdir "$FACTORY_CHECK_SKIPPED"`}, root, results, barePublisher{})
			if checks := c.finished.Evidence.Checks; len(checks) != 1 || checks[0].Detail != restjobs.VerificationSkippedDetail {
				t.Fatalf("held change lost its skip: %+v", checks)
			}
			p := c.finished.Publication
			if p == nil || p.Uncertain || c.finished.Status != restjobs.StatusFailed || strings.Contains(c.finishBody, token) || strings.Contains(unzipText(c.zip), token) || folderTestGit(t, bare, "branch", "--list", "factory/*") != "" {
				t.Fatal("secret escaped or push not blocked")
			}
			if !modern {
				if c.finished.Evidence.Failure != restjobs.FailurePushRefused {
					t.Fatal("missing refusal")
				}
				return
			}
			if p.Held == nil || !p.Held.Checked || p.Held.Total != 1 || p.Held.Findings[0].Path != "draft.txt" || c.finished.Evidence.Failure != restjobs.FailureSecret {
				t.Fatal("missing hold")
			}
			id := runScriptAttempt(t, c, 1, scriptAgent{script: "echo safe > draft.txt"}, []string{"true"}, root, results, barePublisher{})
			if c.finished.Status != restjobs.StatusSucceeded || strings.Contains(folderTestGit(t, bare, "log", "-p", restprovider.JobBranch(id)), token) || exec.Command("git", "-C", bare, "cat-file", "-e", p.Held.Commit).Run() == nil {
				t.Fatal("old commit was sent or replacement failed")
			}
		})
	}
}

func TestHeldWorkKeepsAdvisoryTimeout(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "per check", true: "shared budget"}[shared], func(t *testing.T) {
			want := checkBudgetLimit
			if !shared {
				previous := remoteCheckTimeout
				remoteCheckTimeout = 250 * time.Millisecond
				t.Cleanup(func() { remoteCheckTimeout = previous })
				want = checkTimeLimit()
			}
			root, results := resolvedTempDir(t), resolvedTempDir(t)
			initE2ERepository(t, root)
			c := &agentGitController{delivery: true, secretCheck: true, shortDeadline: true}
			token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
			script := "echo " + token + " > draft.txt; printf 'test:\n\t@echo private-output\n\tsleep 30\n' > Makefile"
			runScriptAttempt(t, c, 0, scriptAgent{script: script}, nil, root, results, &remotePublisherFake{})
			checks := c.finished.Evidence.Checks
			if c.finished.Evidence.Failure != restjobs.FailureSecret || len(checks) != 1 || checks[0].Outcome != restjobs.VerificationNotCompleted || checks[0].Detail != want || checks[0].Output != "" {
				t.Fatalf("failure=%s checks=%+v, want %q without output", c.finished.Evidence.Failure, checks, want)
			}
		})
	}
}

func TestAllowOnlyHeldCommit(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
	results, err := serverResultsBase()
	if err != nil {
		t.Fatal(err)
	}
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	bare := localPush(t, root)
	c := &agentGitController{delivery: true, secretCheck: true}
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	id := runScriptAttempt(t, c, 0, scriptAgent{script: "echo " + token + " > draft"}, []string{"true"}, root, results, barePublisher{})
	if c.finished.Publication == nil || c.finished.Publication.Held == nil {
		t.Fatal("missing hold")
	}
	held := c.finished.Publication.Held
	policy := restserver.ProviderConfig{Backend: "github", Repositories: map[string]string{"widget": "acme/widget"}, BaseBranch: "main"}
	d := restjobs.DeliveryTask{OwnerToken: strings.Repeat("a", 64), JobID: id, Commit: held.Commit, Policy: policy.RemotePublicationPolicy("widget"), Allowed: true}
	d.Text, _ = json.Marshal(map[string]string{"digest": held.Digest})
	path := filepath.Join(results, aliasDirectory("widget"), "threads", id, "held-"+held.Digest)
	stat, err := os.Stat(path)
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("description not private")
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ack struct {
		Outcome *restjobs.ProviderOutcome
		Absent  bool
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ack.Outcome != nil {
			t.Fatal("duplicate acknowledgement")
		}
		if r.URL.Path != "/v1/worker/delivery" {
			t.Fatal("unexpected request")
		}
		if err := json.NewDecoder(r.Body).Decode(&ack); err != nil {
			t.Fatal("invalid request")
		}
		if ack.Outcome == nil && !ack.Absent {
			_ = json.NewEncoder(w).Encode(map[string]any{"task": d, "alias": "widget", "thread_id": id})
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	})
	client := &remoteWorkerClient{secret: folderTestSecret, baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{h}}, publisher: barePublisher{}, publicationConfig: policy}
	client.secretCheck.Store(true)
	config := restserver.RemoteWorkerConfig{Repositories: map[string]string{"widget": root}}
	for _, damage := range []string{"missing", "corrupt"} {
		if damage == "missing" {
			err = os.Remove(path)
		} else {
			err = os.WriteFile(path, []byte("damaged"), 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		client.takeDelivery(t.Context(), config)
		if ack.Outcome == nil || ack.Outcome.Commit != held.Commit {
			t.Errorf("%s description: did not send the approved commit", damage)
		}
		ack.Outcome = nil
	}
	if err = os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	client.takeDelivery(t.Context(), config)
	if ack.Outcome == nil || ack.Outcome.Commit != held.Commit || folderTestGit(t, bare, "rev-parse", restprovider.JobBranch(id)) != held.Commit {
		t.Fatal("approval did not send the held commit")
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Error("kept delivered description")
	}
	c.published = held.Commit
	runScriptAttempt(t, c, 1, scriptAgent{script: "echo again " + token + " > another"}, []string{"true"}, root, results, barePublisher{})
	if p := c.finished.Publication; p == nil || p.Held == nil || p.Held.Total != 1 || p.Held.Findings[0].Path != "another" {
		t.Fatal("approval did not stop at the previously sent commit")
	}
	previous := filepath.Join(filepath.Dir(path), "held-"+c.finished.Publication.Held.Digest)
	runScriptAttempt(t, c, 2, scriptAgent{script: "rm draft another; echo clean > replacement"}, []string{"true"}, root, results, barePublisher{})
	if _, err = os.Stat(previous); !os.IsNotExist(err) {
		t.Error("kept superseded description")
	}
}

func TestUnfinishedCopyStaysOutOfPublishedHistory(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	bare := localPush(t, root)
	c := &agentGitController{delivery: true}
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo private-text > draft.txt; exit 1"}, []string{"true"}, root, results, barePublisher{})
	if c.finished.Status != restjobs.StatusFailed || readDownloadZip(t, c.zip)["files/draft.txt"] != "private-text\n" {
		t.Fatal("missing private draft")
	}
	id := runScriptAttempt(t, c, 1, scriptAgent{script: "rm draft.txt && echo ready > final.txt"}, []string{"true"}, root, results, barePublisher{})
	history := folderTestGit(t, bare, "log", "-p", restprovider.JobBranch(id))
	if c.finished.Status != restjobs.StatusSucceeded || !strings.Contains(history, "+ready") || strings.Contains(history, "private-text") {
		t.Fatal("expected only the finished change in published history")
	}
}

func TestDownloadAfterFailedDraft(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	c := &agentGitController{delivery: true}
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo one > draft.txt; exit 1"}, []string{"true"}, root, results, nil)
	c.zip = nil
	runScriptAttempt(t, c, 1, scriptAgent{script: "true"}, []string{"true"}, root, results, nil)
	if c.finished.Status != restjobs.StatusSucceeded || changedPaths(c.finished.Evidence.Changes) != "draft.txt" || !strings.Contains(unzipText(c.zip), "draft.txt") {
		t.Fatal("ordinary download lost the draft")
	}
}

func TestSkippedCheckPublishes(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	c := &agentGitController{delivery: true}
	p := &remotePublisherFake{}
	runScriptAttempt(t, c, 0, scriptAgent{script: `printf 'test-changed:\n\t@mkdir "$$FACTORY_CHECK_SKIPPED"\ncheck:\n\t@echo quick\n' > Makefile`}, nil, root, results, p)
	checks := c.finished.Evidence.Checks
	if p.calls != 1 || len(checks) != 2 || checks[0].Detail != restjobs.VerificationSkippedDetail || checks[1].Outcome != restjobs.VerificationPassed || checks[1].Output != "quick" || !strings.Contains(p.last.Summary, "`make test-changed` skipped") {
		t.Fatalf("checks=%+v PR=%s", checks, p.last.Summary)
	}
}

func TestAdvisoryTimeoutPublishes(t *testing.T) {
	previous := remoteCheckTimeout
	remoteCheckTimeout = 250 * time.Millisecond
	t.Cleanup(func() { remoteCheckTimeout = previous })
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	c := &agentGitController{delivery: true, shortDeadline: true}
	p := &remotePublisherFake{}
	runScriptAttempt(t, c, 0, scriptAgent{script: "printf 'test:\n\tsleep 30\n' > Makefile"}, nil, root, results, p)
	checks := c.finished.Evidence.Checks
	if p.calls != 1 || c.finished.Status != restjobs.StatusSucceeded || len(checks) != 1 || checks[0].Outcome != restjobs.VerificationNotCompleted || !strings.Contains(p.last.Summary, "`make test` did not finish") {
		t.Fatalf("status=%s checks=%+v PR=%s", c.finished.Status, checks, p.last.Summary)
	}
}

func TestWorkflowRefusalKeepsCorrectionChecks(t *testing.T) {
	logged := captureLog(t)
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	c := &agentGitController{delivery: true}
	p := &remotePublisherFake{err: restprovider.ErrWorkflowPermission}
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo draft > draft"}, []string{"false"}, root, results, p)
	if p.calls != 0 || c.finished.Publication != nil {
		t.Fatal("a failed required check reached delivery")
	}
	runScriptAttempt(t, c, 1, scriptAgent{script: "mkdir -p .github/workflows; echo change > .github/workflows/test.yml; printf 'test:\n\t@echo ok\nlint:\n\t@false\n' > Makefile"}, nil, root, results, p)
	finish := c.finished
	checks := finish.Evidence.Checks
	if p.calls != 1 || finish.Status != restjobs.StatusFailed || finish.Evidence.Failure != restjobs.FailureWorkflowPermission || finish.Publication == nil || finish.Publication.Uncertain || len(c.zip) == 0 || !strings.Contains(logged.String(), "workflow_permission") {
		t.Fatalf("workflow refusal: %s %s, calls=%d", finish.Status, finish.Evidence.Failure, p.calls)
	}
	if len(checks) != 2 || checks[0].Outcome != restjobs.VerificationPassed || checks[0].Output != "ok" || checks[1].Outcome != restjobs.VerificationFailed {
		t.Fatalf("correction lost its results: %+v", checks)
	}
}

func TestShortDeadlinePublishesWithoutCopy(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	c := &agentGitController{delivery: true, shortDeadline: true}
	p := &remotePublisherFake{}
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo one > draft"}, []string{"true"}, root, results, p)
	if c.downloads != 0 || p.calls != 1 || c.finished.Status != restjobs.StatusSucceeded {
		t.Fatal("copy took priority over publication")
	}
}

func TestAnswerAfterPublishedChange(t *testing.T) {
	for _, mode := range []string{"process", "host"} {
		t.Run(mode, func(t *testing.T) {
			root, results := resolvedTempDir(t), resolvedTempDir(t)
			initE2ERepository(t, root)
			controller := &agentGitController{}
			publisher := &remotePublisherFake{}
			agent := scriptAgent{script: "echo kept > draft"}
			if mode == "host" {
				agent.host = requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir(), Protected: []string{results}})
			}
			runScriptAttempt(t, controller, 0, agent, []string{"true"}, root, results, publisher)
			if controller.finished.Status != restjobs.StatusSucceeded || publisher.calls != 1 {
				t.Fatal("first run did not publish")
			}
			agent.script = "cat draft"
			runScriptAttempt(t, controller, 1, agent, []string{"sh", "-c", `test -f "$FACTORY_CHANGED_FILES" && test ! -s "$FACTORY_CHANGED_FILES"`}, root, results, publisher)
			finish := controller.finished
			if finish.Status != restjobs.StatusSucceeded || finish.Publication != nil || publisher.calls != 1 || finish.Evidence.Reply != "done kept" || len(finish.Evidence.Changes) != 0 {
				t.Fatalf("follow-up answer: %+v", finish)
			}
		})
	}
}

func TestStartAgainAfterUncertainPublication(t *testing.T) {
	for _, script := range []string{"true", "echo more > more"} {
		root, results := resolvedTempDir(t), resolvedTempDir(t)
		initE2ERepository(t, root)
		controller := &agentGitController{}
		publisher := &remotePublisherFake{err: os.ErrPermission}
		runScriptAttempt(t, controller, 0, scriptAgent{script: "echo kept > draft"}, []string{"true"}, root, results, publisher)
		if controller.finished.Publication == nil || !controller.finished.Publication.Uncertain || publisher.calls != 1 {
			t.Fatal("expected uncertain publication")
		}
		publisher.err = nil
		runScriptAttempt(t, controller, 1, scriptAgent{script: script}, []string{"true"}, root, results, publisher)
		if script == "true" {
			if publisher.calls != 1 || controller.finished.Evidence.Failure != restjobs.FailureNoChanges {
				t.Error("retried uncertain publication")
			}
		} else if publisher.calls != 2 || controller.finished.Status != restjobs.StatusSucceeded || changedPaths(controller.finished.Evidence.Changes) != "more" {
			t.Error("expected only new edits")
		}
	}
}

func TestPostgresAnswerAfterUncertainPublication(t *testing.T) {
	store := runtimePostgresStore(t)
	for _, uncertain := range []bool{true, false} {
		root, results := resolvedTempDir(t), resolvedTempDir(t)
		initE2ERepository(t, root)
		publisher := &remotePublisherFake{}
		if uncertain {
			publisher.err = os.ErrPermission
		}
		request := restjobs.Request{Repository: "widget", Task: "change the project"}
		key := fmt.Sprintf("ticket-%t", uncertain)
		ticket, _, err := store.AdmitThreadAs(key, "alice", request)
		if err != nil {
			t.Fatal(err)
		}
		var attempt restjobs.AttemptHandle
		claim := func(id string) {
			t.Helper()
			claimed, err := store.ClaimRemoteAttempt(t.Context(), id, "worker", "boot", []string{"widget"}, false)
			if err != nil {
				t.Fatal(err)
			}
			attempt = claimed.Attempt
			if _, err := store.BindRemotePublicationPolicy(attempt, restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}); err != nil {
				t.Fatal(err)
			}
		}
		controller := &agentGitController{decide: func(finish remoteWorkerFinish) error {
			evidence := restjobs.VerificationEvidence{Failure: finish.Evidence.Failure, Checks: finish.Evidence.Checks, Reply: finish.Evidence.Reply, Changes: finish.Evidence.Changes}
			if finish.Publication == nil {
				return store.FinishRemoteAttempt(attempt, finish.Status, evidence)
			}
			// The Worker ran under the test's own job ID, so its commit gets the branch of the stored job.
			result := restjobs.RemotePublicationResult{Uncertain: finish.Publication.Uncertain}
			if finish.Publication.Outcome != nil {
				outcome := *finish.Publication.Outcome
				outcome.Branch, result.Outcome = "factory/job/"+attempt.JobID, &outcome
			}
			if err := store.RecordRemotePublicationCommit(attempt, publisher.last.Commit); err != nil {
				return err
			}
			return store.FinishRemotePublicationAttempt(attempt, finish.Status, evidence, result)
		}}
		claim(key + "-first")
		runScriptAttempt(t, controller, 0, scriptAgent{script: "echo kept > draft"}, []string{"true"}, root, results, publisher)
		_, followUp, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, key+"-next", "alice", request)
		if err != nil {
			t.Fatal(err)
		}
		claim(key + "-next")
		runScriptAttempt(t, controller, 1, scriptAgent{script: "true"}, []string{"true"}, root, results, publisher)
		status, failure := restjobs.StatusSucceeded, restjobs.Failure("")
		if uncertain {
			status, failure = restjobs.StatusFailed, restjobs.FailureNoChanges
		}
		got, err := store.Get(followUp.ID)
		if err != nil || got.Status != status || got.Verification == nil || got.Verification.Failure != failure || !strings.HasPrefix(got.Verification.Reply, "done") || publisher.calls != 1 {
			t.Fatalf("answer after uncertain=%t: %s %+v %v", uncertain, got.Status, got.Verification, err)
		}
	}
}

// runtimePostgresStore is a store in a schema of its own in the test database.
func runtimePostgresStore(t *testing.T) *restjobs.PostgresStore {
	t.Helper()
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to let a real store decide")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	scoped, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test PostgreSQL URL")
	}
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = admin.Close() })
	schema := fmt.Sprintf("factory_agent_git_%d", time.Now().UnixNano())
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	query := scoped.Query()
	query.Set("search_path", schema)
	scoped.RawQuery = query.Encode()
	store, err := restjobs.OpenPostgresStore(scoped.String(), restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 8, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	return store
}

func TestStartAgainAfterRefusedPush(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	controller := &agentGitController{}
	publisher := &remotePublisherFake{err: restprovider.ErrPushRefused}
	runScriptAttempt(t, controller, 0, scriptAgent{script: "echo kept > draft"}, []string{"true"}, root, results, publisher)
	finish := controller.finished
	if finish.Status != restjobs.StatusFailed || finish.Evidence.Failure != "push_refused" || finish.Publication == nil || finish.Publication.Uncertain || publisher.calls != 1 {
		t.Fatalf("expected refusal, got %s %s", finish.Status, finish.Evidence.Failure)
	}
	if checks := finish.Evidence.Checks; len(checks) != 1 || checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("delivery changed passing check: %+v", checks)
	}
	commit := publisher.last.Commit
	publisher.err = nil
	runScriptAttempt(t, controller, 1, scriptAgent{script: "true"}, []string{"true"}, root, results, publisher)
	if controller.finished.Status != restjobs.StatusSucceeded || publisher.calls != 2 || publisher.last.Commit != commit || changedPaths(controller.finished.Evidence.Changes) != "draft" {
		t.Fatal("Start again did not publish the refused commit")
	}
}

func TestStartAgainRetriesGitHubCommit(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	controller := &agentGitController{rejectIntent: true}
	publisher := &remotePublisherFake{}
	runScriptAttempt(t, controller, 0, scriptAgent{script: "echo kept > draft"}, []string{"true"}, root, results, publisher)
	if controller.finished.Status != restjobs.StatusFailed || publisher.calls != 0 {
		t.Fatal("expected intent failure")
	}
	controller.rejectIntent = false
	runScriptAttempt(t, controller, 1, scriptAgent{script: "true"}, []string{"true"}, root, results, publisher)
	if controller.finished.Status != restjobs.StatusSucceeded || publisher.calls != 1 || changedPaths(controller.finished.Evidence.Changes) != "draft" {
		t.Fatalf("retry: %s calls %d", controller.finished.Status, publisher.calls)
	}
}

// Without a saved note that the commit is sent, nothing is sent, and Start again sends it once.
func TestPublicationWaitsForItsSavedNote(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	controller := &agentGitController{}
	publisher := &remotePublisherFake{}
	lock := `f="$(git rev-parse --git-path refs/factory/published).lock"; `
	runScriptAttempt(t, controller, 0, scriptAgent{script: `echo kept > draft; ` + lock + `mkdir -p "$(dirname "$f")"; echo held > "$f"`}, []string{"true"}, root, results, publisher)
	if controller.finished.Status != restjobs.StatusFailed || controller.finished.Evidence.Failure != restjobs.FailurePublish || publisher.calls != 0 {
		t.Fatalf("status %s failure %s calls %d", controller.finished.Status, controller.finished.Evidence.Failure, publisher.calls)
	}
	runScriptAttempt(t, controller, 1, scriptAgent{script: lock + `rm "$f"`}, []string{"true"}, root, results, publisher)
	if controller.finished.Status != restjobs.StatusSucceeded || publisher.calls != 1 || changedPaths(controller.finished.Evidence.Changes) != "draft" {
		t.Fatalf("retry: status %s calls %d", controller.finished.Status, publisher.calls)
	}
}

func TestTicketCannotListItsChanges(t *testing.T) {
	for _, script := range []string{"echo draft > draft; chmod 000 draft", "echo draft > 'bad\nname'"} {
		root, results := resolvedTempDir(t), resolvedTempDir(t)
		initE2ERepository(t, root)
		controller := &agentGitController{}
		runScriptAttempt(t, controller, 0, scriptAgent{script: script}, []string{"true"}, root, results, nil)
		if controller.finished.Status != restjobs.StatusFailed || controller.finished.Evidence.Failure.Reason() != "Factory could not save the result." {
			t.Errorf("status %s failure %s", controller.finished.Status, controller.finished.Evidence.Failure)
		}
		runScriptAttempt(t, controller, 1, scriptAgent{script: "if test -f draft; then chmod 600 draft; else mv 'bad\nname' draft; fi; grep draft draft"}, []string{"true"}, root, results, nil)
		if controller.finished.Status != restjobs.StatusSucceeded || !strings.Contains(controller.zipped, "draft") {
			t.Fatal("retry lost draft")
		}
	}
}

func TestTicketRetriesMissingDownload(t *testing.T) {
	for _, reject := range []int{1, 2} {
		root := resolvedTempDir(t)
		initE2ERepository(t, root)
		controller := &agentGitController{rejectDownloads: reject}
		runScriptAttempt(t, controller, 0, scriptAgent{script: "echo draft > draft"}, []string{"true"}, root, resolvedTempDir(t), nil)
		if controller.downloads != 2 || controller.finished.Status != restjobs.StatusSucceeded || containsLimitation(controller.finished.Evidence.Limitations, "Factory could not save the download.") != (reject == 2) {
			t.Errorf("downloads=%d limitations=%v", controller.downloads, controller.finished.Evidence.Limitations)
		}
	}
}

// A failed run keeps its workspace as it is, so the next run must not start with a repository the agent left there.
func TestRunStartsWithoutTheRepositoryAFailedRunLeft(t *testing.T) {
	f := newAgentGitFixture(t)
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	controller := &agentGitController{}
	check := []string{"test", "-f", "f.txt"}
	runScriptAttempt(t, controller, 0, scriptAgent{script: nestedRepositoryScript + "exit 1", env: f.env}, check, root, results, nil)
	if controller.finished.Status != restjobs.StatusFailed {
		t.Fatalf("run 1 finished %s", controller.finishBody)
	}
	runScriptAttempt(t, controller, 1, scriptAgent{script: "test -f nested/file.txt && ! test -e nested/.git && echo 2 > f.txt", env: f.env}, check, root, results, nil)
	if controller.finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("run 2 finished %s", controller.finishBody)
	}
}

// When a repository cannot be removed, Git must not read the worktree, and the log must say so although the run has
// failed already for another reason.
func TestChangesAreNotReadWhenARepositoryCannotBeRemoved(t *testing.T) {
	f := newAgentGitFixture(t)
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	controller := &agentGitController{}
	// Nothing can be deleted from a folder that is not writable.
	script := nestedRepositoryScript + `git config core.fsmonitor "$MARK"; chmod 500 .`
	runScriptAttempt(t, controller, 0, scriptAgent{script: script, env: f.env}, []string{"false"}, root, results, nil)
	if controller.finished.Status != restjobs.StatusFailed || controller.finished.Evidence.Failure != restjobs.FailureChecks {
		t.Errorf("finished %s", controller.finishBody)
	}
	if got := changedPaths(controller.finished.Evidence.Changes); got != "" {
		t.Errorf("listed changes %q", got)
	}
	if !strings.Contains(logged.String(), "remove a repository inside the worktree") {
		t.Errorf("log = %q", logged.String())
	}
	// A follow-up stops before its agent starts, and the log says why each time.
	logged.Reset()
	runScriptAttempt(t, controller, 1, scriptAgent{script: "exit 0", env: f.env}, []string{"true"}, root, results, nil)
	if controller.finished.Status != restjobs.StatusFailed || controller.finished.Evidence.Failure != restjobs.FailureWorkspace {
		t.Errorf("the follow-up finished %s", controller.finishBody)
	}
	if !strings.Contains(logged.String(), "nested/.git") {
		t.Errorf("log = %q", logged.String())
	}
	f.assertUntouched(t)
	// The test's own clean-up needs the folder writable again.
	matches, _ := filepath.Glob(filepath.Join(results, "*", "threads", "*", "*", "nested"))
	for _, dir := range matches {
		_ = os.Chmod(dir, 0o700)
	}
}

// Two runs of one ticket go through the Worker's own steps: workspace, agent in the host sandbox, check in the host
// sandbox, list of changes, commit, and push to a local bare repository or, without a provider, the download.
func TestWorkerIsSafeFromGitStateAnAgentLeaves(t *testing.T) {
	for _, tt := range agentGitCases {
		for _, publish := range []bool{true, false} {
			name := tt.name + "/download"
			if publish {
				name = tt.name + "/publish"
			}
			t.Run(name, func(t *testing.T) {
				f := newAgentGitFixture(t)
				root, results := resolvedTempDir(t), resolvedTempDir(t)
				initE2ERepository(t, root)
				mustWrite(t, filepath.Join(root, "tracked", "keep.txt"), "keep\n", 0o600)
				mustSymlink(t, "tracked/keep.txt", filepath.Join(root, "link"))
				testGit(t, root, "add", "-A")
				testGit(t, root, "-c", "user.name=B", "-c", "user.email=b@example.invalid", "commit", "-qm", "tracked")
				bare := localPush(t, root)
				host := requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir(), Protected: []string{results}})
				controller := &agentGitController{}
				var publisher restprovider.Publisher
				if publish {
					publisher = barePublisher{}
				}
				for run, script := range []string{"echo 1 > f.txt\n" + tt.script, secondRunScript} {
					jobID := runScriptAttempt(t, controller, run, scriptAgent{host: host, script: script, env: f.env}, []string{"test", "-f", "f.txt"}, root, results, publisher)
					if controller.finished.Status != restjobs.StatusSucceeded || len(controller.finished.Evidence.Checks) != 1 || controller.finished.Evidence.Checks[0].Outcome != restjobs.VerificationPassed {
						t.Errorf("run %d finished %s", run+1, controller.finishBody)
					}
					if got := changedPaths(controller.finished.Evidence.Changes); run == 0 && got != tt.changes {
						t.Errorf("listed changes %q, want %q", got, tt.changes)
					}
					kept := []string{controller.finishBody, controller.zipped, folderSnapshot(t, results)}
					if publish {
						if branch := restprovider.JobBranch(jobID); controller.finished.Publication != nil && controller.finished.Publication.Outcome != nil {
							tree := folderTestGit(t, bare, "ls-tree", "-r", branch)
							if strings.Contains(tree, "160000") {
								t.Errorf("published a submodule:\n%s", tree)
							}
							kept = append(kept, folderTestGit(t, bare, "log", "-p", "--no-ext-diff", "--no-textconv", branch))
						} else {
							t.Errorf("run %d was not published", run+1)
						}
					} else if !strings.Contains(controller.zipped, "files/f.txt") {
						t.Errorf("run %d sent no download", run+1)
					}
					f.assertUntouched(t, kept...)
				}
			})
		}
	}
}

// A projects-folder ticket stores its result as a branch of the operator's own project, and Approve merges it. Here the
// agent runs without the host sandbox, so the Worker's own steps are shown to be safe without it.
func TestFolderTicketIsSafeFromGitStateAnAgentLeaves(t *testing.T) {
	for _, tt := range agentGitCases {
		t.Run(tt.name, func(t *testing.T) {
			f := newAgentGitFixture(t)
			ticket := newFolderTicket(t, folderTicketMemory(t))
			mustWrite(t, filepath.Join(ticket.project, "README.md"), "read me\n", 0o600)
			mustWrite(t, filepath.Join(ticket.project, "tracked", "keep.txt"), "keep\n", 0o600)
			mustSymlink(t, "tracked/keep.txt", filepath.Join(ticket.project, "link"))
			folderTestGit(t, ticket.project, "add", "-A")
			folderTestGit(t, ticket.project, "commit", "-qm", "tracked")
			if got := ticket.runAgent(scriptAgent{script: "echo 1 > f.txt\n" + tt.script, env: f.env}); got != tt.changes {
				t.Errorf("listed changes %q, want %q", got, tt.changes)
			}
			ticket.runAgent(scriptAgent{script: secondRunScript, env: f.env})
			ticket.approveAndClose()
			if data, err := os.ReadFile(filepath.Join(ticket.project, "f.txt")); err != nil || string(data) != "2\n" {
				t.Errorf("the approved change is not in the project: %q %v", data, err)
			}
			f.assertUntouched(t, folderTestGit(t, ticket.project, "log", "-p", "--no-ext-diff", "--no-textconv"), folderSnapshot(t, ticket.results))
		})
	}
}

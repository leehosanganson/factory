//go:build linux

package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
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
	ask      *askRunner
	steps    *attemptSteps
	progress *heartbeatStep
	host     *hostsandbox.Sandbox
	script   string
	prompt   *string
	env      []string
}

func (a scriptAgent) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if a.ask != nil {
		return a.ask.Run(ctx, task)
	}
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
case " $* " in *' push --porcelain '*|*' clone --template='*|*' fetch '*'/acme/widget.git '*)
  export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0='url.`+bare+`.insteadOf' GIT_CONFIG_VALUE_0='`+restprovider.GitHubWebOrigin+`/acme/widget.git' ;;
esac
exec '`+real+`' "$@"
`, 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bare
}

// agentGitController answers the Worker and keeps what it was sent.
type agentGitController struct {
	noPublish                  bool
	proof                      func(*http.Request)
	update                     bool
	reviewBase                 string
	start                      int
	worker                     string
	freshHistory               string
	review                     *restjobs.RemotePublicationPolicy
	gitlab, gitLink            bool
	connected, folder          bool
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
	case "proof":
		if c.proof != nil {
			c.proof(r)
		}
		w.WriteHeader(503)
		return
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
	if controller.folder && run > 0 {
		// Folder result branches use the first eight characters of the job ID.
		jobID = fmt.Sprintf("%08d", run) + jobID[8:]
	}
	script, _ := agent.(scriptAgent)
	client := &remoteWorkerClient{baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{controller}}, secret: "made-up-secret", workerID: "worker", bootID: "boot", host: script.host}
	config := restserver.RemoteWorkerConfig{CommitName: "Human", CommitEmail: "human@example.invalid", VerificationChecks: [][]string{check}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "60s", HarnessOutputBytes: 4096}}
	if check == nil {
		config.VerificationChecks = nil
	}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: jobID, ThreadID: threadID, ThreadPosition: run + 1}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "worker", BootID: "boot"}}
	claim.Attempt.steps = script.steps
	claim.Job.Update = controller.update
	claim.Job.Request.NoPublish = controller.noPublish
	if controller.worker != "" {
		client.workerID, claim.Attempt.WorkerID = controller.worker, controller.worker
	}
	claim.TicketStart = controller.start
	claim.Published = controller.published
	if controller.gitLink {
		claim.GitProject = &remoteWorkerGitLinkProject{Alias: "widget"}
	}
	if controller.connected {
		project := testProject("widget")
		project.Repository = "acme/widget"
		claim.GitHubProject = &project
	}
	// A folder can supply the checkout for a GitHub review, but cannot publish a PR itself.
	if controller.folder && controller.review == nil {
		config.ProjectsFolder = filepath.Dir(root)
		claim.FolderProject = &remoteWorkerFolderProject{Alias: "widget"}
	}
	if controller.freshHistory != "" {
		if controller.review == nil {
			claim.Job.ThreadPosition = 1
		}
		claim.TicketHistory = controller.freshHistory
		claim.FreshCopy = true
	}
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
					script := "test ! -e project.txt && grep -qx human keep.txt && echo done > resumed"
					c.review.Moved = true
					if work != "none" {
						setup := "echo local > gone.txt; exit 1"
						switch work {
						case "commit":
							setup = "echo local > gone.txt; git -c user.name=Test -c user.email=test@example.invalid commit -am local; exit 1"
						case "agent-merge":
							setup = "git -c user.name=Test -c user.email=test@example.invalid merge --no-ff --no-commit $(git -c user.name=Test -c user.email=test@example.invalid commit-tree HEAD^{tree} -p HEAD -m other) && " + setup
						}
						runScriptAttempt(t, c, 1, scriptAgent{script: setup}, []string{"true"}, root, results, p)
						c.review.Moved = false
						script = "grep -qx local gone.txt && test ! -e project.txt || exit 1"
						if work == "agent-merge" {
							script += "; git rev-parse --verify MERGE_HEAD && git merge --quit || exit 1"
						}
						script += "; echo done > resumed"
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
					runScriptAttempt(t, c, 2, scriptAgent{script: script, prompt: &prompt, steps: &attemptSteps{}, progress: &progress}, []string{"true"}, root, results, p)
					merging := update && work == "none" && !conflict
					if !merging && progress.Code != harness.StepEditing {
						t.Fatalf("merge=%t agent progress=%q", merging, progress.Code)
					}
					if c.finished.Status != restjobs.StatusSucceeded || (prompt != "") != !merging || (c.reviewBase != "") != merging {
						t.Fatalf("agent=%t merge=%t failure=%s", prompt != "", c.reviewBase != "", c.finished.Evidence.Failure)
					}
					if work != "none" && folderTestGit(t, bare, "show", branch+":gone.txt") != "local" {
						t.Fatal("lost unsent work")
					}
					if work == "commit" && update && !conflict {
						c.review.PreviousCommit = folderTestGit(t, bare, "rev-parse", branch)
						runScriptAttempt(t, c, 3, scriptAgent{script: "exit 1"}, []string{"true"}, root, results, p)
						if c.finished.Status != restjobs.StatusSucceeded || c.reviewBase == "" || folderTestGit(t, bare, "show", branch+":project.txt") != "new" {
							t.Fatal("update did not resume after publication", c.finished.Evidence.Failure)
						}
					}
				})
			}
		}
	}
}

func TestWorkerCheckBaseline(t *testing.T) {
	for _, row := range []struct {
		project, stage, withHistory, withoutHistory string
	}{
		{"connected", "new", "README.md", "README.md"},
		{"connected", "answer", "README.md draft.txt", "README.md"},
		{"connected", "review", "README.md first.txt", "README.md"},
		{"link", "new", "README.md", "README.md"},
		{"link", "answer", "README.md draft.txt", "README.md draft.txt"},
		{"link", "review", "README.md first.txt", "README.md"},
		{"full", "new", "README.md feature.txt", "README.md"},
		{"full", "answer", "README.md draft.txt feature.txt", "README.md"},
		{"full", "review", "README.md first.txt", "README.md"},
		{"shallow", "new", "README.md", "README.md"},
		{"shallow", "answer", "README.md draft.txt", "README.md"},
		{"shallow", "review", "README.md first.txt", "README.md"},
		{"folder", "new", "README.md", "README.md"},
		{"folder", "answer", "README.md draft.txt", "README.md"},
		{"folder", "review", "README.md first.txt", "README.md"},
	} {
		for _, history := range []string{"present", "missing"} {
			want := row.withHistory
			if history == "missing" {
				want = row.withoutHistory
			}
			t.Run(row.project+"/"+row.stage+"/"+history, func(t *testing.T) {
				source, results := resolvedTempDir(t), resolvedTempDir(t)
				initE2ERepository(t, source)
				testGit(t, source, "commit", "--allow-empty", "-qm", "second")
				controller := &agentGitController{gitLink: row.project == "link", connected: row.project == "connected", folder: row.project == "folder"}
				var publisher restprovider.Publisher
				if !controller.gitLink && !controller.folder {
					publisher = &remotePublisherFake{}
				}
				run := 0
				if row.stage == "review" {
					run = 1
					bare := localPush(t, source)
					const branch = "factory/job/00000000-0000-4000-8000-000000000010"
					testGit(t, source, "checkout", "-qb", "first")
					mustWrite(t, filepath.Join(source, "first.txt"), "first", 0o600)
					testGit(t, source, "add", "first.txt")
					testGit(t, source, "commit", "-qm", "first round")
					head := projectGit(t, source, "rev-parse", "HEAD")
					testGit(t, source, "push", bare, "HEAD:refs/heads/"+branch)
					testGit(t, source, "checkout", "-q", "main")
					controller.review = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", PullNumber: 3, Branch: branch, PreviousCommit: head}
					publisher = restprovider.NewGitHubPublisherWithTokenPush("fake", correctionClient(t, branch, &head), func(_ context.Context, _, _, _, _, commit string) error {
						head = commit
						return nil
					})
				}
				root := filepath.Join(resolvedTempDir(t), "widget")
				if row.project == "full" {
					testGit(t, source, "clone", source, root)
					if run == 0 {
						mustWrite(t, filepath.Join(root, "feature.txt"), "feature", 0o600)
						projectGit(t, root, "add", "feature.txt")
						projectGit(t, root, "commit", "-qm", "local feature")
					}
					if history == "missing" {
						testGit(t, root, "branch", "-m", "feature")
						testGit(t, root, "remote", "remove", "origin")
					}
				} else {
					testGit(t, source, "clone", "--depth=1", "file://"+source, root)
					if history == "present" {
						testGit(t, root, "fetch", "--unshallow")
					}
					if controller.folder {
						testGit(t, root, "remote", "remove", "origin")
					}
				}
				if row.stage == "review" {
					runScriptAttempt(t, &agentGitController{}, 0, scriptAgent{script: "true"}, []string{"true"}, root, results, nil)
				}
				if row.stage == "answer" {
					ask := &askRunner{reply: "FACTORY-ASK-NONCE: Update the README?", writes: "draft.txt"}
					runScriptAttempt(t, controller, 0, scriptAgent{ask: ask}, []string{"true"}, root, results, publisher)
					if controller.finished.Evidence.AwaitingAnswer == nil {
						t.Fatal("ticket did not pause for an answer")
					}
					run = 1
				}
				logged := captureLog(t)
				agent := scriptAgent{script: "echo edit >> README.md"}
				check := []string{"sh", "-c", `test -n "$FACTORY_CHANGED_FILES" && tr '\0' ' ' < "$FACTORY_CHANGED_FILES"`}
				runScriptAttempt(t, controller, run, agent, check, root, results, publisher)
				checks := controller.finished.Evidence.Checks
				if len(checks) != 1 || strings.TrimSpace(checks[0].Output) != want || checks[0].Outcome != restjobs.VerificationPassed || controller.finished.Status != restjobs.StatusSucceeded {
					t.Fatalf("want %q, got %+v (failure %s)", want, checks, controller.finished.Evidence.Failure)
				}
				if history == "missing" && !strings.Contains(logged.String(), "comparison history is unavailable") {
					t.Fatal("missing comparison warning")
				}
			})
		}
	}
}

func TestShallowLinkWarnsAgent(t *testing.T) {
	source := resolvedTempDir(t)
	initE2ERepository(t, source)
	testGit(t, source, "commit", "--allow-empty", "-qm", "second")
	root := resolvedTempDir(t)
	testGit(t, source, "clone", "--depth=1", "file://"+source, root)
	controller := &agentGitController{gitLink: true}
	var prompt string
	agent := scriptAgent{script: "test -f README.md && ! git merge-base origin/main HEAD && echo edit >> README.md", prompt: &prompt}
	check := []string{"sh", "-c", `printf 'README.md\0' | cmp - "$FACTORY_CHANGED_FILES"`}
	runScriptAttempt(t, controller, 0, agent, check, root, resolvedTempDir(t), nil)
	checks := controller.finished.Evidence.Checks
	if controller.finished.Status != restjobs.StatusSucceeded || len(checks) != 1 || checks[0].Outcome != restjobs.VerificationPassed || !strings.Contains(prompt, "history is unavailable") {
		t.Fatalf("shallow run: %s, checks: %+v, prompt: %q", controller.finished.Status, checks, prompt)
	}
}

func TestPostgresFreshAfterCancel(t *testing.T) {
	s := runtimePostgresStore(t)
	req := restjobs.Request{Repository: "widget", Task: "first task", Agent: "writer"}
	ticket, _, err := s.AdmitSessionThreadAs("initial", "alice", req)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(key, worker string) restjobs.AttemptClaim {
		t.Helper()
		got, err := s.ClaimRemoteAttemptWithHarness(t.Context(), key, worker, "boot", []string{"widget"}, true, []string{"writer"}, []restjobs.HarnessSelection{{Agent: "writer", SessionRevision: 2}})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	queue := func(key string) string {
		t.Helper()
		_, job, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, key, "alice", req)
		if err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	confirm := func(id string) {
		t.Helper()
		if ok, err := s.FreshCopy(t.Context(), ticket.Thread.ID, id, "alice", "alder", "writer", 2, true); err != nil || !ok {
			t.Fatal("could not confirm fresh copy", err)
		}
	}
	if err := s.FinishRemoteAttempt(claim("initial", "birch").Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{}); err != nil {
		t.Fatal(err)
	}
	confirm(queue("prepare"))
	root, _ := newDownloadTestRepo(t)
	copies := filepath.Join(resolvedTempDir(t), aliasDirectory("widget"), "threads")
	partial := filepath.Join(copies, ticket.Thread.ID)
	if err := os.MkdirAll(partial, 0700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(partial, "draft"), "unfinished", 0600)
	if err := s.FinishRemoteAttempt(claim("prepare", "alder").Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureWorkspace}); err != nil {
		t.Fatal(err)
	}
	first, second := queue("blue"), queue("later")
	if _, err := s.Cancel(second); err != nil {
		t.Fatal(err)
	}
	confirm(first)
	got := claim("retry", "alder")
	if got.Job.ID != first || !got.FreshCopy {
		t.Fatal("wrong correction or workspace")
	}
	prep, err := restworkspace.BeginFreshTicket(copies, got.ThreadID, got.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer prep.Close()
	manager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: prep.Root})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := manager.CreateContext(t.Context(), got.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prep.Publish(t.Context(), ws, 0); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(copies, ".kept-"+got.ThreadID+"-"+got.Job.ID)
	if data, err := os.ReadFile(filepath.Join(kept, "draft")); err != nil || string(data) != "unfinished" {
		t.Fatal("partial copy lost", err)
	}
	localFreshCopyWithDiscussion(t, got.Attempt.WorkerID)
}

func TestPostgresTicketStart(t *testing.T) {
	for _, agent := range []string{"writer", ""} {
		for _, work := range []string{"never", "local"} {
			for _, checkout := range []string{"current", "earlier", "missing", "unmarked", "no worktree"} {
				t.Run(fmt.Sprintf("agent=%s/%s/%s", agent, work, checkout), func(t *testing.T) {
					s, expire := runtimePostgresStoreWithExpiry(t)
					root, _ := newDownloadTestRepo(t)
					results := resolvedTempDir(t)
					req := restjobs.Request{Repository: "widget", Task: "first", Agent: "writer"}
					ticket, _, err := s.AdmitSessionThreadAs("first", "alice", req)
					if err != nil {
						t.Fatal(err)
					}
					take := func(key, worker string) restjobs.AttemptClaim {
						t.Helper()
						got, err := s.ClaimRemoteAttemptWithFolders(t.Context(), key, worker, "boot", []string{"widget"}, restjobs.FolderEligibility{TicketStart: true}, true, []string{"writer"}, []restjobs.HarnessSelection{{Agent: "writer", SessionRevision: 2}})
						if err != nil {
							t.Fatal(key, err)
						}
						return got
					}
					queue := func(key string) string {
						_, job, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, key, "alice", req)
						if err != nil {
							t.Fatal(err)
						}
						return job.ID
					}
					first := take("first", "birch")
					if work == "local" {
						err = s.FinishRemoteAttempt(first.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureChecks, Run: &restjobs.RunSummary{Isolation: restjobs.IsolationProcess}})
					} else {
						err = s.FinishRemoteAttempt(first.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureWorkspace})
					}
					if err != nil {
						t.Fatal(err)
					}
					if ok, err := s.FreshCopy(t.Context(), ticket.Thread.ID, queue("return"), "alice", "alder", "writer", 2, true); err != nil || !ok {
						t.Fatal("confirmation", err)
					}
					move := take("return", "alder")
					c := &agentGitController{worker: "alder"}
					copies := filepath.Join(results, aliasDirectory("widget"), "threads")
					const id = "00000000-0000-4000-8000-000000000010"
					if checkout != "missing" {
						c.freshHistory = "first task"
						c.start = 2
						if checkout == "earlier" {
							c.start = 1
						}
						runScriptAttempt(t, c, 1, scriptAgent{script: "echo private > draft; exit 1"}, nil, root, results, nil)
						c.freshHistory = ""
						dir := filepath.Join(copies, id)
						switch checkout {
						case "unmarked":
							err = os.Remove(filepath.Join(dir, ".ticket-start"))
						case "no worktree":
							err = os.RemoveAll(filepath.Join(dir, "worktree"))
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					if checkout == "unmarked" {
						// After a reported run the draft is current even without a marker.
						err = s.FinishRemoteAttempt(move.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureChecks, Run: &restjobs.RunSummary{Isolation: restjobs.IsolationProcess}})
					} else {
						expire(move.Job.ID)
						err = s.ResolveInterrupted(move.Job.ID, restjobs.InterruptedDispositionFailed)
					}
					if err != nil {
						t.Fatal(err)
					}
					req.Agent = agent
					queue("retry")
					retry := take("retry", "alder")
					c.start = retry.TicketStart
					script := "test ! -e draft && test -f keep.txt"
					if checkout == "current" || checkout == "unmarked" {
						script = "grep -qx private draft"
					}
					runScriptAttempt(t, c, 2, scriptAgent{script: script}, []string{"true"}, root, results, nil)
					if checkout == "no worktree" {
						if c.finished.Evidence.Failure != restjobs.FailureTicketIdentity {
							t.Fatal("expected confirmation for damaged installed copy", c.finished.Evidence.Failure)
						}
						c.freshHistory = "first task"
						runScriptAttempt(t, c, 2, scriptAgent{script: script}, []string{"true"}, root, results, nil)
					}
					if c.finished.Status != restjobs.StatusSucceeded {
						t.Fatal(c.finished.Evidence.Failure)
					}
					if checkout == "earlier" {
						checkKeptDraft(t, copies, id, "draft", "private\n")
					}
					if checkout == "missing" && work == "never" {
						if err := s.FinishRemoteAttempt(retry.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureNoFiles}); err != nil {
							t.Fatal(err)
						}
						queue("elsewhere")
						take("elsewhere", "cedar")
					}
				})
			}
		}
	}
}

func TestPostgresMissingFreshCheckout(t *testing.T) {
	for _, target := range []string{"alder", "birch", "cedar"} {
		t.Run(target, func(t *testing.T) {
			s, expire := runtimePostgresStoreWithExpiry(t)
			root, _ := newDownloadTestRepo(t)
			results := map[string]string{"birch": resolvedTempDir(t), "alder": resolvedTempDir(t), "cedar": resolvedTempDir(t)}
			c := &agentGitController{worker: "birch"}
			id := runScriptAttempt(t, c, 0, scriptAgent{script: "echo private > draft"}, []string{"true"}, root, results["birch"], nil)
			req := restjobs.Request{Repository: "widget", Task: "first", Agent: "writer"}
			ticket, _, err := s.AdmitSessionThreadAs("first", "alice", req)
			if err != nil {
				t.Fatal(err)
			}
			take := func(key, worker string) (restjobs.AttemptClaim, error) {
				return s.ClaimRemoteAttemptWithHarness(t.Context(), key, worker, "boot", []string{"widget"}, true, []string{"writer"}, []restjobs.HarnessSelection{{Agent: "writer", SessionRevision: 2}})
			}
			queue := func(key string) string {
				t.Helper()
				_, job, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, key, "alice", req)
				if err != nil {
					t.Fatal(err)
				}
				return job.ID
			}
			confirm := func(job, worker string) {
				t.Helper()
				if ok, err := s.FreshCopy(t.Context(), ticket.Thread.ID, job, "alice", worker, "writer", 2, true); err != nil || !ok {
					t.Fatal("confirmation refused", err)
				}
			}
			first, err := take("first", "birch")
			if err != nil || s.FinishRemoteAttempt(first.Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{}) != nil {
				t.Fatal("first run", err)
			}
			confirm(queue("move"), "alder")
			move, err := take("move", "alder")
			if err != nil || !move.FreshCopy {
				t.Fatal("move", err)
			}
			expire(move.Job.ID)
			if err := s.ResolveInterrupted(move.Job.ID, restjobs.InterruptedDispositionFailed); err != nil {
				t.Fatal(err)
			}
			queue("retry")
			retry, err := take("retry", "alder")
			if err != nil || retry.FreshCopy {
				t.Fatal("retry", err)
			}
			c.worker = "alder"
			runScriptAttempt(t, c, 1, scriptAgent{script: "exit 1"}, nil, root, results["alder"], nil)
			if c.finished.Evidence.Failure != restjobs.FailureTicketIdentity {
				t.Fatalf("missing checkout: %s", c.finished.Evidence.Failure)
			}
			if err := s.FinishRemoteAttempt(retry.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: c.finished.Evidence.Failure}); err != nil {
				t.Fatal(err)
			}
			job := queue("recover")
			if _, err := take("unconfirmed", target); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
				t.Fatal("took job without confirmation", err)
			}
			confirm(job, target)
			got, err := take("recover", target)
			if err != nil || !got.FreshCopy {
				t.Fatal("recovery", err)
			}
			c.worker, c.freshHistory = target, "first task"
			runScriptAttempt(t, c, 2, scriptAgent{script: "test ! -e draft && test -f keep.txt"}, []string{"true"}, root, results[target], nil)
			if c.finished.Status != restjobs.StatusSucceeded {
				t.Fatal(c.finished.Evidence.Failure)
			}
			if target == "birch" {
				checkKeptDraft(t, filepath.Join(results[target], aliasDirectory("widget"), "threads"), id, "draft", "private\n")
			}
		})
	}
}

func TestLocalFreshCopyWithDiscussion(t *testing.T) {
	localFreshCopyWithDiscussion(t, "alder")
}

func localFreshCopyWithDiscussion(t *testing.T, destination string) {
	root, _ := newDownloadTestRepo(t)
	birch, alder := resolvedTempDir(t), resolvedTempDir(t)
	c := &agentGitController{worker: "birch"}
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo unsent > draft"}, []string{"true"}, root, birch, nil)
	if c.finished.Status != restjobs.StatusSucceeded {
		t.Fatal("first run failed")
	}
	before := folderSnapshot(t, birch)
	c.worker = destination
	c.freshHistory = "\nrequest by alice: first task\ncomment by alice: use the blue version\n"
	var prompt string
	runScriptAttempt(t, c, 1, scriptAgent{script: "test ! -e draft && test -f keep.txt", prompt: &prompt}, []string{"true"}, root, alder, nil)
	if c.finished.Status != restjobs.StatusSucceeded || !strings.Contains(prompt, c.freshHistory) || before != folderSnapshot(t, birch) {
		t.Fatal("lost discussion, reused a draft or changed the original files")
	}
}

func TestFreshWorkerRestart(t *testing.T) {
	if copies := os.Getenv("FACTORY_TEST_PREPARATION"); copies != "" {
		p, err := restworkspace.BeginFreshTicket(copies, cleanupTicketID, "00000000-0000-4000-8000-000000000011")
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(p.Root, "unfinished"), "clone", 0600)
		return // Exit without closing the preparation.
	}
	f := newCleanupFixture(t)
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFreshWorkerRestart$")
	child.Env = append(os.Environ(), "FACTORY_TEST_PREPARATION="+f.threads)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("prepare: %v: %s", err, out)
	}
	if entries, err := os.ReadDir(f.threads); err != nil || len(entries) != 1 {
		t.Fatal("no interrupted preparation", err)
	}
	f.client.sweepTickets(t.Context(), f.config)
	if entries, err := os.ReadDir(f.threads); err != nil || len(entries) != 0 || f.asked != 0 {
		t.Fatalf("startup left %v, asked Controller %d times: %v", entries, f.asked, err)
	}
}

func simulateFullPreparation(t *testing.T) {
	old := preparationSpace
	t.Cleanup(func() { preparationSpace = old })
	preparationSpace = func(path string) error {
		entries, err := os.ReadDir(path)
		if err != nil || len(entries) == 0 {
			t.Fatalf("expected partial checkout before cleanup: %v, %v", entries, err)
		}
		return restworkspace.ErrFreshSpace
	}
}

func TestFreshStopsAfterIdentity(t *testing.T) {
	root, _ := newDownloadTestRepo(t)
	results := resolvedTempDir(t)
	copies := filepath.Join(results, aliasDirectory("widget"), "threads")
	c := &agentGitController{freshHistory: "first task"}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	mustWrite(t, filepath.Join(bin, "git"), `#!/bin/sh
case " $* " in *' update-ref --no-deref refs/factory/published '*) exit 1;; esac
exec '`+git+`' "$@"
`, 0700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var prompt string
	for _, run := range []int{1, 2} {
		want := restjobs.FailureSave
		if run == 2 {
			simulateFullPreparation(t)
			want = restjobs.FailureFreshSpace
		}
		runScriptAttempt(t, c, run, scriptAgent{script: "echo unexpected", prompt: &prompt}, []string{"true"}, root, results, barePublisher{})
		if entries, err := os.ReadDir(copies); err != nil || len(entries) != 0 || prompt != "" || c.finished.Evidence.Failure != want {
			t.Fatalf("left %v, agent ran=%v, failure=%s: %v", entries, prompt != "", c.finished.Evidence.Failure, err)
		}
	}
}

func TestTicketFolderRecovery(t *testing.T) {
	root, _ := newDownloadTestRepo(t)
	for _, damage := range []string{"unmarked dirty", "older start", "future start", "bad start", "long start", "missing", "empty", "worktree", "worktree/.git", "state", "output", ".source-revision.json", "bad record", "permission"} {
		for _, run := range []string{"ordinary", "confirmed", "retry"} {
			t.Run(damage+"/"+run, func(t *testing.T) {
				results := resolvedTempDir(t)
				id := runScriptAttempt(t, &agentGitController{}, 0, scriptAgent{script: "echo draft > keep.txt; exit 1"}, nil, root, results, nil)
				copies := filepath.Join(results, aliasDirectory("widget"), "threads")
				dir := filepath.Join(copies, id)
				var err error
				switch damage {
				case "unmarked dirty":
				case "older start":
					mustWrite(t, filepath.Join(dir, ".ticket-start"), "1", 0600)
				case "future start":
					mustWrite(t, filepath.Join(dir, ".ticket-start"), "3", 0600)
				case "bad start":
					mustWrite(t, filepath.Join(dir, ".ticket-start"), "broken", 0600)
				case "long start":
					mustWrite(t, filepath.Join(dir, ".ticket-start"), strings.Repeat("1", 5000), 0600)
				case "bad record":
					mustWrite(t, filepath.Join(dir, ".source-revision.json"), "{", 0600)
				case "missing", "empty":
					if err = os.RemoveAll(dir); err == nil && damage == "empty" {
						err = os.Mkdir(dir, 0700)
					}
				case "permission":
					err = os.Chmod(filepath.Join(dir, "state"), 0755)
				default:
					err = os.RemoveAll(filepath.Join(dir, damage))
				}
				if err != nil {
					t.Fatal(err)
				}
				original, err := os.Stat(dir)
				if err != nil && damage != "missing" {
					t.Fatal(err)
				}
				if run == "ordinary" {
					c := &agentGitController{}
					var prompt string
					runScriptAttempt(t, c, 1, scriptAgent{script: "grep -qx draft keep.txt", prompt: &prompt}, []string{"true"}, root, results, nil)
					if c.finished.Status == restjobs.StatusSucceeded {
						return
					}
					if prompt != "" || c.finished.Evidence.Failure != restjobs.FailureTicketIdentity {
						t.Fatalf("no fresh start offered: %s", c.finished.Evidence.Failure)
					}
				}
				c := &agentGitController{start: 2}
				if run == "retry" && damage != "missing" && damage != "older start" {
					var prompt string
					runScriptAttempt(t, c, 2, scriptAgent{script: "exit 1", prompt: &prompt}, nil, root, results, nil)
					if prompt != "" || c.finished.Evidence.Failure != restjobs.FailureTicketIdentity {
						t.Fatal("replaced an unknown checkout without asking", c.finished.Evidence.Failure)
					}
					c = &agentGitController{start: 4}
				}
				if run != "retry" || c.start == 4 {
					c.freshHistory = "first task"
				}
				job := runScriptAttempt(t, c, 2, scriptAgent{script: "test -f keep.txt && ! grep -qx draft keep.txt"}, []string{"true"}, root, results, nil)
				if c.finished.Status != restjobs.StatusSucceeded {
					t.Fatal("cannot start clean:", c.finished.Evidence.Failure)
				}
				if original != nil {
					if kept, err := os.Stat(filepath.Join(copies, ".kept-"+id+"-"+job)); err != nil || !os.SameFile(original, kept) {
						t.Fatal("old folder not kept", err)
					}
				}
			})
		}
	}
}

func TestFreshPreparationRetry(t *testing.T) {
	const ticket = "00000000-0000-4000-8000-000000000010"
	const retry = "00000000-0000-4000-8000-000000000012"
	root, _ := newDownloadTestRepo(t)
	for _, stop := range []string{"folder", "unfinished checkout", "complete", "link", "linked worktree", "collision", "identity", "permissions"} {
		t.Run(stop, func(t *testing.T) {
			results := resolvedTempDir(t)
			copies := filepath.Join(results, aliasDirectory("widget"), "threads")
			dir := filepath.Join(copies, ticket)
			kept := filepath.Join(copies, ".kept-"+ticket+"-"+retry)
			other := filepath.Join(copies, "00000000-0000-4000-8000-000000000099")
			if err := os.MkdirAll(other, 0700); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(other, "draft"), "private", 0600)
			before := folderSnapshot(t, other)
			m, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: copies})
			if err != nil {
				t.Fatal(err)
			}
			switch stop {
			case "complete", "unfinished checkout":
				ws, err := m.CreateContext(t.Context(), ticket)
				if err != nil {
					t.Fatal(err)
				}
				mustWrite(t, filepath.Join(ws.WorktreePath, "draft"), "unsent", 0600)
				if stop == "unfinished checkout" {
					if err := os.Remove(filepath.Join(dir, ".source-revision.json")); err != nil {
						t.Fatal(err)
					}
				}
			case "link":
				err = os.Symlink(other, dir)
			default:
				err = os.Mkdir(dir, 0700)
				if err == nil {
					switch stop {
					case "linked worktree":
						err = os.Symlink(other, filepath.Join(dir, "worktree"))
					case "collision":
						err = os.Mkdir(kept, 0700)
					case "identity":
						err = os.Symlink(filepath.Join(other, "missing"), filepath.Join(dir, ".source-revision.json"))
					case "permissions":
						err = os.Chmod(dir, 0755)
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			original, err := os.Lstat(dir)
			if err != nil {
				t.Fatal(err)
			}
			attempt := func(run int, history string) restjobs.Status {
				c := &agentGitController{freshHistory: history}
				runScriptAttempt(t, c, run, scriptAgent{script: "test -f keep.txt && test ! -e draft"}, []string{"true"}, root, results, nil)
				return c.finished.Status
			}
			recoverable := stop != "link" && stop != "permissions" && stop != "collision"
			if stop == "folder" || stop == "unfinished checkout" {
				c := &agentGitController{}
				runScriptAttempt(t, c, 1, scriptAgent{script: "exit 1"}, nil, root, results, nil)
				if c.finished.Evidence.Failure != restjobs.FailureTicketIdentity || attempt(0, "") != restjobs.StatusFailed {
					t.Fatal("expected a missing checkout that needs confirmation")
				}
			}
			status := attempt(2, "first task")
			want, path := restjobs.StatusFailed, dir
			if recoverable {
				want, path = restjobs.StatusSucceeded, kept
			}
			if got, err := os.Lstat(path); status != want || err != nil || !os.SameFile(original, got) || before != folderSnapshot(t, other) {
				t.Fatalf("retry = %s, want %s and original folder at %s: %v", status, want, path, err)
			}
		})
	}
}

func TestMovedReviewCheckout(t *testing.T) {
	root, run := newDownloadTestRepo(t)
	bare := localPush(t, root)
	t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
	birch, err := serverResultsBase()
	if err != nil {
		t.Fatal(err)
	}
	alder := resolvedTempDir(t)
	c := &agentGitController{worker: "birch", delivery: true}
	runScriptAttempt(t, c, 0, scriptAgent{script: "echo first > keep.txt"}, []string{"true"}, root, birch, barePublisher{})
	if c.finished.Status != restjobs.StatusSucceeded || c.finished.Publication == nil || c.finished.Publication.Outcome == nil {
		t.Fatal("Birch did not publish")
	}
	first := c.finished.Publication.Outcome
	before := folderSnapshot(t, birch)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/7" {
			t.Errorf("unexpected review write %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		pr := restprovider.PullRequest{Number: 7, URL: first.URL, State: "open", Body: "Reviewer's own notes"}
		pr.Head.Ref, pr.Head.Repo.FullName = first.Branch, first.Repository
		pr.Head.SHA = folderTestGit(t, bare, "rev-parse", first.Branch)
		pr.Base.Ref, pr.Base.Repo.FullName = "main", first.Repository
		json.NewEncoder(w).Encode(pr)
	}))
	defer server.Close()
	publisher := restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, "fake", server.Client(), restprovider.GitPushBranchWithToken)
	c.worker = "alder"
	c.review = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: first.Repository, BaseBranch: "main", PullNumber: 7, Branch: first.Branch, PreviousCommit: first.Commit, Moved: true}
	for i, change := range []string{"grep -qx first keep.txt && echo second >> keep.txt", "grep -qx human keep.txt && echo third >> keep.txt"} {
		if i == 1 {
			c.review.Moved = false
			run("fetch", bare, first.Branch)
			run("checkout", "--detach", "FETCH_HEAD")
			mustWrite(t, filepath.Join(root, "keep.txt"), "first\nhuman\nsecond\n", 0600)
			run("commit", "-qam", "reviewer")
			run("push", bare, "HEAD:refs/heads/"+first.Branch)
			run("checkout", "--detach", "HEAD~3")
		}
		runScriptAttempt(t, c, i+1, scriptAgent{script: change}, []string{"true"}, root, alder, publisher)
		if c.finished.Status != restjobs.StatusSucceeded || c.finished.Publication == nil || c.finished.Publication.Outcome == nil {
			t.Fatalf("correction %d failed: %s", i+1, c.finished.Evidence.Failure)
		}
		out := c.finished.Publication.Outcome
		if out.Number != first.Number || out.Branch != first.Branch || out.URL != first.URL {
			t.Fatal("replacement review")
		}
		c.review.PreviousCommit = out.Commit
	}
	if folderSnapshot(t, birch) != before || folderTestGit(t, bare, "show", first.Branch+":keep.txt") != "first\nhuman\nsecond\nthird" {
		t.Fatal("changed Birch or lost work")
	}

	for mode, history := range map[string]string{"automatic descendant": "", "confirmed descendant": "first task"} {
		t.Run(mode, func(t *testing.T) {
			results := resolvedTempDir(t)
			policy := *c.review
			policy.Moved, policy.PreviousCommit = true, first.Commit
			retry := &agentGitController{review: &policy, freshHistory: history, start: 4}
			runScriptAttempt(t, retry, 3, scriptAgent{script: "grep -qx third keep.txt"}, []string{"true"}, root, results, publisher)
			if retry.finished.Status != restjobs.StatusSucceeded {
				t.Fatal("cannot start at the latest review commit", retry.finished.Evidence.Failure)
			}
			policy.PreviousCommit = strings.Repeat("d", len(first.Commit))
			var prompt string
			runScriptAttempt(t, retry, 3, scriptAgent{script: "exit 1", prompt: &prompt}, nil, root, resolvedTempDir(t), publisher)
			if prompt != "" || retry.finished.Evidence.Failure != restjobs.FailureReviewHistory {
				t.Fatal("expected a rewritten branch refusal", retry.finished.Evidence.Failure)
			}
		})
	}

	t.Run("held on return", func(t *testing.T) {
		thread := strings.TrimPrefix(first.Branch, "factory/job/")
		copies := filepath.Join(birch, aliasDirectory("widget"), "threads")
		draft := strings.Repeat("d", 200)
		mustWrite(t, filepath.Join(copies, thread, "worktree", draft), "private draft\n", 0600)
		c.worker, c.secretCheck, c.freshHistory = "birch", true, "first task"
		c.review.Moved = true
		id := runScriptAttempt(t, c, 1, scriptAgent{script: "echo fourth >> keep.txt; echo 'ghp_'h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, []string{"true"}, root, birch, publisher)
		if c.finished.Publication == nil || c.finished.Publication.Held == nil || c.finished.Evidence.Failure != restjobs.FailureSecret {
			t.Fatalf("correction not held: %s", c.finished.Evidence.Failure)
		}
		held := c.finished.Publication.Held
		d := restjobs.DeliveryTask{OwnerToken: strings.Repeat("a", 64), JobID: id, Commit: held.Commit, Policy: *c.review, Allowed: true}
		d.Text, _ = json.Marshal(map[string]string{"digest": held.Digest})
		var ack struct{ Outcome *restjobs.ProviderOutcome }
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&ack); err != nil {
				t.Fatal(err)
			}
			if ack.Outcome == nil {
				json.NewEncoder(w).Encode(map[string]any{"task": d, "alias": "widget", "thread_id": thread})
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
		})
		policy := restserver.ProviderConfig{Backend: "github", Repositories: map[string]string{"widget": first.Repository}, BaseBranch: "main"}
		restarted := &remoteWorkerClient{workerID: "birch", bootID: "restart", secret: folderTestSecret, baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{h}}, publisher: publisher, publicationConfig: policy}
		restarted.secretCheck.Store(true)
		restarted.takeDelivery(t.Context(), restserver.RemoteWorkerConfig{Repositories: map[string]string{"widget": root}})
		if ack.Outcome == nil || ack.Outcome.Commit != held.Commit || folderTestGit(t, bare, "show", first.Branch+":keep.txt") != "first\nhuman\nsecond\nthird\nfourth" {
			t.Fatal("restarted Worker did not deliver the held correction")
		}
		if folderTestGit(t, bare, "ls-tree", first.Branch, draft) != "" {
			t.Fatal("sent the draft")
		}
		c.review.PreviousCommit, c.review.Moved, c.freshHistory = held.Commit, false, ""
		runScriptAttempt(t, c, 2, scriptAgent{script: "grep -qx fourth keep.txt && echo fifth >> keep.txt"}, []string{"true"}, root, birch, publisher)
		if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", first.Branch+":keep.txt") != "first\nhuman\nsecond\nthird\nfourth\nfifth" {
			t.Fatal("next run did not continue the delivered correction")
		}
		checkKeptDraft(t, copies, thread, draft, "private draft\n")
	})
}

func checkKeptDraft(t *testing.T, copies, thread, name, want string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(copies, ".kept-"+thread+"-*", "worktree", name))
	if err != nil || len(matches) != 1 {
		t.Fatal("missing saved draft")
	}
	if data, err := os.ReadFile(matches[0]); err != nil || string(data) != want {
		t.Fatal("changed draft")
	}
}

func TestMovedReviewBeforeAgent(t *testing.T) {
	root, run := newDownloadTestRepo(t)
	bare := localPush(t, root)
	const branch = "factory/job/00000000-0000-4000-8000-000000000010"
	head := strings.TrimSpace(run("rev-parse", "HEAD"))
	run("push", bare, "HEAD:refs/heads/"+branch)
	for _, tc := range []struct {
		mode  string
		want  restjobs.Failure
		calls int32
	}{
		{"closed", restjobs.FailureReviewClosed, 1}, {"merged", restjobs.FailureReviewMerged, 1},
		{"branch", restjobs.FailureReviewChanged, 1}, {"fork", restjobs.FailureReviewChanged, 1},
		{"base", restjobs.FailureReviewChanged, 1}, {"project", restjobs.FailureReviewChanged, 1},
		{"number", restjobs.FailureReviewChanged, 1}, {"commit", restjobs.FailureReviewChanged, 1},
		{"denied", restjobs.FailureReviewPermission, 1}, {"offline", restjobs.FailureReviewLookup, 3},
		{"disk full", restjobs.FailureFreshSpace, 1}, {"slow fetch", "", 1}, {"fetch timeout", "review_fetch_timeout", 1}, {"ahead", "", 1}, {"ignored", "", 1},
		{"slow", restjobs.FailureReviewLookup, 3}, {"recovers", "", 2}, {"changed during fetch", restjobs.FailureReviewChanged, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			policy := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", Branch: branch, PullNumber: 3, PreviousCommit: head, Moved: true}
			if tc.mode == "changed during fetch" {
				mustWrite(t, filepath.Join(root, "keep.txt"), "later\n", 0600)
				run("commit", "-qam", "later")
				run("push", bare, "HEAD:refs/heads/"+branch)
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/3" {
					t.Error("wrong destination")
				}
				pr := restprovider.PullRequest{Number: 3, URL: "https://github.com/acme/widget/pull/3", State: "open"}
				pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = branch, head, policy.Repository
				pr.Base.Ref, pr.Base.Repo.FullName = "main", policy.Repository
				switch tc.mode {
				case "closed":
					pr.State = "closed"
				case "merged":
					pr.Merged = true
				case "branch":
					pr.Head.Ref = "other"
				case "fork":
					pr.Head.Repo.FullName = "fork/widget"
				case "base":
					pr.Base.Ref = "other"
				case "project":
					pr.Base.Repo.FullName = "acme/other"
				case "number":
					pr.Number++
				case "commit":
					pr.Head.SHA = strings.Repeat("a", len(head))
				case "denied":
					w.WriteHeader(403)
					return
				case "offline":
					w.WriteHeader(503)
					return
				case "slow":
					<-r.Context().Done()
					return
				case "recovers":
					if n == 1 {
						w.WriteHeader(429)
						return
					}
				}
				json.NewEncoder(w).Encode(pr)
			}))
			defer server.Close()
			p := restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, "fake", server.Client(), nil)
			c := &agentGitController{delivery: true, review: &policy}
			results := resolvedTempDir(t)
			copies := filepath.Join(results, aliasDirectory("widget"), "threads")
			thread := filepath.Base(branch)
			if tc.mode == "ahead" || tc.mode == "ignored" {
				runScriptAttempt(t, c, 1, scriptAgent{script: "echo ok"}, []string{"true"}, "", results, p)
				calls.Store(0)
				c.freshHistory = "first task"
				tree := filepath.Join(copies, thread, "worktree")
				mustWrite(t, filepath.Join(tree, "draft"), "private", 0600)
				if tc.mode == "ahead" {
					folderTestGit(t, tree, "add", "draft")
					folderTestGit(t, tree, "commit", "-m", "unpublished")
				} else {
					mustWrite(t, filepath.Join(tree, ".git", "info", "exclude"), "draft\n", 0600)
				}
			}
			limit := 6 * time.Second
			if tc.mode == "disk full" || tc.mode == "slow fetch" || tc.mode == "fetch timeout" {
				action := "sleep 6"
				if tc.mode == "disk full" {
					simulateFullPreparation(t)
					action = "exit 1"
				}
				limit += 6 * time.Second
				c.shortDeadline = tc.mode == "fetch timeout"
				git, err := exec.LookPath("git")
				if err != nil {
					t.Fatal(err)
				}
				bin := t.TempDir()
				mustWrite(t, filepath.Join(bin, "git"), "#!/bin/sh\ncase \" $* \" in *' fetch '*'--no-tags -- https:'*) "+action+";; esac\nexec '"+git+"' \"$@\"\n", 0700)
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			var prompt string
			start := time.Now()
			runScriptAttempt(t, c, 2, scriptAgent{script: "test ! -e draft; test $(git rev-parse HEAD) = " + head + "; echo ok", prompt: &prompt}, []string{"true"}, "", results, p)
			if tc.mode == "ahead" || tc.mode == "ignored" {
				checkKeptDraft(t, copies, thread, "draft", "private")
			}
			if elapsed := time.Since(start); elapsed > limit || calls.Load() != tc.calls || c.finished.Evidence.Failure != tc.want || (prompt != "") != (tc.want == "") {
				t.Fatalf("elapsed=%v reads=%d ran=%t failure=%s", elapsed, calls.Load(), prompt != "", c.finished.Evidence.Failure)
			}
		})
	}
}

func TestPostgresStoppedMove(t *testing.T) {
	for _, report := range []string{"before start", "after start", "no report", "missing closed", "missing branch", "missing commit", "missing advanced", "missing open", "partial open", "earlier", "earlier any", "missing any", "current any", "lost identity", "lost start", "missing elsewhere", "missing elsewhere any"} {
		t.Run(report, func(t *testing.T) {
			s, expire := runtimePostgresStoreWithExpiry(t)
			root, git := newDownloadTestRepo(t)
			bare := localPush(t, root)
			req := restjobs.Request{Repository: "widget", Task: "change the project", Agent: "writer"}
			ticket, _, err := s.AdmitSessionThreadAs("first", "alice", req)
			if err != nil {
				t.Fatal(err)
			}
			dest := restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}
			take := func(key, worker string) (restjobs.AttemptClaim, error) {
				folders := restjobs.FolderEligibility{TicketStart: true, MovedAgents: []string{"writer"}, ReviewDestinations: map[string]restjobs.RemotePublicationPolicy{"widget": dest}}
				return s.ClaimRemoteAttemptWithFolders(t.Context(), key, worker, "boot", []string{"widget"}, folders, true, []string{"writer"}, []restjobs.HarnessSelection{{Agent: "writer", SessionRevision: 1}})
			}
			var start int
			claim := func(key, worker string) (restjobs.AttemptHandle, restjobs.RemotePublicationPolicy) {
				t.Helper()
				got, err := take(key, worker)
				if err != nil {
					t.Fatal(key, err)
				}
				policy, err := s.BindRemotePublicationPolicy(got.Attempt, dest)
				start = got.TicketStart
				if err != nil || got.FreshCopy || policy.Moved != (key == "move") {
					t.Fatalf("%s: moved=%t fresh=%t: %v", key, policy.Moved, got.FreshCopy, err)
				}
				return got.Attempt, policy
			}
			first, _ := claim("first", "birch")
			out := restjobs.ProviderOutcome{Provider: "github", Repository: dest.Repository, Number: 3, URL: "https://github.com/acme/widget/pull/3", Branch: "factory/job/" + first.JobID, Commit: strings.TrimSpace(git("rev-parse", "HEAD")), State: "open"}
			git("push", bare, "HEAD:refs/heads/"+out.Branch)
			if err := s.RecordRemotePublicationCommit(first, out.Commit); err != nil {
				t.Fatal(err)
			}
			if err := s.FinishRemotePublicationAttempt(first, restjobs.StatusSucceeded, restjobs.VerificationEvidence{}, restjobs.RemotePublicationResult{Outcome: &out}); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "move", "alice", req); err != nil {
				t.Fatal(err)
			}
			birch, alder := resolvedTempDir(t), resolvedTempDir(t)
			runScriptAttempt(t, &agentGitController{worker: "birch"}, 0, scriptAgent{script: "echo birch > keep.txt; exit 1"}, nil, root, birch, nil)
			move, policy := claim("move", "alder")
			if strings.HasSuffix(report, " any") {
				req.Agent = ""
			}
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				pr := restprovider.PullRequest{Number: 3, URL: out.URL, State: "open"}
				pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.FullName = out.Branch, out.Commit, dest.Repository
				pr.Base.Ref, pr.Base.Repo.FullName = "main", dest.Repository
				switch report {
				case "before start":
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				case "missing closed":
					pr.State = "closed"
				case "missing branch":
					pr.Head.Ref = "changed"
				case "missing commit":
					pr.Head.SHA = strings.Repeat("f", len(out.Commit))
				}
				_ = json.NewEncoder(w).Encode(pr)
			}))
			defer server.Close()
			p := restprovider.NewGitHubPublisherWithTokenPushAt(server.URL, "fake", server.Client(), nil)
			if strings.HasPrefix(report, "missing") || report == "partial open" || strings.HasPrefix(report, "earlier") {
				expire(move.JobID)
				if err := s.ResolveInterrupted(move.JobID, restjobs.InterruptedDispositionFailed); err != nil {
					t.Fatal(err)
				}
				if _, _, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "resume", "alice", req); err != nil {
					t.Fatal(err)
				}
				a, resume := claim("resume", "alder")
				if strings.HasPrefix(report, "missing elsewhere") {
					if err := s.FinishRemoteAttempt(a, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureNoFiles}); err != nil {
						t.Fatal(err)
					}
					if _, _, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "recover", "alice", req); err != nil {
						t.Fatal(err)
					}
					got, err := take("recover", "cedar")
					if err != nil || got.TicketStart != 4 {
						t.Fatal("missing automatic recovery", err)
					}
					policy, err := s.BindRemotePublicationPolicy(got.Attempt, dest)
					if err != nil || !policy.Moved || policy.PreviousCommit != out.Commit {
						t.Fatal("lost published commit", err)
					}
					return
				}
				if report == "missing advanced" {
					mustWrite(t, filepath.Join(root, "keep.txt"), "later\n", 0600)
					git("commit", "-qam", "later")
					git("push", bare, "HEAD:refs/heads/"+out.Branch)
				}
				copies := filepath.Join(alder, aliasDirectory("widget"), "threads")
				const id = "00000000-0000-4000-8000-000000000010"
				if report == "partial open" {
					if err := os.MkdirAll(filepath.Join(copies, id), 0700); err != nil {
						t.Fatal(err)
					}
					mustWrite(t, filepath.Join(copies, id, "draft"), "private", 0600)
				}
				if strings.HasPrefix(report, "earlier") {
					// A first visit left an unmarked draft here before the return.
					runScriptAttempt(t, &agentGitController{}, 0, scriptAgent{script: "echo old > draft; echo obsolete > keep.txt; exit 1"}, nil, root, alder, nil)
				}
				c := &agentGitController{worker: "alder", review: &resume, start: start}
				var prompt string
				runScriptAttempt(t, c, 2, scriptAgent{script: "test ! -e draft && test $(git rev-parse HEAD) = " + out.Commit, prompt: &prompt}, []string{"true"}, root, alder, p)
				var want restjobs.Failure
				switch report {
				case "partial open", "earlier", "earlier any":
					want = restjobs.FailureTicketIdentity
				case "missing closed":
					want = restjobs.FailureReviewClosed
				case "missing branch", "missing commit", "missing advanced":
					want = restjobs.FailureReviewChanged
				}
				if want == restjobs.FailureTicketIdentity {
					if reads.Load() != 0 || prompt != "" || c.finished.Evidence.Failure != want {
						t.Fatal("unknown copy did not wait for confirmation", c.finished.Evidence.Failure)
					}
					c.freshHistory = "first task"
					runScriptAttempt(t, c, 3, scriptAgent{script: "test ! -e draft", prompt: &prompt}, []string{"true"}, root, alder, p)
					want = ""
					if strings.HasPrefix(report, "earlier") {
						checkKeptDraft(t, copies, id, "draft", "old\n")
					}
				}
				if reads.Load() != 1 || c.finished.Evidence.Failure != want || (prompt != "") != (want == "") {
					t.Fatalf("review reads=%d agent ran=%t failure=%s, want %s", reads.Load(), prompt != "", c.finished.Evidence.Failure, want)
				}
				if want != "" {
					if err := s.FinishRemoteAttempt(a, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: want}); err != nil {
						t.Fatal(err)
					}
				}
				if report == "partial open" {
					kept := filepath.Join(copies, ".kept-"+id+"-00000000-0000-4000-8000-000000000013", "draft")
					if data, err := os.ReadFile(kept); err != nil || string(data) != "private" {
						t.Fatal("lost partial folder", err)
					}
				}
				return
			}
			c := &agentGitController{delivery: true, worker: "alder", review: &policy, start: start}
			runScriptAttempt(t, c, 1, scriptAgent{script: "echo alder > keep.txt"}, []string{"false"}, root, alder, p)
			holder, results := "alder", alder
			if report == "before start" {
				if c.finished.Evidence.Failure != restjobs.FailureReviewLookup {
					t.Fatal(c.finished.Evidence.Failure)
				}
				holder, results = "birch", birch
			} else if c.finished.Evidence.Failure != restjobs.FailureChecks {
				t.Fatal(c.finished.Evidence.Failure)
			}
			if report == "no report" || report == "current any" || report == "lost start" {
				expire(move.JobID)
				err = s.ResolveInterrupted(move.JobID, restjobs.InterruptedDispositionFailed)
			} else {
				evidence := restjobs.VerificationEvidence{Failure: c.finished.Evidence.Failure}
				if c.finished.Evidence.Isolation != "" {
					evidence.Run = &restjobs.RunSummary{Isolation: c.finished.Evidence.Isolation}
				}
				err = s.FinishRemoteAttempt(move, restjobs.StatusFailed, evidence)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, next, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "resume", "alice", req)
			if err != nil {
				t.Fatal(err)
			}
			if owner, err := s.FilesWorker(next.ID, false); err != nil || owner != holder {
				t.Errorf("files on %q, want %q: %v", owner, holder, err)
			}
			if holder == "alder" {
				if local, err := s.LocalFilesWorker(next.ID, false, dest); err != nil || local != holder {
					t.Errorf("review would replace local edits on %s: %v", holder, err)
				}
				if _, err := take("unconfirmed", "cedar"); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
					t.Fatal("cedar should need confirmation", err)
				}
				if ok, err := s.FreshCopy(t.Context(), ticket.Thread.ID, next.ID, "alice", "cedar", req.Agent, 2, false); err != nil || !ok {
					t.Fatal("cannot offer a fresh start on cedar", err)
				}
			}
			retry, resume := claim("resume", holder)
			if report == "lost identity" || report == "lost start" {
				file := ".source-revision.json"
				if report == "lost start" {
					file = ".ticket-start"
				}
				dir := filepath.Join(results, aliasDirectory("widget"), "threads", "00000000-0000-4000-8000-000000000010")
				if err := os.Remove(filepath.Join(dir, file)); err != nil {
					t.Fatal(err)
				}
				c = &agentGitController{worker: holder, review: &resume, start: start}
				runScriptAttempt(t, c, 2, scriptAgent{script: "exit 1"}, nil, root, results, p)
				if c.finished.Evidence.Failure != restjobs.FailureTicketIdentity {
					t.Fatalf("expected confirmation: %s", c.finished.Evidence.Failure)
				}
				if err := s.FinishRemoteAttempt(retry, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: c.finished.Evidence.Failure}); err != nil {
					t.Fatal(err)
				}
				if _, _, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "again", "alice", req); err != nil {
					t.Fatal(err)
				}
				if _, err := take("again", holder); !errors.Is(err, restjobs.ErrNoQueuedJobs) {
					t.Fatal("did not wait for confirmation", err)
				}
				return
			}
			marker := filepath.Join(results, "seen")
			script := fmt.Sprintf("grep -qx %s keep.txt && touch %q; exit 1", holder, marker)
			runScriptAttempt(t, &agentGitController{delivery: true, worker: holder, review: &resume, start: start}, 2, scriptAgent{script: script}, nil, root, results, p)
			if _, err := os.Stat(marker); err != nil {
				t.Fatal("agent did not see draft", err)
			}
		})
	}
}

func TestPostgresResumeReview(t *testing.T) {
	for _, prior := range []string{"check", "question", "interrupted"} {
		for _, files := range []string{"draft", "local commit and draft"} {
			t.Run(prior+"/"+files, func(t *testing.T) {
				s := runtimePostgresStore(t)
				root, git := newDownloadTestRepo(t)
				results := resolvedTempDir(t)
				bare := localPush(t, root)
				request := restjobs.Request{Repository: "widget", Task: "change the project"}
				ticket, _, err := s.AdmitSessionThreadAs("first", "alice", request)
				if err != nil {
					t.Fatal(err)
				}
				c := &agentGitController{delivery: true}
				claim := func(key string) restjobs.AttemptHandle {
					t.Helper()
					if key != "first" {
						if _, _, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, key, "alice", request); err != nil {
							t.Fatal(err)
						}
					}
					got, err := s.ClaimRemoteAttempt(t.Context(), key, "worker", "boot", []string{"widget"}, true)
					if err != nil {
						t.Fatal(err)
					}
					policy, err := s.BindRemotePublicationPolicy(got.Attempt, restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"})
					if err != nil || got.FreshCopy || policy.Moved || key != "first" && policy.PullNumber != 3 {
						t.Fatal("not an ordinary continuation", err)
					}
					c.review = &policy
					return got.Attempt
				}
				a := claim("first")
				out := restjobs.ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 3, URL: "https://github.com/acme/widget/pull/3", Branch: "factory/job/" + a.JobID, Commit: strings.TrimSpace(git("rev-parse", "HEAD")), State: "open"}
				git("push", bare, "HEAD:refs/heads/"+out.Branch)
				if err := s.RecordRemotePublicationCommit(a, out.Commit); err != nil {
					t.Fatal(err)
				}
				if err := s.FinishRemotePublicationAttempt(a, restjobs.StatusSucceeded, restjobs.VerificationEvidence{}, restjobs.RemotePublicationResult{Outcome: &out}); err != nil {
					t.Fatal(err)
				}
				a = claim("unfinished")
				runScriptAttempt(t, &agentGitController{}, 0, scriptAgent{script: "echo ok"}, []string{"true"}, root, results, nil)
				p := restprovider.NewGitHubPublisher("fake", nil, nil)
				runScriptAttempt(t, c, 1, scriptAgent{script: "echo draft > keep.txt"}, []string{"false"}, root, results, p)
				if c.finished.Evidence.Failure != restjobs.FailureChecks {
					t.Fatal(c.finished.Evidence.Failure)
				}
				// Model the terminal report separately from the files left on disk.
				switch prior {
				case "check":
					err = s.FinishRemoteAttempt(a, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureChecks})
				case "question":
					err = s.FinishRemoteAttempt(a, restjobs.StatusSucceeded, restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which file?"}})
				case "interrupted":
					err = s.FinishAttempt(a, restjobs.StatusFailed)
				}
				if err != nil {
					t.Fatal(err)
				}
				copies := filepath.Join(results, aliasDirectory("widget"), "threads")
				work := filepath.Join(copies, "00000000-0000-4000-8000-000000000010", "worktree")
				if files != "draft" {
					folderTestGit(t, work, "commit", "-qam", "unfinished")
					mustWrite(t, filepath.Join(work, "notes"), "more work", 0600)
				}
				head := folderTestGit(t, work, "rev-parse", "HEAD")
				claim("resume")
				marker := filepath.Join(results, "seen")
				script := fmt.Sprintf("grep -qx draft keep.txt && test $(git rev-parse HEAD) = %s && touch %q; exit 1", head, marker)
				runScriptAttempt(t, c, 2, scriptAgent{script: script}, []string{"true"}, root, results, p)
				if _, err := os.Stat(marker); err != nil {
					t.Fatal("agent did not see unfinished files and HEAD", err)
				}
			})
		}
	}
}

func TestReviewFetchOmitsOldFiles(t *testing.T) {
	root, run := newDownloadTestRepo(t)
	bare := localPush(t, root)
	testGit(t, bare, "config", "uploadpack.allowFilter", "true")
	const branch = "factory/job/00000000-0000-4000-8000-000000000010"
	previous := strings.TrimSpace(run("rev-parse", "HEAD"))
	old := strings.TrimSpace(run("rev-parse", "HEAD:keep.txt"))
	mustWrite(t, filepath.Join(root, "keep.txt"), "new contents\n", 0600)
	run("commit", "-qam", "replace file")
	run("push", bare, "HEAD:refs/heads/"+branch)
	dir := resolvedTempDir(t)
	publisher := restprovider.NewGitHubPublisher("fake", nil, nil)
	dir, err := publisher.CloneReview(t.Context(), "acme/widget", branch, previous, dir)
	if err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "merge-base", "--is-ancestor", previous, "HEAD")
	if remoteChangesGit(t.Context(), dir, nil, "cat-file", "-e", old).Run() == nil {
		t.Fatal("review fetched the replaced file")
	}
}

func TestReviewCheckout(t *testing.T) {
	for _, mode := range []string{"fresh", "history refused", "linked temp", "dirty equal", "deleted", "tag", "returning", "dirty", "rewritten", "question", "corrected", "conflict", "binary", "ticket-deleted", "project-deleted", "update", "sandbox", "failed-check", "stop", "timeout", "denied", "lookup", "fetch", "moved", "moved-again", "moved computer", "already current"} {
		t.Run(mode, func(t *testing.T) {
			root, run := newDownloadTestRepo(t)
			results := resolvedTempDir(t)
			bare := localPush(t, root)
			const branch = "factory/job/00000000-0000-4000-8000-000000000010"
			previous := strings.TrimSpace(run("rev-parse", "HEAD"))
			base := previous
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
			if mode != "dirty equal" && mode != "fresh" && mode != "corrected" && mode != "moved computer" {
				script := "echo ok"
				if mode == "dirty" {
					script = "echo draft > keep.txt; exit 1"
				}
				runScriptAttempt(t, c, 0, scriptAgent{script: script}, []string{"true"}, root, results, nil)
			}
			switch mode {
			case "update", "sandbox":
				run("rm", "gone.txt")
				mustWrite(t, filepath.Join(root, "keep.txt"), "human\n", 0600)
			case "ticket-deleted":
				run("rm", "keep.txt")
			case "binary":
				mustWrite(t, filepath.Join(root, "other file"), "human\x00data", 0600)
				run("add", "other file")
				mustWrite(t, filepath.Join(root, "keep.txt"), "human\x00data", 0600)
			default:
				mustWrite(t, filepath.Join(root, "keep.txt"), "human\n", 0600)
			}
			run("commit", "-qam", "human")
			run("push", bare, "HEAD:refs/heads/"+branch)
			if mode == "dirty equal" {
				runScriptAttempt(t, c, 0, scriptAgent{script: "echo draft > keep.txt; exit 1"}, []string{"true"}, root, results, nil)
				previous = strings.TrimSpace(run("rev-parse", "HEAD"))
			}
			head := folderTestGit(t, bare, "rev-parse", branch)
			if mode == "deleted" || mode == "tag" {
				run("push", bare, ":refs/heads/"+branch)
				if mode == "tag" {
					run("push", bare, "HEAD:refs/tags/"+branch)
				}
			}
			if mode == "rewritten" {
				previous = strings.Repeat("d", len(previous))
			}
			if mode == "linked temp" {
				link := filepath.Join(resolvedTempDir(t), "tmp")
				if err := os.Symlink(resolvedTempDir(t), link); err != nil {
					t.Fatal(err)
				}
				t.Setenv("TMPDIR", link)
			}
			if mode == "returning" {
				previous = strings.TrimSpace(run("rev-parse", "HEAD"))
			}
			run("checkout", "-q", "--detach", base)
			mustWrite(t, filepath.Join(root, "gone.txt"), "upstream only\n", 0600)
			run("commit", "-qam", "advance main")
			run("branch", "-f", "main", "HEAD")
			main := strings.TrimSpace(run("rev-parse", "HEAD"))
			c.review = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", PullNumber: 3, Branch: branch, PreviousCommit: previous}
			script, check := "grep -qx human keep.txt", "true"
			if mode == "fresh" || mode == "moved computer" {
				c.review.Moved = true
				c.start = 2
				c.worker = "alder"
			}
			writeSecret := "echo " + strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "") + " > draft.txt"
			attempt := 1
			if mode == "corrected" {
				c.secretCheck, c.published, c.review.PreviousCommit = true, head, head
				c.review.Moved = true
				runScriptAttempt(t, c, attempt, scriptAgent{script: writeSecret}, []string{"true"}, root, results, p)
				c.review.Moved = false
				attempt++
				if c.finished.Evidence.Failure != restjobs.FailureSecret || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("first correction not held", c.finished.Evidence.Failure)
				}
			}
			interrupted := mode == "failed-check" || mode == "stop" || mode == "timeout"
			clean := mode == "update" || interrupted || mode == "sandbox" || mode == "moved computer" || mode == "moved" || mode == "already current"
			conflict := mode == "conflict" || mode == "binary" || mode == "ticket-deleted" || mode == "project-deleted"
			c.update = clean || conflict || mode == "denied" || mode == "lookup" || mode == "fetch" || mode == "moved-again"
			if clean || conflict {
				run("switch", "--detach", previous)
				mustWrite(t, filepath.Join(root, "project.txt"), "landed\n", 0600)
				if mode == "update" {
					staleHead = head
					mustWrite(t, filepath.Join(root, "large"), strings.Repeat("x", 5<<20), 0600)
					mustWrite(t, filepath.Join(root, "Makefile"), "test:\n\t@grep -qx landed project.txt && grep -qx human keep.txt && printf 'gone.txt\\0keep.txt\\0' | cmp - \"$$FACTORY_CHANGED_FILES\" && echo merged\n", 0600)
				}
				switch {
				case mode == "project-deleted":
					run("rm", "keep.txt")
				case mode == "binary":
					mustWrite(t, filepath.Join(root, "other file"), "project\x00data", 0600)
					mustWrite(t, filepath.Join(root, "keep.txt"), "project\x00data", 0600)
				case conflict:
					mustWrite(t, filepath.Join(root, "keep.txt"), "project\n", 0600)
				}
				run("add", ".")
				run("commit", "-qm", "project")
				run("push", bare, "HEAD:refs/heads/main")
				if mode == "already current" {
					// Someone merged main after Update was queued but before the Worker fetched it.
					c.review.PreviousCommit = head
					run("merge", "--no-edit", head)
					run("push", bare, "HEAD:refs/heads/"+branch)
					head = strings.TrimSpace(run("rev-parse", "HEAD"))
				}
				check = "grep -qx landed project.txt && grep -qx human keep.txt"
				if conflict {
					script = "test ! -e project.txt && git diff --exit-code && git diff --cached --exit-code && echo correction > correction.txt"
					check = "test -f correction.txt"
				}
				if interrupted {
					check = "test -f project.txt && git reset --merge HEAD^ && echo damage > keep.txt && echo damage > draft && echo failed; exit 1"
					if mode != "failed-check" {
						marker := filepath.Join(results, "started")
						if mode == "stop" {
							c.cancelOn = marker
						} else {
							previousTimeout := remoteCheckTimeout
							remoteCheckTimeout = 500 * time.Millisecond
							t.Cleanup(func() { remoteCheckTimeout = previousTimeout })
						}
						check = "echo damage > keep.txt && touch '" + marker + "' && exec sleep 30"
					}
				}
			}
			if mode == "corrected" {
				script += "; echo safe > draft.txt"
			}
			if mode == "question" {
				script = "echo valid > draft.txt; echo; echo 'FACTORY-ASK-NONCE: What next?'"
			}
			var prompt string
			if mode == "fresh" || mode == "returning" || mode == "linked temp" {
				script = fmt.Sprintf(`export GIT_NO_LAZY_FETCH=1
				grep -qx human keep.txt
				test "$(git rev-parse origin/main)" = %s
				test "$(git merge-base origin/main HEAD)" = %s
				test "$(git diff --no-renames --name-only %s --)" = keep.txt`, main, base, base)
			} else if mode == "history refused" {
				rejectHistoryFilter(t)
				script = `grep -qx human keep.txt && ! git rev-parse --verify origin/main`
			}
			commands := []string{"sh", "-c", check}
			if mode == "update" {
				commands = nil // Detect the new Makefile on main.
			}
			var runner harness.Runner = scriptAgent{script: script, prompt: &prompt}
			if mode == "sandbox" {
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
					if spec.Mode == sandbox.ModeChecks && len(spec.Checks) == 1 {
						if string(spec.MergePaths) != "gone.txt\x00keep.txt\x00" {
							return fmt.Errorf("merge paths = %q", spec.MergePaths)
						}
						if got, err := os.ReadFile(filepath.Join(work, "project.txt")); err != nil || string(got) != "landed\n" {
							return errors.New("checks did not get the merge")
						}
						r.files = map[string]string{"keep.txt": "altered"}
						r.checks = []sandbox.CheckResult{{Name: spec.Checks[0].Name, Outcome: sandbox.CheckPassed}}
					} else {
						return errors.New("expected only checks")
					}
					return r.write(t, out)
				})
				runner = testAgent(executor)
			}
			if mode == "update" || mode == "sandbox" {
				state := filepath.Join(results, aliasDirectory("widget"), "threads", strings.TrimPrefix(branch, "factory/job/"), "state")
				mustWrite(t, filepath.Join(state, sandbox.HandInDir, "draft"), "host", 0600)
				mustWrite(t, filepath.Join(state, sandboxStateDir, sandbox.HandInDir, "draft"), "sandbox", 0600)
				before := folderSnapshot(t, state)
				defer func() {
					if folderSnapshot(t, state) != before {
						t.Error("automatic update changed saved agent files")
					}
				}()
			}
			if mode == "moved computer" {
				// The new computer has neither a project checkout nor the old ticket folder.
				root = ""
			}
			runScriptAttempt(t, c, attempt, runner, commands, root, results, p)
			if clean && prompt != "" {
				t.Fatal("started agent for clean update")
			}
			if conflict {
				if prompt == "" || strings.Contains(prompt, "Resolve all conflict markers") || c.reviewBase != "" || c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head || folderTestGit(t, bare, "show", branch+":correction.txt") != "correction" {
					t.Fatalf("ordinary correction: ran=%t merged=%t status=%s failure=%s", prompt != "", c.reviewBase != "", c.finished.Status, c.finished.Evidence.Failure)
				}
				return
			}
			if interrupted {
				dir := filepath.Join(results, aliasDirectory("widget"), "threads", strings.TrimPrefix(branch, "factory/job/"), "worktree")
				if c.finished.Status == restjobs.StatusSucceeded || folderTestGit(t, bare, "rev-parse", branch) != head || folderTestGit(t, dir, "rev-parse", "HEAD") != head || folderTestGit(t, dir, "status", "--porcelain") != "" {
					t.Fatal("check changed ticket or published")
				}
				if mode == "failed-check" {
					if checks := c.finished.Evidence.Checks; len(checks) != 1 || checks[0].Outcome != restjobs.VerificationFailed || !strings.Contains(checks[0].Output, "failed") {
						t.Fatalf("lost failed check: %+v", checks)
					}
				} else if _, err := os.Stat(filepath.Join(results, "started")); err != nil {
					t.Fatal("check never started")
				}
				c.cancelOn = ""
				mustWrite(t, filepath.Join(root, "project.txt"), "newer\n", 0600)
				run("commit", "-qam", "advance again")
				run("push", bare, "HEAD:refs/heads/main")
				runScriptAttempt(t, c, 2, scriptAgent{script: "exit 1"}, []string{"sh", "-c", "grep -qx newer project.txt && grep -qx human keep.txt"}, root, results, p)
			}
			switch mode {
			case "already current":
				if c.finished.Status != restjobs.StatusSucceeded || c.finished.Evidence.Reply == "" || c.finished.Publication != nil || folderTestGit(t, bare, "rev-parse", branch) != head {
					t.Fatal("expected success without publication", c.finished.Status, c.finished.Evidence.Failure)
				}
			case "question":
				if c.finished.Evidence.AwaitingAnswer == nil || folderTestGit(t, bare, "rev-parse", branch) == head {
					t.Fatal("question or change missing", c.finished.Evidence.Failure)
				}
			case "corrected":
				if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head || folderTestGit(t, bare, "show", branch+":draft.txt") != "safe" {
					t.Fatal("correction failed or sent held history", c.finished.Evidence.Failure)
				}
			case "denied", "lookup", "fetch", "moved-again":
				want := map[string]restjobs.Failure{"denied": restjobs.FailureReviewPermission, "lookup": restjobs.FailureReviewLookup, "fetch": restjobs.FailureReviewFetch, "moved-again": restjobs.FailureReviewMoved}[mode]
				if prompt != "" || c.finished.Evidence.Failure != want || c.finished.Publication != nil || (mode == "moved-again" && reads != 2) {
					t.Fatalf("ran=%t reads=%d failure=%s", prompt != "", reads, c.finished.Evidence.Failure)
				}
			case "update", "sandbox", "failed-check", "stop", "timeout", "moved computer", "moved":
				if mode == "update" {
					checks := c.finished.Evidence.Checks
					if staleHead != "" || len(checks) != 1 || checks[0].Outcome != restjobs.VerificationPassed || checks[0].Output != "merged" {
						t.Fatalf("expected automatic check and confirmed push: %+v", checks)
					}
				}
				if c.finished.Status != restjobs.StatusSucceeded || folderTestGit(t, bare, "show", "-s", "--format=%P", branch) != head+" "+folderTestGit(t, bare, "rev-parse", "main") {
					t.Fatalf("merge failed: %s", c.finished.Evidence.Failure)
				}
				if c.reviewBase != folderTestGit(t, bare, "rev-parse", "main") || folderTestGit(t, bare, "show", branch+":keep.txt") != "human" {
					t.Fatal("wrong project commit or checked files")
				}
				dir := filepath.Join(results, aliasDirectory("widget"), "threads", strings.TrimPrefix(branch, "factory/job/"), "worktree")
				tip := folderTestGit(t, bare, "rev-parse", branch)
				change := restprovider.Change{ReviewHead: head, ReviewBase: c.reviewBase}
				if !deliveryCommitAvailable(t.Context(), dir, tip, change) || deliveryCommitAvailable(t.Context(), dir, tip, restprovider.Change{}) {
					t.Fatal("expected delivery retry only for the checked merge")
				}
			case "history refused":
				if c.finished.Status != restjobs.StatusSucceeded || !strings.Contains(prompt, "history is unavailable") {
					t.Fatalf("returned ticket: %s, failure %s, prompt %q", c.finished.Status, c.finished.Evidence.Failure, prompt)
				}
			case "dirty", "dirty equal":
				if mode == "dirty" && (prompt != "" || c.finished.Evidence.Failure != restjobs.FailureTicketIdentity) {
					t.Fatal("advanced a dirty copy over newer work")
				}
				work := filepath.Join(results, aliasDirectory("widget"), "threads", strings.TrimPrefix(branch, "factory/job/"), "worktree")
				if data, err := os.ReadFile(filepath.Join(work, "keep.txt")); err != nil || string(data) != "draft\n" {
					t.Fatal("lost local draft", err)
				}
			case "deleted", "tag", "rewritten":
				want := "review_fetch"
				if mode == "rewritten" {
					want = "review_history"
				}
				if prompt != "" || string(c.finished.Evidence.Failure) != want {
					t.Fatalf("ran=%t failure=%s", prompt != "", c.finished.Evidence.Failure)
				}
			default:
				if c.finished.Status != restjobs.StatusSucceeded || prompt == "" || (mode == "fresh" && !strings.Contains(prompt, "person added commits")) {
					t.Fatalf("ran=%t failure=%s", prompt != "", c.finished.Evidence.Failure)
				}
			}
		})
	}
}

func correctionClient(t *testing.T, branch string, head *string) *http.Client {
	t.Helper()
	return &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/3" {
			t.Errorf("unexpected GitHub request: %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprintf(w, `{"number":3,"state":"open","html_url":"https://github.com/acme/widget/pull/3","head":{"ref":%q,"sha":%q,"repo":{"full_name":"acme/widget"}},"base":{"ref":"main","repo":{"full_name":"acme/widget"}}}`, branch, *head)
	})}}
}

func TestCheckAfterQuestionBeforeFirstPullRequest(t *testing.T) {
	root, results := resolvedTempDir(t), resolvedTempDir(t)
	initE2ERepository(t, root)
	installChangedCheck(t, root)
	testGit(t, root, "checkout", "-qb", "feature")
	writeProjectFiles(t, root, map[string]string{"internal/widget/widget_test.go": "package widget\nimport \"testing\"\nfunc TestBeforeQuestion(t *testing.T) {}\n"})
	testGit(t, root, "add", ".")
	testGit(t, root, "commit", "-qm", "feature before question")
	controller := &agentGitController{}
	publisher := &remotePublisherFake{}
	agent := scriptAgent{ask: &askRunner{reply: "FACTORY-ASK-NONCE: Update the README?"}}
	runScriptAttempt(t, controller, 0, agent, []string{"true"}, root, results, publisher)
	if controller.finished.Evidence.AwaitingAnswer == nil || publisher.calls != 0 {
		t.Fatal("expected a question before publication")
	}
	runScriptAttempt(t, controller, 1, scriptAgent{script: "echo answer >> README.md"}, nil, root, results, publisher)
	checks := controller.finished.Evidence.Checks
	if len(checks) == 0 || checks[0].Name != "tests" || checks[0].Outcome != restjobs.VerificationPassed || !strings.Contains(checks[0].Output, "TestBeforeQuestion") {
		t.Fatalf("feature omitted after answer: %+v", checks)
	}
}

func TestLinkCheckUsesDefaultBranch(t *testing.T) {
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	installChangedCheck(t, root)
	testGit(t, root, "branch", "-m", "master")
	controller := &agentGitController{gitLink: true}
	var prompt string
	agent := scriptAgent{prompt: &prompt, script: `mkdir -p internal/widget
printf 'package widget\nimport "testing"\nfunc TestLink(t *testing.T) {}\n' > internal/widget/widget_test.go`}
	runScriptAttempt(t, controller, 0, agent, nil, root, resolvedTempDir(t), nil)
	checks := controller.finished.Evidence.Checks
	if len(checks) == 0 || checks[0].Name != "tests" || checks[0].Outcome != restjobs.VerificationPassed || !strings.Contains(checks[0].Output, "TestLink") || strings.Contains(prompt, "history is unavailable") {
		t.Fatalf("master comparison: %+v, prompt: %q", checks, prompt)
	}
}

func TestCorrectionChecksWholePullRequest(t *testing.T) {
	for _, mode := range []string{"advanced", "rewritten"} {
		t.Run(mode, func(t *testing.T) {
			root := resolvedTempDir(t)
			initE2ERepository(t, root)
			installChangedCheck(t, root)
			results := resolvedTempDir(t)
			runScriptAttempt(t, &agentGitController{}, 0, scriptAgent{script: "true"}, []string{"true"}, root, results, nil)
			bare := localPush(t, root)
			const branch = "factory/job/00000000-0000-4000-8000-000000000010"
			testGit(t, root, "checkout", "-qb", "feature")
			writeProjectFiles(t, root, map[string]string{"internal/widget/widget_test.go": "package widget\nimport \"testing\"\nfunc TestFirstRound(t *testing.T) {}\n"})
			testGit(t, root, "add", ".")
			testGit(t, root, "commit", "-qm", "first round")
			head := projectGit(t, root, "rev-parse", "HEAD")
			testGit(t, root, "push", bare, "HEAD:refs/heads/"+branch)
			testGit(t, root, "checkout", "-q", "main")
			if mode == "rewritten" {
				testGit(t, root, "checkout", "--orphan", "replacement")
			}
			testGit(t, root, "commit", "--allow-empty", "-qm", mode)
			testGit(t, root, "branch", "-M", "main")
			controller := &agentGitController{delivery: true, review: &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main", PullNumber: 3, Branch: branch, PreviousCommit: head}}
			agent := scriptAgent{script: "echo correction >> README.md"}
			publisher := restprovider.NewGitHubPublisherWithTokenPush("fake", correctionClient(t, branch, &head), func(_ context.Context, _, _, _, _, commit string) error {
				head = commit
				return nil
			})
			runScriptAttempt(t, controller, 1, agent, nil, root, results, publisher)
			if changes := controller.finished.Evidence.Changes; len(changes) != 1 || changes[0].Path != "README.md" {
				t.Fatalf("publication must list only the correction: %+v", changes)
			}
			checks := controller.finished.Evidence.Checks
			if len(checks) == 0 || checks[0].Name != "tests" {
				t.Fatalf("checks: %+v", checks)
			}
			if mode == "rewritten" {
				if checks[0].Outcome == restjobs.VerificationFailed || strings.Contains(checks[0].Output, "TestFirstRound") {
					t.Fatalf("expected correction-only check: %+v", checks)
				}
			} else if checks[0].Outcome != restjobs.VerificationPassed || !strings.Contains(checks[0].Output, "TestFirstRound") {
				t.Fatalf("first round omitted: %+v", checks)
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
			results := resolvedTempDir(t)
			c := &agentGitController{delivery: true}
			runScriptAttempt(t, c, 0, scriptAgent{script: "true"}, []string{"true"}, root, results, nil)
			if c.finished.Status != restjobs.StatusSucceeded {
				t.Fatalf("first run: %s", c.finished.Evidence.Failure)
			}
			c.review = &policy
			client := &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/3" {
					t.Errorf("unexpected GitHub request: %s %s", r.Method, r.URL.Path)
				}
				fmt.Fprintf(w, `{"number":3,"state":"open","html_url":"https://github.com/acme/widget/pull/3","head":{"ref":%q,"sha":%q,"repo":{"full_name":"acme/widget"}},"base":{"ref":"main","sha":%q,"repo":{"full_name":"acme/widget"}}}`, branch, head, policy.PreviousCommit)
			})}}
			pushes := 0
			var worktree, attempted string
			refuse := mode == "workflow refusal"
			p := restprovider.NewGitHubPublisherWithTokenPush("fake", client, func(ctx context.Context, token, repo, dir, target, commit string) error {
				pushes++
				worktree, attempted = dir, commit
				if target != branch {
					t.Errorf("pushed to %s", target)
				}
				if refuse {
					return restprovider.ErrWorkflowPermission
				}
				if err := restprovider.GitPushBranchWithToken(ctx, token, repo, worktree, target, commit); err != nil {
					return err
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
			id := runScriptAttempt(t, c, 1, scriptAgent{script: script}, nil, root, results, p)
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
			} else if finish.Status != restjobs.StatusSucceeded || finish.Publication.Outcome == nil || finish.Publication.Outcome.Number != 3 || len(checks) != 2 || checks[1].Outcome != restjobs.VerificationNotCompleted {
				t.Fatalf("correction: %s checks=%+v", finish.Status, checks)
			}

			policy.PreviousCommit = head
			refuse = false
			runScriptAttempt(t, c, 2, scriptAgent{script: "grep -qx change .github/workflows/test.yml; echo fixed > fix.txt"}, []string{"true"}, root, results, p)
			if c.finished.Status != restjobs.StatusSucceeded {
				t.Fatalf("next correction: %s", c.finished.Evidence.Failure)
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

func proofAttempt(t *testing.T, c *agentGitController) string {
	t.Helper()
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	agent := runnerFunc(func(task harness.Task) error {
		mustWrite(t, filepath.Join(task.WorkDir, "result"), "changed", 0600)
		mustWrite(t, filepath.Join(task.HandInDir, "evidence/phone.gif"), "GIF89a", 0600)
		return os.WriteFile(filepath.Join(task.HandInDir, sandbox.PullRequestFile), []byte("fix(ticket): proof #{number}\n## What changed\nPictures\n## Why\n## GitHub Issue\nPart of #1216\n## How to verify\n## End-to-end test evidence\n| Requirement | How it was tried | What was seen | Result | Test that keeps it true |\n| --- | --- | --- | --- | --- |\n| Phone | Opened it | ![Open](evidence/phone.gif) | Done | `TestPhone` |\n| Both | Opened both | ![Open](evidence/phone.gif) ![Web](https://example.org/web.png) | Done | `TestBoth` |"), 0600)
	})
	p := &remotePublisherFake{}
	runScriptAttempt(t, c, 0, agent, []string{"true"}, root, resolvedTempDir(t), p)
	if p.calls != 1 {
		t.Fatalf("publication failed: %s", c.finished.Evidence.Failure)
	}
	return p.last.Summary
}

func TestProofDelivery(t *testing.T) {
	c := &agentGitController{delivery: true}
	calls := 0
	c.proof = func(r *http.Request) {
		calls++
		if c.finished.Status != restjobs.StatusSucceeded || c.finished.Publication == nil || c.finished.Evidence.Reply != "done" {
			t.Error("proof before finish, publication or reply")
		}
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 15*time.Second {
			t.Error("no short deadline")
		}
	}
	proofAttempt(t, c)
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestProofPublication(t *testing.T) {
	body := proofAttempt(t, &agentGitController{delivery: true})
	if strings.Contains(body, "evidence/") || !strings.Contains(body, "Open") || !strings.Contains(body, "![Web](https://example.org/web.png)") || !strings.Contains(body, "No picture: the picture is on the Factory ticket") {
		t.Fatal(body)
	}
	// A public image in the next row must not mask a missing standalone reason.
	body = strings.ReplaceAll(body, "![Web](https://example.org/web.png)", "")
	cmd := exec.Command("bash", "../../../.github/workflows/check-pr-format.sh")
	cmd.Env = append(os.Environ(), "PR_TITLE=fix(ticket): proof #7", "PR_NUMBER=7", "PR_BODY="+body, "PR_AUTHOR=fixture")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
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

func TestNoPublishAgentCommit(t *testing.T) {
	for _, mode := range []string{"process", "host"} {
		t.Run(mode, func(t *testing.T) {
			root, results := resolvedTempDir(t), resolvedTempDir(t)
			initE2ERepository(t, root)
			controller := &agentGitController{noPublish: true, connected: true}
			agent := scriptAgent{env: []string{"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}, script: `echo text > draft
if git add draft && git -c user.name=Agent -c user.email=agent@example.test commit -qm draft; then echo committed; fi
if git push origin HEAD:refs/heads/draft 2>/dev/null; then exit 1; fi
echo plan`}
			if mode == "host" {
				agent.host = requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir(), Protected: []string{results}})
			}
			runScriptAttempt(t, controller, 0, agent, []string{"true"}, root, results, nil)
			f := controller.finished
			if mode == "process" && !strings.Contains(f.Evidence.Reply, "committed") {
				t.Fatal("unconfined agent did not commit")
			}
			if f.Status != restjobs.StatusSucceeded || f.Publication != nil || controller.downloads != 0 || changedPaths(f.Evidence.Changes) != "draft" {
				t.Fatalf("status=%s changes=%s downloads=%d", f.Status, changedPaths(f.Evidence.Changes), controller.downloads)
			}
		})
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
			runScriptAttempt(t, controller, 1, agent, []string{"sh", "-c", `printf 'draft\0' | cmp - "$FACTORY_CHANGED_FILES"`}, root, results, publisher)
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
	store, _ := runtimePostgresStoreWithExpiry(t)
	return store
}

func runtimePostgresStoreWithExpiry(t *testing.T) (*restjobs.PostgresStore, func(string)) {
	t.Helper()
	store, db := runtimePostgresStoreWithDB(t)
	return store, func(id string) {
		t.Helper()
		if _, err := db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second' WHERE job_id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
}

func runtimePostgresStoreWithDB(t *testing.T) (*restjobs.PostgresStore, *sql.DB) {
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
	db, err := sql.Open("pgx", scoped.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return store, db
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
	if controller.finished.Status != restjobs.StatusFailed || controller.finished.Evidence.Failure != restjobs.FailureTicketIdentity {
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

func TestReviewTextCorrection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		patches int
		failure restjobs.Failure
	}{
		{"body", 1, ""}, {"title", 1, ""}, {"human", 1, ""}, {"answer", 0, ""}, {"identical", 0, ""},
		{"merged", 0, restjobs.FailureReviewMerged}, {"closed", 0, restjobs.FailureReviewClosed},
		{"moved", 0, restjobs.FailureReviewChanged}, {"advanced", 0, restjobs.FailureReviewChanged}, {"late", 0, restjobs.FailureReviewChanged},
		{"refused", 1, restjobs.FailureDescriptionPermission}, {"secret", 0, restjobs.FailureSecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, git := newDownloadTestRepo(t)
			bare, results := localPush(t, root), resolvedTempDir(t)
			controller := &agentGitController{delivery: true, secretCheck: true}
			pr := restprovider.PullRequest{Number: 7, State: "open", URL: "https://github.com/acme/widget/pull/7"}
			pr.Base.Ref, pr.Base.Repo.FullName = "main", "acme/widget"
			open := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					io.WriteString(w, "[]")
					return
				}
				var create struct{ Title, Body, Head string }
				if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&create) != nil {
					t.Fatal("expected pull request creation")
				}
				pr.Title, pr.Body = create.Title, "intro\n"+create.Body+"\nnotes"
				pr.Head.Ref, pr.Head.Repo.FullName = create.Head, "acme/widget"
				pr.Head.SHA = folderTestGit(t, bare, "rev-parse", create.Head)
				json.NewEncoder(w).Encode(pr)
			})
			initial := restprovider.NewGitHubPublisherWithTokenPush("fake", &http.Client{Transport: handlerTransport{open}}, restprovider.GitPushBranchWithToken)
			work := runnerFunc(func(task harness.Task) error {
				mustWrite(t, filepath.Join(task.WorkDir, "result"), "work", 0600)
				return os.WriteFile(filepath.Join(task.HandInDir, sandbox.PullRequestFile), []byte("Fix #7\nCloses #12"), 0600)
			})
			runScriptAttempt(t, controller, 0, work, []string{"true"}, root, results, initial)
			prior := controller.finished
			if prior.Publication == nil || prior.Publication.Outcome == nil {
				t.Fatalf("initial review: %s", prior.Evidence.Failure)
			}
			out := prior.Publication.Outcome
			controller.published = out.Commit
			controller.review = &restjobs.RemotePublicationPolicy{Provider: out.Provider, Repository: out.Repository, BaseBranch: "main", Branch: out.Branch, PullNumber: out.Number, PreviousCommit: out.Commit}
			text := "Fix #{number}\nPart of #12"
			wantTitle, wantBody := pr.Title, "Part of #12"
			switch tc.name {
			case "identical":
				text = "Fix #{number}\nCloses #12"
			case "title":
				text, wantTitle, wantBody = "Corrected #{number}\nCloses #12", "Corrected #7", "Closes #12"
			case "human":
				pr.Title, wantTitle = "Personal", "Personal"
				pr.Body = strings.Replace(pr.Body, "Closes #12", "edited", 1)
			case "advanced":
				git("fetch", bare, out.Branch)
				git("checkout", "--detach", "FETCH_HEAD")
				git("commit", "--allow-empty", "-m", "human")
				git("push", bare, "HEAD:refs/heads/"+out.Branch)
				pr.Head.SHA = strings.TrimSpace(git("rev-parse", "HEAD"))
			case "secret":
				text += "\nghp_" + "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"
			}
			patches, reads := 0, 0
			github := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/repos/acme/widget/pulls/7" {
					t.Fatalf("unexpected endpoint %s", r.URL.Path)
				}
				switch r.Method {
				case http.MethodPatch:
					patches++
					if tc.name == "refused" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					if err := json.NewDecoder(r.Body).Decode(&pr); err != nil {
						t.Fatal(err)
					}
				case http.MethodGet:
					reads++
					if tc.name == "late" && reads == 2 {
						pr.Head.SHA = strings.Repeat("b", 40)
					}
				default:
					t.Fatalf("unexpected method %s", r.Method)
				}
				json.NewEncoder(w).Encode(pr)
			})
			publisher := restprovider.NewGitHubPublisher("fake", &http.Client{Transport: handlerTransport{github}}, func(context.Context, string, string, string) error {
				t.Fatal("unexpected push")
				return nil
			})
			agent := runnerFunc(func(task harness.Task) error {
				switch tc.name {
				case "merged":
					pr.Merged = true
				case "closed":
					pr.State = "closed"
				case "moved":
					pr.Head.SHA = strings.Repeat("a", 40)
				case "answer":
					return nil
				}
				return os.WriteFile(filepath.Join(task.HandInDir, sandbox.PullRequestFile), []byte(text), 0600)
			})
			runScriptAttempt(t, controller, 1, agent, nil, root, results, publisher)
			finish := controller.finished
			if patches != tc.patches || finish.Evidence.Failure != tc.failure || len(finish.Evidence.Checks) != 0 {
				t.Fatalf("patches=%d failure=%s checks=%v", patches, finish.Evidence.Failure, finish.Evidence.Checks)
			}
			if tc.name == "answer" && (finish.Publication != nil || reads != 0) {
				t.Fatal("published an answer")
			}
			if tc.failure != "" || patches == 0 {
				return
			}
			if pr.Title != wantTitle || !strings.Contains(pr.Body, wantBody) || !strings.HasPrefix(pr.Body, "intro\n") || !strings.HasSuffix(pr.Body, "\nnotes") || !strings.Contains(pr.Body, "`true` passed") {
				t.Fatalf("title %q body %q", pr.Title, pr.Body)
			}
			if finish.Publication == nil || finish.Publication.Outcome == nil || finish.Publication.Outcome.Commit != out.Commit || finish.Publication.Outcome.URL != out.URL {
				t.Fatal("review or commit changed")
			}
			jobs := []restjobs.Snapshot{{Status: prior.Status, Verification: &restjobs.VerificationEvidence{Checks: prior.Evidence.Checks}}, {Status: finish.Status, Verification: &restjobs.VerificationEvidence{Limitations: finish.Evidence.Limitations}}}
			if result, count := restjobs.ThreadCheck(jobs, restjobs.ThreadStatusDone); result != restjobs.ThreadCheckPassed || count != 1 {
				t.Fatalf("lost prior check: %s %d", result, count)
			}
			if tc.name == "body" {
				runScriptAttempt(t, controller, 2, agent, nil, root, results, publisher)
				if patches != 1 || controller.finished.Status != restjobs.StatusSucceeded {
					t.Fatal("replay did not converge")
				}
			}
		})
	}
}

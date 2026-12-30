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
	ask    *askRunner
	host   *hostsandbox.Sandbox
	script string
	prompt *string
	env    []string
}

func (a scriptAgent) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if a.ask != nil {
		return a.ask.Run(ctx, task)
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
	return harness.Reply{Text: "done " + string(output)}, nil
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
	review                     *restjobs.RemotePublicationPolicy
	gitlab, gitLink            bool
	connected, folder          bool
	secretCheck                bool
	published                  string
	delivery, shortDeadline    bool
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
func runScriptAttempt(t *testing.T, controller *agentGitController, run int, agent scriptAgent, check []string, root, results string, publisher restprovider.Publisher) string {
	t.Helper()
	const threadID = "00000000-0000-4000-8000-000000000010"
	jobID := []string{threadID, "00000000-0000-4000-8000-000000000011", "00000000-0000-4000-8000-000000000012"}[run]
	if controller.folder && run > 0 {
		// Folder result branches use the first eight characters of the job ID.
		jobID = fmt.Sprintf("%08d", run) + jobID[8:]
	}
	client := &remoteWorkerClient{baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{controller}}, secret: "made-up-secret", workerID: "worker", bootID: "boot", host: agent.host}
	config := restserver.RemoteWorkerConfig{CommitName: "Human", CommitEmail: "human@example.invalid", VerificationChecks: [][]string{check}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "60s", HarnessOutputBytes: 4096}}
	if check == nil {
		config.VerificationChecks = nil
	}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: jobID, ThreadID: threadID, ThreadPosition: run + 1}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "worker", BootID: "boot"}}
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
	if controller.shortDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	if err := runRemoteHarnessAttempt(t.Context(), ctx, func() {}, heartbeat, config, client, claim, agent, root, results, publisher, ""); err != nil {
		t.Fatal(err)
	}
	return jobID
}

func TestWorkerCheckBaseline(t *testing.T) {
	const missing = "unavailable"
	for _, row := range []struct {
		project, stage, withHistory, withoutHistory string
	}{
		{"connected", "new", "README.md", "README.md"},
		{"connected", "answer", "README.md draft.txt", "README.md draft.txt"},
		{"connected", "review", "README.md first.txt", missing},
		{"link", "new", "README.md", "README.md"},
		{"link", "answer", "README.md draft.txt", "README.md draft.txt"},
		{"link", "review", "README.md first.txt", missing},
		{"full", "new", "README.md feature.txt", "README.md"},
		{"full", "answer", "README.md draft.txt feature.txt", "README.md draft.txt"},
		{"full", "review", "README.md first.txt", missing},
		{"shallow", "new", "README.md", "README.md"},
		{"shallow", "answer", "README.md draft.txt", "README.md draft.txt"},
		{"shallow", "review", "README.md first.txt", missing},
		{"folder", "new", "README.md", "README.md"},
		{"folder", "answer", "README.md draft.txt", "README.md draft.txt"},
		{"folder", "review", "README.md first.txt", missing},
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
				if row.stage == "answer" {
					ask := &askRunner{reply: "FACTORY-ASK-NONCE: Update the README?", writes: "draft.txt"}
					runScriptAttempt(t, controller, 0, scriptAgent{ask: ask}, []string{"true"}, root, results, publisher)
					if controller.finished.Evidence.AwaitingAnswer == nil {
						t.Fatal("ticket did not pause for an answer")
					}
					run = 1
				}
				var prompt string
				agent := scriptAgent{script: "echo edit >> README.md", prompt: &prompt}
				check := []string{"sh", "-c", `test -n "$FACTORY_CHANGED_FILES" || { echo unavailable; exit 1; }
tr '\0' ' ' < "$FACTORY_CHANGED_FILES"
if test "$1" = review; then grep -q first.txt "$FACTORY_CHANGED_FILES"; fi`, "check", row.stage}
				runScriptAttempt(t, controller, run, agent, check, root, results, publisher)
				checks := controller.finished.Evidence.Checks
				outcome, status := restjobs.VerificationPassed, restjobs.StatusSucceeded
				if want == missing {
					outcome, status = restjobs.VerificationFailed, restjobs.StatusFailed
				}
				if len(checks) != 1 || strings.TrimSpace(checks[0].Output) != want || checks[0].Outcome != outcome || controller.finished.Status != status {
					t.Fatalf("want %q, got %+v (status %s)", want, checks, controller.finished.Status)
				}
				if want == missing && !strings.Contains(prompt, "history is unavailable") {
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

func TestReviewCheckout(t *testing.T) {
	for _, mode := range []string{"fresh", "returning", "dirty", "rewritten", "history refused"} {
		t.Run(mode, func(t *testing.T) {
			root, run := newDownloadTestRepo(t)
			results := resolvedTempDir(t)
			bare := localPush(t, root)
			const branch = "factory/job/00000000-0000-4000-8000-000000000010"
			previous := strings.TrimSpace(run("rev-parse", "HEAD"))
			base := previous
			c := &agentGitController{delivery: true}
			p := restprovider.NewGitHubPublisher("fake", nil, nil)
			if mode == "returning" || mode == "dirty" || mode == "history refused" {
				script := "echo ok"
				if mode == "dirty" {
					script = "echo draft > keep.txt; exit 1"
				}
				runScriptAttempt(t, c, 0, scriptAgent{script: script}, []string{"true"}, root, results, nil)
			}
			mustWrite(t, filepath.Join(root, "keep.txt"), "human\n", 0600)
			run("commit", "-qam", "human")
			run("push", bare, "HEAD:refs/heads/"+branch)
			if mode == "rewritten" {
				previous = strings.Repeat("d", 40)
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
			var prompt string
			script := fmt.Sprintf(`export GIT_NO_LAZY_FETCH=1
				grep -qx human keep.txt
				test "$(git rev-parse origin/main)" = %s
				test "$(git merge-base origin/main HEAD)" = %s
				test "$(git diff --no-renames --name-only %s --)" = keep.txt`, main, base, base)
			if mode == "history refused" {
				rejectHistoryFilter(t)
				script = `grep -qx human keep.txt && ! git rev-parse --verify origin/main`
			}
			runScriptAttempt(t, c, 1, scriptAgent{script: script, prompt: &prompt}, []string{"true"}, root, results, p)
			switch mode {
			case "history refused":
				if c.finished.Status != restjobs.StatusSucceeded || !strings.Contains(prompt, "history is unavailable") {
					t.Fatalf("returned ticket: %s, failure %s, prompt %q", c.finished.Status, c.finished.Evidence.Failure, prompt)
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
			runScriptAttempt(t, controller, 1, agent, nil, root, resolvedTempDir(t), publisher)
			if changes := controller.finished.Evidence.Changes; len(changes) != 1 || changes[0].Path != "README.md" {
				t.Fatalf("publication must list only the correction: %+v", changes)
			}
			checks := controller.finished.Evidence.Checks
			if len(checks) == 0 || checks[0].Name != "tests" {
				t.Fatalf("checks: %+v", checks)
			}
			if mode == "rewritten" {
				if checks[0].Outcome != restjobs.VerificationFailed || !strings.Contains(checks[0].Output, "origin/main") {
					t.Fatalf("missing comparison warning: %+v", checks)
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
			c := &agentGitController{delivery: true, review: &policy}
			client := correctionClient(t, branch, &head)
			pushes := 0
			p := restprovider.NewGitHubPublisherWithTokenPush("fake", client, func(_ context.Context, _, _, _, target, commit string) error {
				pushes++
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
				d := restjobs.DeliveryTask{Policy: policy, JobID: id, Commit: strings.Repeat("b", 40), Text: text}
				if out, absent, reason := runDelivery(t.Context(), p, d, root); out != nil || !absent || reason != restjobs.FailureWorkflowPermission || pushes != 2 {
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

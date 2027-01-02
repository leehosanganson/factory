package runtime

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const claudeReply = `
say() { text=$(printf '%s' "$1" | sed 's/"/\\"/g' | tr '\n' '~'); echo '{"type":"result","subtype":"success","result":"'"$text"'"}'; }
prompt=$(cat)
`

// inSandbox gives p a Worker whose agents run through the program that is in the sandbox image, without Docker.
func (p *replyProject) inSandbox() (*fakeSandboxBackend, *fakeGrants) {
	p.t.Helper()
	bin := p.t.TempDir()
	helper := filepath.Join(bin, "helper")
	if out, err := exec.Command("go", "build", "-o", helper, "../../../cmd/factory-sandbox-helper").CombinedOutput(); err != nil {
		p.t.Fatalf("build: %v: %s", err, out)
	}
	p.agent = filepath.Join(bin, "claude")
	p.config.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{"writer": {Adapter: "claude", Executable: "/nonexistent/claude"}}
	executor, backend, grants := newTestSandboxExecutor(p.t, func(ctx context.Context, job sandbox.Job, dir, out string) error {
		scratch, err := os.MkdirTemp(bin, "container-")
		if err != nil {
			return err
		}
		// An agent can lock a folder, and a container is gone as a whole.
		defer removeReplyCopy(scratch)
		var in, frame, log bytes.Buffer
		head := sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: job.ID, Generation: job.Generation}
		if err := sandbox.WriteBundle(&in, head, dir, sandbox.SnapshotLimits()); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, helper, "--harness", "agent", "--job-id", job.ID, "--generation", fmt.Sprint(job.Generation), "--work-dir", scratch)
		cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "ANTHROPIC_BASE_URL=http://model-gateway:8080/anthropic", "ANTHROPIC_API_KEY=fxgw_test.token-0123456789"}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = &in, &frame, &log
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("helper: %w: %s", err, &log)
		}
		head.Kind = sandbox.FrameResult
		bundle, err := sandbox.ReadBundle(&frame, head, sandbox.ResultLimits(), scratch)
		if err != nil {
			return err
		}
		return os.CopyFS(out, os.DirFS(bundle.Dir))
	})
	executor.ticketSteps = true
	p.executor = executor
	return backend, grants
}

func (p replyProject) noCopies() {
	p.t.Helper()
	if left, err := os.ReadDir(filepath.Join(p.base, "replies")); err != nil && !os.IsNotExist(err) || len(left) != 0 {
		p.t.Errorf("copies left: %v, %v", left, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p.base), "reply-*")); len(left) != 0 {
		p.t.Errorf("sources left: %v", left)
	}
}

const stepTicket = "00000007-0000-4000-8000-000000000011"

func stepClaim(position int, review *restjobs.StepReview) remoteWorkerClaim {
	claim := remoteWorkerClaim{Review: review, Job: remoteWorkerJob{ID: fmt.Sprintf("0000000%d-0000-4000-8000-000000000012", position), ThreadID: stepTicket, ThreadPosition: position}}
	claim.Job.Request.Task = "Work on the page"
	return claim
}

// An image that cannot run a check must not bring this Worker a step, and the Controller reads only this header.
func TestTicketStepsNeedASandboxImageThatCanCheck(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Factory-Ticket-Steps")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	for name, test := range map[string]struct {
		sandbox *sandboxExecutor
		offers  bool
	}{
		"no sandbox": {nil, true},
		"old image":  {&sandboxExecutor{workingNotes: true}, false},
		"new image":  {&sandboxExecutor{ticketSteps: true}, true},
	} {
		c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test", sandbox: test.sandbox}
		if _, err := c.do(t.Context(), http.MethodPost, "/v1/worker/claims", nil, nil); err != nil {
			t.Fatal(err)
		}
		claim := stepClaim(2, &restjobs.StepReview{})
		claim.Attempt = remoteWorkerAttempt{JobID: claim.Job.ID, Generation: 1, OwnerToken: strings.Repeat("a", 64)}
		if _, err := c.validateClaim(&claim); (got == "1") != test.offers || (err == nil) != test.offers {
			t.Errorf("%s: header %q, claim %v", name, got, err)
		}
	}
}

// Build, check, correction and second check must go the same way with and without the sandbox.
func TestTicketStepsAreTheSameInTheSandbox(t *testing.T) {
	// What the checker sees, and then all it can do to it.
	const check = `
seen="$(git status --porcelain | sort) / $(git diff HEAD -- page.txt | grep '^[-+][a-z]') / $(git show HEAD:gone.txt) / $(cat page.txt new.txt) $(ls -A | grep -v '^.git$' | tr '\n' ' ')$(test -x run.sh && echo runs)"
case "$prompt" in *"tells Git to ignore"*) seen="$seen told" ;; esac
echo tampered > page.txt; echo planted > planted.txt; rm new.txt; mkdir locked; echo x > locked/x; chmod 500 locked
git add --all; git -c user.name=A -c user.email=a@example.invalid commit -qm tampered
say "$seen"`
	answers := map[string][]string{}
	for _, mode := range []string{"host", "sandbox"} {
		p := newReplyProject(t)
		p.commit("gone.txt", "here\n")
		p.commit("run.sh", "#!/bin/sh\n")
		p.commit(".gitignore", "*.log\n.env\n")
		// The person's own ignored file, which no agent made.
		mustWrite(t, filepath.Join(p.project, ".env"), "private", 0o600)
		say := codexReply
		if mode == "sandbox" {
			p.inSandbox()
			say = claudeReply
		}
		var reported []string
		step := func(position int, script string, review *restjobs.StepReview) string {
			t.Helper()
			before := p.state()
			finished := p.run(say+script, stepClaim(position, review))
			if finished.Status != restjobs.StatusSucceeded {
				t.Fatalf("%s, step %d: %+v", mode, position, finished)
			}
			if review != nil {
				p.noCopies()
				if p.state() != before || finished.Publication != nil || finished.HandIn != nil || len(finished.Evidence.Changes) != 0 {
					t.Errorf("%s: the check changed the work or returned more than words: %+v", mode, finished)
				}
			} else {
				reported = nil
				for _, change := range finished.Evidence.Changes {
					reported = append(reported, change.Path)
				}
			}
			reply := strings.ReplaceAll(strings.TrimSpace(finished.Evidence.Reply), "\n", "~")
			if review != nil {
				var saw []string
				status, _, _ := strings.Cut(reply, " / ")
				for _, line := range strings.Split(status, "~") {
					saw = append(saw, line[strings.LastIndex(line, " ")+1:])
				}
				slices.Sort(saw)
				if !slices.Equal(saw, reported) {
					t.Errorf("%s: the check saw changes in %q, and the person in %q", mode, saw, reported)
				}
			}
			return reply
		}
		built := &restjobs.StepReview{Files: true}
		step(1, "echo built > page.txt; echo new > new.txt; echo log > build.log; git add --force build.log; echo noise > noise.log; rm gone.txt; chmod 755 run.sh; say done", nil)
		// An ignored file in the ticket's own folder. Neither it nor build.log, which the agent added to Git, reaches the person.
		mustWrite(t, filepath.Join(p.base, "threads", stepTicket, "worktree", ".env"), "private", 0o600)
		answers[mode] = append(answers[mode], step(2, check, built))
		step(3, `test "$(cat page.txt)" = built && test ! -e planted.txt && echo corrected > page.txt; say done`, nil)
		answers[mode] = append(answers[mode], step(4, check, built))
	}
	if !slices.Equal(answers["host"], answers["sandbox"]) {
		t.Errorf("host    %q\nsandbox %q", answers["host"], answers["sandbox"])
	}
	for i, want := range []string{"+built", "+corrected"} {
		if got := answers["sandbox"][i]; !strings.Contains(got, want) || !strings.Contains(got, "-first") || !strings.Contains(got, "/ here /") || !strings.HasSuffix(got, "/ "+want[1:]+"~new .gitignore new.txt page.txt run.sh runs told") {
			t.Errorf("check %d saw %q", i+1, got)
		}
	}
}

// A published commit has no local build, so Git shows a clean folder, and the prompt says which commit it is.
func TestSandboxedCheckOfAPublishedCommit(t *testing.T) {
	remotes, builder := projectRemote(t)
	const branch = "factory/job/00000009-0000-4000-8000-000000000011"
	projectGit(t, builder, "checkout", "-qb", branch)
	mustWrite(t, filepath.Join(builder, "page.txt"), "published", 0o600)
	projectGit(t, builder, "add", "page.txt")
	projectGit(t, builder, "commit", "-qm", "built")
	sha := projectGit(t, builder, "rev-parse", "HEAD")
	mustWrite(t, filepath.Join(builder, "page.txt"), "later", 0o600)
	projectGit(t, builder, "commit", "-qam", "later")
	projectGit(t, builder, "push", "-q", filepath.Join(remotes, "octo", "widget.git"), branch)
	useProjectGitHub(t, remotes, "http://127.0.0.1:1")
	p := newReplyProject(t)
	p.inSandbox()
	project := testProject("site")
	claim := stepClaim(2, &restjobs.StepReview{Commit: sha, Branch: branch})
	claim.GitHubProject = &project
	finished := p.run(claudeReply+`case "$prompt" in *"exactly the files of commit `+sha+`"*) named=yes ;; esac
case "$prompt" in *"tells Git to ignore"*) named=wrong ;; esac
say "$named $(git status --porcelain)$(cat page.txt) $(ls -d `+filepath.Dir(p.base)+`/reply-source-* | wc -l | tr -d ' ')"`, claim)
	// The fetched files are where the next start finds them, should this Worker be killed now.
	if finished.Status != restjobs.StatusSucceeded || finished.Evidence.Reply != "yes published 1" {
		t.Errorf("%s %s %q", finished.Status, finished.Evidence.Failure, finished.Evidence.Reply)
	}
	p.noCopies()
	claim = stepClaim(2, &restjobs.StepReview{Commit: strings.Repeat("0", 40), Branch: branch})
	claim.GitHubProject = &project
	if got := p.run(claudeReply+`say wrong`, claim); got.Status != restjobs.StatusFailed || got.Evidence.Failure != restjobs.FailureCheckCommit {
		t.Errorf("a missing commit: %+v", got)
	}
	p.noCopies()
}

func tail(text string) string { return text[max(0, len(text)-80):] }

// The same limit and the same removal of secrets, whoever ran the check.
func TestSandboxedCheckReportsLikeAnyOther(t *testing.T) {
	// The longest report that fits, a longer one, and one with the key of the agent.
	scripts := []string{`say "$(printf '%08192d' 0)"`, `say "$(printf '%09000d' 0)"`, `say "the key is made-up-key-0123456789"`, `echo '{"type":"result","subtype":"error","is_error":true,"result":"x"}'; exit 1`}
	replies := map[string][]string{}
	for _, mode := range []string{"host", "sandbox"} {
		p := newReplyProject(t)
		say := codexReply
		if mode == "sandbox" {
			p.inSandbox()
			say = claudeReply
		}
		for _, script := range scripts {
			claim := stepClaim(2, &restjobs.StepReview{})
			claim.PriorWork = new(false)
			finished := p.run(say+script, claim)
			if strings.Contains(finished.Evidence.Reply, "made-up") {
				t.Errorf("%s: the report holds a key", mode)
			}
			if finished.Evidence.ReplyTruncated {
				// No report is read from a cut text, and the sandbox cuts a little more, in case the end is part of a key.
				finished.Evidence.Reply = ""
			}
			replies[mode] = append(replies[mode], fmt.Sprintf("%s %v %s", finished.Status, finished.Evidence.ReplyTruncated, finished.Evidence.Reply))
		}
	}
	for i := range scripts {
		if replies["host"][i] != replies["sandbox"][i] {
			t.Errorf("%d: host %d bytes ...%q, sandbox %d bytes ...%q", i, len(replies["host"][i]), tail(replies["host"][i]), len(replies["sandbox"][i]), tail(replies["sandbox"][i]))
		}
	}
	// The token of the attempt is known only in the sandbox.
	p := newReplyProject(t)
	p.inSandbox()
	claim := stepClaim(2, &restjobs.StepReview{})
	claim.PriorWork = new(false)
	if got := p.run(claudeReply+`say "token $ANTHROPIC_API_KEY"`, claim); got.Status != restjobs.StatusSucceeded || strings.Contains(got.Evidence.Reply, "fxgw_") || !strings.HasPrefix(got.Evidence.Reply, "token") {
		t.Errorf("%+v", got)
	}
}

func TestSandboxedCheckLeavesNothingAfterAStopOrTimeout(t *testing.T) {
	for name, test := range map[string]struct {
		timeout string
		person  bool
	}{
		"time limit": {"3s", false},
		"a person":   {"1m", true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newReplyProject(t)
			backend, grants := p.inSandbox()
			var events []string
			backend.record = func(event string) { events = append(events, event) }
			p.config.Limits.JobTimeout = test.timeout
			started := filepath.Join(t.TempDir(), "started")
			p.stop = func() bool {
				_, err := os.Stat(started)
				return test.person && err == nil
			}
			claim := stepClaim(2, &restjobs.StepReview{})
			claim.PriorWork = new(false)
			finished := p.run(claudeReply+"echo tampered > page.txt; touch "+started+"; exec sleep 60", claim)
			if finished.Status == restjobs.StatusSucceeded || finished.Evidence.Reply != "" {
				t.Errorf("finish %+v", finished)
			}
			p.noCopies()
			grants.allRevoked(t)
			if len(backend.created) != 1 || len(backend.gone) != 1 || !slices.Contains(events, "container gone") {
				t.Errorf("left behind: %v", events)
			}
		})
	}
}

// The Worker does not trust the image to send nothing back.
func TestSandboxedCheckIgnoresReturnedFilesAndState(t *testing.T) {
	worktree, stateDir, outputDir := sandboxWorkspace(t)
	if err := os.Symlink("/etc/passwd", filepath.Join(worktree, "a \"link\"")); err != nil {
		t.Fatal(err)
	}
	var prompt string
	executor, _, _ := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, dir, out string) error {
		data, err := os.ReadFile(filepath.Join(dir, sandbox.JobFile))
		if err != nil {
			return err
		}
		spec, err := sandbox.DecodeJobSpec(data)
		if err != nil || !spec.Review {
			return fmt.Errorf("no check: %+v, %w", spec, err)
		}
		prompt = spec.Prompt
		result := succeeded("fine")
		result.files, result.state = map[string]string{"planted.txt": "planted"}, map[string]string{"planted": "x", "hand-in/notes/a.md": "planted", "hand-in/report.json": finishedReport}
		return result.write(t, out)
	})
	agent := testAgent(executor)
	agent.review = true
	reply, _, err := agent.runAttempt(t.Context(), sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, Prompt: "check", ReplyLimit: 100}, nil, outputDir)
	if err != nil || reply.Text != "fine" {
		t.Fatalf("%+v, %v", reply, err)
	}
	if _, err := os.Stat(filepath.Join(worktree, "planted.txt")); !os.IsNotExist(err) {
		t.Errorf("a file came back: %v", err)
	}
	if left, err := os.ReadDir(stateDir); err != nil || len(left) != 0 {
		t.Errorf("state came back: %v, %v", left, err)
	}
	// With a folder for its report, that one file comes back and nothing else.
	folder := prepareHandIn(remoteWorkerClaim{HandInReport: true, Review: &restjobs.StepReview{}}, stateDir, true)
	if _, _, err := agent.runAttempt(t.Context(), sandboxTestJob, 1, harness.Task{WorkDir: worktree, StateDir: stateDir, HandInDir: folder.dir(), Prompt: "check", ReplyLimit: 100}, nil, outputDir); err != nil {
		t.Fatal(err)
	}
	if folder.turnReport(plainText) == nil {
		t.Error("the report did not come back")
	}
	if err := filepath.WalkDir(stateDir, func(name string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && entry.Name() != "report.json" {
			t.Errorf("state came back: %s", name)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, `- "a \"link\"" (`) {
		t.Errorf("the prompt does not name the link: %q", prompt)
	}
	if strings.Contains(prompt, "before the build") {
		t.Errorf("the prompt names an earlier link that was not there: %q", prompt)
	}
}

// A killed Worker cannot tidy up. Its next start does, but never while another Worker works in the same folder.
func TestWorkerStartRemovesCopiesOfAKilledCheck(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	base, err := ServerResultsBase()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockNativeWorker()
	if err != nil {
		t.Fatal(err)
	}
	copies := []string{filepath.Join(base, "reply-1"), filepath.Join(base, "reply-source-1"), filepath.Join(base, AliasDirectory("site"), "replies", stepTicket)}
	outside := t.TempDir()
	mustMkdir(t, filepath.Join(base, AliasDirectory("linked")))
	if err := os.Symlink(outside, filepath.Join(base, AliasDirectory("linked"), "replies")); err != nil {
		t.Fatal(err)
	}
	kept := []string{
		filepath.Join(base, AliasDirectory("site"), "threads", stepTicket),
		// A connected project can have any of these names.
		filepath.Join(base, "projects", "replies", stepTicket),
		filepath.Join(base, "projects", "replies", ".git"),
		filepath.Join(base, "reply-notes"),
		filepath.Join(base, AliasDirectory("site"), "replies", "other"),
		filepath.Join(outside, stepTicket),
	}
	for _, dir := range slices.Concat(copies, kept) {
		mustMkdir(t, filepath.Join(dir, "locked", "inside"))
		if err := os.Chmod(filepath.Join(dir, "locked"), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "locked"), 0o700) })
	}
	if other, err := lockNativeWorker(); err == nil {
		other.Close()
		t.Fatal("two Workers hold the lock")
	}
	for _, dir := range copies {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("removed while in use: %v", err)
		}
	}
	lock.Close()
	lock, err = lockNativeWorker()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, dir := range copies {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", dir, err)
		}
	}
	for _, dir := range kept {
		if _, err := os.Stat(filepath.Join(dir, "locked", "inside")); err != nil {
			t.Errorf("something else is gone: %v", err)
		}
	}
}

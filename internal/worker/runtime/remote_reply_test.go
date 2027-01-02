package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type replyRunner struct {
	t         *testing.T
	text, dir string
	err       error
}

func (r *replyRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	r.dir = task.WorkDir
	entries, err := os.ReadDir(r.dir)
	if _, ok := ctx.Deadline(); !ok || err != nil || len(entries) != 0 || !task.TextOnly || task.Resume || task.StateDir != "" || task.Prompt != "thread only" || task.ReplyLimit != 1024 {
		r.t.Fatalf("unexpected task %+v: %v %v", task, entries, err)
	}
	return harness.Reply{Text: r.text}, errors.Join(r.err, os.WriteFile(filepath.Join(r.dir, "unexpected"), []byte("not a result"), 0600))
}

func TestRemoteReplyAttemptFinishesOnlyText(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		err        error
		status     restjobs.Status
		failure    restjobs.Failure
	}{
		{"answer", "hello", nil, restjobs.StatusSucceeded, ""},
		{"empty", "  \n", nil, restjobs.StatusFailed, ""},
		{"used-up plan", "", harness.ValidationError{Reason: harness.ReasonQuotaExhausted}, restjobs.StatusFailed, restjobs.FailureQuota},
		{"other failure", "", errors.New("agent failed"), restjobs.StatusFailed, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			base, err := ServerResultsBase()
			if err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(t.TempDir(), "check-ran")
			var finished remoteWorkerFinish
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if filepath.Base(r.URL.Path) != "finish" {
					t.Errorf("unexpected operation %s", r.URL.Path)
				}
				if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
					t.Error(err)
				}
				_, _ = w.Write([]byte(`{"status":"finished"}`))
			}))
			defer server.Close()
			publisher := &remotePublisherFake{}
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: publisher, folderProjects: true}
			claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: sandboxTestJob}, Attempt: remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1}}
			claim.Job.Request.Reply = true
			claim.Job.Request.Task = "thread only"
			config := restserver.RemoteWorkerConfig{VerificationChecks: [][]string{{"touch", marker}}, ProjectsFolder: t.TempDir(), Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
			runner := &replyRunner{t: t, text: tc.text, err: tc.err}
			heartbeat := make(chan remoteHeartbeatResult, 1)
			heartbeat <- remoteHeartbeatResult{}
			if err := answerRemoteReply(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, runner); err != nil {
				t.Fatal(err)
			}
			if finished.Status != tc.status || finished.Evidence.Failure != tc.failure || finished.Evidence.Reply != strings.TrimSpace(tc.text) || len(finished.Evidence.Checks) != 0 || len(finished.Evidence.Changes) != 0 || finished.Evidence.AwaitingAnswer != nil || finished.Publication != nil || publisher.calls != 0 || len(client.folderPublished) != 0 {
				t.Fatalf("unexpected result %+v", finished)
			}
			if filepath.Dir(runner.dir) != base {
				t.Fatalf("wrong directory %q", runner.dir)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("check ran: %v", err)
			}
			for _, dir := range []string{base, config.ProjectsFolder} {
				if files, err := os.ReadDir(dir); err != nil || len(files) > 0 {
					t.Errorf("retained workspace or result in %s: %v %v", dir, files, err)
				}
			}
		})
	}
}

func TestRemoteReplyDispatchWithoutRepository(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fake := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ncat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "heartbeat":
			_, _ = w.Write([]byte(`{"cancellation_requested":false}`))
		case "finish":
			if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
				t.Error(err)
			}
			_, _ = w.Write([]byte(`{"status":"finished"}`))
		default:
			t.Errorf("unexpected operation %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{
		"writer": {Adapter: "pi", Executable: fake},
		"other":  {Adapter: "codex", Executable: fake},
	}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 10000}}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: sandboxTestJob}, Attempt: remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1}, Harness: &restapi.WorkerHarnessReply{Agent: "writer"}}
	claim.Job.Request.Reply = true
	claim.Job.Request.Task = strings.Repeat("\u00e9", 4001)
	if err := runRemoteWorkerAttempt(context.Background(), config, client, claim); err != nil || finished.Status != restjobs.StatusSucceeded || !finished.Evidence.ReplyTruncated || finished.Evidence.Reply != strings.Repeat("\u00e9", 4000) {
		t.Fatalf("reply dispatch: %s, %d bytes, truncated=%t: %v", finished.Status, len(finished.Evidence.Reply), finished.Evidence.ReplyTruncated, err)
	}
	claim.Harness.Agent = "other"
	finished = remoteWorkerFinish{}
	if err := runRemoteWorkerAttempt(context.Background(), config, client, claim); err != nil || finished.Status != restjobs.StatusFailed || finished.Evidence.Reply != "" {
		t.Fatalf("unsupported profile: %+v: %v", finished, err)
	}
}

func TestReplyCapabilityAndUnsupportedAdapters(t *testing.T) {
	for _, adapter := range []string{"pi", "claude", "codex", "gemini", "opencode", "a2a-pi"} {
		t.Run(adapter, func(t *testing.T) {
			native := nativeHarness{executable: "/bin/sh", adapter: adapter}
			supported := adapter == "pi" || adapter == "claude"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					ReplyJobs      bool `json:"reply_jobs"`
					ProjectReplies bool `json:"project_replies"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ReplyJobs != supported || request.ProjectReplies != isNativeAdapter(adapter) {
					t.Errorf("reply_jobs=%v, project_replies=%v: %v", request.ReplyJobs, request.ProjectReplies, err)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", harnessRuns: newHarnessRuns(map[string]nativeHarness{"agent": native})}
			if _, err := client.claim(context.Background(), "id"); err != nil {
				t.Fatal(err)
			}
			if !supported {
				_, err := native.runner(restapi.HarnessSettings{}, "").Run(context.Background(), harness.Task{TextOnly: true})
				if !errors.Is(err, harness.ErrTextOnlyUnsupported) {
					t.Fatalf("unsupported adapter returned %v", err)
				}
			}
		})
	}
}

// replyProject is a project whose agent does what script says, on a Worker that keeps its results in base.
type replyProject struct {
	t                   *testing.T
	root, project, base string
	agent               string
	config              restserver.RemoteWorkerConfig
	notes               []remoteWorkerNotebook
	past                []remoteWorkerPastTicket
	// executor is set for a Worker with the Docker sandbox.
	executor *sandboxExecutor
	// stop says that a person stopped the ticket.
	stop func() bool
}

func newReplyProject(t *testing.T) replyProject {
	t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
	base, err := ServerResultsBase()
	if err != nil {
		t.Fatal(err)
	}
	root, project := folderTestRoot(t)
	p := replyProject{t: t, root: root, project: project, base: filepath.Join(base, AliasDirectory("site")), agent: filepath.Join(t.TempDir(), "agent")}
	p.commit("page.txt", "first\n")
	// The check would fail every reply that it runs for.
	p.config = restserver.RemoteWorkerConfig{ProjectsFolder: root, VerificationChecks: [][]string{{"sh", "-c", "test ! -e reply-ran"}},
		HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"writer": {Adapter: "codex", Executable: p.agent}},
		Limits:          restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 10000}}
	return p
}

func (p replyProject) commit(file, content string) {
	p.t.Helper()
	mustWrite(p.t, filepath.Join(p.project, file), content, 0o600)
	folderTestGit(p.t, p.project, "add", "--all")
	folderTestGit(p.t, p.project, "commit", "-q", "-m", "Change "+file)
}

// state is everything a reply must leave alone: the project with its Git data, and the ticket's own workspace.
func (p replyProject) state() string {
	p.t.Helper()
	var out strings.Builder
	for _, dir := range []string{p.project, filepath.Join(p.base, "threads")} {
		err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) && path == dir {
				return nil
			}
			// Git's own cleaning after a commit holds this lock for a moment in the background.
			if entry != nil && entry.Name() == "maintenance.lock" {
				return nil
			}
			if err != nil || entry.IsDir() {
				return err
			}
			content, err := os.ReadFile(path)
			fmt.Fprintf(&out, "%s %x\n", path, sha256.Sum256(content))
			return err
		})
		if err != nil {
			p.t.Fatal(err)
		}
	}
	return out.String()
}

// run does one job with a program that stands in for the agent. It prints its reply; it does not call a model.
func (p replyProject) run(script string, claim remoteWorkerClaim) remoteWorkerFinish {
	p.t.Helper()
	mustWrite(p.t, p.agent, "#!/bin/sh\n"+script, 0o700)
	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		operation := filepath.Base(r.URL.Path)
		if operation == "finish" {
			if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
				p.t.Error(err)
			}
		} else if operation != "heartbeat" && claim.ProjectReply != nil {
			p.t.Errorf("a reply asked for %s", r.URL.Path)
		}
		if operation == "heartbeat" {
			_, _ = fmt.Fprintf(w, `{"cancellation_requested":%v}`, p.stop != nil && p.stop())
			return
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", folderProjects: true, sandbox: p.executor}
	if claim.GitHubProject == nil {
		claim.FolderProject = &remoteWorkerFolderProject{Alias: "site"}
	}
	claim.Job.Request.Repository = "site"
	claim.Attempt = remoteWorkerAttempt{JobID: claim.Job.ID, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "worker", BootID: "boot"}
	claim.Harness = &restapi.WorkerHarnessReply{Agent: "writer", APIKey: "made-up", HarnessSettings: restapi.HarnessSettings{Provider: "openai", Model: "gpt-6.1-terra"}}
	if p.executor != nil {
		claim.Harness.Provider, claim.Harness.Model = "anthropic", "sonnet"
	}
	if err := runRemoteWorkerAttempt(p.t.Context(), p.config, client, claim); err != nil {
		p.t.Fatal(err)
	}
	return finished
}

func (p replyProject) reply(script, ticket string) remoteWorkerFinish {
	p.t.Helper()
	claim := remoteWorkerClaim{ProjectReply: &remoteWorkerProjectReply{ThreadID: ticket}, ProjectNotes: p.notes, PastTickets: p.past, Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011"}}
	claim.Job.Request.Reply, claim.Job.Request.Task = true, "What does the page say?"
	before := p.state()
	finished := p.run(script, claim)
	if p.state() != before {
		p.t.Error("the reply changed the project or the ticket's workspace")
	}
	if left, err := os.ReadDir(filepath.Join(p.base, "replies")); err != nil || len(left) > 0 {
		p.t.Errorf("the reply left %v, %v", left, err)
	}
	if evidence := finished.Evidence; finished.Publication != nil || len(evidence.Checks)+len(evidence.Changes)+len(evidence.Limitations) > 0 {
		p.t.Errorf("the reply says more than its text: %+v", finished)
	}
	return finished
}

// codexReply prints a reply the way the agent's program does.
const codexReply = `
while [ "$1" != -o ]; do shift; done
last=$2
say() { echo '{"type":"thread.started","thread_id":"00000005-0000-4000-8000-000000000011"}'; printf '%s' "$1" > "$last"; }
prompt=$(cat)
state=other
case "$prompt" in *"as it is now"*) state=current;; *"already done on this ticket"*) state=ticket;; esac
`

func TestProofComment(t *testing.T) {
	p := newReplyProject(t)
	claim := remoteWorkerClaim{HandIn: true, ProjectReply: &remoteWorkerProjectReply{}, Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011"}}
	claim.Job.Request.Reply, claim.Job.Request.Task = true, "Look"
	finished := p.run(codexReply+`
 case "$prompt" in *"evidence/"*) say "offered proof";; *) say "Here ![phone](evidence/file)";; esac
 `, claim)
	if finished.Evidence.Reply != "Here phone" {
		t.Fatal(finished.Evidence.Reply)
	}
}

func TestProjectReplyReadsACopyAndKeepsNothing(t *testing.T) {
	p := newReplyProject(t)
	script := codexReply + `
answer="$state $(cat page.txt)"
echo changed > page.txt; touch reply-ran; mkdir locked; touch locked/file
git -c user.name=A -c user.email=a@example.invalid commit -qam changed
chmod 500 locked
say "$answer"
`
	finished := p.reply(script, "")
	if finished.Status != restjobs.StatusSucceeded || finished.Evidence.Reply != "current first" {
		t.Fatalf("finish %+v", finished)
	}
	if finished := p.reply("exit 1\n", ""); finished.Status != restjobs.StatusFailed || finished.Evidence.Reply != "" || finished.Evidence.Failure != "" {
		t.Fatalf("a failed agent: %+v", finished)
	}
	if finished := p.reply(`echo '{"type":"turn.failed","error":{"message":"Quota exceeded. Check your plan and billing details."}}'; exit 1`+"\n", ""); finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != restjobs.FailureQuota {
		t.Fatalf("a used-up plan: %+v", finished)
	}
}

// The agent reads the project's notebooks and finished tickets from its own copy, and what it does to the copy is lost too.
func TestProjectReplyReadsTheProjectsNotes(t *testing.T) {
	p := newReplyProject(t)
	folder, err := projectsfolder.Open(p.root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := folder.NewNotebook(t.Context(), "Plan", "blank")
	if err != nil {
		t.Fatal(err)
	}
	writeNote(t, p.root, plan, "costs.md", "# Costs", 1)
	p.notes = []remoteWorkerNotebook{{plan, "Plan"}}
	p.past = []remoteWorkerPastTicket{pastTicket("A-48", "Paint", "", "Sage green")}
	finished := p.reply(codexReply+`
notes=$(printf '%s' "$prompt" | grep -o '/[^ ]*/project-notes-[A-Za-z0-9]*' | head -n 1)
page="$notes/`+plan+`/costs.md"
answer="$state $(tail -n 1 "$page") $(grep Sage "$notes/past_tickets/A-48.md")"
chmod 600 "$page"; echo changed > "$page"
say "$answer"
`, "")
	if got := finished.Evidence; got.Reply != "current "+noteText+" Sage green" || len(got.Notes) > 0 {
		t.Fatalf("finish %+v", finished)
	}
	if page, err := os.ReadFile(filepath.Join(p.root, plan, "pages", "costs.md")); err != nil || !strings.Contains(string(page), noteText) {
		t.Fatalf("the notebook's page = %q, %v", page, err)
	}
}

// The agent sees what the ticket's runs did, also what they did not commit, and the project as it is when there is
// nothing to see.
func TestProjectReplySeesTheTicketsEarlierWork(t *testing.T) {
	const ticket = "00000007-0000-4000-8000-000000000011"
	read := codexReply + `say "$state $(cat page.txt) $(cat new.txt)$(ls gone.txt)"; echo x > new.txt`
	for name, tc := range map[string]struct{ work, want string }{
		"changed":   {"echo by-run > page.txt; git -c user.name=A -c user.email=a@example.invalid commit -qam one; echo new > new.txt; rm gone.txt", "ticket by-run new"},
		"no change": {"true", "current later gone.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newReplyProject(t)
			p.config.CommitName, p.config.CommitEmail = folderCommitName, folderCommitEmail
			p.commit("gone.txt", "here\n")
			run := remoteWorkerClaim{Job: remoteWorkerJob{ID: "00000008-0000-4000-8000-000000000011", ThreadID: ticket, ThreadPosition: 1}}
			run.Job.Request.Task = "Change the page"
			if finished := p.run(codexReply+tc.work+"; say done", run); finished.Status != restjobs.StatusSucceeded {
				t.Fatalf("run %+v", finished)
			}
			p.commit("page.txt", "later\n")
			if got := p.reply(read, ticket).Evidence.Reply; got != tc.want {
				t.Errorf("the agent saw %q, want %q", got, tc.want)
			}
			// Another Worker has no files of the ticket.
			if got := p.reply(read, "00000006-0000-4000-8000-000000000011").Evidence.Reply; got != "current later gone.txt" {
				t.Errorf("without the files the agent saw %q", got)
			}
		})
	}
}

func TestReplyClaimIsRefusedWhenItCouldPublish(t *testing.T) {
	client := &remoteWorkerClient{workerID: "worker", bootID: "boot", githubProjects: true, folderProjects: true}
	claim := func(change func(*remoteWorkerClaim)) error {
		c := remoteWorkerClaim{ProjectReply: &remoteWorkerProjectReply{}, Job: remoteWorkerJob{ID: sandboxTestJob},
			GitHubProject: &remoteWorkerGitHubProject{Alias: "site", Repository: "octo/site", BaseBranch: "main", Token: "ghp_0123456789abcdef0123456789abcdef0123", CommitName: "A", CommitEmail: "a@example.invalid"},
			Attempt:       remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1, OwnerToken: strings.Repeat("ab", 32), WorkerID: "worker", BootID: "boot"}}
		c.Job.Request.Reply, c.Job.Request.Repository, c.Job.Request.Task = true, "site", "answer"
		change(&c)
		_, err := client.validateClaim(&c)
		return err
	}
	if err := claim(func(*remoteWorkerClaim) {}); err != nil {
		t.Fatalf("a reply with its project: %v", err)
	}
	for name, change := range map[string]func(*remoteWorkerClaim){
		"publication": func(c *remoteWorkerClaim) {
			c.Publication = &restjobs.RemotePublicationPolicy{Provider: "github", Repository: "octo/site", BaseBranch: "main"}
		},
		"not a reply":   func(c *remoteWorkerClaim) { c.Job.Request.Reply = false },
		"ticket path":   func(c *remoteWorkerClaim) { c.ProjectReply.ThreadID = "../other" },
		"other project": func(c *remoteWorkerClaim) { c.GitHubProject.Alias = "other" },
	} {
		if claim(change) == nil {
			t.Errorf("%s: the claim was accepted", name)
		}
	}
}

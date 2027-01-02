package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// handInFiles is a hand-in as "kind/name: text or why not" lines.
func handInFiles(left *restjobs.HandIn) []string {
	var lines []string
	if left != nil {
		for _, file := range left.Files {
			lines = append(lines, file.Kind+"/"+file.Name+": "+file.Text+string(file.Refused))
		}
	}
	return lines
}

func plainText(text string) string { return text }

func testHandIn(t *testing.T) *handInFolder {
	t.Helper()
	folder := prepareHandIn(remoteWorkerClaim{HandIn: true}, resolvedTempDir(t), false)
	if folder == nil {
		t.Fatal("no folder")
	}
	return folder
}

func TestTaskHandInFolder(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		claim := remoteWorkerClaim{HandIn: true, HandInTasks: allowed}
		f := prepareHandIn(claim, resolvedTempDir(t), false)
		if strings.Contains(f.prompt(false), "tasks.md") != allowed {
			t.Fatal("wrong instructions")
		}
		p := filepath.Join(f.dir(), "tasks.md")
		if err := os.WriteFile(p, []byte("- [] hide sample-secret"), 0600); err != nil {
			t.Fatal(err)
		}
		left := f.read(func(s string) string {
			return redactWholeSecrets(s, &remoteWorkerClient{secret: "sample-secret"}, claim)
		})
		if !allowed {
			if left != nil {
				t.Fatal("sent tasks to an older server")
			}
			continue
		}
		if left == nil || left.Files[0].Kind != "tasks" || !strings.HasPrefix(left.Files[0].Text, "- [] hide ") || strings.Contains(left.Files[0].Text, "sample-secret") {
			t.Fatal("missing or unclean task")
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("missing", p); err != nil {
			t.Fatal(err)
		}
		if got := f.read(plainText).Files[0]; got.Refused != restjobs.HandInLink || got.Text != "" {
			t.Fatal(got)
		}
	}
}

func TestPullRequestHandIn(t *testing.T) {
	for _, sandboxed := range []bool{true, false} {
		for _, publish := range []bool{true, false} {
			claim := remoteWorkerClaim{HandIn: true, Publication: &restjobs.RemotePublicationPolicy{}}
			if publish {
				claim.Publication.Provider = "gitlab"
			}
			folder := prepareHandIn(claim, resolvedTempDir(t), sandboxed)
			name := folder.dir() + "/pull-request.md"
			if strings.Contains(folder.prompt(false), "pull-request.md") != publish {
				t.Fatal(folder.prompt(false))
			}
			mustWrite(t, name, "Title", 0600)
			if got := folder.pullRequest(plainText); (got == "Title") != publish || folder.read(plainText) != nil {
				t.Fatalf("publish %v: %q or leaked hand-in", publish, got)
			}
			if err := os.Link(name, folder.dir()+"/alias"); err != nil {
				t.Fatal(err)
			}
			if folder.pullRequest(plainText) != "" {
				t.Error("accepted second name")
			}
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("alias", name); err != nil {
				t.Fatal(err)
			}
			if folder.pullRequest(plainText) != "" {
				t.Error("followed link")
			}
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, name, strings.Repeat("a", restjobs.MaxHandInBytes+1), 0600)
			if folder.pullRequest(plainText) != "" {
				t.Error("accepted oversized file")
			}
		}
	}
}

func TestTheWorkerReadsOnlyPlainFilesOfAHandIn(t *testing.T) {
	folder := testHandIn(t)
	dir := folder.dir()
	if left := folder.read(plainText); left != nil {
		t.Fatalf("an empty folder hands in %+v", left)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	mustWrite(t, outside, "Outside", 0o600)
	mustWrite(t, dir+"/notes/a.md", "Made with key-1", 0o600)
	mustWrite(t, dir+"/notes/key-1.md", "B", 0o600)
	mustWrite(t, dir+"/notes/c.txt", "C", 0o600)
	mustWrite(t, dir+"/notes/d.md", "\xff", 0o600)
	mustWrite(t, dir+"/notes/e.md", strings.Repeat("e", restjobs.MaxHandInBytes+1), 0o600)
	mustWrite(t, dir+"/tickets/f.md", "F", 0o600)
	mustWrite(t, dir+"/top.md", "Top", 0o600)
	for _, err := range []error{
		os.Symlink(outside, dir+"/notes/g.md"), os.Link(outside, dir+"/notes/h.md"),
		os.Mkdir(dir+"/notes/i.md", 0o700), syscall.Mkfifo(dir+"/notes/j.md", 0o600),
		os.Symlink(filepath.Dir(outside), dir+"/more"), os.Chmod(dir+"/tickets", 0o100), os.Chmod(dir, 0o100),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	got := handInFiles(folder.read(func(text string) string { return strings.ReplaceAll(text, "key-1", "[removed]") }))
	// In the order of the names that the agent gave.
	want := []string{
		"/more: link", "note/a.md: Made with [removed]", "note/c.txt: misplaced", "note/d.md: not_text", "note/e.md: too_large", "note/g.md: link",
		"note/h.md: link", "note/i.md: not_file", "note/j.md: not_file", "note/[removed].md: B", "ticket/f.md: F", "/top.md: misplaced",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read\n%q, want\n%q", got, want)
	}
	folder.drop(remoteWorkerClaim{})
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder is still there: %v", err)
	}
	if text, err := os.ReadFile(outside); err != nil || string(text) != "Outside" {
		t.Errorf("the file outside = %q, %v", text, err)
	}
}

// Whatever the agent puts in the place of the folder, nothing outside it is read or removed.
func TestAHandInFolderThatTheAgentReplaced(t *testing.T) {
	outside := t.TempDir()
	if err := os.Mkdir(outside+"/notes", 0o700); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, outside+"/notes/secret.md", "Secret", 0o600)
	for name, change := range map[string]struct {
		do   func(dir string) error
		want []string
	}{
		"removed": {os.RemoveAll, nil},
		"a file":  {func(dir string) error { _ = os.RemoveAll(dir); return os.WriteFile(dir, []byte("x"), 0o600) }, []string{"/hand-in: unreadable"}},
		"a link":  {func(dir string) error { _ = os.RemoveAll(dir); return os.Symlink(outside, dir) }, []string{"/hand-in: unreadable"}},
		"a link in it": {func(dir string) error {
			_ = os.Remove(dir + "/notes")
			return os.Symlink(outside+"/notes", dir+"/notes")
		}, []string{"/notes: link"}},
		"links by name": {func(dir string) error {
			_ = os.MkdirAll(dir+"/.links/tickets", 0o700)
			return os.WriteFile(dir+"/.links/tickets/a.md", nil, 0o600)
		}, []string{"ticket/a.md: link"}},
		"very many file": {func(dir string) error {
			for i := range restjobs.MaxHandInFiles + 3 {
				_ = os.WriteFile(fmt.Sprintf("%s/tickets/%02d.md", dir, i), nil, 0o600)
			}
			return nil
		}, nil},
	} {
		folder := testHandIn(t)
		if err := change.do(folder.dir()); err != nil {
			t.Fatal(err)
		}
		left := folder.read(plainText)
		if name == "very many file" {
			if len(left.Files) != restjobs.MaxHandInFiles || left.More != 3 {
				t.Errorf("%s: %d files and %d more", name, len(left.Files), left.More)
			}
		} else if got := handInFiles(left); !reflect.DeepEqual(got, change.want) {
			t.Errorf("%s: %q, want %q", name, got, change.want)
		}
		folder.drop(remoteWorkerClaim{})
	}
	if _, err := os.Stat(outside + "/notes/secret.md"); err != nil {
		t.Error(err)
	}
}

// An agent is told of the folder only when the Controller allows it, starts with an empty one, and only a run that ended
// well hands in.
func TestARunHandsInWhatItsAgentLeft(t *testing.T) {
	root, notebook, site := notebookTestFolder(t)
	results := resolvedTempDir(t)
	run := func(position int, alias string, allowed bool, end error, work func(harness.Task)) remoteWorkerFinish {
		claim := notesClaim(alias, position)
		claim.HandIn, claim.HandInTasks = allowed, allowed
		return runNotesClaim(t, root, results, claim, runnerFunc(func(task harness.Task) error {
			if told := strings.Contains(task.Prompt, "hand-in folder"); told != allowed || (task.HandInDir != "") != allowed {
				t.Errorf("run %d: told %v, folder %q, want %v", position, told, task.HandInDir, allowed)
			}
			work(task)
			return end
		}))
	}
	leave := func(task harness.Task) {
		if !strings.Contains(task.Prompt, task.HandInDir+"/notes/decision.md") {
			t.Errorf("the prompt does not name the folder: %q", task.Prompt)
		}
		if left, _ := filepath.Glob(task.HandInDir + "/*/*"); len(left) > 0 {
			t.Errorf("the folder holds %q", left)
		}
		mustWrite(t, task.HandInDir+"/notes/a.md", "Decision", 0o600)
		mustWrite(t, task.HandInDir+"/tasks.md", "- [] Build", 0600)
	}
	if got := run(1, site, true, nil, leave); got.Status != restjobs.StatusSucceeded || !reflect.DeepEqual(handInFiles(got.HandIn), []string{"note/a.md: Decision", "tasks/tasks.md: - [] Build"}) {
		t.Errorf("finish = %+v", got)
	}
	if got := run(2, site, true, context.DeadlineExceeded, leave); got.Status != restjobs.StatusFailed || got.HandIn != nil {
		t.Errorf("a failed run: %+v", got)
	}
	if got := run(3, site, true, nil, func(harness.Task) {}); got.Status != restjobs.StatusSucceeded || got.HandIn != nil {
		t.Errorf("a run that left nothing: %+v", got)
	}
	if got := run(4, site, false, nil, func(harness.Task) {}); got.Status != restjobs.StatusSucceeded || got.HandIn != nil {
		t.Errorf("without permission: %+v", got)
	}
	// In a notebook an ordinary note stays a change that a person approves.
	run(5, notebook, true, nil, func(task harness.Task) {
		if !strings.Contains(task.Prompt, "do that in your current folder, as always") {
			t.Errorf("the prompt of a notebook run: %q", task.Prompt)
		}
	})
}

type silentRunner struct{ runnerFunc }

func (r silentRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	_, err := r.runnerFunc.Run(ctx, task)
	return harness.Reply{}, err
}

// On a GitHub project new notes and tickets are a result without a pull request. A file that was refused is none, unless the agent also answers.
func TestAHandInNeedsNoPullRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer bool
		want   restjobs.Status
	}{{"a.md", false, restjobs.StatusSucceeded}, {"a.txt", false, restjobs.StatusFailed}, {"a.txt", true, restjobs.StatusSucceeded}} {
		thread := newAskThread(t)
		thread.handIn = true
		leave := runnerFunc(func(task harness.Task) error {
			mustWrite(t, task.HandInDir+"/notes/"+tc.name, "Decision", 0o600)
			return nil
		})
		var runner harness.Runner = leave
		if !tc.answer {
			runner = silentRunner{leave}
		}
		finished := thread.run(runner)
		if tc.want == restjobs.StatusSucceeded && !containsLimitation(finished.Evidence.Limitations, skippedUnchanged) {
			t.Errorf("hand-in alone: %+v", finished.Evidence)
		}
		if finished.Status != tc.want || (finished.HandIn != nil) != (tc.want == restjobs.StatusSucceeded) || finished.Publication != nil || thread.publisher.calls != 0 {
			t.Errorf("%+v: %+v, published %d times", tc, finished, thread.publisher.calls)
		}
	}
}

// A stopped run hands in nothing.
func TestAStoppedRunHandsInNothing(t *testing.T) {
	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{cancellationRequested: true}
	left := &restjobs.HandIn{Files: []restjobs.HandInFile{{Kind: restjobs.HandInNote, Name: "a.md", Text: "A"}}}
	err := finishRemoteExecutionWithPublication(t.Context(), func() {}, heartbeat, restserver.RemoteWorkerConfig{}, client, notesClaim("site", 1), restjobs.VerificationEvidence{}, context.Canceled, nil, left)
	if err != nil || controller.finished.Status != restjobs.StatusCanceled || controller.finished.HandIn != nil {
		t.Errorf("finish = %+v, %v", controller.finished, err)
	}
}

// A mentioned agent hands in from its own copy of the project, which is gone afterwards.
func TestAMentionedAgentHandsIn(t *testing.T) {
	p := newReplyProject(t)
	claim := remoteWorkerClaim{HandIn: true, ProjectReply: &remoteWorkerProjectReply{}, Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011"}}
	claim.Job.Request.Reply, claim.Job.Request.Task = true, "Write the decision down"
	script := codexReply + `
in=$(printf '%s' "$prompt" | grep -o '/[^ ]*/hand-in' | head -n 1)
printf 'Smallest version first\nmade-up' > "$in/notes/decision.md"; printf 'Build the export' > "$in/tickets/export.md"
say done
`
	finished := p.run(script, claim)
	want := []string{"note/decision.md: Smallest version first\n[redacted]", "ticket/export.md: Build the export"}
	if got := handInFiles(finished.HandIn); finished.Status != restjobs.StatusSucceeded || !reflect.DeepEqual(got, want) {
		t.Errorf("finish = %+v, hand-in %q", finished, got)
	}
	if left, err := os.ReadDir(filepath.Join(p.base, "replies")); err != nil || len(left) > 0 {
		t.Errorf("the reply left %v, %v", left, err)
	}
	if finished := p.run(script+"exit 1\n", claim); finished.Status != restjobs.StatusFailed || finished.HandIn != nil {
		t.Errorf("a failed agent: %+v", finished)
	}
}

// An agent may also write its report on the success criteria into a note or a ticket. People never see it there. A run
// without criteria, and a file without a report, keep every byte.
func TestAgentCriteriaHandIn(t *testing.T) {
	const marker = "FACTORY-CRITERIA-ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const plain = "\x1b[31mRed\x1b[0m\r\nFACTORY-CRITERIA-short \r\n\n"
	const reported = "Paint it\n\na: done\n\x1b[32m" + marker + "\x1b[0m\n"
	const unmarked = "Paint it\n\n- `a`: not done: it is \x1b[32mwet\x1b[0m\n"
	left := map[string]string{"notes/plain.md": plain, "notes/result.md": reported, "tickets/next.md": unmarked, "tickets/plain.md": plain}
	for _, criteria := range []bool{true, false} {
		want := []string{"note/plain.md: " + plain, "note/result.md: " + reported, "ticket/next.md: " + unmarked, "ticket/plain.md: " + plain}
		prompt := ""
		if criteria {
			prompt = "\n\nSuccess criteria.\nopen a \"Dry\"\nReport.\n" + marker
			want[1], want[2] = "note/result.md: Paint it", "ticket/next.md: Paint it"
		}
		t.Run(fmt.Sprintf("run/criteria=%t", criteria), func(t *testing.T) {
			root, _, site := notebookTestFolder(t)
			claim := notesClaim(site, 1)
			claim.HandIn, claim.AgentPrompt = true, prompt
			finished := runNotesClaim(t, root, resolvedTempDir(t), claim, runnerFunc(func(task harness.Task) error {
				for name, text := range left {
					mustWrite(t, filepath.Join(task.HandInDir, name), text, 0o600)
				}
				return nil
			}))
			if got := handInFiles(finished.HandIn); finished.Status != restjobs.StatusSucceeded || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, hand-in %q, want %q", finished.Status, got, want)
			}
		})
		t.Run(fmt.Sprintf("mentioned/criteria=%t", criteria), func(t *testing.T) {
			p := newReplyProject(t)
			claim := remoteWorkerClaim{HandIn: true, AgentPrompt: prompt, ProjectReply: &remoteWorkerProjectReply{}, Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011"}}
			claim.Job.Request.Reply, claim.Job.Request.Task = true, "Write the decision down"
			script := codexReply + "in=$(printf '%s' \"$prompt\" | grep -o '/[^ ]*/hand-in' | head -n 1)\n"
			for name, text := range left {
				source := filepath.Join(t.TempDir(), "source")
				mustWrite(t, source, text, 0o600)
				script += "cat '" + source + "' > \"$in/" + name + "\"\n"
			}
			finished := p.run(script+"say done\n", claim)
			if got := handInFiles(finished.HandIn); finished.Status != restjobs.StatusSucceeded || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, hand-in %q, want %q", finished.Status, got, want)
			}
		})
	}
}

// Older helpers lose the hand-in when state is dropped; newer helpers return it separately.
func TestASandboxedAgentHandsIn(t *testing.T) {
	for _, scenario := range []string{"normal", "lost", "hand-in only"} {
		dropped := scenario != "normal"
		worktree, stateDir, outputDir := sandboxWorkspace(t)
		executor, _, _ := newTestSandboxExecutor(t, func(_ context.Context, _ sandbox.Job, _, out string) error {
			result := succeeded("hello")
			result.status.StateDropped = dropped
			if scenario != "lost" {
				result.state = map[string]string{"hand-in/notes/a.md": "Decision", "hand-in/.links/tickets/b.md": ""}
			}
			return result.write(t, out)
		})
		folder := prepareHandIn(remoteWorkerClaim{HandIn: true}, stateDir, true)
		if prompt := folder.prompt(false); !strings.Contains(prompt, sandbox.AgentHandInDir+"/notes/decision.md") || strings.Contains(prompt, stateDir) {
			t.Errorf("the prompt names another folder: %q", prompt)
		}
		task := harness.Task{WorkDir: worktree, StateDir: stateDir, HandInDir: folder.dir(), Prompt: "work", ReplyLimit: 1024}
		if _, _, err := testAgent(executor).runAttempt(t.Context(), sandboxTestJob, 1, task, nil, outputDir); err != nil {
			t.Fatal(err)
		}
		want := []string{"ticket/b.md: link", "note/a.md: Decision"}
		if scenario == "lost" {
			want = []string{"/hand-in: unreadable"}
		}
		if got := handInFiles(folder.read(plainText)); !reflect.DeepEqual(got, want) {
			t.Errorf("state dropped %v: %q, want %q", dropped, got, want)
		}
	}
}

// A Controller that went back to an older version during the run still gets the result, and the answer says what is missing.
func TestAHandInIsLeftOutForAnOlderController(t *testing.T) {
	var finishes []remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent remoteWorkerFinish
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		if finishes = append(finishes, sent); sent.HandIn != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	outcome := remoteWorkerFinish{Status: restjobs.StatusSucceeded, Evidence: remoteWorkerEvidence{Reply: strings.Repeat("é", restjobs.MaxTaskReplyBytes/2)}, HandIn: &restjobs.HandIn{Files: []restjobs.HandInFile{{Kind: restjobs.HandInNote, Name: "a.md", Text: "A"}}}}
	if err := retryRemoteFinish(t.Context(), client, notesClaim("site", 1).Attempt, outcome); err != nil || len(finishes) != 2 {
		t.Fatalf("%d finishes, %v", len(finishes), err)
	}
	if reply := finishes[1].Evidence.Reply; !strings.HasSuffix(reply, "\n\n"+handInLost) || len(reply) > restjobs.MaxTaskReplyBytes {
		t.Errorf("the reply of %d bytes ends %q", len(reply), reply[len(reply)-90:])
	}
}

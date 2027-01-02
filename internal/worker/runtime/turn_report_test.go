package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	finishedReport = `{"state":"finished","result":"The links work."}`
	askingReport   = `{"state":"needs_you","result":"The form works.","blocker":"No address.","tried":"Searched.","need":"Which address?","choices":[{"label":"Test","meaning":"Use test."},{"label":"Live","meaning":"Use live."}],"pick":1}`
)

// reportRunner leaves report in the hand-in folder and answers.
func reportRunner(t *testing.T, report, answer string) harness.Runner {
	return askAfter{&askRunner{reply: answer}, func(task harness.Task) {
		if !strings.Contains(task.Prompt, task.HandInDir+"/report.json") {
			t.Errorf("the agent was not told of the form: %q", task.Prompt)
		}
		if report != "" {
			mustWrite(t, task.HandInDir+"/report.json", report, 0o600)
		}
	}}
}

type askAfter struct {
	*askRunner
	before func(harness.Task)
}

func (r askAfter) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	r.before(task)
	return r.askRunner.Run(ctx, task)
}

func TestTurnReport(t *testing.T) {
	for name, tc := range map[string]struct {
		report, answer, state, question, reply string
	}{
		"finished":          {finishedReport, "Done.", "finished", "", "Done."},
		"asks":              {askingReport, "I am stuck.", "needs_you", "Which address?", "I am stuck."},
		"missing":           {"", "Done.", "", "", "Done."},
		"not in the form":   {`{"state":"finished"}`, "Done.", "", "", "Done."},
		"only in the words": {"", "Done. " + askingReport, "", "", "Done. " + askingReport},
		"ask line":          {finishedReport, askDateReply, "", "Which date should I use?", ""},
		"a secret":          {`{"state":"finished","result":"Key test-secret"}`, "Done.", "finished", "", "Done."},
	} {
		thread := newAskThread(t)
		thread.report = true
		finished := thread.run(reportRunner(t, tc.report, tc.answer))
		e, state, question := finished.Evidence, "", ""
		if e.Report != nil {
			state = e.Report.State
			if strings.Contains(e.Report.Result, "test-secret") {
				t.Errorf("%s: the report holds a secret: %q", name, e.Report.Result)
			}
		}
		if e.AwaitingAnswer != nil {
			question = e.AwaitingAnswer.Question
		}
		if finished.Status != restjobs.StatusSucceeded || finished.HandIn != nil || state != tc.state || question != tc.question || e.Reply != tc.reply {
			t.Errorf("%s: %s, report %+v, question %q, reply %q", name, finished.Status, e.Report, question, e.Reply)
		}
	}
}

// Stuck with changes: the changes are published and the question arrives. A failed check stays failed whatever the report says.
func TestTurnReportAndFacts(t *testing.T) {
	stuck := newAskThread(t)
	stuck.report = true
	runner := reportRunner(t, askingReport, "Half done.").(askAfter)
	runner.writes = "draft"
	if finished := stuck.run(runner); finished.Publication == nil || finished.Evidence.AwaitingAnswer == nil || len(finished.Evidence.Changes) != 1 {
		t.Errorf("stuck with changes: %+v", finished)
	}
	failed := newAskThread(t, []string{"false"})
	failed.report = true
	if finished := failed.run(reportRunner(t, finishedReport, "Done.")); finished.Status != restjobs.StatusFailed || finished.Evidence.Failure != restjobs.FailureChecks || finished.Evidence.Report == nil {
		t.Errorf("failed check: %+v", finished)
	}
	lost := newAskThread(t)
	lost.report = true
	broken := runnerFunc(func(task harness.Task) error {
		mustWrite(t, task.HandInDir+"/report.json", finishedReport, 0o600)
		return harness.ValidationError{Reason: harness.ReasonQuotaExhausted}
	})
	if finished := lost.run(broken); finished.Status != restjobs.StatusFailed || finished.Evidence.Report != nil {
		t.Errorf("failed agent: %+v", finished)
	}
}

// What the agent said before a later turn of the same run is not about that turn.
func TestTurnReportOfAnEarlierTurn(t *testing.T) {
	state := resolvedTempDir(t)
	folder := prepareHandIn(remoteWorkerClaim{HandInReport: true}, state, false)
	task := harness.Task{StateDir: state, HandInDir: folder.dir()}
	write := runnerFunc(func(harness.Task) error {
		mustWrite(t, folder.dir()+"/report.json", finishedReport, 0o600)
		return nil
	})
	if _, err := runTurn(t.Context(), write, task); err != nil || folder.turnReport(plainText) == nil {
		t.Fatalf("no report of the first turn: %v", err)
	}
	if _, err := runTurn(t.Context(), runnerFunc(func(harness.Task) error { return nil }), task); err != nil || folder.turnReport(plainText) != nil {
		t.Errorf("the second turn has the report of the first: %v", err)
	}
	outside := filepath.Join(resolvedTempDir(t), "secret.json")
	mustWrite(t, outside, finishedReport, 0o600)
	if err := os.Symlink(outside, folder.dir()+"/report.json"); err != nil {
		t.Fatal(err)
	}
	if folder.turnReport(plainText) != nil {
		t.Error("a link was read")
	}
}

// An agent that locks the folder, or all of its state, does not make its old question the one of the next turn.
func TestTurnReportOfAnEarlierTurnLocked(t *testing.T) {
	for name, tc := range map[string]struct {
		locked string
		mode   os.FileMode
		report bool
	}{"the hand-in folder": {"hand-in", 0o500, true}, "the state": {"", 0, false}, "the state, which still lists its names": {"", 0o400, false}} {
		state := resolvedTempDir(t)
		folder := prepareHandIn(remoteWorkerClaim{HandInReport: true}, state, false)
		locked := filepath.Join(state, tc.locked)
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		task := harness.Task{StateDir: state, HandInDir: folder.dir()}
		turn := func(report string) {
			t.Helper()
			if _, err := runTurn(t.Context(), runnerFunc(func(harness.Task) error {
				if err := os.Chmod(locked, 0o700); err != nil {
					return err
				}
				if report != "" {
					mustWrite(t, folder.dir()+"/report.json", report, 0o600)
				}
				return nil
			}), task); err != nil {
				t.Fatal(err)
			}
		}
		lock := func() {
			t.Helper()
			if err := os.Chmod(locked, tc.mode); err != nil {
				t.Fatal(err)
			}
		}
		turn(askingReport)
		lock()
		turn("")
		if got := folder.turnReport(plainText); got != nil {
			t.Errorf("%s: the second turn has the report of the first: %+v", name, got)
		}
		turn(askingReport)
		lock()
		turn(finishedReport)
		if got := folder.turnReport(plainText); (got != nil) != tc.report {
			t.Errorf("%s: report of the third turn: %+v", name, got)
		}
	}
}

// The report's name is no way for a file that is not Markdown to become a note or a ticket.
func TestTurnReportIsNoNoteOrTicket(t *testing.T) {
	folder := prepareHandIn(remoteWorkerClaim{HandIn: true, HandInReport: true}, resolvedTempDir(t), false)
	for _, name := range []string{"report.json", "notes/report.json", "tickets/report.json"} {
		mustWrite(t, folder.dir()+"/"+name, finishedReport, 0o600)
	}
	left := folder.read(plainText)
	if left == nil || len(left.Files) != 2 || folder.turnReport(plainText) == nil {
		t.Fatalf("hand-in %+v", left)
	}
	for _, file := range left.Files {
		if file.Refused != restjobs.HandInMisplaced || file.Text != "" {
			t.Errorf("%+v", file)
		}
	}
}

func TestTurnReportPrompt(t *testing.T) {
	plain := prepareHandIn(remoteWorkerClaim{HandInReport: true}, resolvedTempDir(t), false).prompt(false)
	for _, words := range []string{"`state`", "`finished`", "`partial`", "`needs_you`", "`result` (240)", "`left` (160)", "`details` (4000)", "`blocker` (160)", "`tried` (160)", "`need` (120", "`steps` (240)", "`choices` (2 to 5", "`pick`", "cannot find something that the work needs, name it in `left` or ask"} {
		if !strings.Contains(plain, words) {
			t.Errorf("the instructions miss %q", words)
		}
	}
	if strings.Contains(plain, "evidence/") || len(plain) > 1800 {
		t.Errorf("%d bytes: %s", len(plain), plain)
	}
	check := prepareHandIn(remoteWorkerClaim{HandInReport: true, Review: &restjobs.StepReview{}}, resolvedTempDir(t), false).prompt(false)
	if !strings.Contains(check, "before you can check") {
		t.Errorf("a check: %s", check)
	}
	reply := remoteWorkerClaim{HandInReport: true}
	reply.Job.Request.Reply = true
	if prepareHandIn(reply, resolvedTempDir(t), false) != nil || prepareHandIn(remoteWorkerClaim{}, resolvedTempDir(t), false) != nil {
		t.Error("a reply, or a claim of an older Controller, asks for a report")
	}
}

// A check can ask the person, with and without the sandbox.
func TestTurnReportOfACheck(t *testing.T) {
	for _, mode := range []string{"host", "sandbox"} {
		p, say := newReplyProject(t), codexReply
		if mode == "sandbox" {
			p.inSandbox()
			say = claudeReply
		}
		claim := stepClaim(2, &restjobs.StepReview{})
		claim.PriorWork, claim.HandInReport = new(false), true
		script := say + `in=$(printf '%s' "$prompt" | grep -o '/[^ ]*/hand-in' | head -n 1)
[ -d "$in" ] || in="$PWD/../job/state/hand-in"
printf '%s' '` + askingReport + `' > "$in/report.json"
say stuck
`
		finished := p.run(script, claim)
		if e := finished.Evidence; finished.Status != restjobs.StatusSucceeded || e.Report == nil || e.Report.Pick != 1 || e.AwaitingAnswer == nil || e.AwaitingAnswer.Question != "Which address?" {
			t.Errorf("%s: %s %+v", mode, finished.Status, e)
		}
	}
}

// A Controller that went back to an older version during the run still gets the result and the question.
func TestTurnReportForAnOlderController(t *testing.T) {
	var finishes []remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent remoteWorkerFinish
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
		}
		if finishes = append(finishes, sent); sent.Evidence.Report != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"status":"finished"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	outcome := remoteWorkerFinish{Status: restjobs.StatusSucceeded, Evidence: remoteWorkerEvidence{Reply: "Stuck", AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which?"}, Report: &restjobs.AgentReport{State: "needs_you"}}}
	if err := retryRemoteFinish(t.Context(), client, notesClaim("site", 1).Attempt, outcome); err != nil || len(finishes) != 2 {
		t.Fatalf("%d finishes, %v", len(finishes), err)
	}
	if e := finishes[1].Evidence; e.Reply != "Stuck" || e.AwaitingAnswer == nil {
		t.Errorf("finish = %+v", e)
	}
}

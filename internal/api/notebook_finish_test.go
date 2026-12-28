package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestKeepFinishesTicketMemory(t *testing.T) {
	testKeepFinishesTicket(t, func(t *testing.T) approvalStore { return newTestManager(t, managerConfig(4, 64, 8)) })
}

func TestKeepFinishesTicketSQLite(t *testing.T) {
	testKeepFinishesTicket(t, func(t *testing.T) approvalStore {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "keep.db"), managerConfig(4, 64, 8))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.CloseStore() })
		return store
	})
}

func TestPostgresKeepFinishesTicket(t *testing.T) {
	testKeepFinishesTicket(t, func(t *testing.T) approvalStore {
		store, _ := newPostgresRemoteWorkerHTTPFixture(t)
		return store
	})
}

// keepBench is one ticket on the notebook "plan" with a Worker that remembers what was kept, restored and discarded.
type keepBench struct {
	t      *testing.T
	h      *Handler
	store  approvalStore
	ticket string

	mu      sync.Mutex
	settled map[string]string
	// slow is a result the Worker does not answer about, and mute stops its list of what waits.
	slow string
	mute bool
	// renamed is what the Worker says of the files when it keeps a result, or kept it before, and restored when it puts them back.
	renamed, restored string
	// changes are the changed files of each run, and listed is the list of pages, both when set.
	changes []restjobs.ChangedFile
	listed  string
}

var keepAdmin = restserver.Principal{ID: "admin", Role: "operator"}

func newKeepBench(t *testing.T, store approvalStore) *keepBench {
	b := &keepBench{t: t, h: newTestHandler(t, store, nil), store: store, settled: map[string]string{}}
	b.h.config.DashboardOperatorID = "admin"
	b.h.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Plan"}}})
	notebookWorkerSync(b.h)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			for _, call := range notebookWorkerSync(b.h).Ops {
				if result, ok := b.answer(call); ok {
					notebookWorkerSync(b.h, result)
				}
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-stopped })
	return b
}

func (b *keepBench) answer(call notebookOpDeliver) (notebookResultDTO, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var args struct {
		ShortID string `json:"short_id"`
		Choice  string `json:"choice"`
	}
	_ = json.Unmarshal(call.Args, &args)
	if b.slow != "" && args.ShortID == b.slow || b.mute && call.Kind == "working" {
		return notebookResultDTO{}, false
	}
	result := notebookResultDTO{ID: call.ID, OK: true, Message: "Done.", Data: json.RawMessage(`{"ok":true}`)}
	refuse := func(code string) {
		result.OK, result.Code = false, code
	}
	switch state := b.settled[args.ShortID]; call.Kind {
	case "working":
		waiting := []string{}
		for id, state := range b.settled {
			if state == "waiting" {
				waiting = append(waiting, id)
			}
		}
		result.Data, _ = json.Marshal(map[string][]string{"short_ids": waiting})
	case "keep", "keep_supported", "choose":
		if state != "waiting" {
			refuse("result_" + state)
			if state == "kept" && call.Kind != "choose" && b.renamed != "" {
				result.Data = json.RawMessage(b.renamed)
			}
		} else if args.Choice == "mine" {
			b.settled[args.ShortID] = "handled"
		} else {
			b.settled[args.ShortID] = "kept"
			if b.renamed != "" {
				result.Data = json.RawMessage(b.renamed)
			}
		}
	case "list_pages":
		if b.listed != "" {
			result.Data = json.RawMessage(b.listed)
		}
	case "restore_before":
		if state != "kept" {
			refuse("result_" + state)
		} else {
			b.settled[args.ShortID] = "restored"
			if b.restored != "" {
				result.Data = json.RawMessage(b.restored)
			}
		}
	case "discard":
		b.settled[args.ShortID] = "discarded"
	}
	return result, true
}

// run adds a run for person to the ticket, or starts the ticket.
func (b *keepBench) run(person, task string) string {
	b.t.Helper()
	request := restjobs.Request{Repository: "plan", Task: task}
	if b.ticket == "" {
		created, _, err := b.store.AdmitThreadAs("first", person, request)
		if err != nil {
			b.t.Fatal(err)
		}
		b.ticket = created.Thread.ID
		return created.Jobs[0].ID
	}
	_, job, _, err := b.store.AdmitThreadJobAs(b.ticket, request.Task, person, request)
	if err != nil {
		b.t.Fatal(err)
	}
	return job.ID
}

// finish ends the next queued run. A run that succeeds leaves changes that wait.
func (b *keepBench) finish(status restjobs.Status) {
	b.t.Helper()
	claim, err := b.store.ClaimNextAttempt()
	if err != nil {
		b.t.Fatal(err)
	}
	if status == restjobs.StatusSucceeded {
		changes := b.changes
		if changes == nil {
			changes = []restjobs.ChangedFile{{Path: "pages/plan.md", Added: 1}}
		}
		if err := b.store.RecordVerificationEvidenceForAttempt(claim.Attempt, restjobs.VerificationEvidence{
			Changes: changes, Limitations: []string{restjobs.LimitationNotebookChecksSkipped},
		}); err != nil {
			b.t.Fatal(err)
		}
		b.mu.Lock()
		b.settled[claim.Job.ID[:8]] = "waiting"
		b.mu.Unlock()
	}
	if err := b.store.FinishAttempt(claim.Attempt, status); err != nil {
		b.t.Fatal(err)
	}
}

func (b *keepBench) result(person, task string) string {
	b.t.Helper()
	id := b.run(person, task)
	b.finish(restjobs.StatusSucceeded)
	return id
}

func (b *keepBench) press(person restserver.Principal, job, action, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/folder/notebooks/plan/results/"+job+"/"+action, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", person.ID+action+job+body)
	w := httptest.NewRecorder()
	if person.Role == "operator" {
		b.h.ServeAsDashboardOperator(w, r)
	} else {
		b.h.ServeAsDashboardSubmitter(w, r, person)
	}
	return w
}

func (b *keepBench) must(person restserver.Principal, job, action, body string, code int) {
	b.t.Helper()
	if w := b.press(person, job, action, body); w.Code != code {
		b.t.Fatalf("%s %s: %d %s, want %d", person.ID, action, w.Code, w.Body, code)
	}
}

// expect checks the state of the ticket, and who finished it.
func (b *keepBench) expect(state restjobs.ThreadState, by string) {
	b.t.Helper()
	thread, err := b.store.GetThread(b.ticket)
	if err != nil {
		b.t.Fatal(err)
	}
	if got := restjobs.DeriveThreadState(restjobs.SummarizeThread(thread)); got != state || thread.Thread.CompletedBy != by {
		b.t.Fatalf("ticket is %s, finished by %q; want %s by %q", got, thread.Thread.CompletedBy, state, by)
	}
}

func (b *keepBench) workingOn(person restserver.Principal) workingResponse {
	b.t.Helper()
	w := teammateGet(b.t, b.h, "/v1/folder/notebooks/working", person)
	var body workingResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		b.t.Fatalf("working on: %d %s", w.Code, w.Body)
	}
	return body
}

type planDuringRestore struct {
	notebookBackend
	start func()
}

func (b planDuringRestore) callNotebook(ctx context.Context, kind, name string, args any) (json.RawMessage, error) {
	if kind == "restore_before" {
		b.start()
	}
	return b.notebookBackend.callNotebook(ctx, kind, name, args)
}

// lostFinish is a store that cannot finish a ticket once.
type lostFinish struct {
	approvalStore
	lost *bool
}

func (s lostFinish) FinishKeptThreadAs(id, principalID string, operator bool, latestID, keptID string) (restjobs.ThreadSnapshot, error) {
	if !*s.lost {
		*s.lost = true
		return restjobs.ThreadSnapshot{}, errors.New("store unavailable")
	}
	return s.approvalStore.FinishKeptThreadAs(id, principalID, operator, latestID, keptID)
}

func testKeepFinishesTicket(t *testing.T, open func(*testing.T) approvalStore) {
	const review, done, failed = restjobs.ThreadStateReview, restjobs.ThreadStateDone, restjobs.ThreadStateFailed
	scenario := func(name string, check func(*testing.T, *keepBench)) {
		t.Run(name, func(t *testing.T) { check(t, newKeepBench(t, open(t))) })
	}
	for name, press := range map[string][2]string{
		"all":     {"keep", ""},
		"rest":    {"keep", `{"skip_pages_with_problems":true}`},
		"factory": {"choose", `{"choice":"factory"}`},
		"both":    {"choose", `{"choice":"both"}`},
	} {
		scenario("keep "+name+" and undo", func(t *testing.T, b *keepBench) {
			job := b.result("alice", "Plan the week")
			if rows := b.workingOn(alice).HandOffs; len(rows) != 1 {
				t.Fatalf("before: %+v", rows)
			}
			b.must(alice, job, press[0], press[1], 200)
			b.expect(done, "alice")
			if body := b.workingOn(alice); len(body.HandOffs) != 0 || body.Counts.ReadyToReview != 0 || body.Counts.Finished != 1 {
				t.Fatalf("after: %+v", body)
			}
			b.must(alice, job, "restore-before", "", 200)
			b.expect(review, "")
			b.must(alice, job, "keep", "", 409)
			b.expect(review, "")
		})
	}
	scenario("restore cannot reopen a second plan", func(t *testing.T, b *keepBench) {
		goal, err := b.store.(restjobs.GoalStore).CreateGoal("alice", restjobs.GoalInput{Repository: "plan", Name: "Week"})
		if err != nil {
			t.Fatal(err)
		}
		plan := restjobs.Ticket{Task: "Plan the week", Repository: "plan", PlanGoal: goal.ID}
		first, _, err := b.store.CreateTicketAs("original", "alice", plan)
		if err != nil {
			t.Fatal(err)
		}
		b.ticket = first.Thread.ID
		job := b.result("alice", "Write it")
		b.must(alice, job, "keep", "", 200)
		other, _, err := b.store.CreateTicketAs("replacement", "alice", plan)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.store.ReopenKeptThreadAs(b.ticket, "alice", false, job); !errors.Is(err, restjobs.ErrPlanRunning) {
			t.Fatalf("reopen: %v", err)
		}
		if w := b.press(alice, job, "restore-before", ""); w.Code != 409 || !strings.Contains(w.Body.String(), "plan_running") {
			t.Fatal(w.Code, w.Body)
		}
		b.expect(done, "alice")
		if _, err := b.store.CompleteThreadAs(other.Thread.ID, "alice", false); err != nil {
			t.Fatal(err)
		}
		b.must(alice, job, "restore-before", "", 200)
		b.expect(review, "")
	})
	scenario("plan starts during restore", func(t *testing.T, b *keepBench) {
		goals := b.store.(restjobs.GoalStore)
		goal, err := goals.CreateGoal("alice", restjobs.GoalInput{Repository: "plan", Name: "Week"})
		if err != nil {
			t.Fatal(err)
		}
		start := func(key string) string {
			ticket, _, err := b.store.CreateTicketAs(key, "alice", restjobs.Ticket{Task: "Plan the week", Repository: "plan", PlanGoal: goal.ID})
			if err != nil {
				t.Fatal(err)
			}
			return ticket.Thread.ID
		}
		b.ticket = start("original")
		job := b.result("alice", "Write it")
		b.must(alice, job, "keep", "", 200)
		var replacement string
		b.h.backend = planDuringRestore{b.h.backend, func() { replacement = start("replacement") }}
		b.restored = `{"done":true,"renamed":[]}`
		w := b.press(alice, job, "restore-before", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"done":true`) || !strings.Contains(w.Body.String(), `"ticket_reopened":false`) || !strings.Contains(w.Body.String(), `"renamed":[]`) {
			t.Fatal(w.Code, w.Body)
		}
		b.expect(done, "alice")
		if open, err := goals.OpenPlan(goal.ID); err != nil || open != replacement || open == "" {
			t.Fatal(open, err)
		}
	})
	scenario("discard and keep mine leave the ticket", func(t *testing.T, b *keepBench) {
		b.must(alice, b.result("alice", "One"), "choose", `{"choice":"mine"}`, 200)
		b.expect(review, "")
		b.must(alice, b.result("alice", "Two"), "discard", "", 200)
		b.expect(review, "")
	})
	scenario("the same keep again", func(t *testing.T, b *keepBench) {
		job := b.result("alice", "Plan")
		b.must(alice, job, "keep", "", 200)
		before, _ := b.store.GetThread(b.ticket)
		b.must(keepAdmin, job, "keep", "", 409)
		b.expect(done, "alice")
		if after, _ := b.store.GetThread(b.ticket); !after.Thread.CompletedAt.Equal(*before.Thread.CompletedAt) {
			t.Fatal("a second Keep changed when the ticket finished")
		}
	})
	scenario("two people at once", func(t *testing.T, b *keepBench) {
		job := b.result("alice", "Plan")
		people := []restserver.Principal{alice, keepAdmin}
		codes := make([]int, len(people))
		var group sync.WaitGroup
		for i, person := range people {
			group.Go(func() { codes[i] = b.press(person, job, "keep", "").Code })
		}
		group.Wait()
		switch {
		case codes[0] == 200 && codes[1] == 409:
			b.expect(done, "alice")
		case codes[0] == 409 && codes[1] == 200:
			b.expect(done, "admin")
		default:
			t.Fatalf("answers %v, want one success", codes)
		}
	})
	scenario("a run still going, then again", func(t *testing.T, b *keepBench) {
		job := b.result("alice", "Plan")
		b.run("alice", "Add Friday")
		b.must(alice, job, "keep", "", 200)
		b.expect(restjobs.ThreadStateQueued, "")
		b.finish(restjobs.StatusFailed)
		b.expect(failed, "")
		b.must(alice, job, "keep", "", 409)
		b.expect(done, "alice")
	})
	scenario("undo after a close by hand", func(t *testing.T, b *keepBench) {
		job := b.result("alice", "Plan")
		b.run("alice", "Add Friday")
		b.must(alice, job, "keep", "", 200)
		b.finish(restjobs.StatusFailed)
		if _, err := b.store.CompleteThreadAs(b.ticket, "alice", false); err != nil {
			t.Fatal(err)
		}
		b.must(alice, job, "restore-before", "", 200)
		b.expect(done, "alice")
	})
	scenario("a later result still waits", func(t *testing.T, b *keepBench) {
		first := b.result("alice", "Plan")
		second := b.result("alice", "Add Friday")
		b.must(alice, first, "keep", "", 200)
		b.expect(review, "")
		b.must(alice, second, "keep", "", 200)
		b.expect(done, "alice")
	})
	scenario("a follow-up holds the earlier result", func(t *testing.T, b *keepBench) {
		b.result("alice", "Plan the week\nwith details")
		second := b.result("alice", "Add Friday")
		for _, row := range b.workingOn(alice).HandOffs {
			if row.Request != "Plan the week" {
				t.Fatalf("row is named %q, want the ticket's title", row.Request)
			}
		}
		b.must(alice, second, "keep", "", 200)
		b.expect(done, "alice")
		if rows := b.workingOn(alice).HandOffs; len(rows) != 0 {
			t.Fatalf("still working on %+v", rows)
		}
		b.must(alice, second, "restore-before", "", 200)
		b.expect(review, "")
	})
	scenario("the store loses the finish", func(t *testing.T, b *keepBench) {
		b.h.manager = lostFinish{b.store, new(bool)}
		job := b.result("alice", "Plan")
		b.must(alice, job, "keep", "", 200)
		b.expect(review, "")
		b.must(alice, job, "keep", "", 409)
		b.expect(done, "alice")
	})
	scenario("the store loses the finish of a choice", func(t *testing.T, b *keepBench) {
		b.h.manager = lostFinish{b.store, new(bool)}
		job := b.result("alice", "Plan")
		b.must(alice, job, "choose", `{"choice":"both"}`, 200)
		b.expect(review, "")
		b.must(alice, job, "choose", `{"choice":"both"}`, 200)
		b.expect(done, "alice")
		b.must(alice, job, "restore-before", "", 200)
		b.must(alice, job, "choose", `{"choice":"both"}`, 200)
		b.expect(review, "")
	})
	scenario("the pages went back before a choice is sent again", func(t *testing.T, b *keepBench) {
		b.h.manager = lostFinish{b.store, new(bool)}
		job := b.result("alice", "Plan")
		b.must(alice, job, "choose", `{"choice":"factory"}`, 200)
		b.must(alice, job, "restore-before", "", 200)
		b.must(alice, job, "choose", `{"choice":"factory"}`, 200)
		b.expect(review, "")
	})
	combine := func(b *keepBench, person, original string) string {
		b.t.Helper()
		job, _, err := b.store.AdmitAs("combine", person, restjobs.Request{Repository: "plan", Task: notebookCombineTask, Combine: &restjobs.Combine{Result: original, Original: original, Request: "Plan"}})
		if err != nil {
			b.t.Fatal(err)
		}
		return job.ID
	}
	scenario("a combined result", func(t *testing.T, b *keepBench) {
		original := b.result("alice", "Plan")
		combined := combine(b, "alice", original)
		b.finish(restjobs.StatusSucceeded)
		b.must(alice, combined, "keep", "", 200)
		b.expect(done, "alice")
		b.must(alice, combined, "restore-before", "", 200)
		b.expect(review, "")
	})
	scenario("a combine still going", func(t *testing.T, b *keepBench) {
		original := b.result("alice", "Plan")
		combine(b, "alice", original)
		b.must(alice, original, "keep", "", 200)
		b.expect(review, "")
	})
	scenario("an agent still answers a comment", func(t *testing.T, b *keepBench) {
		job := b.result("alice", "Plan")
		if _, err := b.store.AddComment(t.Context(), restjobs.Comment{ThreadID: b.ticket, Key: "ask", Author: "bob", Body: "@codex",
			Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "codex"}}},
			Reply:     &restjobs.ReplyPolicy{Repository: "plan", ReadyAgents: []string{"codex"}}}); err != nil {
			t.Fatal(err)
		}
		if replies, err := b.store.ThreadReplies(t.Context(), b.ticket); err != nil || len(replies) != 1 {
			t.Fatalf("replies %+v, %v; want one", replies, err)
		}
		b.must(alice, job, "keep", "", 200)
		b.expect(review, "")
	})
	scenario("someone who no longer holds the ticket", func(t *testing.T, b *keepBench) {
		original := b.result("alice", "Plan")
		assign := func(owner string) {
			if _, err := b.store.AssignThreadOwnerAs(b.ticket, "alice", false, owner); err != nil {
				t.Fatal(err)
			}
		}
		assign("bob")
		combined := combine(b, "bob", original)
		b.finish(restjobs.StatusSucceeded)
		assign("carol")
		b.must(bob, combined, "keep", "", 200)
		b.expect(review, "")
		b.must(keepAdmin, combined, "keep", "", 409)
		b.expect(done, "admin")
		b.must(bob, combined, "restore-before", "", 200)
		b.expect(done, "admin")
	})
}

// A Worker that is slow about one result holds up nobody else, and tells a second person at the same result.
func TestSlowKeepHoldsUpOnlyItsOwnResult(t *testing.T) {
	saved := notebookWaitTimeout
	t.Cleanup(func() { notebookWaitTimeout = saved })
	notebookWaitTimeout = time.Second
	b := newKeepBench(t, newTestManager(t, managerConfig(4, 64, 8)))
	slow := b.result("alice", "Slow")
	other, _, err := b.store.AdmitThreadAs("other", "alice", restjobs.Request{Repository: "plan", Task: "Quick"})
	if err != nil {
		t.Fatal(err)
	}
	b.ticket = other.Thread.ID
	b.finish(restjobs.StatusSucceeded)
	b.mu.Lock()
	b.slow = slow[:8]
	b.mu.Unlock()

	first := make(chan int, 1)
	go func() { first <- b.press(alice, slow, "keep", "").Code }()
	for held := false; !held; time.Sleep(time.Millisecond) {
		_, held = b.h.settling.Load(slow)
	}
	b.must(alice, other.Jobs[0].ID, "keep", "", 200)
	b.expect(restjobs.ThreadStateDone, "alice")
	select {
	case code := <-first:
		t.Fatalf("the slow Keep already answered %d", code)
	default:
	}
	gone, leave := context.WithCancel(context.Background())
	leave()
	r := httptest.NewRequestWithContext(gone, http.MethodPost, "/", nil)
	if unlock, ok := b.h.lockResult(httptest.NewRecorder(), r, slow); ok {
		unlock()
		t.Fatal("a person who left took the result")
	}
	if code := <-first; code != http.StatusGatewayTimeout {
		t.Fatalf("slow Keep: %d", code)
	}

	unlock, ok := b.h.lockResult(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil), slow)
	if !ok {
		t.Fatal("the result is still held")
	}
	defer unlock()
	notebookWaitTimeout = 20 * time.Millisecond
	if w := b.press(keepAdmin, slow, "keep", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "notebook_busy") {
		t.Fatalf("second person: %d %s", w.Code, w.Body)
	}
}

// When the Worker does not say whether a later result waits, the ticket stays open and Keep can finish it later.
func TestKeepWithoutAnswerAboutTheRest(t *testing.T) {
	saved := notebookWaitTimeout
	t.Cleanup(func() { notebookWaitTimeout = saved })
	b := newKeepBench(t, newTestManager(t, managerConfig(4, 64, 8)))
	first := b.result("alice", "Plan")
	b.must(alice, b.result("alice", "Add Friday"), "discard", "", 200)
	b.mu.Lock()
	b.mute = true
	b.mu.Unlock()
	notebookWaitTimeout = 200 * time.Millisecond
	b.must(alice, first, "keep", "", 200)
	b.expect(restjobs.ThreadStateReview, "")
	b.mu.Lock()
	b.mute = false
	b.mu.Unlock()
	notebookWaitTimeout = saved
	b.must(alice, first, "keep", "", 409)
	b.expect(restjobs.ThreadStateDone, "alice")
}

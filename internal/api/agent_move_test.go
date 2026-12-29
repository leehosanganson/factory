package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func (f *harnessFixture) move(status int, agent, worker, setup string, revision int) {
	f.t.Helper()
	f.admin(status, "move", map[string]any{"agent": agent, "worker": worker, "harness": setup, "revision": revision})
}

func TestPostgresMoveWhileRunningAndQueued(t *testing.T) {
	store, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "agents.json")
	h.config.DashboardOperatorID = "admin"
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	f := &harnessFixture{t: t, h: h}
	w := f.join("one", "boot", map[string]string{"claude": "passed", "pi": "passed"})
	w.moves, w.makes = true, true
	w.keys = []string{"anthropic"}
	w.report()
	id := f.create("Writer", w.id, "claude")
	rounds(2, w)
	h.harness.keys = map[string]modelKey{"anthropic": {value: testModelKey}}
	schedule, _, err := store.CreateSchedule("alice", "notes", restjobs.ScheduleInput{Cron: "0 9 * * 1", Repository: "widget", Task: "Write notes", Assignee: &restjobs.ScheduleAssignee{Kind: "agent", Agent: id}})
	if err != nil {
		t.Fatal(err)
	}
	ticket, _, err := store.AdmitSessionThreadAs("first", "alice", restjobs.Request{Repository: "widget", Task: "First request", Agent: id})
	if err != nil {
		t.Fatal(err)
	}
	var history string
	claim := func(key, setup string) postgresHTTPWorkerClaim {
		t.Helper()
		body := fmt.Sprintf(`{"claim_id":%q,"worker_id":"one","boot_id":"boot","repositories":["widget"],"thread_sessions":true,"sandboxed":true,"ready_agents":[%q]}`, key, id)
		req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
		req.Header.Set("Factory-Agent-Sessions", "1")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		var result struct {
			postgresHTTPWorkerClaim
			Harness WorkerHarnessReply
			History string `json:"ticket_history"`
		}
		if setup == "" && response.Code == 204 {
			return result.postgresHTTPWorkerClaim
		}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Harness.Agent != id || result.Harness.Harness != setup {
			t.Fatalf("%s claim %d, setup %q", key, response.Code, result.Harness.Harness)
		}
		if (result.Harness.APIKey == testModelKey) != (setup == "claude") {
			t.Errorf("%s: wrong key for %s", key, setup)
		}
		history = result.History
		if key == "next" && (!strings.Contains(result.History, "First request") || !strings.Contains(result.History, "First result") || !strings.Contains(result.History, "Which colour?") || strings.Count(response.Body.String(), "@Writer use the palette") != 1) {
			t.Fatalf("history: %s", result.History)
		}
		return result.postgresHTTPWorkerClaim
	}
	if _, err := store.AddComment(t.Context(), restjobs.Comment{ThreadID: ticket.Thread.ID, Author: "bob", Key: "old", Body: "Bob's earlier note", NoStart: true}); err != nil {
		t.Fatal(err)
	}
	first := claim("running", "claude")
	if _, err := store.RunScheduleNow(schedule.ID, "alice", false); err != nil {
		t.Fatal(err)
	}
	f.move(200, id, w.id, "pi", 1)
	claim("running", "claude")
	claim("waiting", "")
	finish := strings.Replace(postgresHTTPFinishBody(first), `"checks":[]`, `"checks":[],"reply":"First result","awaiting_answer":{"question":"Which colour?"}`, 1)
	if got := remoteRequest(h, "/v1/worker/attempts/"+first.Job.ID+"/finish", finish, remoteTestSecret); got.Code != 204 && got.Code != 200 {
		t.Fatal(got.Code)
	}
	rounds(2, w)
	scheduled := claim("scheduled", "pi")
	if scheduled.Job.ID == first.Job.ID {
		t.Fatal("schedule lost its assignee")
	}
	choices := h.mentionDirectory(httptest.NewRequest("GET", "/", nil), ticket, &restjobs.ReplyPolicy{})
	entry, err := store.AddComment(t.Context(), restjobs.Comment{ThreadID: ticket.Thread.ID, Author: "alice", Key: "mention", Body: "@Writer use the palette", RecordOnly: true, Directory: choices})
	if err != nil || len(entry.Mentions) != 1 || entry.Mentions[0].ID != id {
		t.Fatalf("mention not resolved: %v", err)
	}
	if _, _, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, "again", "alice", restjobs.Request{Repository: "widget", Task: "Use blue", Agent: id}); err != nil {
		t.Fatal(err)
	}
	next := claim("next", "pi")
	t.Run("retry excludes new comments", func(t *testing.T) {
		before := history
		if _, err := store.AddComment(t.Context(), restjobs.Comment{ThreadID: ticket.Thread.ID, Author: "alice", Key: "late", Body: "later note", NoStart: true}); err != nil {
			t.Fatal(err)
		}
		claim("next", "pi")
		if history != before {
			t.Error("claim picked up a later note")
		}
	})
	t.Run("retry removes closed comments", func(t *testing.T) {
		if !strings.Contains(history, "Bob's earlier note") {
			t.Fatal("missing earlier note")
		}
		if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice"}, ChangedBy: "admin"}); err != nil {
			t.Fatal(err)
		}
		claim("next", "pi")
		if strings.Contains(history, "Bob's earlier note") {
			t.Error("retry disclosed a closed comment")
		}
	})
	failed := strings.NewReplacer("succeeded", "failed", `"checks":[]`, `"checks":[],"failure":"workspace"`).Replace(postgresHTTPFinishBody(next))
	if got := remoteRequest(h, "/v1/worker/attempts/"+next.Job.ID+"/finish", failed, remoteTestSecret); got.Code != 204 && got.Code != 200 {
		t.Fatal(got.Code)
	}
	if _, _, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, "third", "alice", restjobs.Request{Repository: "widget", Task: "Continue", Agent: id}); err != nil {
		t.Fatal(err)
	}
	rounds(3, w)
	claim("resume", "pi")
	t.Run("failed workspace did not start a session", func(t *testing.T) {
		if !strings.Contains(history, "First result") || strings.Contains(history, "Bob's earlier note") {
			t.Error("wrong history after failed start")
		}
	})
	if got := remoteRequest(h, "/v1/worker/attempts/"+scheduled.Job.ID+"/finish", postgresHTTPFinishBody(scheduled), remoteTestSecret); got.Code != 204 && got.Code != 200 {
		t.Fatal(got.Code)
	}
	after, err := store.RunScheduleNow(schedule.ID, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := claim("after", "pi"); got.Job.ID != after.JobID {
		t.Fatal("wrong job after the move")
	}
}

func TestPostgresMovedAgentUnsharedProject(t *testing.T) {
	store, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.People = []Person{{ID: "alice", Role: "submitter", Enabled: true}}
	ticket, _, err := store.AdmitSessionThreadAs("one", "alice", restjobs.Request{Repository: "private", Task: "Private request"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(ticket.Jobs[0].ID); err != nil {
		t.Fatal(err)
	}
	_, _, _, err = store.AdmitThreadJobAs(ticket.Thread.ID, "two", "alice", restjobs.Request{Repository: "widget", Task: "Public request"})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := h.backgroundViewer("alice", h.accessReader()).OwnThread(ticket.Thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	claim := restjobs.AttemptClaim{ThreadID: ticket.Thread.ID, ThreadPosition: 2, Job: thread.Jobs[1]}
	history, err := h.movedAgentHistory(t.Context(), claim)
	if err != nil || history != "" {
		t.Fatalf("unshared ticket history %q: %v", history, err)
	}
	if err := store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		group, err := tx.Create(ctx, "Home", "")
		if err != nil {
			return err
		}
		if err := tx.PlaceFolder(ctx, "private", group, false); err != nil {
			return err
		}
		return tx.PlaceFolder(ctx, "widget", group, false)
	}); err != nil {
		t.Fatal(err)
	}
	if history, err := h.movedAgentHistory(t.Context(), claim); err != nil || !strings.Contains(history, "Private request") {
		t.Fatalf("shared history %q: %v", history, err)
	}
	if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "private", Limited: true, Members: []string{"alice"}, KnownAliases: []string{"private", "widget"}, ChangedBy: "admin"}); err != nil {
		t.Fatal(err)
	}
	if history, err := h.movedAgentHistory(t.Context(), claim); err != nil || history != "" {
		t.Fatalf("restricted history %q: %v", history, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if history, err := h.movedAgentHistory(ctx, claim); err == nil || history != "" {
		t.Fatal("failed access read must not return history")
	}
}

func TestMovedAgentDowngradedWorker(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed", "pi": "passed"})
	w.moves = true
	w.report()
	id := f.create("Writer", w.id, "claude")
	f.move(200, id, w.id, "pi", 1)
	rounds(2, w)
	w.moves = false
	w.report()
	w.wantOffered()
	if view := f.h.agentViewLocked(id); view.Ready || view.Settings.FailureReason != "update_worker" {
		t.Error("missing Worker update reason")
	}
	w.moves = true
	rounds(3, w)
	w.wantOffered(id)
}

func TestMovedAgentLongHistory(t *testing.T) {
	entries := []restjobs.ThreadEntry{
		{Kind: "request", Author: "alice", Body: "Title\nDescription"},
		{Kind: "comment", Author: "bob", Body: strings.Repeat("界", 400000)},
		{Kind: "comment", AuthorName: "Jill", Body: "latest"},
	}
	history := ticketHistory(entries, "current")
	for _, part := range []string{"alice", "Title", "Description", "Older comments omitted", "Jill", "latest"} {
		if !strings.Contains(history, part) {
			t.Errorf("missing %s", part)
		}
	}
}

func TestMovedAgentSeesQuestionAndPausedWork(t *testing.T) {
	snapshot := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{
		{ID: "a", Submitter: "alice", Request: restjobs.Request{Task: "Paint the door"}, Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which colour?"}}},
		{ID: "b", Submitter: "alice", Request: restjobs.Request{Task: "Use blue"}, Status: restjobs.StatusCanceled},
	}}
	history := ticketHistory(timeline(snapshot, nil, nil, "alice"), "c")
	for _, part := range []string{"Paint the door", "Which colour?", "Use blue", "stopped", "alice"} {
		if !strings.Contains(history, part) {
			t.Fatalf("missing %s: %s", part, history)
		}
	}
}

func TestMoveAcrossWorkersAndRestartBeforeCheck(t *testing.T) {
	f, a := agentMaker(t, map[string]string{"claude": "passed"})
	b := f.join("worker-b", "boot-b", map[string]string{"pi": "passed"})
	a.moves, b.moves, b.makes = true, true, true
	id := f.admin(200, "create", map[string]any{"worker": a.id, "harness": "claude", "name": "Writer", "role": "Notes", "instructions": "Be brief.", "initials": "WR"})["name"].(string)
	rounds(2, a, b)
	late := *a.reports[id]
	before := f.profile(id)
	a.wantOffered(id)
	claimed := f.h.claimableHarnessSelectionsLocked(a.id, func(string) bool { return true })[0]
	f.move(200, id, b.id, "pi", 1)
	f.move(409, id, a.id, "claude", 1)
	a.wantOffered()
	b.wantOffered()
	a.report()
	if a.reports[id] != nil || claimed.Setup != "claude" || claimed.Revision != 1 {
		t.Fatal("old assignment not dropped or running claim changed")
	}
	f = f.restart(a, b)
	before.Program, before.Compute = "Pi", b.id
	got := f.profile(id)
	if got.Capabilities == nil || !got.Capabilities.Stale {
		t.Fatal("expected unknown tools after restart")
	}
	got.Capabilities = nil
	if got != before {
		t.Fatalf("got %+v want %+v", got, before)
	}
	b.wantOffered()
	rounds(2, b, a)
	a.reports[id] = &late
	a.report()
	b.wantOffered(id)
	a.wantOffered()
	if got := f.h.claimableHarnessSelectionsLocked(b.id, func(string) bool { return true })[0]; got.Setup != "pi" || got.Revision != 2 || got.SessionRevision != 2 || got.Model != "" {
		t.Fatalf("next claim %+v", got)
	}
}

func TestMoveDuringCheckAndBack(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed", "pi": "authentication_rejected"})
	w.moves = true
	w.report()
	id := f.create("Writer", w.id, "claude")
	w.report()
	late := *w.reports[id]
	f.move(200, id, w.id, "pi", 1)
	f.move(200, id, w.id, "claude", 2)
	w.report()
	w.wantOffered()
	current := *w.reports[id]
	if current.Validation == late.Validation || current.Revision != 3 {
		t.Fatal("old check reused")
	}
	wrongRevision, wrongCheck, wrongSetup := current, current, current
	wrongRevision.Revision = 1
	wrongCheck.Validation = late.Validation
	wrongSetup.Harness = "pi"
	for _, r := range []harnessAgentReport{late, wrongRevision, wrongCheck, wrongSetup} {
		w.reports[id] = &r
		w.report()
		w.wantOffered()
	}
	w.boot = "boot-new"
	w.reports[id] = &current
	w.report()
	w.wantOffered()
	rounds(2, w)
	w.wantOffered(id)
	f.move(200, id, w.id, "pi", 3)
	rounds(2, w)
	w.wantOffered()
	if got := f.h.harness.agents[id].settings.FailureReason; got != "authentication_rejected" {
		t.Fatalf("failure: %s", got)
	}
	f.move(200, id, w.id, "claude", 4)
	rounds(2, w)
	w.wantOffered(id)
}

func TestMoveRefusalsAndFailedSaveLeaveSetupAlone(t *testing.T) {
	f, w := agentMaker(t, map[string]string{"claude": "passed", "pi": "passed"})
	id := f.create("Writer", w.id, "claude")
	rounds(2, w)
	f.move(409, id, w.id, "pi", 1) // Worker that can create, but would reuse an old session.
	w.moves = true
	w.report()
	fixed := f.join("fixed", "boot", map[string]string{"gemini": "passed"})
	fixed.moves, fixed.makes, fixed.needsModel = true, true, true
	fixed.report()
	f.move(409, id, fixed.id, "gemini", 1)
	f.move(409, id, w.id, "missing", 1)
	f.move(400, "claude", w.id, "pi", 0)
	if got := asMember(f.h, "POST", "/v1/harness", fmt.Sprintf(`{"action":"move","worker":"worker-a","agent":%q,"harness":"pi","revision":1}`, id)); got.Code != 404 {
		t.Fatal(got.Code)
	}
	f.h.config.HarnessSettingsFile = f.t.TempDir()
	f.move(200, id, w.id, "claude", 1)
	f.move(503, id, w.id, "pi", 1)
	w.wantOffered(id)
	f.h.config.HarnessSettingsFile = f.file
	now := time.Now().Add(time.Hour)
	f.h.now = func() time.Time { return now }
	f.move(409, id, w.id, "pi", 1)
	f.admin(200, "remove", map[string]any{"agent": id})
	f.move(400, id, w.id, "pi", 1)
}

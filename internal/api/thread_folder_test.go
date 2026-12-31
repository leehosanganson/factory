package restapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestApproveFolder(t *testing.T) {
	for _, scenario := range []string{"alice", "bob", "ops", "failure", "former", "newer", "busy", "notebook", "conflict", "stale", "unavailable", "reassigned", "changed", "applied", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			m := newTestManager(t, managerConfig(4, 16, 8))
			req := restjobs.Request{Repository: "site", Task: "change title"}
			created, _, err := m.AdmitThreadAs("folder-ticket", "alice", req)
			if err != nil {
				t.Fatal(err)
			}
			id := created.Thread.ID
			h := newTestHandler(t, m, nil)
			h.config.DashboardOperatorID = "ops"
			f := mergeFixture{manager: m, handler: h, threadID: id}
			sync := folderSyncRequest{BranchChecks: true, WorkerID: "worker", BootID: "boot", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}
			if scenario == "notebook" {
				sync.Projects[0].Kind = "notebook"
			}
			h.folders.sync(sync)
			approve := func(who string, want int) {
				t.Helper()
				p := restserver.Principal{ID: who, Role: "submitter"}
				if who == "ops" {
					p.Role = "operator"
				}
				res := f.merge(t, p, true)
				if res.Code != want {
					t.Fatalf("%s: got %d %s, want %d", who, res.Code, res.Body, want)
				}
			}
			approve("alice", 409)
			c, err := m.ClaimNextAttemptForWorker("worker", "boot")
			if err != nil {
				t.Fatal(err)
			}
			evidence := restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "title", Added: 1}}}
			if scenario == "empty" {
				evidence.Changes = nil
			}
			if err := m.RecordVerificationEvidenceForAttempt(c.Attempt, evidence); err != nil {
				t.Fatal(err)
			}
			if err := m.FinishAttempt(c.Attempt, restjobs.StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			if _, err := m.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
				t.Fatal(err)
			}
			approve("eve", 404)
			switch scenario {
			case "stale":
				res := httptest.NewRecorder()
				r := httptest.NewRequest(http.MethodPost, "/v1/threads/"+id+"/merge", nil)
				r.Header.Set("If-Match", "\"old\"")
				h.ServeAsDashboardSubmitter(res, r, restserver.Principal{ID: "alice", Role: "submitter"})
				if res.Code != 409 || !strings.Contains(res.Body.String(), "newer_run") {
					t.Fatal(res.Body.String())
				}
				return
			case "unavailable":
				h.folders.sync(folderSyncRequest{WorkerID: "worker", BootID: "boot"})
				approve("alice", 503)
				return
			case "applied":
				action, _ := h.folders.queue("apply", "site", created.Jobs[0].ID[:8])
				h.folders.sync(sync)
				sync.Results = []folderResultDTO{{ID: action.ID, OK: true}}
				h.folders.sync(sync)
				approve("alice", 409)
				return
			case "former":
				if _, err := m.AssignThreadOwnerAs(id, "alice", false, "eve"); err != nil {
					t.Fatal(err)
				}
				approve("bob", 404)
				return
			case "busy":
				h.folders.queue("new", "other", "")
				approve("bob", 409)
				return
			case "empty":
				approve("bob", 200)
				return
			case "notebook":
				approve("bob", 422)
				return
			case "conflict":
				sync.Projects[0].State = "too_large"
				h.folders.sync(sync)
				approve("bob", 409)
				return
			}
			actor := scenario
			if scenario == "reassigned" {
				actor = "bob"
			}
			if actor != "bob" && actor != "ops" {
				actor = "alice"
			}
			if scenario == "bob" || scenario == "alice" {
				res := teammateGet(t, h, "/v1/threads/"+id, restserver.Principal{ID: actor, Role: "submitter"})
				if !strings.Contains(res.Body.String(), "\"can_approve\":true") {
					t.Fatal(res.Body.String())
				}
			}
			approve(actor, 202)
			approve("alice", 409)
			res := httptest.NewRecorder()
			h.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodPost, "/v1/threads/"+id+"/complete", nil))
			if res.Code != http.StatusConflict {
				t.Fatalf("closed pending approval: %d", res.Code)
			}
			check := func(done bool) {
				t.Helper()
				s, err := m.GetThread(id)
				if err != nil || (s.Thread.CompletedAt != nil) != done || done && s.Thread.CompletedBy != actor {
					t.Fatalf("thread=%+v err=%v", s.Thread, err)
				}
			}
			check(false)
			if scenario == "reassigned" {
				if _, err := m.AssignThreadOwnerAs(id, "alice", false, "eve"); err != nil {
					t.Fatal(err)
				}
				if len(h.folders.sync(sync).Actions) != 0 {
					t.Fatal("sent former owner's approval")
				}
				return
			}
			if scenario == "newer" {
				if _, _, _, err := m.AdmitThreadJobAs(id, "more", "alice", req); err != nil {
					t.Fatal(err)
				}
				if len(h.folders.sync(sync).Actions) != 0 {
					t.Fatal("sent stale result")
				}
				return
			}
			actions := h.folders.sync(sync).Actions
			if len(actions) != 1 || actions[0].Kind != "apply" || actions[0].Name != "site" || actions[0].ShortID != created.Jobs[0].ID[:8] {
				t.Fatalf("actions=%+v", actions)
			}
			check(false)
			if scenario == "changed" {
				if _, _, _, err := m.AdmitThreadJobAs(id, "more", "alice", req); err != nil {
					t.Fatal(err)
				}
			}
			sync.Results = []folderResultDTO{{ID: actions[0].ID, OK: scenario != "failure", Message: "Changes conflict"}}
			h.folders.sync(sync)
			if scenario == "changed" {
				check(false)
				return
			}
			if scenario == "failure" {
				check(false)
				res := httptest.NewRecorder()
				h.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/threads/"+id, nil), restserver.Principal{ID: "alice", Role: "submitter"})
				if !strings.Contains(res.Body.String(), "Changes conflict") || !strings.Contains(res.Body.String(), "Check the project") {
					t.Fatal(res.Body.String())
				}
				approve("bob", 202)
				return
			}
			check(true)
			approve(actor, 409)
		})
	}
}

func TestFolderApprovalSQLiteRestart(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	open := func() *restjobs.SQLiteStore {
		store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "jobs.db"), managerConfig(4, 16, 8))
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	created, _, err := store.AdmitThreadAs("ticket", "alice", restjobs.Request{Repository: "site", Task: "change title"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordVerificationEvidenceForAttempt(c.Attempt, restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "title", Added: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishAttempt(c.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, store, nil)
	report := folderSyncRequest{BranchChecks: true, WorkerID: "worker", BootID: "boot", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}}
	h.folders.sync(report)
	id := created.Thread.ID
	f := mergeFixture{handler: h, threadID: id}
	if res := f.merge(t, restserver.Principal{ID: "alice", Role: "submitter"}, true); res.Code != 202 {
		t.Fatal(res.Body.String())
	}
	actions := h.folders.sync(report).Actions
	if len(actions) != 1 {
		t.Fatalf("actions=%+v", actions)
	}
	if err := store.CloseStore(); err != nil {
		t.Fatal(err)
	}
	store = open()
	defer store.CloseStore()
	h = newTestHandler(t, store, nil)
	report.Results = []folderResultDTO{{ID: actions[0].ID, OK: true}}
	if len(h.folders.sync(report).Actions) != 0 {
		t.Fatal("replayed approval")
	}
	if s, err := store.GetThread(id); err != nil || s.Thread.CompletedAt != nil || len(s.Jobs) != 1 {
		t.Fatalf("thread=%+v err=%v", s.Thread, err)
	}
	if entries, err := store.ThreadComments(t.Context(), id); err != nil || len(entries) != 1 || !strings.Contains(entries[0].Body, "check the project") {
		t.Fatalf("receipt=%+v err=%v", entries, err)
	}
}

func TestFolderApprovalTimeoutAsksForACheck(t *testing.T) {
	started := time.Now()
	action := &folderAction{Kind: "apply", Status: "running", UpdatedAt: started, approval: &folderApproval{threadID: "t", jobID: "j"}}
	f := &folderRegistry{actions: []*folderAction{action}, now: func() time.Time { return started.Add(folderActionTimeout + time.Second) }}
	if f.approving("t") {
		t.Fatal("a Worker that went quiet still blocks the ticket")
	}
	if action.Status != "failed" || !strings.Contains(action.Message, "Check the project before") {
		t.Fatalf("got %q %q", action.Status, action.Message)
	}
}

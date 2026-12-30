package restapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestAcceptResultMemory(t *testing.T) {
	testAcceptResult(t, newTestManager(t, managerConfig(4, 64, 8)))
}
func TestAcceptResultSQLite(t *testing.T) { testAcceptResult(t, openRunNowStore(t)) }
func TestPostgresAcceptResult(t *testing.T) {
	store, _ := newPostgresRemoteWorkerHTTPFixture(t)
	testAcceptResult(t, store)
}

type approvalStore interface {
	restjobs.ThreadStore
	restjobs.EntryStore
	restjobs.ProjectAccessStore
}

// Change the thread after the handler has read it but before the store locks it.
type beforeAcceptance struct {
	approvalStore
	change func()
}

func (s beforeAcceptance) CompleteLatestThreadAs(id, actor string, operator bool, jobID string, issueVersion ...string) (restjobs.ThreadSnapshot, error) {
	s.change()
	return s.approvalStore.CompleteLatestThreadAs(id, actor, operator, jobID, issueVersion...)
}

func (s beforeAcceptance) CompleteApprovedThreadAs(id, principalID string, operator bool, jobID string, approval restjobs.ApprovedReview) (restjobs.ThreadSnapshot, error) {
	s.change()
	return s.approvalStore.CompleteApprovedThreadAs(id, principalID, operator, jobID, approval)
}

func testAcceptResult(t *testing.T, store approvalStore) {
	for _, scenario := range []string{"practice", "link", "answer", "question", "failed", "notebook", "missing folder", "stale", "owner changed", "new run"} {
		t.Run(scenario, func(t *testing.T) {
			h := newTestHandler(t, store, nil)
			h.config.DashboardOperatorID = "ops"
			h.config.People = []Person{{ID: "alice", Name: "Mira"}}
			h.gitLinks = &gitLinks{projects: []GitLinkProject{{Alias: "public"}}}
			req := restjobs.Request{Repository: "local", Task: "Check the title"}
			actor := "alice"
			status := restjobs.StatusSucceeded
			evidence := restjobs.VerificationEvidence{Changes: []restjobs.ChangedFile{{Path: "title", Added: 1}}}
			want := 200
			switch scenario {
			case "link":
				req.Repository, actor = "public", "bob"
			case "answer":
				evidence.Changes, evidence.Reply, actor = nil, "The title is clear.", "ops"
			case "question":
				evidence.AwaitingAnswer, want = &restjobs.AwaitingAnswer{Question: "Which page?"}, 422
			case "notebook":
				evidence.Limitations, want = []string{restjobs.LimitationNotebookChecksSkipped}, 422
			case "failed":
				status, want = restjobs.StatusFailed, 422
			case "missing folder":
				req.Repository, want = "missing", 503
			case "stale":
				want = 409
			case "owner changed":
				actor, want = "bob", 404
			case "new run":
				want = 404
			}
			created, _, err := store.AdmitThreadAs("accept-"+strings.ReplaceAll(scenario, " ", "-"), "alice", req)
			if err != nil {
				t.Fatal(err)
			}
			id, jobID := created.Thread.ID, created.Jobs[0].ID
			if _, err := store.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
				t.Fatal(err)
			}
			path := "/v1/threads/" + id
			approve := func(who, match string, code int) string {
				t.Helper()
				w := httptest.NewRecorder()
				r := httptest.NewRequest(http.MethodPost, path+"/merge", nil)
				r.Header.Set("If-Match", `"`+match+`"`)
				if who == "ops" {
					h.ServeAsDashboardOperator(w, r)
				} else {
					h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
				}
				if w.Code != code {
					t.Fatalf("%s: got %d %s, want %d", who, w.Code, w.Body, code)
				}
				return w.Body.String()
			}
			approve(actor, jobID, 409)
			claim, err := store.ClaimNextAttempt()
			if err != nil {
				t.Fatal(err)
			}
			approve(actor, jobID, 409)
			if err := store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishAttempt(claim.Attempt, status); err != nil {
				t.Fatal(err)
			}
			approve("eve", jobID, 404)
			detail := teammateGet(t, h, path, alice)
			if strings.Contains(detail.Body.String(), `"can_accept":true`) != (want == 200 || want == 404 || scenario == "stale") {
				t.Fatal(detail.Body.String())
			}
			if reader := teammateGet(t, h, path, restserver.Principal{ID: "eve", Role: "submitter"}); strings.Contains(reader.Body.String(), "can_accept") {
				t.Fatalf("reader: %s", reader.Body)
			}
			match := jobID
			switch scenario {
			case "stale":
				match = "old"
			case "owner changed":
				h.manager = beforeAcceptance{store, func() {
					if _, err := store.AssignThreadOwnerAs(id, "alice", false, "eve"); err != nil {
						t.Fatal(err)
					}
				}}
			case "new run":
				h.manager = beforeAcceptance{store, func() {
					if _, _, _, err := store.AdmitThreadJobAs(id, "again", "alice", req); err != nil {
						t.Fatal(err)
					}
				}}
			}
			body := approve(actor, match, want)
			if want == 200 {
				if !strings.Contains(body, `"merged":false`) {
					t.Fatal(body)
				}
				approve(actor, jobID, 409)
			}
			snapshot, err := store.GetThread(id)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := store.ThreadComments(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if want != 200 {
				if snapshot.Thread.CompletedAt != nil || len(entries) != 0 {
					t.Fatalf("refusal completed or commented: %+v %+v", snapshot.Thread, entries)
				}
				return
			}
			name := map[string]string{"alice": "Mira", "ops": "Admin", "bob": "bob"}[actor]
			if snapshot.Thread.CompletedAt == nil || snapshot.Thread.CompletedBy != actor || len(entries) != 1 || entries[0].Author != actor || entries[0].Body != name+" approved this result." {
				t.Fatalf("thread=%+v comments=%+v", snapshot.Thread, entries)
			}
		})
	}
}

package restapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestProofVisibility(t *testing.T) {
	for _, state := range []string{"succeeded", "failed", "canceled", "waiting"} {
		t.Run(state, func(t *testing.T) {
			m := newTestManager(t, managerConfig(4, 8, 8))
			h := newTestHandler(t, m, nil)
			h.config.DashboardOperatorID = "admin"
			ticket, _, err := m.AdmitThreadAs("proof", "alice", restjobs.Request{Repository: "widget", Task: "test"})
			if err != nil {
				t.Fatal(err)
			}
			c, err := m.ClaimNextAttemptForWorker("worker", "boot")
			if err != nil {
				t.Fatal(err)
			}
			id := c.Attempt.JobID
			status := restjobs.Status(state)
			evidence := restjobs.VerificationEvidence{Reply: "finished"}
			if state == "waiting" {
				status = restjobs.StatusSucceeded
				evidence.AwaitingAnswer = &restjobs.AwaitingAnswer{Question: "Why?"}
				evidence.Reply = ""
			}
			if err = m.RecordVerificationEvidenceForAttempt(c.Attempt, evidence); err != nil {
				t.Fatal(err)
			}
			if err = m.SaveProof(t.Context(), c.Attempt, []restjobs.ProofFile{{Proof: restjobs.Proof{Name: "private.gif", MediaType: "image/gif"}, Data: []byte("GIF89a")}}); err != nil {
				t.Fatal(err)
			}
			if err = m.FinishAttempt(c.Attempt, status); err != nil {
				t.Fatal(err)
			}
			files, _ := m.Proofs(t.Context(), id)
			key := files[id][0].Key
			for _, who := range []string{"alice", "bob", "admin", "agent"} {
				get := func(suffix string) *httptest.ResponseRecorder {
					w := httptest.NewRecorder()
					r := httptest.NewRequest("GET", "/v1/threads/"+ticket.Thread.ID+suffix, nil)
					user := who
					if who == "agent" {
						r = r.WithContext(WithAgent(r.Context(), testAgent))
						user = "bob"
					}
					if who == "admin" {
						h.ServeAsDashboardOperator(w, r)
					} else {
						h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: user, Role: "submitter"})
					}
					return w
				}
				detail, file := get(""), get("/proof/"+key)
				want := state == "succeeded" || state == "failed" && who == "alice"
				entries := get("/entries")
				if entries.Code != 200 || strings.Contains(entries.Body.String(), `"body":"finished"`) != want {
					t.Errorf("%s: reply access differs, status %d", who, entries.Code)
				}
				if detail.Code != 200 || strings.Contains(detail.Body.String(), "private.gif") != want || file.Code != map[bool]int{true: 200, false: 404}[want] {
					t.Errorf("%s detail=%d metadata=%v file=%d want visible=%v", who, detail.Code, strings.Contains(detail.Body.String(), "private.gif"), file.Code, want)
				}
			}
		})
	}
}

func TestProofAccess(t *testing.T) {
	m := newTestManager(t, managerConfig(4, 8, 8))
	h := newTestHandler(t, m, nil)
	ticket, _, err := m.AdmitThreadAs("proof", "alice", restjobs.Request{Repository: "widget", Task: "test"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	id := c.Attempt.JobID
	png := "\x89PNG\r\n\x1a\n"
	if err = m.SaveProof(t.Context(), c.Attempt, []restjobs.ProofFile{{Proof: restjobs.Proof{Name: "oops.html", MediaType: "image/png"}, Data: []byte(png)}}); err != nil {
		t.Fatal(err)
	}
	if err = m.FinishAttempt(c.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	list, err := m.Proofs(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	get := func(who, key string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/v1/threads/"+ticket.Thread.ID+"/proof/"+key, nil)
		h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
		return w
	}
	key := list[id][0].Key
	w := get("alice", key)
	if w.Code != 200 || w.Body.String() != png || w.Header().Get("Content-Type") != "image/png" || strings.Contains(w.Header().Get("Content-Disposition"), "html") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w.Code, w.Header())
	}
	next, _, _, err := m.AdmitThreadJobAs(ticket.Thread.ID, "again", "alice", restjobs.Request{Repository: "widget", Task: "again"})
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Jobs) != 2 || get("alice", key).Body.String() != png {
		t.Fatal("a second round hid the first picture")
	}
	if get("alice", "oops.html").Code != 404 {
		t.Fatal("guessable")
	}
}

package restapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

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
	if err = m.SaveProof(t.Context(), id, []restjobs.ProofFile{{Proof: restjobs.Proof{Name: "oops.html", MediaType: "image/png"}, Data: []byte(png)}}); err != nil {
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

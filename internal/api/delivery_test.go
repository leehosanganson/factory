package restapi

import (
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeliveryAccess(t *testing.T) {
	m := newTestManager(t, managerConfig(4, 8, 8))
	h := newPrincipalTestHandler(t, m, restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true}, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true})
	s, _, err := m.AdmitThreadAs("retry-alice", "alice", restjobs.Request{Repository: "widget", Task: "change"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"publish", "publication-check"} {
		for _, who := range []string{"bob", "alice"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/v1/jobs/"+s.Jobs[0].ID+"/"+path, nil)
			h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
			if who == "bob" && w.Code != 404 || who == "alice" && (w.Code != 409 || !strings.Contains(w.Body.String(), "delivery_done")) {
				t.Fatalf("%s %s %d %s", path, who, w.Code, w.Body.String())
			}
		}
	}
}

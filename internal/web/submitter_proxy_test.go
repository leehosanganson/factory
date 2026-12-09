package restweb

import (
	"net/http"
	"testing"
)

func TestSubmitterProxyAllowsOnlyCancelAsJobPost(t *testing.T) {
	denied := []string{"/ui/api/v1/jobs/x/reconcile", "/ui/api/v1/jobs/x/cancel/extra", "/ui/api/v1/jobs/x"}
	for _, path := range denied {
		if submitterProxyAllowed(path, http.MethodPost) {
			t.Errorf("submitter POST %s is proxied, want 404", path)
		}
	}
	if !submitterProxyAllowed("/ui/api/v1/jobs/x/cancel", http.MethodPost) {
		t.Fatal("submitter POST cancel is not proxied")
	}
}

package restweb

import (
	"net/http"
	"testing"
)

func TestProjectChecksProxyAllowlistIsExact(t *testing.T) {
	allowed := []struct{ path, method string }{
		{"/ui/api/v1/projects/website/checks", http.MethodGet},
		{"/ui/api/v1/projects/website/checks", http.MethodPut},
	}
	for _, route := range allowed {
		if !dashboardProxyAllowed(route.path, route.method) {
			t.Errorf("%s %s is not proxied, want allowed", route.method, route.path)
		}
	}
	denied := []struct{ path, method string }{
		{"/ui/api/v1/projects/website/checks", http.MethodPost},
		{"/ui/api/v1/projects/website/checks", http.MethodDelete},
		{"/ui/api/v1/projects//checks", http.MethodPut},
		{"/ui/api/v1/projects/website", http.MethodPut},
		{"/ui/api/v1/projects/a/b/checks", http.MethodPut},
		{"/ui/api/v1/projects/website/checks/extra", http.MethodPut},
	}
	for _, route := range denied {
		if dashboardProxyAllowed(route.path, route.method) {
			t.Errorf("%s %s is proxied, want 404", route.method, route.path)
		}
		if submitterProxyAllowed(route.path, route.method) {
			t.Errorf("%s %s is proxied to a submitter, want 404", route.method, route.path)
		}
	}
}

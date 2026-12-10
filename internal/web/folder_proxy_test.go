package restweb

import (
	"net/http"
	"testing"
)

// The browser reaches the projects folder only through these routes; the Controller
// applies its own operator gate and method rules behind them.
func TestFolderRoutesAreProxiedWithTheirMethods(t *testing.T) {
	for _, tc := range []struct {
		path, method string
		want         bool
	}{
		{"/ui/api/v1/folder/projects", http.MethodGet, true},
		{"/ui/api/v1/folder/projects", http.MethodPost, false},
		{"/ui/api/v1/folder/projects/new", http.MethodPost, true},
		{"/ui/api/v1/folder/projects/refresh", http.MethodPost, true},
		{"/ui/api/v1/folder/projects/new", http.MethodGet, false},
		{"/ui/api/v1/folder/projects/site/apply", http.MethodPost, true},
		{"/ui/api/v1/folder/projects/site/undo", http.MethodGet, false},
		{"/ui/api/v1/folder/actions/abcdef12", http.MethodGet, true},
		{"/ui/api/v1/folder/actions/abcdef12", http.MethodPost, false},
	} {
		if got := dashboardProxyAllowed(tc.path, tc.method); got != tc.want {
			t.Errorf("dashboardProxyAllowed(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

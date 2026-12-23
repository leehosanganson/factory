package restapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestEveryRouteDeclaresItsAccessAndCallers(t *testing.T) {
	seen := map[string]bool{}
	for _, route := range routes {
		if route.access == accessUndeclared || route.callers == 0 || route.methods == "" || route.handle == nil {
			t.Errorf("%s: want an access kind, callers, methods and a handler, got %+v", route.path, route)
		}
		if seen[route.path] {
			t.Errorf("%s is listed twice, so the second is never used", route.path)
		}
		seen[route.path] = true
		if (route.access == accessPublic) != (route.callers == anyone) {
			t.Errorf("%s: public access and use by anyone go together", route.path)
		}
		if (route.access == accessWorker) != (route.callers == workerToken) {
			t.Errorf("%s: worker access and use by a Worker go together", route.path)
		}
		if route.access == accessAdmin && route.callers&(dashboardSubmitter|submitterToken) != 0 {
			t.Errorf("%s: a submitter may use an admin route", route.path)
		}
	}
}

func TestARouteWithoutAnAccessKindIsRefused(t *testing.T) {
	handler := newPrincipalTestHandler(t, newTestManager(t, managerConfig(2, 2, 8)),
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
	)
	handler.config.DashboardOperatorID = "admin"
	saved := routes
	t.Cleanup(func() { routes = saved })
	served := 0
	entry := route{path: "/v1/people/extra", methods: "GET", callers: signedIn | anyone, access: accessOwn, handle: func(_ *Handler, c routeCall) {
		served++
		c.w.WriteHeader(http.StatusOK)
	}}
	ask := func() []int {
		dashboard, token := httptest.NewRecorder(), httptest.NewRecorder()
		handler.ServeAsDashboardOperator(dashboard, httptest.NewRequest(http.MethodGet, entry.path, nil))
		request := httptest.NewRequest(http.MethodGet, entry.path, nil)
		request.Header.Set("Authorization", "Bearer "+namedPrincipalToken("admin"))
		handler.ServeHTTP(token, request)
		return []int{dashboard.Code, token.Code}
	}

	routes = append(slices.Clone(saved), entry)
	if got := ask(); !slices.Equal(got, []int{http.StatusOK, http.StatusOK}) || served != 2 {
		t.Fatalf("declared route answered %v, served %d", got, served)
	}
	entry.access = accessUndeclared
	routes = append(slices.Clone(saved), entry)
	if got := ask(); !slices.Equal(got, []int{http.StatusNotFound, http.StatusNotFound}) || served != 2 {
		t.Fatalf("undeclared route answered %v, served %d", got, served)
	}
	if DashboardRouteAllowed("operator", entry.path, http.MethodGet) {
		t.Fatal("the proxy passes an undeclared route on")
	}
}

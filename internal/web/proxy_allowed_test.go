package restweb

import (
	"strings"

	restapi "github.com/leehosanganson/factory/internal/api"
)

// dashboardProxyAllowed and submitterProxyAllowed report whether the proxy passes method on path, a
// dashboard path, for that role.
func dashboardProxyAllowed(path, method string) bool {
	return restapi.DashboardRouteAllowed("operator", strings.TrimPrefix(path, "/ui/api"), method)
}

func submitterProxyAllowed(path, method string) bool {
	return restapi.DashboardRouteAllowed("submitter", strings.TrimPrefix(path, "/ui/api"), method)
}

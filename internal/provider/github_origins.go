//go:build !e2efake

package restprovider

// GitHubAPIOrigin and GitHubWebOrigin are the only GitHub origins Factory uses:
// the REST API, and the git smart HTTP endpoint that clones and pushes. The
// e2efake build tag replaces them with the end-to-end suite's fake GitHub. The
// production build never sets that tag, so these values never change at run time.
const (
	GitHubAPIOrigin = "https://api.github.com"
	GitHubWebOrigin = "https://github.com"
)

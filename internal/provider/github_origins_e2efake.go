//go:build e2efake

package restprovider

// Only the end-to-end image builds with the e2efake tag (see e2e/compose.yaml).
// Every GitHub call the Controller and Worker make goes to this fake, which
// e2e/fake-github serves on the Compose network.
const (
	GitHubAPIOrigin = "http://github-fake:8080"
	GitHubWebOrigin = "http://github-fake:8080"
)

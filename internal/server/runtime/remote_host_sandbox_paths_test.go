package runtime

import (
	"slices"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestHostProtectedPathsCoverTheWorkersOwnFiles(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/var/lib/factory/claude")
	config := restserver.RemoteWorkerConfig{
		SourcePath:       "/etc/factory/worker.json",
		SharedSecretFile: "/run/secrets/worker",
		ProjectsFolder:   "/srv/projects",
		Repositories:     map[string]string{"widget": "/srv/widget"},
	}
	got := hostProtectedPaths(config, "/var/lib/factory/results")
	for _, want := range []string{"/etc/factory/worker.json", "/run/secrets/worker", "/srv/projects", "/srv/widget", "/var/lib/factory/results", "/var/lib/factory/claude"} {
		if !slices.Contains(got, want) {
			t.Fatalf("hostProtectedPaths() = %v, missing %q", got, want)
		}
	}
}

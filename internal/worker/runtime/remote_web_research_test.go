package runtime

import (
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/webresearch"
)

func TestWebResearchRequiresNativeProfile(t *testing.T) {
	for _, adapter := range []string{"", "pi"} {
		profile := restserver.RemoteHarnessConfig{Adapter: adapter, Executable: "/bin/true", Repositories: []string{"widget"}}
		if adapter == "" {
			profile.Args = []string{"{system_prompt}", "{task}"}
		}
		config := restserver.RemoteWorkerConfig{
			ControllerBaseURL: "http://127.0.0.1:8080", SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a",
			Repositories: map[string]string{"widget": "/srv/widget"}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"agent": profile},
			Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}, ProjectsFolder: t.TempDir(),
			WebResearch: &webresearch.Config{Enabled: true, Kind: "searxng", SearchURL: "https://example.org/search", MaxPages: 1, MaxSearches: 1},
		}
		client, err := newRemoteWorkerClient(config, []byte(strings.Repeat("a", 32)))
		if err != nil {
			t.Fatal(err)
		}
		if (client.research != nil) != (adapter == "pi") {
			t.Errorf("adapter %q: unexpected web research capability", adapter)
		}
	}
}

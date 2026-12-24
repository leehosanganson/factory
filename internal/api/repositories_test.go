package restapi

import (
	"slices"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestRepositoriesListsConfiguredAliasesInNameOrder(t *testing.T) {
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1, MaxEventsPerJob: 1})
	if err != nil {
		t.Fatal(err)
	}
	key, err := restserver.LoadAPIKey(writeAPIKey(t, testAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, key, Config{MaxRequestBodyBytes: 256, MaxTaskBytes: 128, RepositoryAliases: map[string]struct{}{"website": {}, "api": {}, "docs": {}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _, err := handler.ProjectNames(restserver.Principal{ID: "alice", Role: "submitter"}); err != nil || !slices.Equal(got, []string{"api", "docs", "website"}) {
		t.Fatalf("Repositories() = %v", got)
	}
}

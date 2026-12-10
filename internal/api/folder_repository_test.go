package restapi

import (
	"testing"
	"time"
)

// A ready projects-folder project is a repository a request may name; the page
// offers it, so admission must accept it. Unknown or not-ready names stay refused.
func TestFolderProjectIsAnAllowedRequestRepository(t *testing.T) {
	handler := newPrincipalTestHandler(t, newTestManager(t, managerConfig(1, 1, 1)))
	handler.folders.mu.Lock()
	handler.folders.projects = []FolderProject{
		{Name: "site", Versioned: true, State: "ready"},
		{Name: "draft", Versioned: false, State: "needs_setup"},
	}
	handler.folders.reportedAt = time.Now()
	handler.folders.mu.Unlock()

	if !handler.repositoryAllowed("site") {
		t.Fatal("ready folder project refused as a request repository")
	}
	if handler.repositoryAllowed("draft") {
		t.Fatal("folder project that is not ready accepted as a request repository")
	}
	if handler.repositoryAllowed("missing") {
		t.Fatal("unknown name accepted as a request repository")
	}
}

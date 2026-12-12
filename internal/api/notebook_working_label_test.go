package restapi

import (
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// The Working on list labels each hand-off with its own request text: the first non-blank line, trimmed
// and shortened, so two hand-offs to one notebook can be told apart.
func TestWorkingListLabelsEachHandOffWithItsRequest(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)
	if _, _, err := manager.AdmitThreadAs("label-blank-first", "admin", restjobs.Request{Repository: "plan", Task: "\n  \n  Tidy the shopping list  \nsecond line"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.AdmitThreadAs("label-long", "admin", restjobs.Request{Repository: "plan", Task: strings.Repeat("x", 100)}); err != nil {
		t.Fatal(err)
	}

	items := workingHandOffs(t, handler)
	seen := map[string]bool{}
	for _, item := range items {
		seen[item.Request] = true
	}
	if !seen["Tidy the shopping list"] {
		t.Fatalf("items = %+v, want the first non-blank line as the label", items)
	}
	if want := strings.Repeat("x", 80) + "…"; !seen[want] {
		t.Fatalf("items = %+v, want the long request cut to 80 characters", items)
	}
}

func TestWorkingRequestLabelBoundsText(t *testing.T) {
	if got := workingRequestLabel("   \n  "); got != "" {
		t.Fatalf("blank label = %q", got)
	}
	if got := workingRequestLabel(strings.Repeat("é", 81)); got != strings.Repeat("é", 80)+"…" {
		t.Fatalf("multibyte label = %q", got)
	}
	if got := workingRequestLabel(strings.Repeat("é", 80)); got != strings.Repeat("é", 80) {
		t.Fatalf("exact-length label = %q", got)
	}
}

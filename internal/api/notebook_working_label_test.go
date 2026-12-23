package restapi

import (
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// The Working on list names each hand-off as the board names its ticket, also after a follow-up.
func TestWorkingListNamesEachHandOffAsTheBoardDoes(t *testing.T) {
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Home plan"},
	}})
	manager := handler.manager.(*restjobs.LocalManager)
	ticket, _, err := manager.AdmitThreadAs("label-blank-first", "admin", restjobs.Request{Repository: "plan", Task: "\n  \n  Tidy the shopping list  \nsecond line"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := manager.AdmitThreadJobAs(ticket.Thread.ID, "label-follow-up", "admin", restjobs.Request{Repository: "plan", Task: "Add milk"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.AdmitThreadAs("label-long", "admin", restjobs.Request{Repository: "plan", Task: strings.Repeat("x", 100)}); err != nil {
		t.Fatal(err)
	}

	items := workingHandOffs(t, handler)
	seen := map[string]int{}
	for _, item := range items {
		seen[item.Request]++
	}
	if long := strings.Repeat("x", 79) + "…"; seen["Tidy the shopping list"] != 2 || seen[long] != 1 || len(items) != 3 {
		t.Fatalf("items = %+v, want both runs of the first ticket and the shortened title of the second", items)
	}
}

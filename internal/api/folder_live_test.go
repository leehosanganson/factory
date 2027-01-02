package restapi

import (
	"net/http"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/livepage"
)

// newFolderLiveHarness is newLiveHarness with the notebook "plan" in a folder. It goes when folder notebooks go.
func newFolderLiveHarness(t *testing.T, text string) *liveHarness {
	t.Helper()
	x := newLiveHarness(t, text)
	x.keepInFolder()
	return x
}

func newFolderDelegationHarness(t *testing.T, text string) *delegationHarness {
	t.Helper()
	x := newDelegationHarness(t, text)
	x.keepInFolder()
	return x
}

func (x *liveHarness) keepInFolder() {
	h := x.handler
	h.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Plan"}}})
	h.notes, h.live.refuse = nil, nil
	h.keepNotebooksIn(nil)
	h.pages = x.pages
}

func TestFolderPageOpenWithoutTheWorker(t *testing.T) {
	x := newFolderLiveHarness(t, "abc")
	x.handler.pages = workerPages{h: x.handler}
	x.handler.notebooks = newNotebookRegistry(time.Now)
	status, _, data := x.send("admin", http.MethodGet, livePath, "", "")
	wantLiveError(t, status, data, http.StatusServiceUnavailable, livepage.CodeNotebookUnavailable)
}

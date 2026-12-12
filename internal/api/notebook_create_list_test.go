package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A notebook created through the API appears in the list straight away, before the Worker's next
// folder report.
func TestNotebookCreatedThroughTheAPIIsListedBeforeTheNextFolderReport(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{}})

	answered := make(chan *httptest.ResponseRecorder, 1)
	notebookWorkerSync(handler)
	go func() {
		answered <- operatorRequest(handler, http.MethodPost, "/v1/folder/notebooks", `{"title":"House renovation","template":"house-renovation"}`)
	}()
	call := awaitNotebookCall(t, handler)
	if call.Kind != "create" {
		t.Fatalf("delivered call = %+v", call)
	}
	notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Message: "Created.", Data: json.RawMessage(`{"name":"house-renovation","title":"House renovation"}`)})
	if created := <-answered; created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}

	listed := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks", "")
	if listed.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	var body struct {
		Notebooks []notebookSummary `json:"notebooks"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Notebooks) != 1 || body.Notebooks[0] != (notebookSummary{Name: "house-renovation", Title: "House renovation"}) {
		t.Fatalf("notebooks after create = %+v", body.Notebooks)
	}
}

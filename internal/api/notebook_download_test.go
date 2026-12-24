package restapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// answerNotebookDownload sends a download request, lets the Worker answer its export call with result,
// and returns the browser's response. The Worker is an older one, which lists no pictures.
func answerNotebookDownload(t *testing.T, handler *Handler, result notebookResultDTO) *httptest.ResponseRecorder {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/download", "")
	}()
	call := awaitNotebookCall(t, handler)
	if call.Kind != "export_pages" || call.Notebook != "plan" {
		t.Fatalf("delivered call = %+v, want an export of plan", call)
	}
	result.ID = call.ID
	notebookWorkerSync(handler, result)
	if result.OK && !strings.Contains(string(result.Data), "../") {
		call = awaitNotebookCall(t, handler)
		if call.Kind != "list_pages" || call.Notebook != "plan" {
			t.Fatalf("delivered call = %+v, want the list of plan", call)
		}
		notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, OK: true, Data: json.RawMessage(`{"pages":[],"skipped":[],"truncated":false}`)})
	}
	return <-answered
}

func TestNotebookDownloadZipsTheListedPages(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	response := answerNotebookDownload(t, handler, notebookResultDTO{OK: true, Message: "Exported.", Data: json.RawMessage(`{"pages":[{"file":"a.md","content":"# A\n"},{"file":"plan.md","content":"# Plan\n\nHello"}]}`)})
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := response.Header().Get("Content-Disposition"); got != `attachment; filename="plan.zip"` {
		t.Fatalf("Content-Disposition = %q", got)
	}
	body := response.Body.Bytes()
	reader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("the download is not a zip: %v", err)
	}
	files := map[string]string{}
	for _, file := range reader.File {
		entry, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(entry)
		entry.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[file.Name] = string(data)
	}
	want := map[string]string{"a.md": "# A\n", "plan.md": "# Plan\n\nHello"}
	if !maps.Equal(files, want) {
		t.Fatalf("zip files = %v, want %v", files, want)
	}
}

func TestNotebookDownloadRefusesWhatThePageListWouldNot(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	cases := []struct {
		name   string
		result notebookResultDTO
		status int
		code   string
	}{
		{"missing notebook", notebookResultDTO{OK: false, Code: "not_found", Message: "This page no longer exists. Reload the notebook."}, http.StatusNotFound, "not_found"},
		{"too large", notebookResultDTO{OK: false, Code: "notebook_too_large", Message: "This notebook is too large to download as one file."}, http.StatusRequestEntityTooLarge, "notebook_too_large"},
		{"bad page name from the Worker", notebookResultDTO{OK: true, Data: json.RawMessage(`{"pages":[{"file":"../x.md","content":"x"}]}`)}, http.StatusInternalServerError, "notebook_failed"},
	}
	for _, tc := range cases {
		response := answerNotebookDownload(t, handler, tc.result)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.code) {
			t.Fatalf("%s: status=%d body=%s, want %d %s", tc.name, response.Code, response.Body.String(), tc.status, tc.code)
		}
		if strings.Contains(response.Header().Get("Content-Type"), "zip") {
			t.Fatalf("%s: a zip was sent with the error", tc.name)
		}
	}
}

func TestNotebookDownloadRejectsBadRoutesBeforeAnyCall(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	cases := []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/v1/folder/notebooks/Bad_Name/download", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/download/extra", http.StatusNotFound},
		{http.MethodPost, "/v1/folder/notebooks/plan/download", http.StatusNotFound},
		{http.MethodPut, "/v1/folder/notebooks/plan/download", http.StatusNotFound},
	}
	for _, tc := range cases {
		response := operatorRequest(handler, tc.method, tc.path, "")
		if response.Code != tc.status {
			t.Fatalf("%s %s: status=%d body=%s, want %d", tc.method, tc.path, response.Code, response.Body.String(), tc.status)
		}
	}
	if pending := len(handler.notebooks.ops); pending != 0 {
		t.Fatalf("refused requests queued %d calls", pending)
	}
}

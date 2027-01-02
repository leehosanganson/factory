package restapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// noteSourcesHandler has the notebook plan in the database with the documents named, and the code project site in a
// folder report.
func noteSourcesHandler(t *testing.T, documents ...string) *Handler {
	t.Helper()
	clock := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	handler, notes := noteTestHandler(t, &clock, nil)
	handler.config.FileStore = filestore.NewFolder(t.TempDir())
	for _, name := range documents {
		file := restjobs.NoteFile{Key: "key-" + name, Notebook: "plan", Kind: restjobs.NoteSource, Name: name}
		if err := errors.Join(notes.BeginNoteFile(t.Context(), file), notes.PublishNoteFile(t.Context(), file.Key)); err != nil {
			t.Fatal(err)
		}
	}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}})
	return handler
}

func postHandOff(handler *Handler, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/threads", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(response, req)
	return response
}

func TestHandOffWithSourcesStoresThemOnTheJob(t *testing.T) {
	handler := noteSourcesHandler(t, "paper.pdf", "Prices 2026.csv", "Notes.docx")
	response := postHandOff(handler, `{"repository":"plan","task":"Summarise","sources":["paper.pdf","Prices 2026.csv","Notes.docx"]}`, "sources-ok")
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
	}
	var created struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	stored, err := handler.manager.Get(created.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored.Request.Sources, []string{"paper.pdf", "Prices 2026.csv", "Notes.docx"}) {
		t.Fatalf("stored sources = %v", stored.Request.Sources)
	}
	// The same key with other sources is a different request.
	if again := postHandOff(handler, `{"repository":"plan","task":"Summarise","sources":["paper.pdf"]}`, "sources-ok"); again.Code != http.StatusConflict {
		t.Fatalf("same key with other sources: status = %d body = %s, want 409", again.Code, again.Body.String())
	}
}

func TestHandOffRefusesBadSources(t *testing.T) {
	handler := noteSourcesHandler(t, "a.pdf")
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = `"f` + strings.Repeat("x", i) + `.txt"`
	}
	name, many, there := "cannot be used", "at most 10", "no longer there"
	cases := map[string][2]string{
		"traversal":    {`{"repository":"plan","task":"x","sources":["../secret.pdf"]}`, name},
		"folder":       {`{"repository":"plan","task":"x","sources":["a/b.pdf"]}`, name},
		"hidden":       {`{"repository":"plan","task":"x","sources":[".env.txt"]}`, name},
		"type":         {`{"repository":"plan","task":"x","sources":["run.sh"]}`, name},
		"duplicate":    {`{"repository":"plan","task":"x","sources":["a.pdf","a.pdf"]}`, name},
		"too many":     {`{"repository":"plan","task":"x","sources":[` + strings.Join(tooMany, ",") + `]}`, many},
		"not notebook": {`{"repository":"site","task":"x","sources":["a.pdf"]}`, "only be given to a hand-off on a notebook"},
		"not a list":   {`{"repository":"plan","task":"x","sources":"a.pdf"}`, "Request is invalid."},
		"not there":    {`{"repository":"plan","task":"x","sources":["b.pdf"]}`, there},
	}
	for label, tc := range cases {
		if response := postHandOff(handler, tc[0], "bad-"+label); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), tc[1]) {
			t.Errorf("%s: status = %d body = %s, want 400 saying %q", label, response.Code, response.Body.String(), tc[1])
		}
	}
}

func TestFollowUpRefusesSources(t *testing.T) {
	handler := noteSourcesHandler(t, "a.pdf")
	manager := handler.manager.(*restjobs.LocalManager)
	_, threadID := completeThreadJob(t, manager, "sources-first", "", "plan", nil)
	if response := postFollowup(handler, threadID, `{"repository":"plan","task":"more","sources":["a.pdf"]}`, "sources-more"); response.Code != http.StatusBadRequest {
		t.Fatalf("follow-up with sources: status = %d body = %s", response.Code, response.Body.String())
	}
}

const testUpload = "0123456789abcdef0123456789abcdef"

func uploadBody(file string, offset int, data []byte, done bool) string {
	body, _ := json.Marshal(map[string]any{"upload": testUpload, "file": file, "offset": offset, "data": base64.StdEncoding.EncodeToString(data), "done": done})
	return string(body)
}

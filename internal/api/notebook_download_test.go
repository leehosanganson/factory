package restapi

import (
	"archive/zip"
	"bytes"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func TestNotebookDownloadZipsTheListedPages(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler, _ := noteTestHandler(t, &clock, map[string]string{"plan/pages/a.md": "# A\n", "plan/pages/plan.md": "# Plan\n\nHello"})
	response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/download", "")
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

func TestNotebookDownloadRefusesAMissingAndATooLargeNotebook(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler, notes := noteTestHandler(t, &clock, map[string]string{"big/pages/all.md": strings.Repeat("a", projectsfolder.MaxExportBytes+1)})
	notes.titles["big"] = "Big"
	for _, tc := range []struct {
		notebook string
		status   int
		code     string
	}{
		{"gone", http.StatusServiceUnavailable, "notebook_unavailable"},
		{"big", http.StatusRequestEntityTooLarge, "notebook_too_large"},
	} {
		response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/"+tc.notebook+"/download", "")
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.code) {
			t.Errorf("%s: status=%d body=%s, want %d %s", tc.notebook, response.Code, response.Body, tc.status, tc.code)
		}
		if strings.Contains(response.Header().Get("Content-Type"), "zip") {
			t.Errorf("%s: a zip was sent with the error", tc.notebook)
		}
	}
}

func TestNotebookDownloadRejectsBadRoutes(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler, _ := noteTestHandler(t, &clock, nil)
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
}

package runtime

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestReturnedUploadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		claim := remoteWorkerClaim{HandIn: true, ReturnFiles: true}
		claim.Attempt.JobID = "job"
		folder := prepareHandIn(claim, t.TempDir(), false)
		for _, name := range []string{"a.pdf", "b.pdf"} {
			if err := os.WriteFile(filepath.Join(folder.dir(), "files", name), []byte("file"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		seen := map[string]string{}
		client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			var p restjobs.FilePiece
			if err := json.NewDecoder(req.Body).Decode(&p); err != nil {
				t.Fatal(err)
			}
			if p.Refusal == "" {
				time.Sleep(2 * time.Minute)
			}
			if err := req.Context().Err(); err != nil {
				return nil, err
			}
			seen[p.Name] = p.Refusal
			return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
		})}
		c := &remoteWorkerClient{baseURL: "http://controller", client: client, secret: "unused-test-value"}
		if folder.uploadFiles(t.Context(), c, claim) || seen["a.pdf"] == "" || seen["b.pdf"] == "" {
			t.Fatalf("missing refusal: %v", seen)
		}
	})
}

func TestReturnedRefusalIsNotSuccess(t *testing.T) {
	claim := remoteWorkerClaim{HandIn: true, ReturnFiles: true}
	claim.Attempt.JobID = "job"
	folder := prepareHandIn(claim, t.TempDir(), false)
	if err := os.WriteFile(filepath.Join(folder.dir(), "files", "broken.png"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	requests := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req.Body.Close()
		requests++
		return &http.Response{StatusCode: 422, Body: http.NoBody}, nil
	})}
	c := &remoteWorkerClient{baseURL: "http://controller", client: client, secret: "unused-test-value"}
	if folder.uploadFiles(t.Context(), c, claim) || requests != 1 || folder.withUploadWarning("reply") != "reply" {
		t.Fatalf("expected one recorded refusal, got %d requests", requests)
	}
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req.Body.Close()
		return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
	})
	if folder.uploadFiles(t.Context(), c, claim) || !strings.Contains(folder.withUploadWarning("reply"), "could not be returned") {
		t.Fatal("failed refusal report not preserved in reply")
	}
}

func TestReturnedWorkerArchive(t *testing.T) {
	claim := remoteWorkerClaim{HandIn: true, ReturnFiles: true}
	claim.Attempt.JobID = "job"
	folder := prepareHandIn(claim, t.TempDir(), false)
	archive := func(data []byte) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		f, err := w.Create("canvas.fig")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	const secret = "test-private-credential"
	compressed := archive(bytes.Repeat([]byte(secret), 100))
	if bytes.Contains(compressed, []byte(secret[:minSecretPrefix])) {
		t.Fatal("credential visible without unpacking fixture")
	}
	for name, data := range map[string][]byte{
		"private.fig": compressed,
		"nested.zip":  archive(archive([]byte("hidden"))),
		"broken.zip":  []byte("PK\x03\x04bad"),
		"good.fig":    archive([]byte("fig-kiwi")),
	} {
		if err := os.WriteFile(filepath.Join(folder.dir(), "files", name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]restjobs.FilePiece{}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		var p restjobs.FilePiece
		if err := json.NewDecoder(req.Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		seen[p.Name] = p
		return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
	})}
	c := &remoteWorkerClient{baseURL: "http://controller", client: client, secret: secret}
	if !folder.uploadFiles(t.Context(), c, claim) || len(seen["good.fig"].Data) == 0 {
		t.Fatal("valid FIG not returned")
	}
	for _, name := range []string{"private.fig", "nested.zip", "broken.zip"} {
		if p := seen[name]; p.Refusal == "" || len(p.Data) != 0 {
			t.Errorf("%s not safely refused", name)
		}
	}
}

func TestReturnedWorkerFiles(t *testing.T) {
	claim := remoteWorkerClaim{HandIn: true, ReturnFiles: true}
	claim.Attempt.JobID = "job"
	folder := prepareHandIn(claim, t.TempDir(), false)
	if folder == nil || !strings.Contains(folder.prompt(false), "/files/") {
		t.Fatal("missing file instructions")
	}
	dir := filepath.Join(folder.dir(), "files")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, sub := range []string{"a", "b"} {
		check(os.Mkdir(filepath.Join(dir, sub), 0700))
		check(os.WriteFile(filepath.Join(dir, sub, "mock 🌱.fig"), bytes.Repeat([]byte("x"), restjobs.FilePieceBytes*2+1), 0600))
	}
	check(os.Symlink(t.TempDir(), filepath.Join(dir, "c")))
	check(os.WriteFile(filepath.Join(dir, "d.pdf"), nil, 0600))
	for i := 5; i <= 41; i++ {
		check(os.WriteFile(filepath.Join(dir, fmt.Sprintf("z%02d.png", i)), []byte("picture"), 0600))
	}
	var mu sync.Mutex
	seen := map[string][]restjobs.FilePiece{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var p restjobs.FilePiece
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		seen[p.Name] = append(seen[p.Name], p)
		if p.Index == 1 && len(seen[p.Name]) == 2 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "unused-test-value"}
	folder.uploadFiles(t.Context(), c, claim)
	if notes := folder.read(func(s string) string { return s }); notes != nil {
		t.Fatal("binary folder also sent as text")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 41 {
		t.Fatalf("reported %d files", len(seen))
	}
	for _, name := range []string{"a/mock 🌱.fig", "b/mock 🌱.fig"} {
		pieces := seen[name]
		if len(pieces) != 4 || pieces[1].Index != 1 || pieces[2].Index != 1 || !bytes.Equal(pieces[1].Data, pieces[2].Data) {
			t.Fatalf("retry %s: %d pieces", name, len(pieces))
		}
	}
	for name, want := range map[string]string{"c": "Links", "d.pdf": "empty", "z41.png": "40 files"} {
		if len(seen[name]) != 1 || !strings.Contains(seen[name][0].Refusal, want) {
			t.Errorf("missing refusal for %s", name)
		}
	}
}

package restapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/server"
)

const planSources = "/v1/folder/notebooks/plan/sources"

func notePiece(file string, offset int, data []byte, done bool) string {
	b, _ := json.Marshal(map[string]any{"upload": testUpload, "file": file, "offset": offset, "data": data, "done": done})
	return string(b)
}

func fileServer(t *testing.T) *noteServer {
	s := newNoteServer(t)
	s.report()
	t.Cleanup(s.noWorker)
	s.handler.config.FileStore = filestore.NewFolder(t.TempDir())
	return s
}

func TestPostgresNoteFilesWithoutWorker(t *testing.T) {
	s := fileServer(t)
	ctx := t.Context()
	for _, path := range []string{planPages, planSources} {
		s.want(200, "", "GET", path, "")
	}
	for _, tc := range []struct {
		path, file string
		data       []byte
	}{
		{planPictures, "a.png", testPicture(100, 'a')}, {planSources, "book.txt", bytes.Repeat([]byte("abc"), 3000)},
	} {
		first, last := notePiece(tc.file, 0, tc.data, false), notePiece(tc.file, len(tc.data), []byte("!"), true)
		s.want(200, "", "POST", tc.path, first)
		s.want(200, "", "POST", tc.path, `{"upload":"`+testUpload+`","abort":true}`)
		s.want(409, "upload_lost", "POST", tc.path, last)
		s.want(200, "", "POST", tc.path, first)
		s.want(200, "", "POST", tc.path, first)
		s.want(200, "", "POST", tc.path, last)
		s.want(200, "", "POST", tc.path, last)
	}
	files, err := s.store.ReadyNoteFiles(ctx, "plan")
	s.check(err)
	if len(files) != 2 {
		t.Fatalf("ready count %d", len(files))
	}
	for _, path := range []string{planPages, planPages + "?links=true", planSources} {
		body := s.want(200, "", "GET", path, "")
		want := "a.png"
		if path == planSources {
			want = "book.txt"
		}
		if !strings.Contains(body, want) || strings.Contains(body, files[0].Key) || strings.Contains(body, files[1].Key) {
			t.Fatal("file listing wrong")
		}
	}
	for _, query := range []string{"", "&download=true"} {
		r := s.ask("GET", planSources+"?file=book.txt"+query, "")
		if r.Code != 200 || r.Body.String() != strings.Repeat("abc", 3000)+"!" || strings.HasPrefix(r.Header().Get("Content-Disposition"), "attachment") != (query != "") {
			t.Fatal("source read", r.Code)
		}
	}
	pic := string(testPicture(100, 'a')) + "!"
	if s.want(200, "", "GET", planPictures+"/a.png", "") != pic {
		t.Fatal("wrong picture")
	}
	one := "![](a.png)"
	s.want(200, "", "PUT", planPage, saveBody(one, ""))
	archive := s.want(200, "", "GET", "/v1/folder/notebooks/plan/download", "")
	z, err := zip.NewReader(strings.NewReader(archive), int64(len(archive)))
	s.check(err)
	if len(z.File) != 2 {
		t.Fatalf("zip has %d files", len(z.File))
	}
	for _, file := range z.File {
		r, err := file.Open()
		s.check(err)
		b, err := io.ReadAll(r)
		s.check(err)
		s.check(r.Close())
		if string(b) != map[string]string{"a.png": pic, "a.md": one}[file.Name] {
			t.Error("bad zip entry", file.Name)
		}
	}
	s.want(200, "", "PUT", planPage, saveBody("two", textHash(one)))
	s.check(s.store.DeleteNoteFile(ctx, "plan", files[0].Key))
	s.want(404, "not_found", "GET", planPictures+"/a.png", "")
	keys, err := s.store.ExpiredNoteFiles(ctx, time.Now().Add(8*24*time.Hour))
	s.check(err)
	if len(keys) > 0 {
		t.Fatal("old version lost its picture")
	}
	s.want(200, "", "POST", planPage+"/history/"+noteVersionID(1)+"/restore", `{"base_hash":"`+textHash("two")+`"}`)
	if s.want(200, "", "GET", planPictures+"/a.png", "") != pic {
		t.Fatal("restore")
	}
}

func TestPostgresNoteFilesValidation(t *testing.T) {
	s := fileServer(t)
	s.want(400, "invalid_request", "POST", planPictures, notePiece("a.jpg", 0, testPicture(48, 1), true))
	for _, name := range []string{"lie.pdf", "lie.docx", "lie.txt"} {
		s.want(422, "unsupported", "POST", planSources, notePiece(name, 0, []byte("PK\x03\x04\x00"), true))
	}
	for _, path := range []string{planSources, planPictures} {
		name, code, limit := "a.png", "picture_too_large", projectsfolder.MaxPictureBytes
		if path == planSources {
			name, code, limit = "a.pdf", "source_too_large", projectsfolder.MaxSourceBytes
		}
		s.want(413, code, "POST", path, notePiece(name, limit, []byte("a"), true))
		s.want(400, "invalid_request", "POST", path, notePiece(strings.Repeat("b", 500)+name, 0, []byte("a"), true))
	}
}

func TestPostgresNoteFilesSourceConflict(t *testing.T) {
	s := fileServer(t)
	upload := notePiece("one.txt", 0, []byte("hi"), true)
	s.want(200, "", "POST", planSources, upload)
	s.want(200, "", "POST", planSources, upload)
	s.want(409, "source_exists", "POST", planSources, notePiece("one.txt", 0, bytes.Repeat([]byte("a"), 8192), false))
	s.want(409, "source_exists", "POST", planSources, notePiece("one.txt", 0, []byte("new"), true))
	missing := s.want(404, "not_found", "GET", planSources+"?file=missing.txt", "")
	s.limitFiles()
	for _, path := range []string{planSources, planSources + "?file=one.txt", planSources + "?file=one.txt&download=true", "/v1/folder/notebooks/plan/download"} {
		r := asFileUser(s.handler, "alice", "GET", path, "")
		if r.Code != 404 || r.Body.String() != missing {
			t.Errorf("revealed file: %s", path)
		}
	}
	for _, path := range []string{planSources, planPictures} {
		r := asFileUser(s.handler, "alice", "POST", path, notePiece("two.txt", 0, []byte("hi"), true))
		if r.Code != 404 || r.Body.String() != missing {
			t.Errorf("%s without access = %d %s", path, r.Code, r.Body)
		}
	}
	if files, err := s.store.ReadyNoteFiles(s.t.Context(), "plan"); err != nil || len(files) != 1 {
		t.Errorf("files after refused uploads = %v, %v", files, err)
	}
}

func (s *noteServer) limitFiles() {
	_, err := s.store.SetProjectAccess(s.t.Context(), restjobs.ProjectAccessChange{Alias: "plan", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"})
	s.check(err)
}

type slowNoteRead struct {
	filestore.Store
	during func()
}

func (f slowNoteRead) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	f.during()
	return f.Store.Get(ctx, key)
}

func TestPostgresNoteFilesAccessDuringRead(t *testing.T) {
	s := fileServer(t)
	s.want(200, "", "POST", planPictures, notePiece("a.png", 0, testPicture(100, 1), true))
	s.handler.config.FileStore = slowNoteRead{s.handler.config.FileStore, s.limitFiles}
	r := asFileUser(s.handler, "alice", "GET", planPictures+"/a.png", "")
	if r.Code != 404 {
		t.Fatalf("after losing access: %d", r.Code)
	}
}

type interruptedStore struct {
	filestore.Store
	after  func(string)
	failAt string
}

func (f interruptedStore) Put(ctx context.Context, key string, r io.Reader, n int64, sum string) error {
	switch f.failAt {
	case "before":
		return errors.New(key)
	case "during":
		_, _ = io.CopyN(io.Discard, r, n/2)
		return errors.New(key)
	}
	if err := f.Store.Put(ctx, key, r, n, sum); err != nil {
		return err
	}
	if f.after != nil {
		f.after(key)
	}
	if f.failAt == "after" {
		return errors.New(key)
	}
	return nil
}

func TestPostgresNoteFilesInterrupted(t *testing.T) {
	s := fileServer(t)
	ctx := t.Context()
	objects := s.handler.config.FileStore
	upload := notePiece("a.png", 0, testPicture(100, 1), true)
	s.handler.config.FileStore = nil
	s.want(503, "file_unavailable", "POST", planPictures, upload)
	s.want(200, "", "PUT", planPage, saveBody("works", ""))
	s.want(200, "", "GET", planPage, "")
	for _, where := range []string{"before", "during", "after"} {
		s.handler.config.FileStore = interruptedStore{Store: objects, failAt: where}
		body := s.want(503, "file_unavailable", "POST", planPictures, upload)
		var key string
		s.check(s.db.QueryRow(`SELECT object_key FROM factory_note_files WHERE state='pending' ORDER BY created_us DESC LIMIT 1`).Scan(&key))
		if strings.Contains(body, key) {
			t.Fatal("exposed key")
		}
		s.want(404, "not_found", "GET", planPictures+"/a.png", "")
	}
	// The server died with bytes but no publication. A new server must be able to retry the same file.
	s.handler = newPostgresRemoteWorkerHandler(t, s.store)
	s.handler.config.FileStore = objects
	s.want(200, "", "POST", planPictures, upload)
	files, err := s.store.ReadyNoteFiles(ctx, "plan")
	s.check(err)
	if len(files) != 1 {
		t.Fatal("retry")
	}
	s.handler.config.FileStore = nil
	s.want(503, "file_unavailable", "GET", planPictures+"/a.png", "")
	s.handler.config.FileStore = corruptNoteStore{objects}
	s.want(503, "file_unavailable", "GET", planPictures+"/a.png", "")
	s.handler.config.FileStore = objects
	s.check(objects.Delete(ctx, files[0].Key))
	s.want(503, "file_unavailable", "GET", planPictures+"/a.png", "")
	s.want(200, "", "POST", planPictures, upload)
	s.want(200, "", "GET", planPictures+"/a.png", "")
}

func TestPostgresNoteFilesLastPieceAgain(t *testing.T) {
	s := fileServer(t)
	added := func(want int, code, upload string) string {
		var picture projectsfolder.Picture
		s.check(json.Unmarshal([]byte(s.want(want, code, "POST", planPictures, upload)), &picture))
		return picture.File
	}
	end := []byte("the same end")
	last := notePiece("a.png", 100, end, true)
	for n, name := range []string{"a.png", "a 2.png"} {
		id := strings.Repeat(string("cd"[n]), len(testUpload))
		mine := func(piece string) string { return strings.Replace(piece, testUpload, id, 1) }
		added(200, "", mine(notePiece("a.png", 0, testPicture(100, byte(n+1)), false)))
		if got := added(200, "", mine(last)); got != name {
			t.Fatalf("picture %d is %q", n, got)
		}
	}
	for n, name := range []string{"a.png", "a 2.png"} {
		if got := added(200, "", strings.Replace(last, testUpload, strings.Repeat(string("cd"[n]), len(testUpload)), 1)); got != name {
			t.Fatalf("sent again, picture %d is %q", n, got)
		}
	}
	added(409, "upload_lost", last) // Its first pieces never came.
}

func TestPostgresNoteFilesAccessDuringDownload(t *testing.T) {
	s := fileServer(t)
	for _, name := range []string{"secret-a.png", "secret-b.png"} {
		s.want(200, "", "POST", planPictures, notePiece(name, 0, testPicture(100, name[7]), true))
	}
	var once sync.Once
	s.handler.config.FileStore = slowNoteRead{s.handler.config.FileStore, func() { once.Do(s.limitFiles) }}
	r := asFileUser(s.handler, "alice", "GET", "/v1/folder/notebooks/plan/download", "")
	if strings.Contains(r.Body.String(), "secret-") || strings.Contains(r.Body.String(), zipLeftOutFile) {
		t.Fatal("names after losing access")
	}
}

type corruptNoteStore struct{ filestore.Store }

func (corruptNoteStore) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(testPicture(100, 2))), nil
}

func asFileUser(h *Handler, user, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(w, req, restserver.Principal{ID: user, Role: "submitter"})
	return w
}

func TestPostgresNoteFilesTwoServers(t *testing.T) {
	s := fileServer(t)
	other := newPostgresRemoteWorkerHandler(t, s.store)
	other.config.FileStore = s.handler.config.FileStore
	for _, path := range []string{planPictures, planSources} {
		results := make(chan *httptest.ResponseRecorder, 2)
		for i, h := range []*Handler{s.handler, other} {
			go func() {
				user := []string{"alice", "bob"}[i]
				name, data := "same.png", testPicture(30, byte(i))
				if path == planSources {
					name, data = "same.txt", []byte(user)
				}
				results <- asFileUser(h, user, "POST", path, notePiece(name, 0, data, true))
			}()
		}
		a, b := <-results, <-results
		if path == planPictures {
			if a.Code != 200 || b.Code != 200 || !strings.Contains(a.Body.String()+b.Body.String(), "same 2.png") {
				t.Errorf("pictures: %s %s", a.Body, b.Body)
			}
			s.want(200, "", "POST", path, notePiece("same.png", 0, testPicture(30, 0), true))
		} else if !(a.Code == 200 && b.Code == 409 || a.Code == 409 && b.Code == 200) {
			t.Errorf("sources: %s %s", a.Body, b.Body)
		}
	}
	files, err := s.store.ReadyNoteFiles(t.Context(), "plan")
	s.check(err)
	if len(files) != 3 {
		t.Fatalf("%d files", len(files))
	}
}

func TestPostgresNoteFilesChangeDuringWrite(t *testing.T) {
	s := fileServer(t)
	ctx := t.Context()
	objects := s.handler.config.FileStore
	upload := notePiece("a.png", 0, testPicture(100, 1), true)
	s.handler.config.FileStore = interruptedStore{Store: objects, after: func(key string) {
		var state string
		s.check(s.db.QueryRow(`SELECT state FROM factory_note_files WHERE object_key=$1`, key).Scan(&state))
		if state != "pending" {
			t.Fatal(state)
		}
		_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='worker',state='copying' WHERE notebook='plan'`)
		s.check(err)
	}}
	s.want(409, "notebook_busy", "POST", planPictures, upload)
	_, err := s.db.Exec(`UPDATE factory_notebook_homes SET home='database',state='ready' WHERE notebook='plan'`)
	s.check(err)
	s.handler.config.FileStore = interruptedStore{Store: objects, after: func(string) {
		s.limitFiles()
	}}
	missing := s.want(404, "not_found", "GET", planPictures+"/a.png", "")
	r := asFileUser(s.handler, "alice", "POST", planPictures, upload)
	if r.Code != 404 || r.Body.String() != missing {
		t.Fatalf("access changed: %d %s", r.Code, r.Body)
	}
	files, err := s.store.ReadyNoteFiles(ctx, "plan")
	s.check(err)
	if len(files) > 0 {
		t.Fatal("published without access")
	}
	s.handler.config.FileStore = objects
	s.want(200, "", "POST", planPictures, upload)
	r = asFileUser(s.handler, "alice", "GET", planPictures+"/a.png", "")
	if r.Code != 404 || r.Body.String() != missing {
		t.Error("revealed hidden picture")
	}
}

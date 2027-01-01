package restapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestReturnedArchiveLimits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		size  uint64
		body  string
	}{{"too many", 1001, 0, ""}, {"too large", 1, 201 << 20, ""}, {"nested", 1, 0, "PK\x03\x04hidden"}, {"damaged", 1, 1, ""}} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			w := zip.NewWriter(&b)
			for i := range tc.count {
				f, err := w.CreateRaw(&zip.FileHeader{Name: fmt.Sprint(i), CRC32: crc32.ChecksumIEEE([]byte(tc.body)), UncompressedSize64: tc.size + uint64(len(tc.body)), CompressedSize64: uint64(len(tc.body))})
				if err != nil {
					t.Fatal(err)
				}
				if _, err = f.Write([]byte(tc.body)); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if returnedType("design.zip", b.Bytes()) != "" {
				t.Fatal("accepted unchecked ZIP")
			}
		})
	}
}

func TestReturnedTypes(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	if returnedType("Hello world.png", b.Bytes()) != "image/png" || returnedType("wrong.mp4", b.Bytes()) != "" || returnedType("broken.png", b.Bytes()[:36]) != "" || returnedType("script.jpg", []byte("<html>")) != "" || returnedType("x.svg", []byte("<svg/>")) != "" {
		t.Fatal("invalid media accepted or valid picture refused")
	}
}

type manyReturns struct{ *restjobs.PostgresStore }

func (m manyReturns) ReturnedFiles(_ context.Context, project, thread, name, job string) ([]restjobs.ReturnedFile, error) {
	var files []restjobs.ReturnedFile
	for i := range 120 {
		files = append(files, restjobs.ReturnedFile{Project: project, Thread: thread, Job: fmt.Sprintf("run-%d", i/40), Name: fmt.Sprintf("design-%d.fig", i%40), Media: "application/octet-stream"})
	}
	return files, nil
}

func TestPostgresReturnedCommentHistory(t *testing.T) {
	test := newHandInTest(t)
	_, thread := test.run()
	code := restjobs.AssetRef{Kind: restjobs.AssetCode, Ref: "widget"}
	number, _ := assetNumber(test.h.assetIDs(code)[code])
	if err := test.store.LinkThreadAsset(t.Context(), thread, restjobs.ThreadAsset{Number: number, Origin: restjobs.ThreadAssetRun, AddedByKind: "agent", AddedBy: "pi"}); err != nil {
		t.Fatal(err)
	}
	test.h.manager = manyReturns{test.store}
	detail := httptest.NewRecorder()
	test.h.ServeAsDashboardSubmitter(detail, httptest.NewRequest(http.MethodGet, "/v1/threads/"+thread, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	var ticket struct {
		Assets []returnedLine `json:"assets"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &ticket); err != nil || len(ticket.Assets) == 0 || ticket.Assets[0].Kind != "code" {
		t.Fatalf("newer code asset hidden by older downloads: %v (%d assets)", err, len(ticket.Assets))
	}
	for i := range 3 {
		if n := strings.Count(detail.Body.String(), fmt.Sprintf(`"job_id":"run-%d"`, i)); n != 40 {
			t.Errorf("status %d, run %d: got %d of 40", detail.Code, i, n)
		}
	}
}

func TestReturnedFileAccess(t *testing.T) {
	store, db := openLeakDatabaseWithSQL(t)
	w := newLeakWorldWithStore(t, store)
	w.handler.config.FileStore = filestore.NewFolder(t.TempDir())
	data := []byte("fig-kiwi private design")
	other := []byte("fig-kiwi newer ticket")
	put := func(ticket string, body []byte, stamp int) string {
		t.Helper()
		thread, job := w.run("alice", limitedProject, ticket)
		key, digest := filestore.NewKey(), fmt.Sprintf("%x", sha256.Sum256(body))
		if err := w.handler.config.FileStore.Put(t.Context(), key, bytes.NewReader(body), int64(len(body)), digest); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), `INSERT INTO factory_returned_files (job_id,thread_id,project,name,size_bytes,sha256,parts,media,changed_us) VALUES ($1,$2,$3,'design.fig',$4,$5,$6,'application/octet-stream',$7)`, job, thread, limitedProject, len(body), digest, key+":"+digest, stamp); err != nil {
			t.Fatal(err)
		}
		return job
	}
	first := put(leakMarker, data, 1)
	second := put(leakMarker+" second", other, 2)
	id := w.assetID(restjobs.AssetFile, limitedProject+"/design.fig")
	w.limit("alice")
	for version, want := range map[string][]byte{"current": other, first: data, second: other} {
		allowed := w.ask(leakCaller{"alice", true}, "GET", "/v1/assets/"+id+"/content/"+version, "")
		if allowed.Code != http.StatusOK || !bytes.Equal(allowed.Body.Bytes(), want) {
			t.Fatalf("member could not download %s: %d", version, allowed.Code)
		}
		for _, caller := range []leakCaller{{"bob", true}, {"bob", false}} {
			get := func(asset string) *httptest.ResponseRecorder {
				return w.ask(caller, "GET", "/v1/assets/"+asset+"/content/"+version, "")
			}
			got, missing := get(id), get("A-999999")
			if got.Code != http.StatusNotFound || got.Body.String() != missing.Body.String() {
				t.Errorf("private file response differs from missing file: %d", got.Code)
			}
		}
	}
}

func TestPostgresReturnedFiles(t *testing.T) {
	for _, mention := range []bool{false, true} {
		t.Run(fmt.Sprint(mention), func(t *testing.T) {
			test := newHandInTest(t)
			objects := filestore.NewFolder(t.TempDir())
			test.h.config.FileStore = objects
			var claim postgresHTTPWorkerClaim
			var thread string
			if mention {
				claim, thread, _ = test.mention("alice")
			} else {
				claim, thread = test.run()
			}
			data := []byte("%PDF-1.5\n" + strings.Repeat("x", restjobs.FilePieceBytes) + "%%EOF")
			piece := restjobs.FilePiece{Name: "plans/Mock up 🌿.pdf", Size: len(data), Sum: fmt.Sprintf("%x", sha256.Sum256(data)), Data: data[:restjobs.FilePieceBytes]}
			send := func(want int) {
				t.Helper()
				a, _ := json.Marshal(claim.Attempt)
				b, _ := json.Marshal(piece)
				body := string(a[:len(a)-1]) + "," + string(b[1:])
				r := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/file", body, remoteTestSecret)
				if r.Code != want {
					t.Fatalf("file upload: %d, want %d", r.Code, want)
				}
			}
			test.h.config.FileStore = filestore.NewFolder("/dev/null")
			send(503)
			test.h.config.FileStore = objects
			send(204)
			send(204)
			if list, err := test.store.ReturnedFiles(t.Context(), "widget", thread, "", ""); err != nil || len(list) != 0 {
				t.Fatalf("partial upload visible: %d, %v", len(list), err)
			}
			test.restart()
			test.h.config.FileStore = objects
			if !mention {
				if _, err := test.store.Cancel(claim.Job.ID); err != nil {
					t.Fatal(err)
				}
			}
			piece.Index = 1
			piece.Data = data[restjobs.FilePieceBytes:]
			send(204)
			send(204)
			list, err := test.store.ReturnedFiles(t.Context(), "widget", thread, "", "")
			if err != nil || len(list) != 1 {
				t.Fatalf("files: %d %v", len(list), err)
			}
			bad := []byte("broken")
			piece = restjobs.FilePiece{Name: "broken.png", Size: len(bad), Data: bad, Sum: fmt.Sprintf("%x", sha256.Sum256(bad))}
			send(422)
			send(422)
			piece = restjobs.FilePiece{Name: "empty.png", Refusal: "File is empty."}
			send(204)
			status := "canceled"
			if mention {
				status = "failed"
			}
			finish := strings.Replace(postgresHTTPFinishBody(claim), "succeeded", status, 1)
			if r := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", finish, remoteTestSecret); r.Code != http.StatusOK {
				t.Fatalf("finish %s: %d", status, r.Code)
			}
			detail := httptest.NewRecorder()
			test.h.ServeAsDashboardSubmitter(detail, httptest.NewRequest(http.MethodGet, "/v1/threads/"+thread, nil), restserver.Principal{ID: "alice", Role: "submitter"})
			if detail.Code != 200 || !strings.Contains(detail.Body.String(), `"group":"changed"`) || !strings.Contains(detail.Body.String(), `"kind":"file"`) || !strings.Contains(detail.Body.String(), `"refusal":"File is empty."`) {
				t.Fatalf("ticket %d missing file or refusal", detail.Code)
			}
			id := test.h.assetIDs(list[0].Ref())[list[0].Ref()]
			url := "/v1/assets/" + id + "/content/" + claim.Job.ID
			r := principalRequest(test.h, http.MethodGet, url, "", namedPrincipalToken("alice"))
			if r.Code != 200 || !bytes.Equal(r.Body.Bytes(), data) || r.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(r.Header().Get("Content-Disposition"), "attachment") {
				t.Fatalf("download: %d, bytes %d", r.Code, r.Body.Len())
			}
			if r := principalRequest(test.h, http.MethodGet, url, "", ""); r.Code == 200 {
				t.Fatal("anonymous file access")
			}
			if _, err := test.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"bob"}, ChangedBy: "admin"}); err != nil {
				t.Fatal(err)
			}
			if r := principalRequest(test.h, http.MethodGet, url, "", namedPrincipalToken("alice")); r.Code != 404 || strings.Contains(r.Body.String(), piece.Name) {
				t.Fatalf("saved link after revocation: %d", r.Code)
			}
		})
	}
}

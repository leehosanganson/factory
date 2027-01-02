package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/webresearch"
)

func wordFile(t *testing.T, text string) []byte {
	t.Helper()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	part, err := archive.Create("word/document.xml")
	if err == nil {
		_, err = part.Write([]byte(`<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:body></w:document>`))
	}
	if err != nil || archive.Close() != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A ticket on notes in the database gets its documents and web pages, and its result waits for a person.
func TestPostgresWorkingSources(t *testing.T) {
	for _, test := range []struct {
		name     string
		sources  []string
		research string // "", "pages", "refused", "none" or "failed"; or "access", "stop" or "stop-fault", which happen during the search
		script   string
		failure  restjobs.Failure
	}{
		{"documents and web", []string{"Site plan.txt", "Budget.docx", "big.csv"}, "pages", `
test "$(cat "$REF/Site plan.txt")" = measured
grep -q '^Text taken from Budget.docx' "$REF/Budget.docx.text"
grep -q 'nine hundred' "$REF/Budget.docx.text"
test "$(wc -c < "$REF/big.csv")" -eq 2500000
grep -q '^URL: https://example.org/one' "$REF"/web-*-1.md
test ! -e "$REF/private.txt"
test ! -e .factory-sources
`, ""},
		{"one document", []string{"Site plan.txt"}, "", `test "$(ls "$REF" | wc -l)" -eq 1`, ""},
		{"only web", nil, "pages", `test "$(ls "$REF" | wc -l)" -eq 2`, ""},
		{"web pages that cannot be kept", nil, "refused", `test -z "$REF"`, ""},
		{"nothing found", nil, "none", `test -z "$REF"`, ""},
		{"search failed", []string{"Site plan.txt"}, "failed", `test "$(ls "$REF" | wc -l)" -eq 1`, ""},
		{"document removed", []string{"Site plan.txt", "removed.txt"}, "pages", "", restjobs.FailureDocument},
		{"document lost", []string{"lost.txt"}, "", "", restjobs.FailureDocument},
		{"broken Word file", []string{"broken.docx"}, "", "", restjobs.FailureDocument},
		{"access lost during the search", []string{"Site plan.txt"}, "access", "", restjobs.FailureAccess},
		{"stopped during the search", []string{"Site plan.txt"}, "stop", "", ""},
		{"stopped while the Controller is away for a moment", []string{"Site plan.txt"}, "stop-fault", "", ""},
		{"no answer for a document", []string{"Site plan.txt"}, "document-fault", "", restjobs.FailureStart},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			s := runtimePostgresStore(t)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			files := filestore.NewFolder(t.TempDir())
			h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: files})
			check(err)
			s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
			check(s.CreateNotebook(ctx, "journal", "Journal"))
			_, err = s.CreateNote(ctx, "journal", "pages/start.md", "first", restjobs.NoteChange{Actor: projectsfolder.ActorYou})
			check(err)
			for name, data := range map[string][]byte{
				"Site plan.txt": []byte("measured"), "Budget.docx": wordFile(t, "nine hundred"), "big.csv": bytes.Repeat([]byte("1,2,3\n1,2\n"), 250000),
				"private.txt": []byte("not for this ticket"), "lost.txt": []byte("lost"), "broken.docx": []byte("PK\x03\x04broken"),
			} {
				file := restjobs.NoteFile{Key: filestore.NewKey(), Notebook: "journal", Kind: restjobs.NoteSource, Name: name, MediaType: "text/plain", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
				check(s.BeginNoteFile(ctx, file))
				if name != "lost.txt" {
					check(files.Put(ctx, file.Key, bytes.NewReader(data), file.Size, file.SHA256))
				}
				check(s.PublishNoteFile(ctx, file.Key))
			}
			_, _, err = s.AdmitSessionThreadAs("first", "alice", restjobs.Request{Repository: "journal", Task: "write it up", Sources: test.sources, WebResearch: test.research != ""})
			check(err)
			var fault atomic.Value
			fault.Store("none")
			if test.research == "document-fault" {
				fault.Store("/note-file")
			}
			var stopping sync.RWMutex
			c := notesClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stopping.RLock()
				defer stopping.RUnlock()
				if fail := fault.Load().(string); strings.HasSuffix(r.URL.Path, fail) && fault.CompareAndSwap(fail, "none") {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				h.ServeHTTP(w, r)
			}))
			stopped := strings.HasPrefix(test.research, "stop")
			claimed := ""
			c.research = func(_ context.Context, query string) ([]webresearch.Page, error) {
				if query != "write it up" {
					t.Errorf("searched for %q", query)
				}
				switch test.research {
				case "access":
					copies, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "*", "*", workingNotesRoot, "run-*", "*", projectsfolder.SourcesWorkDirName, "*"))
					if len(copies) != 1 {
						t.Error("the document was not there before the search", copies)
					}
					_, err := s.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: "journal", Limited: true, Members: []string{"bob"}, KnownAliases: []string{"journal"}, ChangedBy: "admin"})
					check(err)
				case "stop", "stop-fault":
					// A heartbeat between the two steps would already say that the job is stopped.
					stopping.Lock()
					_, err := s.Cancel(claimed)
					if test.research == "stop-fault" {
						fault.Store("/heartbeat")
					}
					stopping.Unlock()
					check(err)
				case "failed":
					return nil, errors.New("search failed")
				case "none":
					return nil, nil
				case "refused":
					return []webresearch.Page{{URL: "https://example.org/one", Text: "a\x00b"}}, nil
				}
				return []webresearch.Page{{URL: "https://example.org/one", Title: "One", Retrieved: time.Now(), Text: strings.Repeat("long ", 40<<10)}, {URL: "https://example.org/two", Text: "short"}}, nil
			}
			claim, err := c.claim(ctx, "run")
			check(err)
			if claim == nil || !claim.WorkingNotes {
				t.Fatal("the Worker did not get the ticket")
			}
			claimed = claim.Job.ID
			ran := filepath.Join(t.TempDir(), "ran")
			program := filepath.Join(t.TempDir(), "agent")
			check(os.WriteFile(program, []byte(`#!/bin/sh
set -eu
prompt=$(cat)
touch `+ran+`
REF=$(printf '%s' "$prompt" | sed -n -e 's|.*Copies are in \(.*\)/:$|\1|p' -e 's|.*for this request in \(.*\)/: web-.*|\1|p' | head -1)
`+test.script+`
echo written > pages/new.md
printf '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}\n'
`), 0700))
			config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "pi", Executable: program}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 8192}}
			check(runRemoteWorkerAttempt(ctx, config, c, *claim))
			job, err := s.Get(claim.Job.ID)
			check(err)
			_, missing := os.Stat(ran)
			kept := 0
			found, err := s.ReadyNoteFiles(ctx, "journal")
			check(err)
			for _, file := range found {
				if strings.HasPrefix(file.Name, "web-"+job.ID[:8]+"-") {
					kept++
				}
			}
			if want := map[string]int{"pages": 2}[test.research]; kept != want && test.failure == "" {
				t.Errorf("kept %d web pages, want %d", kept, want)
			}
			parent, err := ServerResultsBase()
			check(err)
			if entries, err := os.ReadDir(filepath.Join(parent, workingNotesRoot)); err != nil || len(entries) != 0 {
				t.Error("copies left on the Worker", err)
			}
			if test.failure != "" || stopped {
				want := restjobs.StatusFailed
				if stopped {
					want = restjobs.StatusCanceled
				}
				if job.Status != want || job.Failure() != test.failure || !os.IsNotExist(missing) || kept != 0 || test.research == "stop-fault" && fault.Load() != "none" {
					t.Fatalf("outcome %v %q, agent ran %v, %d pages kept", job.Status, job.Failure(), missing == nil, kept)
				}
				return
			}
			if job.Status != restjobs.StatusSucceeded {
				t.Fatalf("outcome %v %+v", job.Status, job.Verification)
			}
			changes, _, _, err := s.ReviewProposal(ctx, job.ID, "journal", "admin")
			check(err)
			if len(changes) != 1 || changes[0].Path != "pages/new.md" {
				t.Fatalf("proposal = %+v", changes)
			}
		})
	}
}

func TestNoteSourcesOffer(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	research := func(context.Context, string) ([]webresearch.Page, error) { return nil, nil }
	for _, test := range []struct {
		name              string
		sandbox           *sandboxExecutor
		research          bool
		documents, search string
	}{
		{"plain", nil, false, "1", ""},
		{"with search", nil, true, "1", "1"},
		{"old image", &sandboxExecutor{}, true, "", ""},
		{"new image", &sandboxExecutor{workingNotes: true}, true, "1", "1"},
	} {
		c := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test", threadSessions: true, sandbox: test.sandbox}
		if test.research {
			c.research = research
		}
		if _, err := c.do(t.Context(), http.MethodPost, "/v1/worker/claims", struct{}{}, nil); err != nil {
			t.Fatal(err)
		}
		if got.Get("Factory-Note-Sources") != test.documents || got.Get("Factory-Note-Research") != test.search {
			t.Errorf("%s: %q, %q", test.name, got.Get("Factory-Note-Sources"), got.Get("Factory-Note-Research"))
		}
		if got.Get("Factory-Notes-Hand-In") != test.documents {
			t.Errorf("%s: hand-in %q", test.name, got.Get("Factory-Notes-Hand-In"))
		}
	}
}

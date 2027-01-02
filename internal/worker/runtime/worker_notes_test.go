package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func notesClient(t *testing.T, handler http.Handler) *remoteWorkerClient {
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: folderTestSecret, workerID: "folder-worker", bootID: "folder-boot", repositories: []string{"widget"}, threadSessions: true}
}

func TestPostgresWorkerNotesOnDisk(t *testing.T) {
	ctx := t.Context()
	s, expire := runtimePostgresStoreWithExpiry(t)
	objects := filestore.NewFolder(t.TempDir())
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: objects})
	check(err)
	s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	check(s.CreateNotebook(ctx, "plan", "Plan"))
	check(s.ChangeProjectGroups(ctx, "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		group, err := tx.Create(ctx, "Home", "")
		if err != nil {
			return err
		}
		if err = tx.PlaceFolder(ctx, "widget", group, false); err != nil {
			return err
		}
		return tx.PlaceFolder(ctx, "plan", group, false)
	}))
	picture := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("x"), 512<<10)...)
	key := filestore.NewKey()
	sum := fmt.Sprintf("%x", sha256.Sum256(picture))
	size := int64(len(picture))
	check(s.BeginNoteFile(ctx, restjobs.NoteFile{Key: key, Notebook: "plan", Kind: restjobs.NotePicture, Name: "a.png", Size: size, SHA256: sum}))
	check(objects.Put(ctx, key, bytes.NewReader(picture), size, sum))
	check(s.PublishNoteFile(ctx, key))
	files := map[string]string{"a.md": "# A\n![picture](a.png)", "b.md": "# B", "c.md": strings.Repeat("<", 256<<10), "d.md": strings.Repeat("<", 256<<10), "e.md": strings.Repeat("<", 256<<10)}
	for name, body := range files {
		_, err = s.CreateNote(ctx, "plan", "pages/"+name, body, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
		check(err)
	}
	_, _, err = s.AdmitSessionThreadAs("read", "admin", restjobs.Request{Repository: "widget", Task: "read"})
	check(err)
	client := notesClient(t, h)
	claim, err := client.claim(ctx, "read")
	check(err)
	if claim == nil {
		t.Fatal("no job")
	}
	output := resolvedTempDir(t)
	copyNotes := func() (string, string, []restjobs.RunNote) {
		return notesForAgent(ctx, restserver.RemoteWorkerConfig{}, *claim, output, false)
	}
	dir, prompt, notes := copyNotes()
	if dir == "" || prompt != projectNotesPrompt(dir) || len(notes) != len(files) {
		t.Fatalf("got %d notes or missing prompt", len(notes))
	}
	files["a.png"] = string(picture)
	index, err := os.ReadFile(filepath.Join(dir, projectNotesIndex))
	check(err)
	for name, want := range files {
		data, err := os.ReadFile(filepath.Join(dir, "plan", name))
		check(err)
		if string(data) != want || !bytes.Contains(index, []byte(name)) {
			t.Errorf("missing from index or wrong bytes: %s", name)
		}
	}
	check(removeProjectNotes(output))
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("copy survived cleanup")
	}
	expire(claim.Job.ID)
	if dir, _, _ := copyNotes(); dir != "" {
		t.Fatal("expired attempt kept reading")
	}
}

func mockNotesClaim(t *testing.T, batch any, data []byte) *remoteWorkerClaim {
	t.Helper()
	client := notesClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/worker/claims":
			if r.Header.Get("Factory-Database-Notes") != "1" {
				t.Error("no capability")
			}
			job := notesClaim("widget", 1)
			job.FolderProject = nil
			body, _ := json.Marshal(job)
			var fields map[string]any
			_ = json.Unmarshal(body, &fields)
			fields["database_notes"] = []remoteWorkerNotebook{{"plan", "Plan"}}
			_ = json.NewEncoder(w).Encode(fields)
		case strings.HasSuffix(r.URL.Path, "/notes"):
			if batch == nil {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(batch)
		case strings.HasSuffix(r.URL.Path, "/note-file"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		default:
			t.Error("unknown call")
		}
	}))
	claim, err := client.claim(t.Context(), "read")
	if err != nil || claim == nil {
		t.Fatalf("no claim: %v", err)
	}
	return claim
}

func TestWorkerNotesOlderController(t *testing.T) {
	client := notesClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Factory-Working-Notes") != "1" {
			t.Error("missing working notes offer")
		}
		// A strict Controller from before the header still accepts the same JSON fields.
		var request struct {
			ClaimID        string   `json:"claim_id"`
			WorkerID       string   `json:"worker_id"`
			BootID         string   `json:"boot_id"`
			Repositories   []string `json:"repositories"`
			ThreadSessions bool     `json:"thread_sessions"`
			ChecksPresets  bool     `json:"checks_presets"`
			ExecutionReady bool     `json:"execution_ready"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			t.Errorf("strict claim: %v", err)
			w.WriteHeader(400)
			return
		}
		job := notesClaim("widget", 1)
		job.FolderProject = nil
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(job)
	}))
	claim, err := client.claim(t.Context(), "read")
	if err != nil || claim == nil || len(claim.DatabaseNotes) != 0 {
		t.Fatalf("older claim rejected: %v", err)
	}
}

func TestWorkerNotesProtocol(t *testing.T) {
	page := func(path string) map[string]any { return map[string]any{"path": path, "text": []byte("# Page")} }
	one := page("pages/One.md")
	data := []byte("\x89PNG\r\n\x1a\n")
	picture := func(name string, size int) map[string]any {
		return map[string]any{"file": name, "size": size, "sha256": strings.Repeat("0", 64)}
	}
	for name, batch := range map[string]any{
		"refusal":           nil,
		"traversal":         map[string]any{"pages": []any{page("pages/../evil.md")}},
		"twins":             map[string]any{"pages": []any{one, page("pages/one.md")}},
		"bad cursor":        map[string]any{"pages": []any{one}, "next": "pages/other.md"},
		"picture traversal": map[string]any{"pages": []any{one}, "pictures": []any{picture("../a.png", len(data))}},
		"picture twins":     map[string]any{"pages": []any{one}, "pictures": []any{picture("a.png", len(data)), picture("A.png", len(data))}},
	} {
		t.Run(name, func(t *testing.T) {
			claim := mockNotesClaim(t, batch, data)
			dir, prompt, notes := notesForAgent(t.Context(), restserver.RemoteWorkerConfig{}, *claim, resolvedTempDir(t), false)
			if dir != "" || prompt != "" || len(notes) > 0 {
				t.Fatal("accepted bad copy")
			}
		})
	}
	wrongSize := picture("a.png", len(data)-1)
	wrongSize["sha256"] = fmt.Sprintf("%x", sha256.Sum256(data))
	for _, bad := range []any{wrongSize, picture("a.png", len(data))} {
		claim := mockNotesClaim(t, map[string]any{"pages": []any{one}, "pictures": []any{bad}}, data)
		dir, _, notes := notesForAgent(t.Context(), restserver.RemoteWorkerConfig{}, *claim, resolvedTempDir(t), false)
		index, _ := os.ReadFile(filepath.Join(dir, projectNotesIndex))
		if len(notes) != 1 || !bytes.Contains(index, []byte(`Pictures left out: "plan/a.png"`)) {
			t.Error("bad picture not listed as missing")
		}
		if _, err := os.Stat(filepath.Join(dir, "plan", "a.png")); !os.IsNotExist(err) {
			t.Error("bad picture written")
		}
	}
}

func TestWorkerNotesMixedCountAndPictureBytes(t *testing.T) {
	root := resolvedTempDir(t)
	folder, err := openProjectsFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	page := map[string]any{"path": "pages/old.md", "text": []byte("---\ntype: decision\n---\n# Important")}
	data := testPNG(128, "picture")
	picture := map[string]any{"file": "old.png", "updated_at": time.Unix(1, 0), "size": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}
	claim := mockNotesClaim(t, map[string]any{"pages": []any{page}, "pictures": []any{picture}}, data)
	for n, count := range []int{200, 200, 100} {
		alias, err := folder.NewNotebook(t.Context(), fmt.Sprintf("Local %d", n), "blank")
		if err != nil {
			t.Fatal(err)
		}
		pages := filepath.Join(root, alias, "pages")
		if err := os.RemoveAll(pages); err != nil {
			t.Fatal(err)
		}
		for i := range count {
			writeNote(t, root, alias, fmt.Sprintf("p%d.md", i), "# Page", i)
		}
		if n == 0 {
			for i := range 4 {
				mustWrite(t, filepath.Join(pages, fmt.Sprintf("%d.png", i)), string(testPNG(8<<20, "local")), 0600)
			}
		}
		claim.ProjectNotes = append(claim.ProjectNotes, remoteWorkerNotebook{alias, "Local"})
	}
	dir, _, notes := notesForAgent(t.Context(), restserver.RemoteWorkerConfig{ProjectsFolder: root}, *claim, resolvedTempDir(t), false)
	index, _ := os.ReadFile(filepath.Join(dir, projectNotesIndex))
	if len(notes) != 500 || notes[499].File != "old.md" || !bytes.Contains(index, []byte("Pages left out: 1")) || !bytes.Contains(index, []byte(`Pictures left out: "plan/old.png"`)) {
		t.Fatalf("mixed limits: got %d notes, missing omissions or decision", len(notes))
	}
}

func TestWorkerNotesMixed(t *testing.T) {
	root := resolvedTempDir(t)
	folder, err := openProjectsFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	alias, err := folder.NewNotebook(t.Context(), "Local", "blank")
	if err != nil {
		t.Fatal(err)
	}
	pages := filepath.Join(root, alias, "pages")
	if err := os.RemoveAll(pages); err != nil {
		t.Fatal(err)
	}
	for i := range 32 {
		writeNote(t, root, alias, fmt.Sprintf("%02d.md", i), strings.Repeat("a", (256<<10)-64), i)
	}
	data := []byte("\x89PNG\r\n\x1a\n")
	for i := range 100 {
		mustWrite(t, filepath.Join(pages, fmt.Sprintf("%02d.png", i)), string(data), 0600)
	}
	batch := map[string]any{"pages": []any{map[string]any{"path": "pages/old.md", "text": []byte("---\ntype: decision\n---\n# Important\n" + strings.Repeat("b", 4096))}}, "pictures": []any{map[string]any{"file": "old.png", "updated_at": time.Unix(1, 0), "size": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))}}}
	claim := mockNotesClaim(t, batch, data)
	claim.ProjectNotes = []remoteWorkerNotebook{{alias, "Local"}}
	dir, _, notes := notesForAgent(t.Context(), restserver.RemoteWorkerConfig{ProjectsFolder: root}, *claim, resolvedTempDir(t), false)
	index, _ := os.ReadFile(filepath.Join(dir, projectNotesIndex))
	if len(notes) != 32 || notes[31].File != "old.md" || !bytes.Contains(index, []byte("Pages left out: 1")) || !bytes.Contains(index, []byte(`Pictures left out: "plan/old.png"`)) {
		t.Fatalf("mixed limits: got %d notes, missing omissions or decision", len(notes))
	}
}

func TestWorkerNotesRefusedNotebookKeepsTheOthers(t *testing.T) {
	root := resolvedTempDir(t)
	folder, err := openProjectsFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	alias, err := folder.NewNotebook(t.Context(), "Local", "blank")
	if err != nil {
		t.Fatal(err)
	}
	writeNote(t, root, alias, "Kept.md", "still here", 1)
	claim := mockNotesClaim(t, nil, nil)
	claim.ProjectNotes = []remoteWorkerNotebook{{alias, "Local"}}
	claim.DatabaseNotes[0].Title = "Private now"
	dir, _, notes := notesForAgent(t.Context(), restserver.RemoteWorkerConfig{ProjectsFolder: root}, *claim, resolvedTempDir(t), false)
	index, _ := os.ReadFile(filepath.Join(dir, projectNotesIndex))
	if !slices.ContainsFunc(notes, func(n restjobs.RunNote) bool { return n.File == "Kept.md" }) {
		t.Errorf("notes = %v, want the ones of the other notebook", notes)
	}
	if !bytes.Contains(index, []byte("could not copy one of the project's notebooks")) || bytes.Contains(index, []byte("Private now")) {
		t.Errorf("index = %s", index)
	}
}

func TestWorkerNotesWithoutTheProjectsFolder(t *testing.T) {
	batch := map[string]any{"pages": []any{map[string]any{"path": "pages/Kept.md", "text": []byte("# Kept")}}}
	claim := mockNotesClaim(t, batch, nil)
	claim.ProjectNotes = []remoteWorkerNotebook{{"local", "Local"}}
	gone := filepath.Join(resolvedTempDir(t), "gone")
	mustWrite(t, gone, "not a folder", 0o600)
	dir, _, notes := notesForAgent(t.Context(), restserver.RemoteWorkerConfig{ProjectsFolder: gone}, *claim, resolvedTempDir(t), false)
	index, _ := os.ReadFile(filepath.Join(dir, projectNotesIndex))
	if len(notes) != 1 || notes[0].File != "Kept.md" || !bytes.Contains(index, []byte("could not copy some of the project's notes")) {
		t.Errorf("notes = %v, index = %s", notes, index)
	}
}

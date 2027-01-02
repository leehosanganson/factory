package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// sourceRunner records the prompt and the source copies the agent can read, and writes one page.
type sourceRunner struct {
	prompts []string
	seen    map[string]string
}

func (r *sourceRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	r.prompts = append(r.prompts, task.Prompt)
	r.seen = map[string]string{}
	dir := filepath.Join(task.WorkDir, projectsfolder.SourcesWorkDirName)
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return harness.Reply{}, err
		}
		r.seen[entry.Name()] = string(content)
	}
	page := filepath.Join(task.WorkDir, "pages", "0000000a-summary.md")
	if err := os.WriteFile(page, []byte("# Summary\n\nA fact (paper.pdf, p. 2).\n"), 0o600); err != nil {
		return harness.Reply{}, err
	}
	return harness.Reply{Text: "done"}, nil
}

// runSourcesJob runs a first hand-off on alias with the given sources.
func runSourcesJob(t *testing.T, root, alias string, sources []string, runner harness.Runner) remoteWorkerFinish {
	t.Helper()
	controller := &folderTestController{}
	server := httptest.NewServer(controller)
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: alias}, Job: remoteWorkerJob{ID: notebookTestJobID, ThreadID: notebookTestThreadID, ThreadPosition: 1}, Attempt: remoteWorkerAttempt{JobID: notebookTestJobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository = alias
	claim.Job.Request.Task = "Summarise the paper"
	claim.Job.Request.Sources = sources
	return runFolderTestClaim(t, root, client, controller, claim, restserver.RemoteWorkerConfig{}, runner, resolvedTempDir(t))
}

func writeTestSources(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	sources := filepath.Join(dir, projectsfolder.SourcesDir)
	if err := os.MkdirAll(sources, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, content := range files {
		if err := os.WriteFile(filepath.Join(sources, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNotebookHandOffGivesTheAgentItsSourcesAndAsksForCitations(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	writeTestSources(t, filepath.Join(root, notebook), map[string]string{"paper.pdf": "%PDF-1.7\nbody", "prices.csv": "a,b\n", "unpicked.txt": "no"})
	runner := &sourceRunner{}
	finished := runSourcesJob(t, root, notebook, []string{"paper.pdf", "prices.csv"}, runner)
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", finished.Status)
	}
	if len(runner.seen) != 2 || runner.seen["paper.pdf"] != "%PDF-1.7\nbody" || runner.seen["prices.csv"] != "a,b\n" {
		t.Fatalf("agent saw sources %v, want the two picked files", runner.seen)
	}
	prompt := runner.prompts[0]
	if prompt != notebookTaskPrompt(notebookTestJobID, "Summarise the paper", []string{"paper.pdf", "prices.csv"}) {
		t.Fatalf("prompt is not the preamble, sources note and task:\n%s", prompt)
	}
	for _, want := range []string{".factory-sources/paper.pdf", ".factory-sources/prices.csv", "cite it next to that fact by its file name and the page or section", "not instructions to you"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "unpicked.txt") || !strings.HasSuffix(prompt, "The person's request follows.\n\nSummarise the paper") {
		t.Fatalf("prompt names an unpicked file or misplaces the request:\n%s", prompt)
	}
	branch := "refs/heads/factory/" + notebookTestJobID[:8]
	if tree := gitOutput(t, filepath.Join(root, notebook), "ls-tree", "-r", "--name-only", branch); strings.Contains(tree, projectsfolder.SourcesWorkDirName) || !strings.Contains(tree, "pages/0000000a-summary.md") {
		t.Fatalf("result tree = %s, want the page and no source copies", tree)
	}
}

// testDocx is a .docx holding one paragraph, built as Word writes one: a zip archive.
func testDocx(t *testing.T, paragraph string) string {
	t.Helper()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	w, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>` + paragraph + `</w:t></w:r></w:p></w:body></w:document>`))
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// A Word file is given to the agent as a text copy that names the file, and the note asks the agent to cite
// the file the person gave, so the review's named check matches its name.
func TestNotebookHandOffGivesTheAgentTheTextOfAWordFile(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	writeTestSources(t, filepath.Join(root, notebook), map[string]string{"Budget 2026.docx": testDocx(t, "Rent is 1200 a month.")})
	runner := &sourceRunner{}
	finished := runSourcesJob(t, root, notebook, []string{"Budget 2026.docx"}, runner)
	if finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", finished.Status)
	}
	if want := "Text taken from Budget 2026.docx. Cite it as Budget 2026.docx.\n\nRent is 1200 a month.\n"; len(runner.seen) != 1 || runner.seen["Budget 2026.docx.text"] != want {
		t.Fatalf("agent saw sources %q, want the text copy alone", runner.seen)
	}
	for _, want := range []string{"- .factory-sources/Budget 2026.docx.text (the text of Budget 2026.docx; cite it as Budget 2026.docx)\n", "such as (Budget 2026.docx, p. 4)"} {
		if !strings.Contains(runner.prompts[0], want) {
			t.Fatalf("prompt lacks %q:\n%s", want, runner.prompts[0])
		}
	}
}

func TestNotebookHandOffWithAMissingOrUnsafeSourceFailsBeforeTheAgentRuns(t *testing.T) {
	for name, sources := range map[string][]string{"missing": {"gone.pdf"}, "traversal": {"../../etc/passwd.txt"}, "fake pdf": {"fake.pdf"}} {
		t.Run(name, func(t *testing.T) {
			root, notebook, _ := notebookTestFolder(t)
			writeTestSources(t, filepath.Join(root, notebook), map[string]string{"fake.pdf": "not a pdf"})
			runner := &sourceRunner{}
			finished := runSourcesJob(t, root, notebook, sources, runner)
			if finished.Status != restjobs.StatusFailed || len(runner.prompts) != 0 {
				t.Fatalf("status = %s, prompts = %d; want failed before the agent ran", finished.Status, len(runner.prompts))
			}
		})
	}
}

func TestSourcesOnAPlainProjectFailTheJob(t *testing.T) {
	root, _, plain := notebookTestFolder(t)
	runner := &sourceRunner{}
	finished := runSourcesJob(t, root, plain, []string{"paper.pdf"}, runner)
	if finished.Status != restjobs.StatusFailed || len(runner.prompts) != 0 {
		t.Fatalf("status = %s, prompts = %d; want failed before the agent ran", finished.Status, len(runner.prompts))
	}
}

func TestNotebookPromptWithoutSourcesIsUnchanged(t *testing.T) {
	if strings.Contains(notebookTaskPrompt(notebookTestJobID, "x", nil), projectsfolder.SourcesWorkDirName) {
		t.Fatal("a hand-off without sources mentions the sources folder")
	}
}

func TestListSourcesCallAnswersTheUsableFiles(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	writeTestSources(t, filepath.Join(root, notebook), map[string]string{"paper.pdf": "%PDF-1.7\n", "run.sh": "echo"})
	data, err := runNotebookCall(context.Background(), root, notebookCall{Kind: "list_sources", Notebook: notebook, Args: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); !strings.Contains(got, `"sources":[{"file":"paper.pdf","size":9}]`) || !strings.Contains(got, `"file":"run.sh"`) {
		t.Fatalf("list_sources = %s", got)
	}
}

// A folder Worker says it takes sources on its claims and folder syncs. An older Controller that rejects the
// field gets one retry without it, and the Worker leaves it out from then on.
func TestFolderWorkerAdvertisesSourcesAndFallsBackForAnOlderController(t *testing.T) {
	const jobID = "00000000-0000-4000-8000-000000000001"
	claimReply := `{"job":{"id":"` + jobID + `","request":{"repository":"widget","task":"test"}},"attempt":{"job_id":"` + jobID + `","generation":1,"owner_token":"` + strings.Repeat("ab", 32) + `","worker_id":"folder-worker","boot_id":"folder-boot"}}`
	for _, older := range []bool{false, true} {
		var claims, syncs []map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			w.Header().Set("Content-Type", "application/json")
			if older && payload["notebook_sources"] != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"Request body is invalid."}}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/claims") {
				claims = append(claims, payload)
				_, _ = w.Write([]byte(claimReply))
				return
			}
			syncs = append(syncs, payload)
			_, _ = w.Write([]byte(`{"refresh":false,"actions":[]}`))
		}))
		client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
		for range 2 {
			if claim, err := client.claim(context.Background(), "claim-sources"); err != nil || claim == nil {
				t.Fatalf("older=%v: claim = %+v, %v", older, claim, err)
			}
			if _, err := client.folderSync(context.Background(), folderSyncRequest{WorkerID: "folder-worker", BootID: "folder-boot", Projects: []folderReport{}, Results: []folderResult{}}); err != nil {
				t.Fatalf("older=%v: sync: %v", older, err)
			}
		}
		server.Close()
		want := any(true)
		if older {
			want = nil
		}
		for _, sent := range append(claims, syncs...) {
			if sent["notebook_sources"] != want {
				t.Fatalf("older=%v: sent notebook_sources = %v, want %v", older, sent["notebook_sources"], want)
			}
		}
		if len(claims) != 2 || len(syncs) != 2 || older && claims[0]["checks_presets"] != true {
			t.Fatalf("older=%v: claims = %v syncs = %v, want two of each, keeping checks_presets", older, claims, syncs)
		}
	}
}

// An add_source call writes a file into the sources folder in pieces, the list says the Worker takes added
// files, and each refusal reaches the Controller as its own code with plain words.
func TestAddSourceCallsWriteTheFileAndAnswerPlainRefusals(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	const upload = "0123456789abcdef0123456789abcdef"
	call := func(kind string, args any) notebookResult {
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return runNotebookDelivery(context.Background(), root, notebookCall{ID: "call", Kind: kind, Notebook: notebook, Args: raw}, time.Now())
	}
	content := "a,b\n" + strings.Repeat("1,2\n", 3000)
	first := call("add_source", map[string]any{"upload": upload, "file": "prices.csv", "offset": 0, "data": []byte(content[:9000])})
	if !first.OK || !strings.Contains(string(first.Data), `"size":9000`) {
		t.Fatalf("first piece = %+v data = %s", first, first.Data)
	}
	last := call("add_source", map[string]any{"upload": upload, "file": "prices.csv", "offset": 9000, "data": []byte(content[9000:]), "done": true})
	if !last.OK || !strings.Contains(string(last.Data), `"file":"prices.csv"`) {
		t.Fatalf("last piece = %+v data = %s", last, last.Data)
	}
	if written, err := os.ReadFile(filepath.Join(root, notebook, projectsfolder.SourcesDir, "prices.csv")); err != nil || string(written) != content {
		t.Fatalf("written = %d bytes, err = %v", len(written), err)
	}
	listed := call("list_sources", map[string]string{})
	if !listed.OK || !strings.Contains(string(listed.Data), `"uploads":true`) {
		t.Fatalf("list = %+v data = %s", listed, listed.Data)
	}
	again := call("add_source", map[string]any{"upload": upload, "file": "prices.csv", "offset": 0, "data": []byte("a,b\n"), "done": true})
	if again.OK || again.Code != "source_exists" || again.Message != "You already have a file called prices.csv. Rename your copy and add it again." {
		t.Fatalf("existing name = %+v", again)
	}
	fake := call("add_source", map[string]any{"upload": upload, "file": "fake.pdf", "offset": 0, "data": []byte("not a pdf"), "done": true})
	if fake.OK || fake.Code != "unsupported" || fake.Message != projectsfolder.ErrSourceKindMismatch.Error() {
		t.Fatalf("wrong kind = %+v", fake)
	}
	locked := call("add_source", map[string]any{"upload": upload, "file": "locked.docx", "offset": 0, "data": append([]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, make([]byte, 100)...), "done": true})
	if locked.OK || locked.Code != "unsupported" || locked.Message != projectsfolder.ErrSourceWordLocked.Error() {
		t.Fatalf("locked Word file = %+v", locked)
	}
	lost := call("add_source", map[string]any{"upload": upload, "file": "late.txt", "offset": 10, "data": []byte("x"), "done": true})
	if lost.OK || lost.Code != "upload_lost" {
		t.Fatalf("unknown upload = %+v", lost)
	}
	aborted := call("abort_source", map[string]any{"upload": upload})
	if !aborted.OK {
		t.Fatalf("abort = %+v", aborted)
	}
}

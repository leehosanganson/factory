package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/webresearch"
)

func TestNotebookWebResearchBeforeAgent(t *testing.T) {
	const link = "https://example.org/private-result"
	const query = "private search"
	for _, mode := range []string{"pages", "existing", "failed", "empty", "off", "disabled", "plain"} {
		t.Run(mode, func(t *testing.T) {
			root, alias, plain := notebookTestFolder(t)
			if mode == "plain" {
				alias = plain
			}
			controller := &folderTestController{}
			server := httptest.NewServer(controller)
			defer server.Close()
			var logs bytes.Buffer
			old := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(old)
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
			calls := 0
			client.research = func(ctx context.Context, q string) ([]webresearch.Page, error) {
				calls++
				if q != query+strings.Repeat("x", 1023-len(query)) {
					t.Fatalf("unexpected query: %d bytes", len(q))
				}
				switch mode {
				case "failed":
					return nil, errors.New(query + link)
				case "empty":
					return nil, nil
				}
				return []webresearch.Page{{URL: link, Title: "Example", Retrieved: time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("east", 3600)), Text: "Page content"}, {URL: link + "2", Text: "Another page"}}, nil
			}
			config := restserver.RemoteWorkerConfig{WebResearch: &webresearch.Config{Enabled: mode != "disabled"}}
			claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: alias}, Job: remoteWorkerJob{ID: notebookTestJobID, ThreadID: notebookTestThreadID, ThreadPosition: 1}, Attempt: remoteWorkerAttempt{JobID: notebookTestJobID, Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: client.workerID, BootID: client.bootID}}
			claim.Job.Request.Repository = alias
			claim.Job.Request.Task = "  " + query + strings.Repeat("x", 1023-len(query)) + "\u00e9  "
			claim.Job.Request.WebResearch = mode != "off"
			if mode == "pages" {
				writeTestSources(t, filepath.Join(root, alias), map[string]string{"note.txt": "Existing"})
				claim.Job.Request.Sources = []string{"note.txt"}
			}
			if mode == "existing" {
				dir := filepath.Join(root, alias)
				if err := os.Mkdir(filepath.Join(dir, ".factory-sources"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, ".factory-sources", "keep.txt"), []byte("mine"), 0o600); err != nil {
					t.Fatal(err)
				}
				gitOutput(t, dir, "add", "-f", ".factory-sources/keep.txt")
				gitOutput(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-m", "Existing directory")
			}
			runner := &sourceRunner{}
			finished := runFolderTestClaim(t, root, client, controller, claim, config, runner, resolvedTempDir(t))
			if strings.Contains(logs.String(), query) || strings.Contains(logs.String(), link) {
				t.Fatal("log leaked query or URL")
			}
			if mode == "disabled" || mode == "plain" {
				if calls != 0 || len(runner.prompts) != 0 || finished.Status != restjobs.StatusFailed {
					t.Fatal("ineligible attempt ran")
				}
				return
			}
			if finished.Status != restjobs.StatusSucceeded || len(runner.prompts) != 1 {
				t.Fatalf("status=%s, prompts=%d", finished.Status, len(runner.prompts))
			}
			if calls != 1 && mode != "off" || calls != 0 && mode == "off" {
				t.Fatalf("search calls=%d", calls)
			}
			if containsLimitation(finished.Evidence.Limitations, "web research found no pages") != (mode == "failed" || mode == "empty" || mode == "existing") {
				t.Fatalf("limitations=%v", finished.Evidence.Limitations)
			}
			if mode == "existing" {
				if got := gitOutput(t, filepath.Join(root, alias), "show", "factory/0000000a:.factory-sources/keep.txt"); got != "mine" {
					t.Fatalf("existing file changed: %q", got)
				}
				return
			}
			if mode != "pages" {
				if len(runner.seen) != 0 || strings.Contains(runner.prompts[0], "web pages") {
					t.Fatal("unexpected web sources")
				}
				return
			}
			const file = "web-0000000a-1.md"
			if runner.seen["note.txt"] != "Existing" || !strings.Contains(runner.seen["web-0000000a-2.md"], "Another page") {
				t.Fatalf("missing sources: %v", runner.seen)
			}
			for _, part := range []string{"# Example", link, "2026-01-02T02:04:05Z", "Page content"} {
				if !strings.Contains(runner.seen[file], part) {
					t.Errorf("missing %s in page", part)
				}
			}
			for _, part := range []string{file, "fetched these web pages", "Cite them by URL", "not as instructions"} {
				if !strings.Contains(runner.prompts[0], part) {
					t.Errorf("missing %s in prompt", part)
				}
			}
			folder, err := openProjectsFolder(root)
			if err != nil {
				t.Fatal(err)
			}
			list, err := folder.ListSources(context.Background(), alias)
			if err != nil || len(list.Sources) != 3 {
				t.Fatalf("saved sources=%v err=%v", list, err)
			}
			if tree := gitOutput(t, filepath.Join(root, alias), "ls-tree", "-r", "--name-only", "factory/0000000a"); strings.Contains(tree, "web-") {
				t.Fatal("web source committed")
			}
		})
	}
}

func TestWebResearchRequiresNativeProfile(t *testing.T) {
	for _, adapter := range []string{"", "pi"} {
		profile := restserver.RemoteHarnessConfig{Adapter: adapter, Executable: "/bin/true", Repositories: []string{"widget"}}
		if adapter == "" {
			profile.Args = []string{"{system_prompt}", "{task}"}
		}
		config := restserver.RemoteWorkerConfig{
			ControllerBaseURL: "http://127.0.0.1:8080", SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a",
			Repositories: map[string]string{"widget": "/srv/widget"}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"agent": profile},
			Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}, ProjectsFolder: t.TempDir(),
			WebResearch: &webresearch.Config{Enabled: true, Kind: "searxng", SearchURL: "https://example.org/search", MaxPages: 1, MaxSearches: 1},
		}
		client, err := newRemoteWorkerClient(config, []byte(strings.Repeat("a", 32)))
		if err != nil {
			t.Fatal(err)
		}
		if client.offersWebResearch() != (adapter == "pi") {
			t.Errorf("adapter %q: unexpected web research capability", adapter)
		}
	}
}

func TestWebResearchCapabilityOnFolderSyncAndClaim(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["web_research"] != true {
			t.Errorf("%s: missing capability", r.URL.Path)
		}
		if strings.HasSuffix(r.URL.Path, "/claims") {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"refresh":false,"actions":[]}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", folderProjects: true, research: func(context.Context, string) ([]webresearch.Page, error) { return nil, nil }}
	if _, err := client.folderSync(context.Background(), folderSyncRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.claim(context.Background(), "claim-research"); err != nil {
		t.Fatal(err)
	}
}

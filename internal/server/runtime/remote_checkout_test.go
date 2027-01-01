package runtime

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNoPublishCheckout(t *testing.T) {
	remotes, seed := projectRemote(t)
	bare := filepath.Join(remotes, "octo/widget.git")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer worker" || r.Header.Get("Factory-Repository") != "octo/widget" {
			w.WriteHeader(403)
			return
		}
		args := []string{"upload-pack", "--stateless-rpc"}
		switch r.Header.Get("Factory-Git-Read") {
		case "refs":
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			_, _ = w.Write([]byte("001e# service=git-upload-pack\n0000"))
			args = append(args, "--advertise-refs")
		case "pack":
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
		default:
			t.Error("unexpected write")
			w.WriteHeader(403)
			return
		}
		cmd := exec.Command("git", append(args, bare)...)
		cmd.Stdin = r.Body
		cmd.Stdout = w
		if err := cmd.Run(); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client := remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "worker"}
	claim := remoteWorkerClaim{GitHubProject: &remoteWorkerGitHubProject{Repository: "octo/widget", BaseBranch: "main"}}
	path := filepath.Join(t.TempDir(), "copy")
	if err := client.cloneForReading(t.Context(), claim, path); err != nil {
		t.Fatal(err)
	}
	projectGit(t, path, "commit", "--allow-empty", "-m", "draft")
	if exec.Command("git", "-C", path, "push", "origin", "main").Run() == nil {
		t.Fatal("agent pushed")
	}
	if projectGit(t, bare, "rev-parse", "main") != projectGit(t, seed, "rev-parse", "HEAD") {
		t.Fatal("project changed")
	}
}

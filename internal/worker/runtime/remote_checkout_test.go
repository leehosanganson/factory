package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestNoPublishCheckoutTimeoutMessage(t *testing.T) {
	var controller agentGitController
	client := folderTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "checkout" {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		controller.ServeHTTP(w, r)
	}))
	config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"pi": {Adapter: "pi"}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "250ms"}}
	claim := remoteWorkerClaim{GitHubProject: &remoteWorkerGitHubProject{Repository: "octo/widget", BaseBranch: "main"}}
	claim.Job.Request.NoPublish = true
	claim.Job.ID = "00000000-0000-4000-8000-000000000010"
	claim.Attempt = remoteWorkerAttempt{JobID: claim.Job.ID, Generation: 1, WorkerID: client.workerID, BootID: client.bootID}
	if err := runRemoteWorkerAttempt(t.Context(), config, client, claim); err != nil {
		t.Fatal(err)
	}
	reason := controller.finished.Evidence.Failure.Reason()
	if !strings.Contains(reason, "ran out of time copying the project from GitHub") {
		t.Fatalf("checkout message: %q", reason)
	}
}

func TestNoPublishCheckoutDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	client := remoteWorkerClient{baseURL: server.URL, client: server.Client()}
	claim := remoteWorkerClaim{GitHubProject: &remoteWorkerGitHubProject{Repository: "octo/widget", BaseBranch: "main"}}
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	err := client.cloneForReading(ctx, claim, filepath.Join(t.TempDir(), "copy"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost checkout deadline: %v", err)
	}
}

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

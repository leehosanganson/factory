package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type replyRunner struct {
	t         *testing.T
	text, dir string
}

func (r *replyRunner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	r.dir = task.WorkDir
	entries, err := os.ReadDir(r.dir)
	if _, ok := ctx.Deadline(); !ok || err != nil || len(entries) != 0 || !task.TextOnly || task.Resume || task.StateDir != "" || task.Prompt != "thread only" || task.ReplyLimit != 1024 {
		r.t.Fatalf("unexpected task %+v: %v %v", task, entries, err)
	}
	return harness.Reply{Text: r.text}, os.WriteFile(filepath.Join(r.dir, "unexpected"), []byte("not a result"), 0600)
}

func TestRemoteReplyAttemptFinishesOnlyText(t *testing.T) {
	for _, tc := range []struct {
		text   string
		status restjobs.Status
	}{{"hello", restjobs.StatusSucceeded}, {"  \n", restjobs.StatusFailed}} {
		t.Run(string(tc.status), func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			base, err := serverResultsBase()
			if err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(t.TempDir(), "check-ran")
			var finished remoteWorkerFinish
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if filepath.Base(r.URL.Path) != "finish" {
					t.Errorf("unexpected operation %s", r.URL.Path)
				}
				if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
					t.Error(err)
				}
				_, _ = w.Write([]byte(`{"status":"finished"}`))
			}))
			defer server.Close()
			publisher := &remotePublisherFake{}
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", publisher: publisher, folderProjects: true}
			claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: sandboxTestJob}, Attempt: remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1}}
			claim.Job.Request.Reply = true
			claim.Job.Request.Task = "thread only"
			config := restserver.RemoteWorkerConfig{VerificationChecks: [][]string{{"touch", marker}}, ProjectsFolder: t.TempDir(), Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
			runner := &replyRunner{t: t, text: tc.text}
			heartbeat := make(chan remoteHeartbeatResult, 1)
			heartbeat <- remoteHeartbeatResult{}
			if err := runRemoteReplyAttempt(context.Background(), context.Background(), func() {}, heartbeat, config, client, claim, runner); err != nil {
				t.Fatal(err)
			}
			if finished.Status != tc.status || finished.Evidence.Reply != strings.TrimSpace(tc.text) || len(finished.Evidence.Checks) != 0 || len(finished.Evidence.Changes) != 0 || finished.Evidence.AwaitingAnswer != nil || finished.Publication != nil || publisher.calls != 0 || len(client.folderPublished) != 0 {
				t.Fatalf("unexpected result %+v", finished)
			}
			if filepath.Dir(runner.dir) != base {
				t.Fatalf("wrong directory %q", runner.dir)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("check ran: %v", err)
			}
			for _, dir := range []string{base, config.ProjectsFolder} {
				if files, err := os.ReadDir(dir); err != nil || len(files) > 0 {
					t.Errorf("retained workspace or result in %s: %v %v", dir, files, err)
				}
			}
		})
	}
}

func TestRemoteReplyDispatchWithoutRepository(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fake := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ncat\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var finished remoteWorkerFinish
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "heartbeat":
			_, _ = w.Write([]byte(`{"cancellation_requested":false}`))
		case "finish":
			if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
				t.Error(err)
			}
			_, _ = w.Write([]byte(`{"status":"finished"}`))
		default:
			t.Errorf("unexpected operation %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
	config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{
		"writer": {Adapter: "pi", Executable: fake},
		"other":  {Adapter: "codex", Executable: fake},
	}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 10000}}
	claim := remoteWorkerClaim{Job: remoteWorkerJob{ID: sandboxTestJob}, Attempt: remoteWorkerAttempt{JobID: sandboxTestJob, Generation: 1}, Harness: &restapi.WorkerHarnessReply{Agent: "writer"}}
	claim.Job.Request.Reply = true
	claim.Job.Request.Task = strings.Repeat("\u00e9", 4001)
	if err := runRemoteWorkerAttempt(context.Background(), config, client, claim); err != nil || finished.Status != restjobs.StatusSucceeded || !finished.Evidence.ReplyTruncated || finished.Evidence.Reply != strings.Repeat("\u00e9", 4000) {
		t.Fatalf("reply dispatch: %s, %d bytes, truncated=%t: %v", finished.Status, len(finished.Evidence.Reply), finished.Evidence.ReplyTruncated, err)
	}
	claim.Harness.Agent = "other"
	finished = remoteWorkerFinish{}
	if err := runRemoteWorkerAttempt(context.Background(), config, client, claim); err != nil || finished.Status != restjobs.StatusFailed || finished.Evidence.Reply != "" {
		t.Fatalf("unsupported profile: %+v: %v", finished, err)
	}
}

func TestReplyCapabilityAndUnsupportedAdapters(t *testing.T) {
	for _, adapter := range []string{"pi", "claude", "codex", "gemini", "opencode", "a2a-pi"} {
		t.Run(adapter, func(t *testing.T) {
			native := nativeHarness{adapter: adapter}
			supported := adapter == "pi" || adapter == "claude"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					ReplyJobs bool `json:"reply_jobs"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ReplyJobs != supported {
					t.Errorf("reply_jobs=%v: %v", request.ReplyJobs, err)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", harnessRuns: newHarnessRuns(map[string]nativeHarness{"agent": native})}
			if _, err := client.claim(context.Background(), "id"); err != nil {
				t.Fatal(err)
			}
			if !supported {
				_, err := native.runner(restapi.HarnessSettings{}, "").Run(context.Background(), harness.Task{TextOnly: true})
				if !errors.Is(err, harness.ErrTextOnlyUnsupported) {
					t.Fatalf("unsupported adapter returned %v", err)
				}
			}
		})
	}
}

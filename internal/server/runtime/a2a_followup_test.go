package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestRemoteWorkerA2APiThreadFollowup(t *testing.T) {
	for _, missingSession := range []bool{false, true} {
		name := "retained_session"
		if missingSession {
			name = "missing_session_fails_without_replay"
		}
		t.Run(name, func(t *testing.T) {
			const threadID = "00000000-0000-4000-9000-000000000001"
			const workerID = "followup-worker"
			const secret = "followup-test-secret-0123456789012345"
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			initE2ERepository(t, root)
			state, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_STATE_HOME", state)
			t.Setenv("PI_CODING_AGENT_DIR", state)
			base, err := serverResultsBase()
			if err != nil {
				t.Fatal(err)
			}
			threadDir := filepath.Join(base, aliasDirectory("widget"), "threads", threadID)
			sessionPath := filepath.Join(threadDir, "state", "fixture_thread.jsonl")
			harness := filepath.Join(state, "pi")
			script := `#!/bin/sh
set -eu
[ "${1:-}" = --list-models ] && exit 0
printf 'invoked\n' >> "$PI_CODING_AGENT_DIR/invocations"
session_dir= session= session_id=
while [ "$#" -gt 0 ]; do
 case "$1" in
 --session-dir) session_dir=$2; shift 2 ;;
 --session) session=$2; shift 2 ;;
 --session-id) session_id=$2; shift 2 ;;
 -p|--no-extensions|--no-skills|--no-mcp|--no-prompt-templates|--no-approve) shift ;;
 *) exit 21 ;;
 esac
done
task=$(head -n 1)
case "$task" in
 seed-thread)
  [ "$session_id" = thread ] && [ -z "$session" ]
  [ ! -e retained-edit.txt ]
  printf 'retained workspace edit\n' > retained-edit.txt
  printf 'seed-session-state\n' > "$session_dir/fixture_thread.jsonl"
  printf '%s\n' "$PWD" > "$PI_CODING_AGENT_DIR/first-workdir"
  printf '%s\n' "$session_dir" > "$PI_CODING_AGENT_DIR/first-state-dir"
  printf 'first reply\n'
  ;;
 followup-only)
  [ -z "$session_id" ] && [ "$session" = "$session_dir/fixture_thread.jsonl" ]
  [ "$PWD" = "$(cat "$PI_CODING_AGENT_DIR/first-workdir")" ]
  [ "$session_dir" = "$(cat "$PI_CODING_AGENT_DIR/first-state-dir")" ]
  [ "$(cat retained-edit.txt)" = 'retained workspace edit' ]
  [ "$(cat "$session")" = 'seed-session-state' ]
  printf 'followup-session-state\n' >> "$session"
  printf 'followup workspace edit\n' >> retained-edit.txt
  printf 'continued reply from retained session\n'
  ;;
 *) exit 22 ;;
esac
`
			if err := os.WriteFile(harness, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			secretFile := filepath.Join(state, "worker-secret")
			if err := os.WriteFile(secretFile, []byte(secret), 0o600); err != nil {
				t.Fatal(err)
			}

			var mu sync.Mutex
			var bootID string
			claims := make(map[string]int)
			var finishes []remoteWorkerFinish
			var secondFinishCalls int
			var downloads int
			var firstSecondFinish remoteWorkerFinish
			completed := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+secret {
					t.Errorf("unexpected worker request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if r.URL.Path == "/v1/worker/harness" {
					_, _ = w.Write([]byte(`{"agents":{}}`))
					return
				}
				if r.URL.Path == "/v1/worker/claims" {
					var req struct {
						ClaimID        string `json:"claim_id"`
						WorkerID       string `json:"worker_id"`
						BootID         string `json:"boot_id"`
						ThreadSessions bool   `json:"thread_sessions"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ClaimID == "" || req.WorkerID != workerID || req.BootID == "" || !req.ThreadSessions {
						t.Errorf("invalid session-capable claim: %+v, %v", req, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if bootID == "" {
						bootID = req.BootID
					}
					if bootID != req.BootID {
						t.Error("Worker boot ID changed between Thread jobs")
					}
					if len(finishes) >= 2 {
						w.WriteHeader(http.StatusNoContent)
						return
					}
					n, exists := claims[req.ClaimID]
					if !exists {
						n = len(finishes) + 1
						claims[req.ClaimID] = n
					}
					if n != len(finishes)+1 {
						t.Errorf("replayed completed claim %d", n)
					}
					task := "seed-thread"
					if n == 2 {
						task = "followup-only"
					}
					id := fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
					_, _ = fmt.Fprintf(w, `{"job":{"id":%q,"thread_id":%q,"thread_position":%d,"request":{"repository":"widget","task":%q}},"attempt":{"job_id":%q,"generation":1,"owner_token":%q,"worker_id":%q,"boot_id":%q}}`, id, threadID, n, task, id, fmt.Sprintf("%064d", n), workerID, bootID)
					return
				}
				var n int
				var action string
				if _, err := fmt.Sscanf(r.URL.Path, "/v1/worker/attempts/00000000-0000-4000-8000-%d/%s", &n, &action); err != nil || n < 1 || n > 2 {
					t.Errorf("unexpected attempt path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				var payload remoteWorkerFinish
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Generation != 1 || payload.OwnerToken != fmt.Sprintf("%064d", n) || payload.WorkerID != workerID || payload.BootID != bootID {
					t.Errorf("invalid attempt ownership: %+v, %v", payload, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch action {
				case "heartbeat":
					_, _ = fmt.Fprint(w, `{"cancellation_requested":false}`)
				case "download":
					// The project has no GitHub, so each changed Job sends its zip.
					downloads++
					_, _ = fmt.Fprint(w, `{"status":"recorded"}`)
				case "finish":
					if n == 2 {
						secondFinishCalls++
						if secondFinishCalls == 1 {
							firstSecondFinish = payload
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						}
						if !reflect.DeepEqual(payload, firstSecondFinish) {
							t.Error("finish retry changed outcome")
						}
					}
					if n != len(finishes)+1 {
						t.Errorf("duplicate or out-of-order finish for job %d", n)
						w.WriteHeader(http.StatusConflict)
						return
					}
					finishes = append(finishes, payload)
					if n == 1 && missingSession {
						if err := os.Remove(sessionPath); err != nil {
							t.Errorf("remove retained session: %v", err)
						}
					}
					w.WriteHeader(http.StatusNoContent)
					if n == 2 {
						completed <- struct{}{}
					}
				default:
					t.Errorf("unexpected action %s", action)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			config := restserver.RemoteWorkerConfig{
				ControllerBaseURL: server.URL, SharedSecretFile: secretFile, WorkerID: workerID,
				Repositories:    map[string]string{"widget": root},
				HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"local": {Adapter: "a2a-pi", Executable: harness, Repositories: []string{"widget"}}},
				Limits:          restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 4096},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			done := make(chan error, 1)
			go func() { done <- RunRemoteWorker(ctx, config) }()
			joined := false
			defer func() {
				cancel()
				if !joined {
					select {
					case <-done:
					case <-time.After(4 * time.Second):
						t.Error("Worker did not stop")
					}
				}
			}()
			select {
			case <-completed:
			case err := <-done:
				joined = true
				t.Fatalf("Worker exited before follow-up finish: %v", err)
			case <-ctx.Done():
				t.Fatal("timed out waiting for follow-up finish")
			}
			mu.Lock()
			changed := 0
			for _, finish := range finishes {
				if finish.Status == restjobs.StatusSucceeded && len(finish.Evidence.Changes) > 0 {
					changed++
				}
			}
			if downloads != changed {
				t.Errorf("sent %d change downloads for %d succeeded Jobs with changes", downloads, changed)
			}
			mu.Unlock()
			cancel()
			select {
			case err := <-done:
				joined = true
				if err != nil {
					t.Fatalf("Worker shutdown: %v", err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("Worker did not join on shutdown")
			}
			mu.Lock()
			gotFinishes := append([]remoteWorkerFinish(nil), finishes...)
			gotClaims, gotRetries := len(claims), secondFinishCalls
			mu.Unlock()
			if len(gotFinishes) != 2 || gotClaims != 2 || gotRetries != 2 {
				t.Fatalf("finishes=%+v claim IDs=%d second finish calls=%d", gotFinishes, gotClaims, gotRetries)
			}
			expectedStatus, expectedReply := restjobs.StatusSucceeded, "continued reply from retained session"
			expectedInvocations := "invoked\ninvoked\n"
			expectedSession := "seed-session-state\nfollowup-session-state\n"
			expectedEdit := "retained workspace edit\nfollowup workspace edit\n"
			if missingSession {
				expectedStatus, expectedReply = restjobs.StatusFailed, ""
				expectedInvocations, expectedEdit = "invoked\n", "retained workspace edit\n"
			}
			for i, finish := range gotFinishes {
				status, reply := restjobs.StatusSucceeded, "first reply"
				if i == 1 {
					status, reply = expectedStatus, expectedReply
				}
				// A harness failure never reaches check detection, so only a
				// finished harness run reports the no-project-checks limitation.
				noChecksLimitation := restjobs.LimitationNoProjectChecksFound
				if status != restjobs.StatusSucceeded {
					noChecksLimitation = restjobs.LimitationNoChecksConfigured
				}
				if finish.Status != status || finish.Evidence.Reply != reply || finish.Evidence.ReplyTruncated || len(finish.Evidence.Checks) != 0 || !reflect.DeepEqual(finish.Evidence.Limitations, []string{restjobs.LimitationAgentNotVerdict, noChecksLimitation}) {
					t.Errorf("job %d finish=%+v, want status=%s reply=%q with no verification claims", i+1, finish, status, reply)
				}
			}
			for path, want := range map[string]string{
				filepath.Join(state, "invocations"):                       expectedInvocations,
				filepath.Join(state, "first-workdir"):                     filepath.Join(threadDir, "worktree") + "\n",
				filepath.Join(state, "first-state-dir"):                   filepath.Join(threadDir, "state") + "\n",
				filepath.Join(threadDir, "worktree", "retained-edit.txt"): expectedEdit,
			} {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Errorf("%s=%q, %v; want %q", path, got, err, want)
				}
			}
			if missingSession {
				if _, err := os.Stat(sessionPath); !os.IsNotExist(err) {
					t.Errorf("failed follow-up recreated session: %v", err)
				}
			} else if data, err := os.ReadFile(sessionPath); err != nil || string(data) != expectedSession {
				t.Errorf("retained session=%q, %v; want %q", data, err, expectedSession)
			}
			if _, err := os.Stat(filepath.Join(root, "retained-edit.txt")); !os.IsNotExist(err) {
				t.Errorf("harness changed source repository: %v", err)
			}
			for _, directory := range []string{"tasks", "results"} {
				if _, err := os.Stat(filepath.Join(base, aliasDirectory("widget"), directory)); !os.IsNotExist(err) {
					t.Errorf("Thread created standalone %s workspace: %v", directory, err)
				}
			}
		})
	}
}

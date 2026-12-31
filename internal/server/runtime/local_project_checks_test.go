package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// localCheckRun is the outcome of one job run by the all-in-one server's own worker.
type localCheckRun struct {
	job       restjobs.Snapshot
	worktree  string
	makeRan   string
	makeEnv   string
	repoRoot  string
	configRan bool
	// output is what each check printed, which the job API leaves out.
	output []string
}

// runLocalCheckJob runs one job through the all-in-one server's in-process worker in a project whose
// Makefile has a test target. A fake make on PATH records where it ran and its environment, then exits
// with makeExit. preset, when set, is saved as the project's check choice before the job.
func runLocalCheckJob(t *testing.T, preset string, makeExit int, mutate func(*restserver.Config)) localCheckRun {
	t.Helper()
	config, key := runtimeFixture(t)
	root := config.Repositories["trusted"]
	if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte("test:\n\t@true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "Makefile"}, {"commit", "-q", "-m", "makefile"}} {
		if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	harness := filepath.Join(t.TempDir(), "fake-harness.sh")
	if err := os.WriteFile(harness, []byte("#!/bin/sh\necho edited > result.txt\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	config.Harness = restserver.HarnessConfig{Executable: harness, Args: []string{"{task}", "{system_prompt}"}}
	out := t.TempDir()
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\npwd > %q\nenv > %q\nexit %d\n", filepath.Join(out, "make-ran"), filepath.Join(out, "make-env"), makeExit)
	if err := os.WriteFile(filepath.Join(bin, "make"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FACTORY_CHECK_TEST_SECRET", "s3cret-must-not-leak")
	configMarker := filepath.Join(out, "configured-check-ran")
	if mutate != nil {
		mutate(&config)
	}
	for i, check := range config.VerificationChecks {
		for j, arg := range check {
			config.VerificationChecks[i][j] = strings.ReplaceAll(arg, "{marker}", configMarker)
		}
	}
	store, err := restjobs.NewManager(restjobs.Config{QueueCapacity: config.Limits.QueueCapacity, MaxConcurrentJobs: config.Limits.Workers})
	if err != nil {
		t.Fatal(err)
	}
	if preset != "" {
		if err := store.SetProjectCheckPreset("trusted", preset); err != nil {
			t.Fatal(err)
		}
	}
	resultsBase := testResultsBase(t)
	listenerReady := make(chan net.Listener, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, config, runtimeOptions{
			ResultsBase: resultsBase,
			OpenStore:   func(restserver.Config) (restjobs.Store, error) { return store, nil },
			Listen: func(network, _ string) (net.Listener, error) {
				listener, err := net.Listen(network, "127.0.0.1:0")
				if err == nil {
					listenerReady <- listener
				}
				return listener, err
			},
		})
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(serverWait):
			t.Error("server did not shut down")
		}
	}()
	var listener net.Listener
	select {
	case listener = <-listenerReady:
	case err := <-done:
		t.Fatalf("server exited before listener startup: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("server did not start a listener")
	}
	baseURL := "http://" + listener.Addr().String()
	waitForStatus(t, baseURL+"/readyz", http.StatusOK)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/jobs", strings.NewReader(`{"repository":"trusted","task":"change the project"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "local-checks")
	response, err := runtimeTestClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var admitted struct {
		Job restjobs.Snapshot `json:"job"`
	}
	if response.StatusCode != http.StatusAccepted || json.NewDecoder(response.Body).Decode(&admitted) != nil {
		response.Body.Close()
		t.Fatalf("job submission status=%d", response.StatusCode)
	}
	response.Body.Close()
	var snapshot restjobs.Snapshot
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		poll, err := http.NewRequest(http.MethodGet, baseURL+"/v1/jobs/"+admitted.Job.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		poll.Header.Set("Authorization", "Bearer "+key)
		polled, err := runtimeTestClient.Do(poll)
		if err == nil {
			_ = json.NewDecoder(polled.Body).Decode(&snapshot)
			polled.Body.Close()
			if snapshot.Status.Terminal() {
				break
			}
		}
	}
	if !snapshot.Status.Terminal() {
		t.Fatalf("job did not finish: %+v", snapshot)
	}
	ran, _ := os.ReadFile(filepath.Join(out, "make-ran"))
	env, _ := os.ReadFile(filepath.Join(out, "make-env"))
	_, configErr := os.Stat(configMarker)
	stored, err := store.Get(admitted.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	var output []string
	if stored.Verification != nil {
		for _, check := range stored.Verification.Checks {
			output = append(output, check.Output)
		}
	}
	return localCheckRun{
		output:    output,
		job:       snapshot,
		worktree:  filepath.Join(resultsBase, aliasDirectory("trusted"), "results", admitted.Job.ID, "attempts", "1", "worktree"),
		makeRan:   strings.TrimSpace(string(ran)),
		makeEnv:   string(env),
		repoRoot:  root,
		configRan: configErr == nil,
	}
}

func localLimitations(run localCheckRun) []string {
	if run.job.Verification == nil {
		return nil
	}
	return run.job.Verification.Limitations
}

func TestAllInOneServerSkipsChecksForAnAnswer(t *testing.T) {
	run := runLocalCheckJob(t, "", 1, func(config *restserver.Config) {
		mustWrite(t, config.Harness.Executable, "#!/bin/sh\necho answered\n", 0700)
	})
	if run.job.Status != restjobs.StatusSucceeded || run.makeRan != "" || !containsLimitation(localLimitations(run), skippedUnchanged) {
		t.Fatalf("make ran in %q, limitations %v", run.makeRan, localLimitations(run))
	}
}

func TestAllInOneServerRunsDetectedProjectTestsInJobWorktree(t *testing.T) {
	run := runLocalCheckJob(t, "", 0, nil)
	if run.job.Status != restjobs.StatusSucceeded || run.job.Verification == nil {
		t.Fatalf("job = %+v, want succeeded with evidence", run.job)
	}
	want := []restjobs.VerificationCheck{{Name: restjobs.VerificationCheckTests, Outcome: restjobs.VerificationPassed}}
	if fmt.Sprint(untimed(run.job.Verification.Checks)) != fmt.Sprint(want) {
		t.Fatalf("checks = %+v, want detected project tests passed", run.job.Verification.Checks)
	}
	if run.makeRan != run.worktree || run.makeRan == run.repoRoot {
		t.Fatalf("project tests ran in %q, want the job worktree %q", run.makeRan, run.worktree)
	}
	if strings.Contains(run.makeEnv, "s3cret-must-not-leak") || strings.Contains(run.makeEnv, "FACTORY_CHECK_TEST_SECRET") {
		t.Fatal("project tests inherited a secret from the server environment")
	}
	if containsLimitation(localLimitations(run), restjobs.LimitationNoChecksConfigured) {
		t.Fatalf("limitations = %+v, want no missing-checks note", localLimitations(run))
	}
}

func TestAllInOneServerMarksFailingProjectTestsFailedWithoutFailingTheJob(t *testing.T) {
	run := runLocalCheckJob(t, "", 1, nil)
	if run.job.Status != restjobs.StatusSucceeded || run.job.Verification == nil {
		t.Fatalf("job = %+v, want succeeded: detected checks are advisory", run.job)
	}
	want := []restjobs.VerificationCheck{{Name: restjobs.VerificationCheckTests, Outcome: restjobs.VerificationFailed}}
	if fmt.Sprint(untimed(run.job.Verification.Checks)) != fmt.Sprint(want) {
		t.Fatalf("checks = %+v, want project tests failed", run.job.Verification.Checks)
	}
}

func TestAllInOneServerRunsNothingWhenOwnerChecksThemselves(t *testing.T) {
	run := runLocalCheckJob(t, restjobs.ProjectChecksNone, 0, nil)
	if run.job.Status != restjobs.StatusSucceeded || run.job.Verification == nil || len(run.job.Verification.Checks) != 0 || run.makeRan != "" {
		t.Fatalf("job = %+v make ran in %q, want no checks", run.job, run.makeRan)
	}
	if !containsLimitation(localLimitations(run), restjobs.LimitationChecksChosenNone) {
		t.Fatalf("limitations = %+v, want the owner's choice", localLimitations(run))
	}
}

func TestAllInOneServerOperatorChecksWinOverProjectTests(t *testing.T) {
	run := runLocalCheckJob(t, restjobs.ProjectChecksAutomatic, 0, func(config *restserver.Config) {
		config.VerificationChecks = [][]string{{"touch", "{marker}"}}
	})
	want := []restjobs.VerificationCheck{{Name: "check-01", Outcome: restjobs.VerificationPassed}}
	if run.job.Status != restjobs.StatusSucceeded || run.job.Verification == nil || fmt.Sprint(untimed(run.job.Verification.Checks)) != fmt.Sprint(want) {
		t.Fatalf("job = %+v, want only the operator check", run.job)
	}
	if !run.configRan || run.makeRan != "" {
		t.Fatalf("operator check ran=%v, project tests ran in %q; want only the operator check", run.configRan, run.makeRan)
	}
}

func TestAllInOneServerAutoChecksOffRunsNoDetectedChecks(t *testing.T) {
	off := false
	run := runLocalCheckJob(t, "", 0, func(config *restserver.Config) { config.AutoChecks = &off })
	if run.job.Status != restjobs.StatusSucceeded || run.job.Verification == nil || len(run.job.Verification.Checks) != 0 || run.makeRan != "" {
		t.Fatalf("job = %+v make ran in %q, want no checks with auto_checks off", run.job, run.makeRan)
	}
	if !containsLimitation(localLimitations(run), restjobs.LimitationNoChecksConfigured) {
		t.Fatalf("limitations = %+v, want no checks configured", localLimitations(run))
	}
}

// The server hides the secrets it holds in what every kind of check prints.
func TestAllInOneServerHidesItsOwnSecretsInCheckOutput(t *testing.T) {
	const password = "made-up/password"
	printing := []string{"sh", "-c", "echo using " + password + " and made-up%2Fpassword"}
	for name, checks := range map[string][][]string{"operator's checks": {printing}, "detected checks": nil} {
		t.Run(name, func(t *testing.T) {
			run := runLocalCheckJob(t, "", 0, func(config *restserver.Config) {
				config.Persistence = restserver.PersistenceConfig{Backend: "postgres", DSN: "postgres://factory:made-up%2Fpassword@127.0.0.1/factory"}
				config.VerificationChecks = checks
				tool, err := exec.LookPath("make")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(tool, []byte("#!/bin/sh\n"+printing[2]+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			})
			if want := []string{"using [redacted] and [redacted]"}; !slices.Equal(run.output, want) {
				t.Fatalf("output = %q, want %q", run.output, want)
			}
		})
	}
}

// TestRemoteWorkerExecutableProfileFollowsProjectChecks covers a Worker whose harness is an executable
// profile rather than a native agent: it runs through the same executor as the all-in-one server.
func TestRemoteWorkerExecutableProfileFollowsProjectChecks(t *testing.T) {
	for _, tt := range []struct {
		preset     string
		configured [][]string
		wantChecks []restjobs.VerificationCheck
		wantLimit  string
	}{
		{preset: "", wantChecks: []restjobs.VerificationCheck{{Name: restjobs.VerificationCheckTests, Outcome: restjobs.VerificationPassed, Output: "using [redacted]", Confirmed: &[]restjobs.CheckSetup{{Program: "make", Environment: "host"}}}}},
		{preset: "", configured: [][]string{{"sh", "-c", "echo operator uses test-secret"}}, wantChecks: []restjobs.VerificationCheck{{Name: "check-01", Outcome: restjobs.VerificationPassed, Output: "operator uses [redacted]"}}},
		{preset: restjobs.ProjectChecksNone, wantChecks: []restjobs.VerificationCheck{}, wantLimit: restjobs.LimitationChecksChosenNone},
	} {
		t.Run(fmt.Sprintf("preset %s, configured %v", tt.preset, tt.configured != nil), func(t *testing.T) {
			root := resolvedTempDir(t)
			initE2ERepository(t, root)
			if err := os.WriteFile(filepath.Join(root, "Makefile"), []byte("test:\n\t@true\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"add", "Makefile"}, {"commit", "-q", "-m", "makefile"}} {
				if output, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v: %s", args, err, output)
				}
			}
			t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
			out, bin := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "make"), []byte(fmt.Sprintf("#!/bin/sh\npwd > %q\necho using test-secret\n", filepath.Join(out, "make-ran"))), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			harness := filepath.Join(t.TempDir(), "fake-harness.sh")
			if err := os.WriteFile(harness, []byte("#!/bin/sh\necho edited > result.txt\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			var finished remoteWorkerFinish
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/heartbeat") {
					_, _ = w.Write([]byte(`{"cancellation_requested":false}`))
					return
				}
				if err := json.NewDecoder(r.Body).Decode(&finished); err != nil {
					t.Error(err)
				}
				_, _ = w.Write([]byte(`{"status":"finished"}`))
			}))
			t.Cleanup(server.Close)
			config := restserver.RemoteWorkerConfig{
				WorkerID:        "worker-a",
				Repositories:    map[string]string{"widget": root},
				HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"local": {Executable: harness, Args: []string{"{system_prompt}", "{task}"}, Repositories: []string{"widget"}}},
				Limits:          restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096},

				VerificationChecks: tt.configured,
			}
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
			const jobID = "00000000-0000-4000-8000-000000000003"
			claim := remoteWorkerClaim{ChecksPreset: tt.preset, Job: remoteWorkerJob{ID: jobID}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
			claim.Job.Request.Repository = "widget"
			claim.Job.Request.Task = "change the project"
			if err := runRemoteWorkerAttempt(context.Background(), config, client, claim); err != nil {
				t.Fatal(err)
			}
			if finished.Status != restjobs.StatusSucceeded || !reflect.DeepEqual(untimed(finished.Evidence.Checks), tt.wantChecks) {
				t.Fatalf("finish = %+v, want checks %+v", finished, tt.wantChecks)
			}
			ran, _ := os.ReadFile(filepath.Join(out, "make-ran"))
			if dir := strings.TrimSpace(string(ran)); tt.configured == nil && len(tt.wantChecks) > 0 && (dir == "" || dir == root) || len(tt.wantChecks) == 0 && dir != "" {
				t.Fatalf("project tests ran in %q (source checkout %q)", dir, root)
			}
			if tt.wantLimit != "" && !containsLimitation(finished.Evidence.Limitations, tt.wantLimit) {
				t.Fatalf("limitations = %+v, want %q", finished.Evidence.Limitations, tt.wantLimit)
			}
		})
	}
}

package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func configRemoteWithChecks(checks [][]string, auto *bool) restserver.RemoteWorkerConfig {
	return restserver.RemoteWorkerConfig{VerificationChecks: checks, AutoChecks: auto, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
}

func TestAdvisoryCheckTimeoutKillsChildAndRecordsNotCompleted(t *testing.T) {
	previous := remoteCheckTimeout
	remoteCheckTimeout = 300 * time.Millisecond
	t.Cleanup(func() { remoteCheckTimeout = previous })
	dir := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "pid")
	plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"sh", "-c", "echo $$ > " + pidFile + "; sleep 30"}, Advisory: true}}}
	evidence, err := runRemoteCheckPlan(context.Background(), dir, plan, t.TempDir())
	if err != nil || evidence.Checks[0].Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("advisory timeout: %+v %v", evidence, err)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
	}
	t.Fatalf("timed-out check process %d is still running", pid)
}

func TestConfiguredCheckTimeoutFailsJob(t *testing.T) {
	previous := remoteCheckTimeout
	remoteCheckTimeout = 200 * time.Millisecond
	t.Cleanup(func() { remoteCheckTimeout = previous })
	evidence, err := runRemoteChecks(context.Background(), t.TempDir(), [][]string{{"sleep", "30"}})
	if err == nil || evidence.Checks[0].Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("configured timeout: %+v %v", evidence, err)
	}
}

func TestAdvisoryCheckFailureDoesNotStopOthers(t *testing.T) {
	dir := t.TempDir()
	plan := remoteCheckPlan{checks: []remoteCheck{
		{Name: restjobs.VerificationCheckLint, Argv: []string{"sh", "-c", "exit 1"}, Advisory: true},
		{Name: restjobs.VerificationCheckTests, Argv: []string{"touch", "ran-after-failure"}, Advisory: true},
	}}
	evidence, err := runRemoteCheckPlan(context.Background(), dir, plan, t.TempDir())
	if err != nil {
		t.Fatalf("advisory failure failed the job: %v", err)
	}
	if evidence.Checks[0].Outcome != restjobs.VerificationFailed || evidence.Checks[1].Outcome != restjobs.VerificationPassed {
		t.Fatalf("advisory outcomes: %+v", evidence.Checks)
	}
}

func TestAdvisoryChecksRemoveTheirOutputButKeepHarnessFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "harness-result"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "mkdir -p dist/nested && echo x > dist/nested/out && echo c > coverage.out && echo ok > .cache-marker"
	plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"sh", "-c", script}, Advisory: true}}}
	if _, err := runRemoteCheckPlan(context.Background(), dir, plan, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"dist", "coverage.out", ".cache-marker"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("check output %s remains: %v", gone, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "harness-result")); err != nil || string(data) != "kept" {
		t.Fatalf("harness output removed: %v", err)
	}
}

func TestAdvisoryChecksReceiveNoSecretsAndScratchHome(t *testing.T) {
	t.Setenv("FACTORY_CHECK_TEST_SECRET", "must-not-inherit")
	dir := t.TempDir()
	script := `test -z "$FACTORY_CHECK_TEST_SECRET" && test "$HOME" != "$PWD" && test "$TMPDIR" = "$HOME" && case "$GOCACHE" in "$PWD"/*) exit 1;; esac && test -n "$PATH"`
	plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"sh", "-c", script}, Advisory: true}}}
	evidence, err := runRemoteCheckPlan(context.Background(), dir, plan, t.TempDir())
	if err != nil || evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("advisory environment contract: %+v %v", evidence, err)
	}
}

func TestPlanRemoteChecksPrefersConfiguredAndHonorsOptOut(t *testing.T) {
	fakeToolPath(t, "make")
	dir := t.TempDir()
	writeProjectFiles(t, dir, map[string]string{"Makefile": "test:\n\ttrue\n"})
	configured := [][]string{{"test", "-d", "."}}
	plan := planRemoteChecks(configRemoteWithChecks(configured, nil), dir, restjobs.ProjectChecksAutomatic)
	if len(plan.checks) != 1 || plan.checks[0].Advisory || plan.checks[0].Name != "check-01" || plan.limitation != "" {
		t.Fatalf("configured checks did not win: %+v", plan)
	}
	off := false
	plan = planRemoteChecks(configRemoteWithChecks(nil, &off), dir, restjobs.ProjectChecksAutomatic)
	if len(plan.checks) != 0 || plan.limitation != restjobs.LimitationNoChecksConfigured {
		t.Fatalf("auto_checks=false: %+v", plan)
	}
	plan = planRemoteChecks(configRemoteWithChecks(nil, nil), dir, restjobs.ProjectChecksAutomatic)
	if len(plan.checks) != 1 || !plan.checks[0].Advisory || plan.checks[0].Name != restjobs.VerificationCheckTests {
		t.Fatalf("default auto detection: %+v", plan)
	}
	plan = planRemoteChecks(configRemoteWithChecks(nil, nil), t.TempDir(), restjobs.ProjectChecksAutomatic)
	if len(plan.checks) != 0 || plan.limitation != restjobs.LimitationNoProjectChecksFound {
		t.Fatalf("empty project: %+v", plan)
	}
}

func TestAdvisoryChecksShareToolCachesOutsideWorktreeWithPerRunHome(t *testing.T) {
	dir := t.TempDir()
	cacheRoot := t.TempDir()
	outputs := []string{filepath.Join(t.TempDir(), "run-1"), filepath.Join(t.TempDir(), "run-2")}
	for _, out := range outputs {
		script := `printf '%s\n%s\n' "$GOMODCACHE" "$HOME" > "$1"`
		plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"sh", "-c", script, "sh", out}, Advisory: true}}}
		if _, err := runRemoteCheckPlan(context.Background(), dir, plan, cacheRoot); err != nil {
			t.Fatal(err)
		}
	}
	var modules, homes []string
	for _, out := range outputs {
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) != 2 {
			t.Fatalf("unexpected environment record %q", data)
		}
		modules, homes = append(modules, lines[0]), append(homes, lines[1])
	}
	if modules[0] != modules[1] || modules[0] == "" {
		t.Fatalf("module cache not shared: %v", modules)
	}
	if pathWithin(modules[0], dir) || !pathWithin(modules[0], cacheRoot) {
		t.Fatalf("module cache %q is not under the cache root outside the worktree", modules[0])
	}
	if homes[0] == homes[1] || pathWithin(homes[0], cacheRoot) {
		t.Fatalf("HOME must differ per run and not be the shared cache: %v", homes)
	}
	if _, err := os.Stat(homes[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("per-run HOME was not removed: %v", err)
	}
}

func TestAdvisoryChecksRefuseCacheInsideWorktree(t *testing.T) {
	dir := t.TempDir()
	plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"touch", "ran"}, Advisory: true}}}
	evidence, err := runRemoteCheckPlan(context.Background(), dir, plan, filepath.Join(dir, "cache"))
	if err != nil || evidence.Checks[0].Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("cache inside worktree was accepted: %+v %v", evidence, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("check ran despite unsafe cache root")
	}
}

func TestAdvisoryBudgetStopsLaterChecks(t *testing.T) {
	previous := remoteCheckTimeout
	remoteCheckTimeout = 250 * time.Millisecond
	t.Cleanup(func() { remoteCheckTimeout = previous })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "third-ran")
	slow := []string{"sh", "-c", "sleep 5"}
	plan := remoteCheckPlan{checks: []remoteCheck{
		{Name: restjobs.VerificationCheckTests, Argv: slow, Advisory: true},
		{Name: restjobs.VerificationCheckLint, Argv: slow, Advisory: true},
		{Name: restjobs.VerificationCheckVet, Argv: []string{"sh", "-c", "touch " + marker}, Advisory: true},
	}}
	evidence, err := runRemoteCheckPlan(ctx, dir, plan, t.TempDir())
	if err != nil {
		t.Fatalf("advisory budget exhaustion failed the job: %v", err)
	}
	for i, check := range evidence.Checks {
		if i == 0 && !strings.Contains(check.Detail, "250ms") || i > 0 && !strings.Contains(check.Detail, "40%") {
			t.Fatalf("wrong limit shown for check %d: %s", i, check.Detail)
		}
		if check.Outcome != restjobs.VerificationNotCompleted {
			t.Fatalf("check %d outcome = %s, want not_completed", i, check.Outcome)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("check ran after the total budget was used up")
	}
}

func TestAdvisoryCleanupRemovesSymlinksWithoutTouchingTargets(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "target.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"sh", "-c", `ln -s "$1" link-to-target`, "sh", target}, Advisory: true}}}
	if _, err := runRemoteCheckPlan(context.Background(), dir, plan, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "link-to-target")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created symlink remains: %v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep" {
		t.Fatalf("symlink target was modified or removed: %q %v", data, err)
	}
}

func TestAdvisoryEnvironmentKeysAreExactAndGOPATHIsRemoved(t *testing.T) {
	caches := checkCaches{goModules: "/c/go-mod", goBuild: "/c/go-build", npm: "/c/npm", xdg: "/c/xdg"}
	var keys []string
	for _, entry := range advisoryCheckEnvironment("/w", "/s", caches) {
		keys = append(keys, strings.SplitN(entry, "=", 2)[0])
	}
	sort.Strings(keys)
	want := []string{"GOCACHE", "GOMODCACHE", "GOPATH", "HOME", "PATH", "PWD", "TMPDIR", "XDG_CACHE_HOME", "npm_config_cache"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("advisory env keys = %v, want %v", keys, want)
	}

	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "gopath")
	script := `mkdir -p "$GOPATH" && printf '%s' "$GOPATH" > "$1"`
	plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Argv: []string{"sh", "-c", script, "sh", out}, Advisory: true}}}
	if _, err := runRemoteCheckPlan(context.Background(), dir, plan, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil || string(data) == "" {
		t.Fatalf("GOPATH not recorded: %v", err)
	}
	if _, err := os.Stat(string(data)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("per-run GOPATH remains after the run: %v", err)
	}
}

func TestAutomaticChecksFallBackToWebsiteOnlyWithoutProjectChecks(t *testing.T) {
	fakeToolPath(t, "make")
	off := false
	site := map[string]string{"index.html": `<html></html>`}
	tests := []struct {
		name      string
		config    restserver.RemoteWorkerConfig
		files     map[string]string
		wantNames []string
		wantLimit string
	}{
		{name: "pages without tests run the website check", config: configRemoteWithChecks(nil, nil), files: site, wantNames: []string{restjobs.VerificationCheckWebsite}},
		{name: "tests with pages run only the tests", config: configRemoteWithChecks(nil, nil), files: map[string]string{"index.html": `<html></html>`, "Makefile": "test:\n\ttrue\n"}, wantNames: []string{restjobs.VerificationCheckTests}},
		{name: "nothing to check keeps the no-checks limitation", config: configRemoteWithChecks(nil, nil), files: map[string]string{"README.md": "hi"}, wantLimit: restjobs.LimitationNoProjectChecksFound},
		{name: "auto checks disabled does not fall back to the website", config: configRemoteWithChecks(nil, &off), files: site, wantLimit: restjobs.LimitationNoChecksConfigured},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeSiteFiles(t, dir, tt.files)
			plan := planRemoteChecks(tt.config, dir, restjobs.ProjectChecksAutomatic)
			var names []string
			for _, check := range plan.checks {
				names = append(names, check.Name)
			}
			if strings.Join(names, ",") != strings.Join(tt.wantNames, ",") {
				t.Fatalf("checks = %v, want %v", names, tt.wantNames)
			}
			if plan.limitation != tt.wantLimit {
				t.Fatalf("limitation = %q, want %q", plan.limitation, tt.wantLimit)
			}
		})
	}
}

func TestAutomaticWebsiteFallbackRunsAndNeverFailsTheJob(t *testing.T) {
	dir := t.TempDir()
	writeSiteFiles(t, dir, map[string]string{"index.html": `<a href="missing.html">gone</a>`})
	plan := planRemoteChecks(configRemoteWithChecks(nil, nil), dir, restjobs.ProjectChecksAutomatic)
	evidence, err := runRemoteCheckPlan(context.Background(), dir, plan, "")
	if err != nil {
		t.Fatalf("website fallback failed the job: %v", err)
	}
	if len(evidence.Checks) != 1 || evidence.Checks[0].Name != restjobs.VerificationCheckWebsite || evidence.Checks[0].Outcome != restjobs.VerificationFailed {
		t.Fatalf("evidence = %+v, want a failed website check", evidence.Checks)
	}
}

func TestRemoteCheckTimeoutAllowsFifteenMinutes(t *testing.T) {
	if remoteCheckTimeout != 15*time.Minute {
		t.Fatalf("remoteCheckTimeout = %v, want 15m", remoteCheckTimeout)
	}
	// A check with no job deadline may use the full limit for each check.
	if got := time.Until(remoteCheckBudgetEnd(context.Background(), 2)); got < 29*time.Minute {
		t.Fatalf("budget for two checks = %v, want about 30m", got)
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

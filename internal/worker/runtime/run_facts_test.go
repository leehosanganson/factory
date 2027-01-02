package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func claimHeaders(t *testing.T, c *remoteWorkerClient) http.Header {
	t.Helper()
	header := http.Header{}
	c.setRunFacts(header)
	return header
}

// factsClient is a Worker with the agents of the fixture, which it has read once.
func factsClient(t *testing.T, f *checkFixture) *remoteWorkerClient {
	t.Helper()
	c := &remoteWorkerClient{profile: "Linux/1.0.0", harnessRuns: newHarnessRuns(configuredNativeHarnesses(f.config))}
	c.versions = newAgentVersions(c.agentPrograms(), func(ctx context.Context, path string) (string, error) { return programVersion(ctx, nil, path) })
	c.versions.pause = 0
	for _, program := range c.versions.programs {
		c.versions.read(t.Context(), program, true)
	}
	return c
}

func TestClaimSaysWhatWouldRun(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*testing.T, *checkFixture)
		want   string
	}{
		"versions": {func(*testing.T, *checkFixture) {}, "claude=claude/2.1.358, codex=codex/0.180.0"},
		"second setup": {func(_ *testing.T, f *checkFixture) {
			f.config.HarnessProfiles["second"] = f.config.HarnessProfiles["claude"]
		}, "claude=claude/2.1.358, codex=codex/0.180.0, second=claude/2.1.358"},
		"cannot be read":       {func(t *testing.T, f *checkFixture) { f.program(t, "claude", "echo MK_private") }, "claude=claude, codex=codex/0.180.0"},
		"exits with a failure": {func(t *testing.T, f *checkFixture) { f.program(t, "claude", "echo '2.1.358 (Claude Code)'; exit 1") }, "claude=claude, codex=codex/0.180.0"},
		"trial version":        {func(t *testing.T, f *checkFixture) { f.program(t, "codex", "echo 'codex-cli 0.181.0-alpha.3'") }, "claude=claude/2.1.358, codex=codex"},
		"two versions": {func(t *testing.T, f *checkFixture) {
			f.program(t, "codex", "echo 'codex-cli 0.1.0'; echo 'codex-cli 0.2.0'")
		}, "claude=claude/2.1.358, codex=codex"},
		"gone": {func(t *testing.T, f *checkFixture) { f.remove(t, "codex") }, "claude=claude/2.1.358, codex=codex"},
		"own program": {func(_ *testing.T, f *checkFixture) {
			f.config.HarnessProfiles["own"] = restserver.RemoteHarnessConfig{Executable: "bash"}
		}, "claude=claude/2.1.358, codex=codex/0.180.0"},
		"only an own program": {func(_ *testing.T, f *checkFixture) {
			f.config.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{"own": {Executable: "bash"}}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCheckFixture(t)
			test.change(t, f)
			got := claimHeaders(t, factsClient(t, f))
			if got.Get("Factory-Agent-Versions") != test.want || got.Get("Factory-Worker-Profile") != "Linux/1.0.0" {
				t.Errorf("said %v, want %q", got, test.want)
			}
		})
	}
}

// The agents in Docker are in another image. Nothing on this computer may answer for them.
func TestClaimWithDockerSandboxSaysOnlyWhatTheImageSays(t *testing.T) {
	f := newCheckFixture(t)
	f.config.HarnessProfiles["pi"] = restserver.RemoteHarnessConfig{Adapter: "a2a-pi", Executable: "pi"}
	for want, known := range map[string]map[string]string{
		"claude=claude, codex=codex, pi=a2a-pi":                   nil,
		"claude=claude/3.0.0, codex=codex/4.0.0, pi=a2a-pi/5.0.0": {"claude": "3.0.0", "codex": "4.0.0", "pi": "5.0.0"},
	} {
		c := factsClient(t, f)
		c.useSandbox(&sandboxExecutor{agentVersions: known})
		if got := claimHeaders(t, c).Get("Factory-Agent-Versions"); got != want {
			t.Errorf("said %q, want %q", got, want)
		}
	}
}

func TestWorkerProfileFollowsTheSetup(t *testing.T) {
	own := map[string]string{"linux": "Linux/1.0.0", "darwin": "Mac/1.0.0"}[goruntime.GOOS]
	for _, test := range []struct {
		role   string
		docker bool
		want   string
	}{{"remote-worker", true, "Standard/1.0.0"}, {"remote-worker", false, "Kubernetes/1.0.0"}, {"", false, own}} {
		t.Setenv("FACTORY_IMAGE_ROLE", test.role)
		if got := workerProfile(restserver.RemoteWorkerConfig{Sandbox: &restserver.RemoteSandboxConfig{Enabled: test.docker}}); got != test.want {
			t.Errorf("role %q, docker %v: %q, want %q", test.role, test.docker, got, test.want)
		}
	}
}

// A claim starts nothing. After an update the old version is never said again, and the new one comes without a restart.
func TestAgentUpdateIsSeen(t *testing.T) {
	f := newCheckFixture(t)
	c := factsClient(t, f)
	var starts atomic.Int32
	ask := c.versions.ask
	c.versions.ask = func(ctx context.Context, path string) (string, error) { starts.Add(1); return ask(ctx, path) }
	done := make(chan struct{})
	ctx, stop := context.WithCancel(t.Context())
	go func() { defer close(done); c.versions.run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	said := func() string { return claimHeaders(t, c).Get("Factory-Agent-Versions") }
	waitFor(t, func() bool { return starts.Load() == 2 && said() == "claude=claude/2.1.358, codex=codex/0.180.0" })
	for range 50 {
		said()
	}
	if got := starts.Load(); got != 2 {
		t.Fatalf("claims started %d programs", got-2)
	}

	// A package manager can give the new file the old date and the old size.
	path := filepath.Join(f.bin, "claude")
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f.program(t, "new", "echo '2.1.359 (Claude Code)'")
	if err := errors.Join(os.Chtimes(filepath.Join(f.bin, "new"), old.ModTime(), old.ModTime()), os.Rename(filepath.Join(f.bin, "new"), path)); err != nil {
		t.Fatal(err)
	}
	if got := said(); strings.Contains(got, "2.1.358") {
		t.Fatalf("after the update a claim says %q", got)
	}
	waitFor(t, func() bool { return said() == "claude=claude/2.1.359, codex=codex/0.180.0" })
}

// A disk can give a new file the number of the one that was removed, and its date can be old too.
func TestReplacedFileWithTheSameNumberIsSeen(t *testing.T) {
	f := newCheckFixture(t)
	c := factsClient(t, f)
	path, program := filepath.Join(f.bin, "claude"), agentProgram{"Claude Code", "claude"}
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f.program(t, "claude", "echo '2.1.359 (Claude Code)'")
	if err := errors.Join(os.Chtimes(path, old.ModTime(), old.ModTime()), os.Chtimes(f.bin, time.Now(), old.ModTime().Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := c.versions.of(program); got != "" {
		t.Errorf("said %q of a program that was replaced", got)
	}
}

// The program that answered can be replaced before its answer is kept.
func TestAgentUpdateDuringTheReadIsNotBelieved(t *testing.T) {
	f := newCheckFixture(t)
	c := factsClient(t, f)
	program := agentProgram{"Claude Code", "claude"}
	c.versions.ask = func(context.Context, string) (string, error) {
		f.program(t, "claude", "echo '2.1.1000 (Claude Code)'")
		return "2.1.358 (Claude Code)", nil
	}
	c.versions.read(t.Context(), program, true)
	if got := c.versions.of(program); got != "" {
		t.Errorf("said %q of a program that was replaced", got)
	}
}

// The whole Worker with an agent that never answers: it claims at once, and it stops at once. An older server gets the
// headers and no new field.
func TestHangingAgentDelaysNoClaim(t *testing.T) {
	f := newCheckFixture(t)
	f.program(t, "claude", ": > \"$0.started\"; while :; do :; done")
	claims := make(chan http.Header, 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/worker/claims" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			for field := range body {
				if strings.Contains(field, "version") || strings.Contains(field, "profile") {
					t.Errorf("a claim has the field %s, which an older server refuses", field)
				}
			}
			select {
			case claims <- r.Header.Clone():
			default:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	f.config.ControllerBaseURL, f.config.HostSandbox, f.config.RequireCredentials = server.URL, nil, false
	f.config.Repositories = map[string]string{"widget": t.TempDir()}
	f.config.Limits = restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096}
	for name, profile := range f.config.HarnessProfiles {
		profile.Repositories, profile.Executable = []string{"widget"}, filepath.Join(f.bin, name)
		f.config.HarnessProfiles[name] = profile
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	started := time.Now()
	go func() { done <- RunRemoteWorker(ctx, f.config) }()
	for range 2 {
		select {
		case got := <-claims:
			if said := got.Get("Factory-Agent-Versions"); !strings.HasPrefix(said, "claude=claude, codex=codex") || got.Get("Factory-Worker-Profile") == "" {
				t.Errorf("said %v", got)
			}
		case err := <-done:
			t.Fatalf("the Worker stopped: %v", err)
		case <-time.After(checkVersionTimeout - time.Second):
			t.Fatal("no claim while the agent hangs")
		}
	}
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(f.bin, "claude.started")); return err == nil })
	if time.Since(started) >= checkVersionTimeout {
		t.Fatal("too slow to show that a claim does not wait")
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(checkVersionTimeout / 2):
		t.Fatal("the Worker waits for the agent when it stops")
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it did not happen in time")
		}
	}
}

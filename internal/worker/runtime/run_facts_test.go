package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/workers"
)

// newFactsFixture has agents that are installed as npm does it: a node script, with a link to it in the PATH.
func newFactsFixture(t *testing.T) *checkFixture {
	t.Helper()
	f := newCheckFixture(t)
	if err := os.Symlink("/bin/sh", filepath.Join(f.home, "node")); err != nil {
		t.Fatal(err)
	}
	f.agent(t, "claude", "echo '2.1.358 (Claude Code)'")
	f.agent(t, "codex", "echo 'codex-cli 0.180.0'")
	return f
}

func (f *checkFixture) agentFile(name string) string {
	return filepath.Join(f.home, "lib/node_modules", name, "cli.js")
}

func (f *checkFixture) agent(t *testing.T, name, script string) {
	t.Helper()
	path, link := f.agentFile(name), filepath.Join(f.bin, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("#!"+filepath.Join(f.home, "node")+"\n"+script+"\n"), 0o700), os.RemoveAll(link), os.Symlink(path, link)); err != nil {
		t.Fatal(err)
	}
}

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
		"cannot be read":       {func(t *testing.T, f *checkFixture) { f.agent(t, "claude", "echo MK_private") }, "claude=claude, codex=codex/0.180.0"},
		"exits with a failure": {func(t *testing.T, f *checkFixture) { f.agent(t, "claude", "echo '2.1.358 (Claude Code)'; exit 1") }, "claude=claude, codex=codex/0.180.0"},
		"trial version":        {func(t *testing.T, f *checkFixture) { f.agent(t, "codex", "echo 'codex-cli 0.181.0-alpha.3'") }, "claude=claude/2.1.358, codex=codex"},
		"two versions": {func(t *testing.T, f *checkFixture) {
			f.agent(t, "codex", "echo 'codex-cli 0.1.0'; echo 'codex-cli 0.2.0'")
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
			f := newFactsFixture(t)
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
	f := newFactsFixture(t)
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
	said := func(folder string) string {
		description, err := workers.Load(folder)
		if err != nil {
			t.Fatal(err)
		}
		return description.Name + "/" + description.Version
	}
	own := said(map[string]string{"linux": "linux", "darwin": "mac"}[goruntime.GOOS])
	for _, test := range []struct {
		role   string
		docker bool
		want   string
	}{{"remote-worker", true, said("standard")}, {"remote-worker", false, said("kubernetes")}, {"", false, own}} {
		t.Setenv("FACTORY_IMAGE_ROLE", test.role)
		if got := workerProfile(restserver.RemoteWorkerConfig{Sandbox: &restserver.RemoteSandboxConfig{Enabled: test.docker}}); got != test.want {
			t.Errorf("role %q, docker %v: %q, want %q", test.role, test.docker, got, test.want)
		}
	}
}

// A claim starts nothing. After an update the old version is never said again, and the new one comes without a restart.
func TestAgentUpdateIsSeen(t *testing.T) {
	f := newFactsFixture(t)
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
	path := f.agentFile("claude")
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f.agent(t, "new", "echo '2.1.359 (Claude Code)'")
	if err := errors.Join(os.Chtimes(f.agentFile("new"), old.ModTime(), old.ModTime()), os.Rename(f.agentFile("new"), path)); err != nil {
		t.Fatal(err)
	}
	if got := said(); strings.Contains(got, "2.1.358") {
		t.Fatalf("after the update a claim says %q", got)
	}
	waitFor(t, func() bool { return said() == "claude=claude/2.1.359, codex=codex/0.180.0" })
}

// The script stays the same file while the agent that it starts is updated. It never says a version.
func TestAgentBehindAScriptHasNoVersion(t *testing.T) {
	f := newFactsFixture(t)
	target := filepath.Join(f.home, "real-claude")
	update := func(version string) {
		t.Helper()
		if err := os.WriteFile(target, []byte("#!/bin/sh\necho '"+version+" (Claude Code)'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	update("2.1.358")
	if err := os.Remove(filepath.Join(f.bin, "claude")); err != nil {
		t.Fatal(err)
	}
	f.program(t, "claude", "exec "+target+" \"$@\"")
	c := factsClient(t, f)
	for _, version := range []string{"2.1.358", "2.1.359"} {
		update(version)
		if got := claimHeaders(t, c).Get("Factory-Agent-Versions"); got != "claude=claude, codex=codex/0.180.0" {
			t.Errorf("with %s behind the script it said %q", version, got)
		}
	}
}

func TestOnlyAnAgentItselfSaysItsVersion(t *testing.T) {
	const store = "/nix/store/0c-claude-2.1.358/bin/claude"
	for name, test := range map[string]struct {
		path, text string
		want       bool
	}{
		"program":                     {"/home/a/.local/share/claude/versions/2.1.358", "\x7fELF", true},
		"npm":                         {"/usr/lib/node_modules/@openai/codex/bin/codex.js", "#!/usr/bin/env node\nimport", true},
		"own node script":             {"/home/a/bin/claude", "#!/usr/bin/env node\nspawn()", false},
		"sh":                          {"/usr/local/bin/claude", "#!/bin/sh\nexec /opt/claude \"$@\"\n", false},
		"python":                      {"/usr/local/bin/claude", "#!/usr/bin/env python3\n", false},
		"sh of npm":                   {"/usr/lib/node_modules/.bin/claude", "#!/bin/sh\nexec node x \"$@\"\n", false},
		"version manager":             {"/usr/bin/mise", "\x7fELF", false},
		"Nix":                         {store, "#! /nix/store/1c-bash/bin/bash -e\nexport A='1'\nexec -a \"$0\" \"/nix/store/2c-claude/bin/.claude-wrapped\"  \"$@\" \n", true},
		"Nix, node with a flag":       {store, "#! /nix/store/1c-bash/bin/bash -e\nexec \"/nix/store/2c-node/bin/node\" --no-warnings /nix/store/3c-pi/cli.js \"$@\"\n", true},
		"Nix, node":                   {store, "#!/nix/store/2c-node/bin/node\n", true},
		"Nix, but a file outside":     {store, "#!/nix/store/1c-bash/bin/bash\nexec /home/a/.local/bin/claude \"$@\"\n", false},
		"Nix, node of a file outside": {store, "#!/nix/store/1c-bash/bin/bash\nexec /nix/store/2c-node/bin/node /home/a/cli.js \"$@\"\n", false},
		"Nix, from the PATH":          {store, "#!/nix/store/1c-bash/bin/bash\nclaude \"$@\"\n", false},
		"Nix, one of two":             {store, "#!/nix/store/1c-bash/bin/bash\n[ -x ~/claude ] && exec ~/claude\nexec /nix/store/2c-claude/bin/claude \"$@\"\n", false},
	} {
		if got := isAgentFile(test.path, test.text); got != test.want {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}

// A Worker with all the agents it can have, each with the longest name, goes through the server's own claim.
func TestServerKeepsTheFactsOfTheMostAgents(t *testing.T) {
	c := &remoteWorkerClient{profile: "Linux/1.0.0", harnessRuns: map[string]*harnessAgentRun{}}
	box := &sandboxExecutor{agentVersions: map[string]string{"opencode": "123456.123456.123456"}}
	setup := func(i int) string { return fmt.Sprintf("%s%02d", strings.Repeat("s", 62), i) }
	for i := range restserver.MaxWorkerAgents {
		c.harnessRuns[setup(i)] = &harnessAgentRun{native: nativeHarness{adapter: "opencode", sandbox: box}}
	}
	for i := range restserver.MaxCreatedAgents {
		c.harnessRuns[fmt.Sprintf("%s%02d", strings.Repeat("m", 62), i)] = &harnessAgentRun{native: nativeHarness{adapter: "opencode", sandbox: box}, harness: setup(i)}
	}
	header := claimHeaders(t, c)
	selections := []restjobs.HarnessSelection{{Agent: setup(15)}, {Agent: strings.Repeat("m", 62) + "00", Setup: setup(0)}}
	restapi.AddRunFacts(selections, header)
	want := restjobs.RunFacts{WorkerProfile: "Linux", WorkerProfileVersion: "1.0.0", Program: "OpenCode", ProgramVersion: "123456.123456.123456"}
	for _, selection := range selections {
		if selection.RunFacts != want {
			t.Errorf("of %d bytes the server kept %+v for %s", len(header.Get("Factory-Agent-Versions")), selection.RunFacts, selection.Agent)
		}
	}
}

// A disk can give a new file the number of the one that was removed, and its date can be old too.
func TestReplacedFileWithTheSameNumberIsSeen(t *testing.T) {
	f := newFactsFixture(t)
	c := factsClient(t, f)
	path, program := f.agentFile("claude"), agentProgram{"Claude Code", "claude"}
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f.agent(t, "claude", "echo '2.1.359 (Claude Code)'")
	if err := errors.Join(os.Chtimes(path, old.ModTime(), old.ModTime()), os.Chtimes(filepath.Dir(path), time.Now(), old.ModTime().Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if got := c.versions.of(program); got != "" {
		t.Errorf("said %q of a program that was replaced", got)
	}
}

// The program that answered can be replaced before its answer is kept.
func TestAgentUpdateDuringTheReadIsNotBelieved(t *testing.T) {
	f := newFactsFixture(t)
	c := factsClient(t, f)
	program := agentProgram{"Claude Code", "claude"}
	c.versions.ask = func(context.Context, string) (string, error) {
		f.agent(t, "claude", "echo '2.1.1000 (Claude Code)'")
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
	f := newFactsFixture(t)
	f.agent(t, "claude", ": > \"$0.started\"; while :; do :; done")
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

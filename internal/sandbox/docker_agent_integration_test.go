package sandbox_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/sandbox"
	restworker "github.com/leehosanganson/factory/internal/worker"
)

// agentTestImage is the agent sandbox image with testdata/fake-agent installed
// as each agent ahead of the real ones on PATH, so no test calls a real model. make
// test-sandbox-docker sets FACTORY_TEST_SANDBOX_AGENT_IMAGE to the agent image,
// pinned by its image ID.
func agentTestImage(t *testing.T) string {
	t.Helper()
	base := os.Getenv("FACTORY_TEST_SANDBOX_AGENT_IMAGE")
	if base == "" {
		t.Skip("FACTORY_TEST_SANDBOX_AGENT_IMAGE is not set; run make test-sandbox-docker")
	}
	source, err := os.ReadFile("testdata/fake-agent/agent.sh")
	if err != nil {
		t.Fatal(err)
	}
	fakes := filepath.Join(t.TempDir(), "fake-agents")
	if err := os.Mkdir(fakes, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "codex", "opencode", "pi", "gemini"} {
		if err := os.WriteFile(filepath.Join(fakes, name), source, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tunnel, err := os.ReadFile("testdata/fake-agent/tunnel.js")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakes, "tunnel.js"), tunnel, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "image", "inspect", "--format={{range .Config.Env}}{{println .}}{{end}}", base).Output()
	if err != nil {
		t.Fatalf("inspect the agent image: %v", err)
	}
	path := ""
	for _, entry := range strings.Split(string(out), "\n") {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			path = value
		}
	}
	suffix := randomHex(t)
	builder := "factory-sandbox-agent-build-" + suffix
	tag := "factory-sandbox-agent-test:" + suffix
	dockerOK(t, nil, "create", "--pull=never", "--name="+builder, "--label=factory.sandbox.test="+suffix, base)
	defer dockerCleanup(t, "rm", "--force", builder)
	dockerOK(t, nil, "cp", fakes, builder+":/opt/fake-agents")
	dockerOK(t, nil, "commit", "--change=ENV PATH=/opt/fake-agents:"+path, builder, tag)
	t.Cleanup(func() { dockerCleanup(t, "image", "rm", tag) })
	id, err := exec.Command("docker", "image", "inspect", "--format={{.Id}}", tag).Output()
	if err != nil {
		t.Fatalf("inspect the test image: %v", err)
	}
	return strings.TrimSpace(string(id))
}

func agentProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "--quiet")
	mustWrite(t, filepath.Join(dir, "README.md"), "# demo\n", 0o644)
	mustWrite(t, filepath.Join(dir, "old.txt"), "remove me\n", 0o644)
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "commit", "--quiet", "-m", "start")
	return dir
}

// turns counts the "turn" lines in the agent's session files under state.
func turns(t *testing.T, state string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(state, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		count += strings.Count(string(data), "turn\n")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return count
}

// withoutTimes returns checks to compare exactly. A check that passed ran, so it must have a time.
func withoutTimes(t *testing.T, checks []sandbox.CheckResult) []sandbox.CheckResult {
	t.Helper()
	checks = slices.Clone(checks)
	for i := range checks {
		if checks[i].Outcome == sandbox.CheckPassed {
			if checks[i].DurationMS < 1 {
				t.Errorf("check %s passed and has no time", checks[i].Name)
			}
			checks[i].DurationMS = 0
		}
	}
	return checks
}

// TestDockerIntegrationAgentRoundTrip runs each agent, through the Factory
// runner the helper uses, in the agent sandbox with the gateway as its only
// network peer. The fake agent answers with what the gateway's fake provider
// saw, changes the project, reads the notes beside it, and keeps session state;
// a second job on the same thread resumes from the state the first returned.
func TestDockerIntegrationAgentRoundTrip(t *testing.T) {
	image := agentTestImage(t)
	for _, agent := range []struct{ adapter, provider string }{
		{"claude", "anthropic"}, {"codex", "openai"}, {"opencode", "openai"}, {"pi", "anthropic"}, {"gemini", "google"},
	} {
		t.Run(agent.adapter, func(t *testing.T) {
			job := sandbox.Job{ID: "agent-" + agent.adapter + "-" + randomHex(t), Generation: 1}
			gw := startGateway(t, job.ID)
			job.Gateway = sandbox.GatewayAccess{Network: gw.network, URL: "http://model-gateway:8080", Token: gw.token}
			d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 1 << 30, ScratchBytes: 256 << 20, PIDs: 128, RunTimeout: 2 * time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { assertNoJobContainers(t, job) })
			project, state := agentProject(t), t.TempDir()
			spec := sandbox.JobSpec{
				Version: 1, Mode: sandbox.ModeAgent, Adapter: agent.adapter, Provider: agent.provider, Model: "test-model",
				Prompt: "tidy the readme", ReplyLimit: 8 << 10,
				Checks: []sandbox.CheckSpec{
					{Name: "build", Argv: []string{"bash", "-c", "test -f new.txt && ! test -e /work/job/notes && echo built > build.txt"}, TimeoutSeconds: 60},
					{Name: "go-test", Argv: []string{"go", "test", "./..."}, TimeoutSeconds: 60},
				},
			}

			for turn := 1; turn <= 2; turn++ {
				spec.Resume = turn == 2
				snapshot, err := sandbox.BuildSnapshot(context.Background(), project, spec, state, t.TempDir())
				if err != nil {
					t.Fatalf("BuildSnapshot: %v", err)
				}
				note := filepath.Join(t.TempDir(), "index.md")
				mustWrite(t, note, "the notes\n", 0o400)
				snapshot.Files = append(snapshot.Files, sandbox.SourceFile{Name: sandbox.JobNotesDir + "/index.md", Path: note})
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				bundle, err := sandbox.Run(ctx, d, job, snapshot.Files, t.TempDir())
				cancel()
				if err != nil {
					t.Fatalf("Run %d: %v", turn, err)
				}
				result, err := sandbox.ReadResult(bundle)
				if err != nil {
					t.Fatalf("ReadResult %d: %v", turn, err)
				}
				t.Logf("turn %d: status %+v, reply %q, checks %+v", turn, result.Status, result.Reply, result.Checks)
				if result.Status.Outcome != sandbox.OutcomeSucceeded {
					log, _ := os.ReadFile(filepath.Join(bundle.Dir, "logs", "agent.txt"))
					t.Fatalf("turn %d failed: %+v\n%s", turn, result.Status, log)
				}
				if !strings.HasPrefix(result.Reply, agent.adapter+" replied: ") || !strings.Contains(result.Reply, `"saw_real_key":true`) || !strings.Contains(result.Reply, `"saw_token":false`) {
					t.Errorf("reply = %q, want the fake provider's answer through the gateway", result.Reply)
				}
				if strings.Contains(result.Reply, gw.token) || strings.Contains(result.Reply, gw.realKey) {
					t.Error("the reply holds the token or the real key")
				}
				want := []sandbox.CheckResult{{Name: "build", Outcome: sandbox.CheckPassed}, {Name: "go-test", Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckMissingTool}}
				if !slices.Equal(withoutTimes(t, result.Checks), want) {
					t.Errorf("checks = %+v, want %+v", result.Checks, want)
				}
				if !slices.Contains(result.Status.Skipped, sandbox.Skipped{Path: "passwd-link", Reason: sandbox.SkipSymlink}) {
					t.Errorf("skipped = %+v, want the link the agent made", result.Status.Skipped)
				}
				if err := sandbox.ApplyPatch(bundle, project); err != nil {
					t.Fatalf("ApplyPatch: %v", err)
				}
				if err := sandbox.ReplaceState(bundle, state); err != nil {
					t.Fatalf("ReplaceState: %v", err)
				}
				for name, want := range map[string]string{"README.md": "changed\n", "new.txt": "new\n", "copied.txt": "the notes\n", "build.txt": "built\n"} {
					if got, err := os.ReadFile(filepath.Join(project, name)); err != nil || string(got) != want {
						t.Errorf("%s = %q, %v; want %q", name, got, err, want)
					}
				}
				for _, name := range []string{"old.txt", "passwd-link"} {
					if _, err := os.Lstat(filepath.Join(project, name)); !errors.Is(err, fs.ErrNotExist) {
						t.Errorf("%s exists after applying: %v", name, err)
					}
				}
				if got := turns(t, state); got != turn {
					t.Errorf("state holds %d turns after turn %d", got, turn)
				}
				// The project starts the next turn as the agent left it, with the
				// deleted file back so the next turn deletes it again.
				mustWrite(t, filepath.Join(project, "old.txt"), "remove me\n", 0o644)
			}
		})
	}
}

// TestDockerIntegrationNotebook has the real helper report what an agent did to
// the notes of a database notebook: which file became which, what is new, also
// when Git would ignore it, and that an untouched picture is not sent back.
func TestDockerIntegrationNotebook(t *testing.T) {
	image := agentTestImage(t)
	label, err := exec.Command("docker", "image", "inspect", `--format={{index .Config.Labels "factory.working-notes"}}`, image).Output()
	if err != nil || strings.TrimSpace(string(label)) != "1" {
		t.Fatalf("the image says %q about database notebooks, %v", label, err)
	}
	job := sandbox.Job{ID: "notebook-" + randomHex(t), Generation: 1}
	gw := startGateway(t, job.ID)
	job.Gateway = sandbox.GatewayAccess{Network: gw.network, URL: "http://model-gateway:8080", Token: gw.token}
	d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 1 << 30, ScratchBytes: 256 << 20, PIDs: 128, RunTimeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assertNoJobContainers(t, job) })
	notes := t.TempDir()
	if err := os.Mkdir(filepath.Join(notes, "pages"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b", "same"} {
		mustWrite(t, filepath.Join(notes, "pages", name+".md"), "# "+name+"\n", 0o644)
	}
	mustWrite(t, filepath.Join(notes, "pages", "plan.png"), "a picture", 0o644)
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: "claude", Provider: "anthropic", Model: "test-model", Prompt: "swap the notes", ReplyLimit: 8 << 10, Notebook: true}
	snapshot, err := sandbox.BuildSnapshot(context.Background(), notes, spec, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bundle, err := sandbox.Run(ctx, d, job, snapshot.Files, t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	result, err := sandbox.ReadResult(bundle)
	if err != nil || result.Status.Outcome != sandbox.OutcomeSucceeded || result.Reply != "swapped" {
		log, _ := os.ReadFile(filepath.Join(bundle.Dir, "logs", "agent.txt"))
		t.Fatalf("result %+v, %v\n%s", result, err, log)
	}
	report, err := sandbox.ReadNoteReport(bundle)
	if err != nil {
		t.Fatalf("ReadNoteReport: %v", err)
	}
	got := map[string]string{}
	for _, entry := range report.Entries {
		text := "unchanged"
		if entry.Regular() && entry.SHA256 == "" {
			data, err := os.ReadFile(filepath.Join(bundle.Dir, filepath.FromSlash(entry.Source)))
			if err != nil {
				t.Fatal(err)
			}
			text = string(data)
		}
		got[entry.Path] = entry.Original + "|" + text
	}
	for path, want := range map[string]string{
		"pages/a.md": "pages/b.md|# b\n", "pages/b.md": "pages/a.md|# a\nmore\n",
		"pages/same.md": "pages/same.md|# same\n", "pages/draft.md": "|new\n", "pages/plan.png": "|unchanged",
	} {
		if got[path] != want {
			t.Errorf("%s = %q, want %q", path, got[path], want)
		}
	}
	if len(report.Linked) != 0 {
		t.Errorf("gone notes = %v, want none", report.Linked)
	}
}

// TestDockerIntegrationReview has an independent check look at a build and then
// try to change it. It sees the built files and what changed, and only its
// words leave the container.
func TestDockerIntegrationReview(t *testing.T) {
	image := agentTestImage(t)
	label, err := exec.Command("docker", "image", "inspect", `--format={{index .Config.Labels "factory.ticket-steps"}}`, image).Output()
	if err != nil || strings.TrimSpace(string(label)) != "1" {
		t.Fatalf("the image says %q about checks, %v", label, err)
	}
	job := sandbox.Job{ID: "review-" + randomHex(t), Generation: 1}
	gw := startGateway(t, job.ID)
	job.Gateway = sandbox.GatewayAccess{Network: gw.network, URL: "http://model-gateway:8080", Token: gw.token}
	d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 1 << 30, ScratchBytes: 256 << 20, PIDs: 128, RunTimeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assertNoJobContainers(t, job) })
	project := agentProject(t)
	mustWrite(t, filepath.Join(project, "README.md"), "# built\n", 0o644)
	mustWrite(t, filepath.Join(project, "new.txt"), "new\n", 0o644)
	if err := os.Remove(filepath.Join(project, "old.txt")); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	review, err := restworker.ListReviewFiles(t.Context(), project, scratch)
	if err != nil {
		t.Fatal(err)
	}
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: "claude", Provider: "anthropic", Model: "test-model", Prompt: "check the build", ReplyLimit: 8 << 10, Review: true, NoProof: true}
	snapshot, err := sandbox.BuildSnapshot(t.Context(), project, spec, t.TempDir(), scratch)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	bundle, err := sandbox.Run(ctx, d, job, append(snapshot.Files, review.Files...), t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	result, err := sandbox.ReadResult(bundle)
	const want = "M README.md, D old.txt,?? new.txt, # demo > # built mounts=0 caps=0000000000000000 routes=0 secrets=ANTHROPIC_API_KEY"
	if err != nil || result.Status.Outcome != sandbox.OutcomeSucceeded || result.Reply != want {
		log, _ := os.ReadFile(filepath.Join(bundle.Dir, "logs", "agent.txt"))
		t.Errorf("reply %q, want %q; %+v, %v\n%s", result.Reply, want, result.Status, err, log)
	}
	for _, file := range bundle.Files {
		if !strings.HasPrefix(file.Path, "evidence/") && !strings.HasPrefix(file.Path, "logs/") {
			t.Errorf("%s came back from a check", file.Path)
		}
		data, err := os.ReadFile(filepath.Join(bundle.Dir, filepath.FromSlash(file.Path)))
		if err != nil || strings.Contains(string(data), gw.token) {
			t.Errorf("%s holds the gateway token, or %v", file.Path, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(project, "README.md")); err != nil || string(data) != "# built\n" {
		t.Errorf("the build is now %q, %v", data, err)
	}
}

// TestDockerIntegrationOperatorLogin runs each agent with an operator login
// from the test's own environment, passed to the sandbox by name only. The
// fake agent has no gateway route: it calls the provider's API host with the
// login through the gateway's tunnel, which the gateway fixture sends to its
// fake TLS provider. That provider answers with the login's SHA-256, so the
// login arrives unchanged while neither the gateway nor its log holds it, and
// nothing the sandbox returns does either. Checks see neither the login nor
// the proxy.
func TestDockerIntegrationOperatorLogin(t *testing.T) {
	image := agentTestImage(t)
	for _, agent := range []struct{ adapter, provider, login, host string }{
		{"claude", "anthropic", "CLAUDE_CODE_OAUTH_TOKEN", "api.anthropic.com"},
		{"codex", "openai", "CODEX_API_KEY", "api.openai.com"},
		{"opencode", "openai", "OPENAI_API_KEY", "api.openai.com"},
		{"pi", "anthropic", "ANTHROPIC_API_KEY", "api.anthropic.com"},
		{"gemini", "google", "GEMINI_API_KEY", "generativelanguage.googleapis.com"},
	} {
		t.Run(agent.adapter, func(t *testing.T) {
			value := "fake-operator-login-" + randomHex(t) + randomHex(t)
			t.Setenv(agent.login, value)
			job := sandbox.Job{ID: "login-" + agent.adapter + "-" + randomHex(t), Generation: 1, LoginEnv: []string{agent.login}}
			gw := startTunnelGateway(t, job.ID)
			job.Gateway = sandbox.GatewayAccess{Network: gw.network, URL: "http://model-gateway:8080", Token: gw.token}
			d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 1 << 30, ScratchBytes: 256 << 20, PIDs: 128, RunTimeout: 2 * time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { assertNoJobContainers(t, job) })
			spec := sandbox.JobSpec{
				Version: 1, Mode: sandbox.ModeAgent, Adapter: agent.adapter, Provider: agent.provider, Model: "test-model",
				Prompt: "tidy the readme", ReplyLimit: 8 << 10, LoginEnv: []string{agent.login},
				Checks: []sandbox.CheckSpec{
					{Name: "no-login", Argv: []string{"sh", "-c", "! env | grep -e PROXY -e " + agent.login}, TimeoutSeconds: 60},
				},
			}
			snapshot, err := sandbox.BuildSnapshot(context.Background(), agentProject(t), spec, t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("BuildSnapshot: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			bundle, err := sandbox.Run(ctx, d, job, snapshot.Files, t.TempDir())
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			result, err := sandbox.ReadResult(bundle)
			if err != nil {
				t.Fatalf("ReadResult: %v", err)
			}
			t.Logf("status %+v, reply %q, checks %+v", result.Status, result.Reply, result.Checks)
			if result.Status.Outcome != sandbox.OutcomeSucceeded {
				log, _ := os.ReadFile(filepath.Join(bundle.Dir, "logs", "agent.txt"))
				t.Fatalf("the job failed: %+v\n%s", result.Status, log)
			}
			sum := sha256.Sum256([]byte(value))
			for _, want := range []string{
				agent.adapter + " replied: ", `"fake_provider":true`, `"host":"` + agent.host + `"`,
				`"login_sha256":"` + hex.EncodeToString(sum[:]) + `"`, `"saw_token":false`,
			} {
				if !strings.Contains(result.Reply, want) {
					t.Errorf("reply = %q, want %s from the fake provider through the tunnel", result.Reply, want)
				}
			}
			if want := []sandbox.CheckResult{{Name: "no-login", Outcome: sandbox.CheckPassed}}; !slices.Equal(withoutTimes(t, result.Checks), want) {
				t.Errorf("checks = %+v, want %+v: a check saw the login or the proxy", result.Checks, want)
			}
			err = filepath.WalkDir(bundle.Dir, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				data, err := os.ReadFile(path)
				if strings.Contains(string(data), value) || strings.Contains(string(data), gw.token) {
					t.Errorf("%s holds the login or the token", path)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			logs, err := exec.Command("docker", "logs", gw.network).CombinedOutput()
			if err != nil {
				t.Fatalf("gateway logs: %v", err)
			}
			if strings.Contains(string(logs), value) {
				t.Error("the gateway log holds the login")
			}
			if want := "tunnel job=" + job.ID + ` generation=1 host="` + agent.host + `:443" status=200`; !strings.Contains(string(logs), want) {
				t.Errorf("gateway log has no %s:\n%s", want, logs)
			}
		})
	}
}

// TestDockerIntegrationAgentCancelRemovesContainer cancels a run while the
// agent is still working.
func TestDockerIntegrationAgentCancelRemovesContainer(t *testing.T) {
	image := agentTestImage(t)
	job := sandbox.Job{ID: "agent-cancel-" + randomHex(t), Generation: 1}
	gw := startGateway(t, job.ID)
	job.Gateway = sandbox.GatewayAccess{Network: gw.network, URL: "http://model-gateway:8080", Token: gw.token}
	d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 1 << 30, ScratchBytes: 256 << 20, PIDs: 128, RunTimeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assertNoJobContainers(t, job) })
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: "claude", Provider: "anthropic", Model: "test-model", Prompt: "wait for me", ReplyLimit: 8 << 10}
	snapshot, err := sandbox.BuildSnapshot(context.Background(), agentProject(t), spec, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := sandbox.Run(ctx, d, job, snapshot.Files, t.TempDir())
		done <- err
	}()
	waitForAgent(t, job, cancel)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, sandbox.ErrCanceled) {
			t.Fatalf("Run error = %v, want a cancellation", err)
		}
		t.Logf("Run error: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("Run did not return after cancel")
	}
}

// TestDockerIntegrationAgentStopHandsBackItsWork stops a run as a person does,
// while the agent works, and gets its changes and state.
func TestDockerIntegrationAgentStopHandsBackItsWork(t *testing.T) {
	image := agentTestImage(t)
	job := sandbox.Job{ID: "agent-stop-" + randomHex(t), Generation: 1}
	gw := startGateway(t, job.ID)
	job.Gateway = sandbox.GatewayAccess{Network: gw.network, URL: "http://model-gateway:8080", Token: gw.token}
	d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 1 << 30, ScratchBytes: 256 << 20, PIDs: 128, RunTimeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { assertNoJobContainers(t, job) })
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: "claude", Provider: "anthropic", Model: "test-model", Prompt: "edit, then wait", ReplyLimit: 8 << 10}
	snapshot, err := sandbox.BuildSnapshot(context.Background(), agentProject(t), spec, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bundle := stopWaitingAgent(t, d, job, snapshot.Files)
	result, err := sandbox.ReadResult(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status.Reason != sandbox.ReasonStopped || result.Reply != "" {
		t.Fatalf("result = %+v, want stopped", result)
	}
	for name, want := range map[string]string{"patch/files/README.md": "changed\n", "state/claude-config/projects/session.jsonl": "turn\n"} {
		if data, err := os.ReadFile(filepath.Join(bundle.Dir, filepath.FromSlash(name))); err != nil || string(data) != want {
			t.Errorf("%s = %q, %v; want %q", name, data, err, want)
		}
	}
}

// stopWaitingAgent runs job until its fake agent waits, stops it the way a
// person's stop or a steer note does, and returns the work it hands back.
func stopWaitingAgent(t *testing.T, d *sandbox.Docker, job sandbox.Job, files []sandbox.SourceFile) sandbox.Bundle {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := make(chan struct{})
	type ending struct {
		bundle sandbox.Bundle
		err    error
	}
	done := make(chan ending, 1)
	staging := t.TempDir()
	go func() {
		bundle, err := sandbox.RunStoppable(ctx, stop, sandbox.StopGrace, d, job, files, staging)
		done <- ending{bundle, err}
	}()
	waitForAgent(t, job, cancel)
	stopped := time.Now()
	close(stop)
	end := <-done
	if end.err != nil {
		t.Fatalf("RunStoppable: %v", end.err)
	}
	t.Logf("the stopped run handed back its work in %s", time.Since(stopped))
	return end.bundle
}

// A steer note stops one container and continues in another. The second agent
// sees the file and the session the first one left, and the note.
func TestDockerIntegrationAgentResumesAfterAGentleStop(t *testing.T) {
	image := agentTestImage(t)
	d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 1 << 30, ScratchBytes: 256 << 20, PIDs: 128, RunTimeout: 2 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	project, state := agentProject(t), t.TempDir()
	// Each turn has its own network and token, as on the Worker.
	turn := func(prompt string, resume bool) (sandbox.Job, []sandbox.SourceFile) {
		t.Helper()
		job := sandbox.Job{ID: "agent-steer-" + randomHex(t), Generation: 1}
		gw := startGateway(t, job.ID)
		job.Gateway = sandbox.GatewayAccess{Network: gw.network, URL: "http://model-gateway:8080", Token: gw.token}
		t.Cleanup(func() { assertNoJobContainers(t, job) })
		spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: "claude", Provider: "anthropic", Model: "test-model", Prompt: prompt, Resume: resume, ReplyLimit: 8 << 10}
		snapshot, err := sandbox.BuildSnapshot(context.Background(), project, spec, state, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return job, snapshot.Files
	}

	job, files := turn("edit, then wait", false)
	bundle := stopWaitingAgent(t, d, job, files)
	if result, err := sandbox.ReadResult(bundle); err != nil || result.Status.Reason != sandbox.ReasonStopped {
		t.Fatalf("result = %+v, %v; want stopped", result, err)
	}
	assertNoJobContainers(t, job)
	if err := sandbox.CheckPatchSent(bundle, project, files); err != nil {
		t.Fatal(err)
	}
	if err := sandbox.KeepWork(bundle, project, state, t.TempDir()); err != nil {
		t.Fatal(err)
	}

	job, files = turn("edit, then wait\n\nnote: use the new schema\n\nYou were paused so that the notes above could reach you.", true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bundle, err = sandbox.Run(ctx, d, job, files, t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	result, err := sandbox.ReadResult(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if want := "resume=yes file=changed session=turn note=use the new schema"; result.Status.Outcome != sandbox.OutcomeSucceeded || strings.TrimSpace(result.Reply) != want {
		t.Fatalf("resumed agent: status %+v, reply %q; want %q", result.Status, result.Reply, want)
	}
}

// waitForAgent returns once job's fake agent waits to be stopped in its
// container.
func waitForAgent(t *testing.T, job sandbox.Job, cancel func()) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("the agent did not start")
		}
		out, _ := exec.Command("docker", "ps", "--quiet", "--filter=label=factory.sandbox.job="+job.ID).Output()
		if id := strings.TrimSpace(string(out)); id != "" {
			if top, err := exec.Command("docker", "top", id).Output(); err == nil && strings.Contains(string(top), "sleep 600") {
				return
			}
		}
	}
}

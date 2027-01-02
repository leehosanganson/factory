package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	workerruntime "github.com/leehosanganson/factory/internal/worker/runtime"
)

// fakeKey is in the environment, in the sign-in files, in the config folder and in what each program prints.
const fakeKey = "sk-fake-7.7.7-never-show-this-key-0123456789"

type checkedHome struct{ root, home, bin, config string }

func newCheckedHome(t *testing.T) checkedHome {
	t.Helper()
	root := t.TempDir()
	h := checkedHome{root: root, home: filepath.Join(root, "home"), bin: filepath.Join(root, "bin")}
	for _, folder := range []string{h.home, h.bin, filepath.Join(root, "tmp")} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]string{"HOME": h.home, "PATH": h.bin, "TMPDIR": filepath.Join(root, "tmp"), "XDG_CONFIG_HOME": "", "XDG_STATE_HOME": "", "PI_CODING_AGENT_DIR": "", "CLAUDE_CONFIG_DIR": "", "FACTORY_IMAGE_ROLE": "",
		"ANTHROPIC_API_KEY": fakeKey, "CLAUDE_CODE_OAUTH_TOKEN": "", "CODEX_API_KEY": "", "OPENAI_API_KEY": ""} {
		t.Setenv(name, value)
	}
	w, err := newWorkerService(nil)
	if err != nil {
		t.Fatal(err)
	}
	h.config = w.config
	return h
}

func (h checkedHome) program(t *testing.T, name, script string) {
	t.Helper()
	text := fmt.Sprintf("#!/bin/sh\necho 'key %s'\necho 'key %s' >&2\n%s\n", fakeKey, fakeKey, script)
	if err := os.WriteFile(filepath.Join(h.bin, name), []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
}

// join writes what factory worker join would, with these agents.
func (h checkedHome) join(t *testing.T, sandbox bool, agents ...string) {
	t.Helper()
	secret := filepath.Join(h.root, "secret")
	workerFixtureWrite(t, secret, fakeKey)
	profiles := map[string]any{}
	for _, agent := range agents {
		profiles[agent] = map[string]any{"adapter": agent, "executable": filepath.Join(h.bin, agent), "args": []string{}, "repositories": []string{"local"}}
	}
	body, err := json.Marshal(map[string]any{
		"controller_base_url": "https://factory.test", "shared_secret_file": secret, "worker_id": "computer", "require_harness_credentials": true,
		"host_sandbox": map[string]any{"enabled": sandbox}, "repositories": map[string]string{"local": h.root}, "harness_profiles": profiles,
		"limits": map[string]any{"job_timeout": "5m", "harness_output_bytes": 1 << 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	workerFixtureWrite(t, h.config, string(body))
}

// check runs the command as text and as JSON, and fails when one shows the key or a file changes.
func (h checkedHome) check(t *testing.T, args ...string) (string, workerruntime.WorkerCheck, error) {
	t.Helper()
	before := h.files(t)
	var text, data, errOut bytes.Buffer
	err := run(append([]string{"worker", "check"}, args...), strings.NewReader(""), &text, &errOut)
	errJSON := run(append([]string{"worker", "check", "--json"}, args...), strings.NewReader(""), &data, &errOut)
	if (err == nil) != (errJSON == nil) {
		t.Errorf("text ends with %v and --json with %v", err, errJSON)
	}
	all := text.String() + data.String() + errOut.String() + fmt.Sprint(err, errJSON)
	for _, part := range []string{fakeKey, "7.7.7", h.root} {
		if strings.Contains(all, part) {
			t.Errorf("the output shows %q:\n%s", part, all)
		}
	}
	if after := h.files(t); after != before {
		t.Errorf("files changed from\n%s\nto\n%s", before, after)
	}
	var result workerruntime.WorkerCheck
	if err := json.Unmarshal(data.Bytes(), &result); err != nil {
		t.Fatalf("%v in %s", err, data.String())
	}
	return text.String(), result, err
}

func (h checkedHome) files(t *testing.T) string {
	t.Helper()
	var list strings.Builder
	err := filepath.WalkDir(h.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if path != filepath.Join(h.root, "tmp") { // Its time changes, and nothing may stay in it.
			fmt.Fprintln(&list, path, info.Size(), info.Mode(), info.ModTime())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return list.String()
}

func says(t *testing.T, text string, words ...string) {
	t.Helper()
	for _, word := range words {
		if !strings.Contains(text, word) {
			t.Errorf("the output lacks %q:\n%s", word, text)
		}
	}
}

func TestWorkerCheckWithAnEmptyHome(t *testing.T) {
	h := newCheckedHome(t)
	text, result, err := h.check(t)
	if err == nil || result.Works {
		t.Error("an empty computer is ready")
	}
	says(t, text, "Profile: "+map[string]string{"darwin": "Mac"}[runtime.GOOS], " 1.0.0\n", "\nPrograms\n", "\nSandbox\n", "\nAgents\n",
		"problem  Configuration: not found.", "factory worker join", "problem  git: not found.", "Fix: Install git", "problem  Agents: none found.")

	h.program(t, "claude", "echo '2.1.358 (Claude Code)'")
	text, _, err = h.check(t)
	if err == nil {
		t.Error("ready without a configuration")
	}
	version := "ok       Claude Code: version 2.1.358"
	if runtime.GOOS == "linux" { // It would join with a sandbox, and this test has none.
		version = "warning  Claude Code: found. Its version is not checked, because the sandbox is not ready."
	}
	says(t, text, version, "\nSign-in\n", "ok       Claude Code: has a login")
}

func TestWorkerCheckListsAllProblemsAndThenPasses(t *testing.T) {
	h := newCheckedHome(t)
	h.join(t, false, "claude", "codex", "pi")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(h.home, ".pi", "agent"))
	h.program(t, "bash", "")
	h.program(t, "bwrap", "exit 1")
	h.program(t, "codex", "echo 'codex-cli 0.180.0'")
	h.program(t, "pi", "echo 1.2.9")
	workerFixtureWrite(t, filepath.Join(h.home, ".pi", "agent", "auth.json"), `{"provider":{"key":"`+fakeKey+`"}}`)
	workerFixtureWrite(t, filepath.Join(h.home, ".claude", ".credentials.json"), `{"key":"`+fakeKey+`"}`)
	text, result, err := h.check(t)
	if err == nil {
		t.Error("ready with several problems")
	}
	says(t, text, "problem  git: not found.", "problem  Claude Code: not found.", "warning  Pi: version 1.2.9 is older than 1.3.0, the oldest that Factory was tried with.", "Update it: a later release may not use it.", "ok       Codex: version 0.180.0")

	h.join(t, true, "claude", "codex", "pi")
	text, result, err = h.check(t)
	if err == nil {
		t.Error("ready without its sandbox")
	}
	says(t, text, "problem  git: not found.", "problem  Claude Code: not found.", "problem  Sandbox: not ready.", "Codex: found. Its version is not checked, because the sandbox is not ready.")
	for _, point := range result.Points {
		if point.Part == "sandbox" && strings.Contains(strings.ToLower(point.Words+point.Fix), "without") {
			t.Errorf("advice to work without a sandbox: %+v", point)
		}
	}

	h.join(t, false, "claude", "codex", "pi") // No test computer is sure to have a sandbox.
	h.program(t, "git", "")
	h.program(t, "claude", "echo '2.1.358 (Claude Code)'")
	text, result, err = h.check(t)
	if err != nil || !result.Works {
		t.Errorf("not ready after the repair: %v\n%s", err, text)
	}
	says(t, text, "ok       git: found.", "ok       Claude Code: version 2.1.358", "works without a sandbox", "personal skills and settings load", "\nWorks without a sandbox, with Claude Code, Codex, Pi.\n")
	if result.Sandbox || strings.Contains(text, "Ready") {
		t.Errorf("without a sandbox it is called ready:\n%s", text)
	}
}

func TestWorkerCheckSaysReadyOnlyWithASandbox(t *testing.T) {
	for sandbox, want := range map[bool]string{true: "\nReady to take work with Codex.\n", false: "\nWorks without a sandbox, with Codex.\n"} {
		var out bytes.Buffer
		if err := sayWorkerCheck(&out, workerruntime.WorkerCheck{Works: true, Sandbox: sandbox, Agents: []string{"Codex"}}); err != nil {
			t.Fatal(err)
		}
		says(t, out.String(), want)
	}
}

func TestWorkerCheckRunsBesideTheWorker(t *testing.T) {
	h := newCheckedHome(t)
	h.join(t, false, "claude")
	for _, name := range []string{"bash", "git"} {
		h.program(t, name, "")
	}
	h.program(t, "claude", "echo '2.1.358 (Claude Code)'")
	base, err := workerruntime.ServerResultsBase()
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(base, "native-worker.lock")
	workerFixtureWrite(t, lock, "")
	file, err := os.Open(lock)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if text, _, err := h.check(t); err != nil {
		t.Errorf("the check fails while the Worker runs: %v\n%s", err, text)
	}
}

func TestWorkerCheckReadsTheNamedConfig(t *testing.T) {
	h := newCheckedHome(t)
	path := filepath.Join(h.root, "other.json")
	workerFixtureWrite(t, path, `{"`+fakeKey+`": 1}`)
	text, _, err := h.check(t, "--config", path)
	if err == nil {
		t.Error("a wrong configuration is ready")
	}
	says(t, text, "problem  Configuration: cannot be read, or has a mistake.", "--check")
	for _, args := range [][]string{{"--config"}, {"--config", "relative.json"}, {"--json", "--json"}, {"extra"}} {
		if err := run(append([]string{"worker", "check"}, args...), nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || err.Error() != workerCheckUsage {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// The check finds the login of Pi only where the Worker finds it: the service names the folder itself, and a Worker that
// someone starts has only what the shell says.
func TestWorkerCheckLooksWhereTheWorkerLooks(t *testing.T) {
	h := newCheckedHome(t)
	h.join(t, false, "pi")
	for _, name := range []string{"bash", "git"} {
		h.program(t, name, "")
	}
	h.program(t, "pi", "echo 1.3.0")
	workerFixtureWrite(t, filepath.Join(h.home, ".pi", "agent", "auth.json"), `{"provider":{"key":"`+fakeKey+`"}}`)
	text, _, err := h.check(t)
	if err == nil {
		t.Error("finds a login that factory worker remote does not find")
	}
	says(t, text, "Set PI_CODING_AGENT_DIR for the Worker")

	w, err := newWorkerService(nil)
	if err != nil {
		t.Fatal(err)
	}
	unit := w.unitFile()
	workerFixtureWrite(t, w.unit, string(unit))
	text, _, err = h.check(t, "--config", filepath.Join(h.root, "none.json"))
	if err == nil || os.Getenv("PI_CODING_AGENT_DIR") != "" {
		t.Errorf("another Worker gets the folders of the service:\n%s", text)
	}
	t.Setenv("PATH", "/nowhere")
	t.Setenv("ANTHROPIC_API_KEY", fakeKey)
	if text, _, err = h.check(t); err != nil {
		t.Errorf("does not look as the service does: %v\n%s", err, text)
	}
	if os.Getenv("ANTHROPIC_API_KEY") != "" {
		t.Error("takes a key of the shell for a key of the service")
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/gemini"
	"github.com/leehosanganson/factory/internal/sandbox"
)

const (
	gatewayToken = "fxgw_test.token-0123456789"
	gatewayHost  = "http://model-gateway:8080"
	// operatorLogin is the value of every login variable in login mode.
	operatorLogin = "sk-ant-oat01-operator.login-9876543210"
)

// fakeAgent speaks just enough of each agent's command-line protocol for its
// runner: it records its arguments and environment beside the project,
// changes README.md, adds new.txt, deletes old.txt, keeps some session state,
// and prints a reply. It also prints the gateway token it was given to
// standard error. A prompt containing "fail" makes it fail instead, and one
// containing "wait" makes it work until it is stopped; the other prompt cases below make it misbehave in the ways the helper must handle.
const fakeAgent = `#!/bin/sh
name=$(basename "$0")
printf '%s\n' "$@" > "$PWD/../$name.args"
env > "$PWD/../$name.env"
prompt=$(cat)
case "$prompt" in *"Earlier ticket history"*) echo history > history.txt ;; esac
key="$ANTHROPIC_API_KEY$OPENAI_API_KEY$CODEX_API_KEY$CLAUDE_CODE_OAUTH_TOKEN$GEMINI_API_KEY"
[ -z "$key" ] && key=$(sed -n 's/.*"apiKey":"\([^"]*\)".*/\1/p' "$PI_CODING_AGENT_DIR/models.json")
echo "diagnostic: key=$key" >&2
case "$prompt" in
  *"empty commit"*) git commit -q --allow-empty -m empty || exit 1 ;;
  *"staged edit"*) echo staged > README.md && git add README.md && git show HEAD:README.md > README.md || exit 1 ;;
  *"status error"*) git config status.showUntrackedFiles invalid || exit 1 ;;
  *"status warning"*) ln -s rules ../rules && git config core.excludesFile "$PWD/../rules" || exit 1 ;;
esac
case "$prompt" in *"answer only"*) echo '{"type":"result","subtype":"success","result":"answered"}'; exit 0 ;; esac
case "$prompt" in *fail*) echo draft > draft.txt; exit 3 ;; esac
case "$prompt" in *"many files"*) mkdir many; i=0; while [ $i -le 10000 ]; do : > "many/$i"; i=$((i+1)); done ;; esac
case "$prompt" in *"leak the key"*) printf 'KEY=%s\n' "$key" > debug.env ;; esac
case "$prompt" in *"reserved folder"*) mkdir .factory-job && echo planted > .factory-job/job.json ;; esac
case "$prompt" in *"leave a process"*)
  ( sh -c 'echo $$ > "$0"; exec sleep 300' "$PWD/../stray.pid" </dev/null >/dev/null 2>&1 & )
  while [ ! -s "$PWD/../stray.pid" ]; do sleep 0.1; done ;;
esac
case "$prompt" in *"copy the note"*) cp "$PWD/../job/notes/index.md" copied.txt ;; esac
case "$prompt" in *"lock the notes"*) chmod -R a-w "$PWD/../job/notes" && chmod a-w "$PWD/../job" ;; esac
case "$prompt" in *"delete the job folder"*) rm -rf "$PWD/../job" ;; esac
case "$prompt" in *"swap the job folder"*) mv "$PWD/../job" "$PWD/../kept" && ln -s "$PWD" "$PWD/../job" ;; esac
case "$prompt" in *"request text"*) printf 'Title\n%s' "$key" > "$PWD/../job/state/hand-in/pull-request.md" ;; esac
case "$prompt" in *"return proof"*)
  in="$PWD/../job/state/hand-in"
  printf 'Title\n| Phone | ![Open](evidence/phone.gif) | [Video](evidence/clip.mp4) |' > "$in/pull-request.md"
  printf 'GIF89a' > "$in/evidence/phone.gif"; echo bad > "$in/evidence/clip.mp4"; echo hidden > "$in/evidence/other" ;; esac
case "$prompt" in *"turn report"*) printf '{"state":"finished","result":"Key %s"}' "$(printf %s "$key" | sed 's/^./\\u0066/')" > "$PWD/../job/state/hand-in/report.json" ;; esac
case "$prompt" in *"linked report"*) ln -s /etc/passwd "$PWD/../job/state/hand-in/report.json" ;; esac
case "$prompt" in *"hand in"*)
  in="$PWD/../job/state/hand-in"
  echo A > "$in/notes/a.md"; ln -s /etc/passwd "$in/notes/link.md"; ln "$in/notes/a.md" "$in/notes/hard.md"
  printf 'Two %s' "$key" > "$in/tickets/b.md"; printf 'x' > "$in/tickets/$(printf 'c\nd').md"; printf 'y' > "$in/tickets/c d.md"
  mkdir "$in/tickets/deep"; : > "$in/tickets/deep/e.md"; mkfifo "$in/tickets/pipe.md"; : > "$in/top.md"
  printf '%s' "- [] Check $key" > "$in/tasks.md"
  mkdir "$in/files/a"; printf '\000\377abc' > "$in/files/a/mock.fig"; ln -s /etc/passwd "$in/files/link"
  printf '%s' "$key" > "$in/files/private.pdf"
  head -c 600000 /dev/zero > "$in/tickets/long.md"; chmod 500 "$in/tickets" ;; esac
printf 'changed\n' > README.md
case "$prompt" in *"stubborn"*) trap '' TERM ;; esac
case "$prompt" in *"wait"*)
  mkdir -p "$CLAUDE_CONFIG_DIR/projects" && echo turn >> "$CLAUDE_CONFIG_DIR/projects/session.jsonl"
  : > "$PWD/../ready"
  while :; do sleep 0.1; done ;;
esac
printf 'new\n' > new.txt
rm -f old.txt
ln -s /etc/passwd passwd-link
case "$name" in
claude)
  mkdir -p "$CLAUDE_CONFIG_DIR/projects"
  echo turn >> "$CLAUDE_CONFIG_DIR/projects/session.jsonl"
  case "$prompt" in *"key in state"*) printf '{"key":"%s"}\n' "$key" > "$CLAUDE_CONFIG_DIR/settings.json" ;; esac
  case "$prompt" in *"big state"*) head -c 17000000 /dev/zero > "$CLAUDE_CONFIG_DIR/cache.bin" ;; esac
  case "$prompt" in *"tight budget"*|*"large binary"*)
    for n in 1 2 3 4; do head -c 15727616 /dev/zero > "$CLAUDE_CONFIG_DIR/$n"; done ;; esac
  case "$prompt" in *"large binary"*)
    printf 'note' > "$in/notes/a.md"
    head -c 8192 /dev/zero > "$in/files/large.bin" ;; esac
  case "$prompt" in *"tight budget"*)
    head -c 3400 /dev/zero >> "$in/evidence/phone.gif"
    printf '%03500d' 0 >> "$in/pull-request.md" ;; esac
  text="claude replied"
  case "$prompt" in *"say the key"*) text="the key is $key\\nclaude replied" ;; esac
  case "$*" in *stream-json*) printf '{"type":"result","subtype":"success","result":"%s"}\n' "$text" ;; *) echo "$text" ;; esac ;;
codex)
  out=; prev=
  for arg in "$@"; do [ "$prev" = "-o" ] && out=$arg; prev=$arg; done
  mkdir -p "$CODEX_HOME/sessions" && echo turn >> "$CODEX_HOME/sessions/s.jsonl"
  # Codex links its helpers by name in CODEX_HOME on every run.
  mkdir -p "$CODEX_HOME/tmp/arg0" && ln -sf /bin/sh "$CODEX_HOME/tmp/arg0/apply_patch"
  printf '%s\n' '{"type":"thread.started","thread_id":"0b6f1c2e-5f0a-4d3b-9c1e-2a4b6c8d0e1f"}'
  printf 'codex replied' > "$out" ;;
opencode)
  mkdir -p "$HOME/.local/share/opencode" && echo turn >> "$HOME/.local/share/opencode/s.json"
  printf '%s\n' '{"type":"step_start","sessionID":"ses_abc","part":{"type":"step-start"}}'
  printf '%s\n' '{"type":"text","sessionID":"ses_abc","part":{"type":"text","text":"opencode replied"}}' ;;
pi)
  dir=; prev=
  for arg in "$@"; do [ "$prev" = "--session-dir" ] && dir=$arg; prev=$arg; done
  [ -z "$dir" ] || echo turn >> "$dir/1_thread.jsonl"
  case "$*" in *"--mode json"*) echo '{"type":"message_end","message":{"role":"assistant","model":"actual","usage":{"input":12,"cacheRead":0,"output":4},"content":[{"type":"text","text":"pi replied"}]}}' ;; *) echo "pi replied" ;; esac ;;
gemini)
  sid=; prev=
  for arg in "$@"; do case "$prev" in --session-id|--resume) sid=$arg ;; esac; prev=$arg; done
  mkdir -p "$HOME/.gemini/tmp/chats" && echo turn >> "$HOME/.gemini/tmp/chats/s.json"
  printf '{"session_id":"%s","response":"gemini replied"}\n' "$sid" ;;
esac
`

// fakeAgentEnv points the helper at fake agents and a fake gateway route, and
// restores the variables the helper sets for itself.
func fakeAgentEnv(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"claude", "codex", "opencode", "pi", "gemini"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(fakeAgent), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_BASE_URL", gatewayHost+"/anthropic")
	t.Setenv("OPENAI_BASE_URL", gatewayHost+"/openai/v1")
	t.Setenv("ANTHROPIC_API_KEY", gatewayToken)
	t.Setenv("OPENAI_API_KEY", gatewayToken)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", gatewayHost+"/google")
	t.Setenv("GEMINI_API_KEY", gatewayToken)
}

func agentEnv(t *testing.T) {
	t.Helper()
	fakeAgentEnv(t)
	// Gemini's runner needs root-owned system settings, as the image ships;
	// the fake agent does not read them.
	// /etc/passwd is a symlink on some hosts (NixOS), and the helper refuses symlinks.
	passwd, err := filepath.EvalSymlinks("/etc/passwd")
	if err != nil {
		t.Skipf("no /etc/passwd to stand in for the system settings: %v", err)
	}
	if info, err := os.Stat(passwd); err != nil || info.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Skip("no root-owned file to stand in for the Gemini system settings on this computer")
	}
	settings := geminiSystemSettings
	geminiSystemSettings = passwd
	t.Cleanup(func() { geminiSystemSettings = settings })
}

// restoreHelperEnv restores, when t ends, the variables the helper sets for
// itself, so the next run starts from the test's environment.
func restoreHelperEnv(t *testing.T) {
	for _, name := range []string{"HOME", "TMPDIR", "GIT_CONFIG_NOSYSTEM", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR"} {
		t.Setenv(name, os.Getenv(name))
	}
}

type agentRunResult struct {
	scratch string
	bundle  sandbox.Bundle
	result  sandbox.Result
}

// runAgent sends project files, the job, and any state through the helper in
// agent mode, as the worker will, and reads back the validated result.
func runAgent(t *testing.T, spec sandbox.JobSpec, project map[string]string, state map[string]string) agentRunResult {
	t.Helper()
	restoreHelperEnv(t)
	source := t.TempDir()
	var files []sandbox.SourceFile
	add := func(name, content string) {
		path := filepath.Join(source, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, sandbox.SourceFile{Name: name, Path: path})
	}
	for name, content := range project {
		add(name, content)
	}
	job, err := spec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	add(sandbox.JobFile, string(job))
	for name, content := range state {
		add(sandbox.JobStateDir+"/"+name, content)
	}
	var frame bytes.Buffer
	if err := sandbox.WriteFiles(&frame, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: jobID, Generation: 2}, files, sandbox.SnapshotLimits()); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	stopWhenReady(t, scratch)
	var stdout bytes.Buffer
	if err := run([]string{"--job-id=" + jobID, "--generation=2", "--work-dir=" + scratch, "--harness=agent"}, &frame, &stdout); err != nil {
		t.Fatalf("run: %v", err)
	}
	bundle, err := sandbox.ReadBundle(&stdout, sandbox.Header{Kind: sandbox.FrameResult, JobID: jobID, Generation: 2}, sandbox.ResultLimits(), t.TempDir())
	if err != nil {
		t.Fatalf("result frame: %v", err)
	}
	result, err := sandbox.ReadResult(bundle)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	assertNoToken(t, bundle)
	return agentRunResult{scratch: scratch, bundle: bundle, result: result}
}

func assertNoToken(t *testing.T, bundle sandbox.Bundle) {
	t.Helper()
	for _, file := range bundle.Files {
		data, err := os.ReadFile(filepath.Join(bundle.Dir, filepath.FromSlash(file.Path)))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(gatewayToken)) {
			t.Errorf("result file %s carries the gateway token", file.Path)
		}
		if bytes.Contains(data, []byte(operatorLogin)) {
			t.Errorf("result file %s carries the operator's login", file.Path)
		}
	}
}

func agentJob(adapter, provider string) sandbox.JobSpec {
	return sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: adapter, Provider: provider, Model: "test-model", Prompt: "tidy the readme", ReplyLimit: 8 << 10}
}

var baseProject = map[string]string{"README.md": "old readme\n", "old.txt": "remove me\n", "keep.txt": "same\n"}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func environment(t *testing.T, path string) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, line := range strings.Split(readText(t, path), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			env[name] = value
		}
	}
	return env
}

func TestReviewCheckPaths(t *testing.T) {
	agentEnv(t)
	for _, tc := range []struct {
		name  string
		paths []byte
		check string
	}{
		{"missing", nil, `test -z "$FACTORY_CHANGED_FILES"`},
		{"empty", []byte{}, `test -f "$FACTORY_CHANGED_FILES" && test ! -s "$FACTORY_CHANGED_FILES"`},
		{"long", []byte(strings.Repeat("x", 240) + "\x00"), `test "$(wc -c < "$FACTORY_CHANGED_FILES")" -eq 241`},
		{"deleted", []byte("deleted.txt\x00"), `printf 'deleted.txt\0' | cmp - "$FACTORY_CHANGED_FILES"`},
		{"advisory", []byte("README.md\x00deleted file\x00"), `printf 'README.md\0deleted file\0' | cmp - "$FACTORY_CHANGED_FILES"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := agentJob("pi", "anthropic")
			spec.Mode, spec.Prompt, spec.MergePaths = sandbox.ModeChecks, "", tc.paths
			spec.Checks = []sandbox.CheckSpec{{Name: "list", Argv: []string{"sh", "-c", tc.check}, TimeoutSeconds: 10, Advisory: tc.name == "advisory"}}
			got := runAgent(t, spec, baseProject, nil)
			if len(got.result.Checks) != 1 || got.result.Checks[0].Outcome != sandbox.CheckPassed {
				t.Fatalf("wrong change list: %+v", got.result.Checks)
			}
		})
	}
}

func TestReviewChecksOnly(t *testing.T) {
	agentEnv(t)
	spec := agentJob("pi", "anthropic")
	spec.Mode, spec.Prompt = sandbox.ModeChecks, ""
	spec.Checks = []sandbox.CheckSpec{{Name: "kept", Argv: []string{"grep", "-qx", "same", "keep.txt"}, TimeoutSeconds: 10}}
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || len(got.result.Checks) != 1 || got.result.Checks[0].Outcome != sandbox.CheckPassed {
		t.Fatal("missing check")
	}
	if _, err := os.Stat(filepath.Join(got.scratch, "pi.args")); !os.IsNotExist(err) {
		t.Fatal("agent started")
	}
}

func TestTextOnlyAgentFlagsAndReplyOnlyResult(t *testing.T) {
	agentEnv(t)
	for adapter, flags := range map[string][]string{"pi": {"--no-tools\n", "--no-context-files\n", "--no-session\n", "--no-mcp\n"}, "claude": {"--tools\n\n", "--no-session-persistence\n", "--strict-mcp-config\n"}} {
		t.Run(adapter, func(t *testing.T) {
			spec := agentJob(adapter, "anthropic")
			spec.TextOnly = true
			got := runAgent(t, spec, nil, nil)
			args := readText(t, filepath.Join(got.scratch, adapter+".args"))
			for _, flag := range flags {
				if !strings.Contains(args, flag) {
					t.Errorf("missing %q in %q", flag, args)
				}
			}
			if strings.Contains(args, "bypassPermissions") || strings.Contains(args, "--no-approve") || strings.Contains(args, "--session-id") {
				t.Errorf("unsafe args %q", args)
			}
			if _, err := os.Stat(filepath.Join(got.scratch, "project", ".git")); !os.IsNotExist(err) {
				t.Errorf("unexpected Git baseline: %v", err)
			}
			if got.result.Reply != adapter+" replied" || len(got.bundle.Files) != 2 {
				t.Fatalf("want only status and reply, got %+v %+v", got.result, got.bundle.Files)
			}
		})
	}
}

func TestAgentModeReturnsTheChangesReplyAndState(t *testing.T) {
	agentEnv(t)
	for _, choice := range []struct{ adapter, provider, reply, state string }{
		{"claude", "anthropic", "claude replied", "claude-config/projects/session.jsonl"},
		{"codex", "openai", "codex replied", "codex-home/sessions/s.jsonl"},
		{"opencode", "anthropic", "opencode replied", "opencode-home/.local/share/opencode/s.json"},
		{"opencode", "openai", "opencode replied", "opencode-home/.local/share/opencode/s.json"},
		{"pi", "anthropic", "pi replied", "1_thread.jsonl"},
		{"pi", "openai", "pi replied", "1_thread.jsonl"},
		{"gemini", "google", "gemini replied", "gemini-home/.gemini/tmp/chats/s.json"},
	} {
		t.Run(choice.adapter+"-"+choice.provider, func(t *testing.T) {
			got := runAgent(t, agentJob(choice.adapter, choice.provider), baseProject, nil)
			if u := got.result.Status.Usage; choice.adapter == "pi" && (u == nil || u.Model != "actual" || u.Input == nil || *u.Input != 12 || u.Cached == nil || *u.Cached != 0) {
				t.Fatalf("sandbox usage: %+v", u)
			}
			if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Reply != choice.reply {
				t.Fatalf("result = %+v", got.result)
			}
			project := t.TempDir()
			for name, content := range baseProject {
				if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := sandbox.ApplyPatch(got.bundle, project); err != nil {
				t.Fatalf("ApplyPatch: %v", err)
			}
			if readText(t, filepath.Join(project, "README.md")) != "changed\n" || readText(t, filepath.Join(project, "new.txt")) != "new\n" || readText(t, filepath.Join(project, "keep.txt")) != "same\n" {
				t.Fatal("the agent's changes did not come back")
			}
			if _, err := os.Stat(filepath.Join(project, "old.txt")); !os.IsNotExist(err) {
				t.Fatalf("old.txt was not deleted: %v", err)
			}
			for _, file := range got.bundle.Files {
				if file.Path == "patch/files/keep.txt" {
					t.Fatal("an unchanged file came back")
				}
			}
			if skipped := got.result.Status.Skipped; len(skipped) != 1 || skipped[0].Path != "passwd-link" || skipped[0].Reason != sandbox.SkipSymlink {
				t.Fatalf("skipped = %+v, want the agent's symlink", skipped)
			}
			state := t.TempDir() + "/state"
			if err := sandbox.ReplaceState(got.bundle, state); err != nil {
				t.Fatal(err)
			}
			if readText(t, filepath.Join(state, filepath.FromSlash(choice.state))) != "turn\n" {
				t.Fatal("the agent's state did not come back")
			}
			// Gemini's runner keeps no diagnostics, on a worker or here.
			if log := readText(t, filepath.Join(got.bundle.Dir, "logs", "agent.txt")); choice.adapter != "gemini" && !strings.Contains(log, "diagnostic: key=[gateway token]") {
				t.Fatalf("agent log = %q, want the diagnostic with the token removed", log)
			}
		})
	}
}

// The notes are beside the project, only while the agent runs, and no part of the result. Only Gemini must be told.
func TestAgentModeKeepsTheNotesOutOfTheResult(t *testing.T) {
	agentEnv(t)
	project := maps.Clone(baseProject)
	project[sandbox.JobNotesDir+"/index.md"] = "NOTE-TEXT\n"
	project[sandbox.JobNotesDir+"/plans/route.md"] = "NOTE-TEXT\n"
	for adapter, provider := range map[string]string{"claude": "anthropic", "gemini": "google"} {
		t.Run(adapter, func(t *testing.T) {
			spec := agentJob(adapter, provider)
			spec.Prompt = "copy the note, then lock the notes"
			spec.Checks = []sandbox.CheckSpec{{Name: "notes-gone", Argv: []string{"sh", "-c", "! test -e ../job/notes"}, TimeoutSeconds: 10}}
			got := runAgent(t, spec, project, nil)
			if got.result.Status.Outcome != sandbox.OutcomeSucceeded || len(got.result.Checks) != 1 || got.result.Checks[0].Outcome != sandbox.CheckPassed {
				t.Fatalf("result = %+v", got.result)
			}
			for _, file := range got.bundle.Files {
				holds := strings.Contains(readText(t, filepath.Join(got.bundle.Dir, filepath.FromSlash(file.Path))), "NOTE-TEXT")
				if copied := file.Path == sandbox.PatchFilesDir+"/copied.txt"; holds != copied {
					t.Errorf("%s holds the note: %t", file.Path, holds)
				}
			}
			if !hasFile(got.bundle, sandbox.PatchFilesDir+"/copied.txt") {
				t.Error("the agent could not read the note")
			}
			told := strings.Contains(readText(t, filepath.Join(got.scratch, adapter+".args")), "--include-directories\n"+filepath.Join(got.scratch, "job", "notes")+"\n")
			if told != (adapter == "gemini") {
				t.Errorf("told of the folder by name: %t", told)
			}
		})
	}
}

// The agent can change the folder that holds the notes. That costs neither its finished work nor a file of the project.
func TestAgentModeKeepsTheWorkWhenTheJobFolderIsGone(t *testing.T) {
	agentEnv(t)
	for _, notes := range []bool{true, false} {
		for _, prompt := range []string{"delete the job folder", "swap the job folder"} {
			project := maps.Clone(baseProject)
			project["notes/mine.txt"] = "the project's own\n"
			if notes {
				project[sandbox.JobNotesDir+"/index.md"] = "NOTE-TEXT\n"
			}
			spec := agentJob("claude", "anthropic")
			spec.Prompt = prompt
			spec.Checks = []sandbox.CheckSpec{{Name: "own-file", Argv: []string{"test", "-f", "notes/mine.txt"}, TimeoutSeconds: 10}}
			got := runAgent(t, spec, project, nil)
			if got.result.Status.Outcome != sandbox.OutcomeSucceeded || len(got.result.Checks) != 1 || got.result.Checks[0].Outcome != sandbox.CheckPassed || !hasFile(got.bundle, sandbox.PatchFilesDir+"/new.txt") {
				t.Errorf("%s, notes %t: result = %+v", prompt, notes, got.result)
			}
		}
	}
}

func TestAgentModeTranslatesTheGatewayForEachAgent(t *testing.T) {
	agentEnv(t)
	t.Run("claude", func(t *testing.T) {
		got := runAgent(t, agentJob("claude", "anthropic"), baseProject, nil)
		env := environment(t, filepath.Join(got.scratch, "claude.env"))
		if env["ANTHROPIC_BASE_URL"] != gatewayHost+"/anthropic" || env["ANTHROPIC_API_KEY"] != gatewayToken {
			t.Fatalf("claude env = %v", env)
		}
		if env["CLAUDE_CONFIG_DIR"] != filepath.Join(got.scratch, "job", "state", "claude-config") || env["HOME"] != filepath.Join(got.scratch, "home") {
			t.Fatalf("claude env = %v", env)
		}
		if _, ok := env["OPENAI_API_KEY"]; ok {
			t.Fatal("claude got the OpenAI route")
		}
	})
	t.Run("codex", func(t *testing.T) {
		got := runAgent(t, agentJob("codex", "openai"), baseProject, nil)
		env := environment(t, filepath.Join(got.scratch, "codex.env"))
		if env["CODEX_API_KEY"] != gatewayToken || env["CODEX_HOME"] != filepath.Join(got.scratch, "job", "state", "codex-home") {
			t.Fatalf("codex env = %v", env)
		}
		// The gateway carries no websockets, so Codex streams over HTTP.
		if args := readText(t, filepath.Join(got.scratch, "codex.args")); !strings.Contains(args, `base_url="`+gatewayHost+`/openai/v1"`) || !strings.Contains(args, "supports_websockets=false") {
			t.Fatalf("codex args = %q", args)
		}
	})
	t.Run("gemini", func(t *testing.T) {
		got := runAgent(t, agentJob("gemini", "google"), baseProject, nil)
		env := environment(t, filepath.Join(got.scratch, "gemini.env"))
		if env["GOOGLE_GEMINI_BASE_URL"] != gatewayHost+"/google" || env["GEMINI_API_KEY"] != gatewayToken || env["HTTPS_PROXY"] != "" {
			t.Fatalf("gemini env = %v", env)
		}
		if env["HOME"] != filepath.Join(got.scratch, "job", "state", "gemini-home") || env["GEMINI_CLI_SYSTEM_SETTINGS_PATH"] != geminiSystemSettings {
			t.Fatalf("gemini env = %v", env)
		}
		if args := readText(t, filepath.Join(got.scratch, "gemini.args")); !strings.Contains(args, "--model\ntest-model\n") {
			t.Fatalf("gemini args = %q", args)
		}
	})
	for provider, route := range map[string]struct{ key, url string }{
		"anthropic": {"ANTHROPIC_API_KEY", gatewayHost + "/anthropic/v1"},
		"openai":    {"OPENAI_API_KEY", gatewayHost + "/openai/v1"},
	} {
		t.Run("opencode-"+provider, func(t *testing.T) {
			got := runAgent(t, agentJob("opencode", provider), baseProject, nil)
			env := environment(t, filepath.Join(got.scratch, "opencode.env"))
			var config struct {
				Provider map[string]struct {
					Options map[string]string `json:"options"`
				} `json:"provider"`
			}
			if err := json.Unmarshal([]byte(env["OPENCODE_CONFIG_CONTENT"]), &config); err != nil {
				t.Fatal(err)
			}
			if env[route.key] != gatewayToken || config.Provider[provider].Options["baseURL"] != route.url {
				t.Fatalf("opencode env = %v", env)
			}
		})
	}
	for provider, url := range map[string]string{"anthropic": gatewayHost + "/anthropic", "openai": gatewayHost + "/openai/v1"} {
		t.Run("pi-"+provider, func(t *testing.T) {
			got := runAgent(t, agentJob("pi", provider), baseProject, nil)
			env := environment(t, filepath.Join(got.scratch, "pi.env"))
			agentDir := filepath.Join(got.scratch, "home", ".pi", "agent")
			if env["PI_CODING_AGENT_DIR"] != agentDir {
				t.Fatalf("pi env = %v", env)
			}
			for name := range env {
				if strings.HasSuffix(name, "_API_KEY") {
					t.Fatalf("pi got key variable %s", name)
				}
			}
			var models struct {
				Providers map[string]map[string]string `json:"providers"`
			}
			if err := json.Unmarshal([]byte(readText(t, filepath.Join(agentDir, "models.json"))), &models); err != nil {
				t.Fatal(err)
			}
			if len(models.Providers) != 1 || models.Providers[provider]["baseUrl"] != url || models.Providers[provider]["apiKey"] != gatewayToken {
				t.Fatalf("models.json = %+v", models)
			}
			var settings map[string]any
			if err := json.Unmarshal([]byte(readText(t, filepath.Join(agentDir, "settings.json"))), &settings); err != nil {
				t.Fatal(err)
			}
			if settings["transport"] != "sse" || settings["enableInstallTelemetry"] != false {
				t.Fatalf("settings.json = %v", settings)
			}
			if args := readText(t, filepath.Join(got.scratch, "pi.args")); !strings.Contains(args, "--provider\n"+provider+"\n--model\ntest-model\n") {
				t.Fatalf("pi args = %q", args)
			}
		})
	}
}

func TestAgentModeGivesClaudeTheProjectsInstructions(t *testing.T) {
	agentEnv(t)
	project := maps.Clone(baseProject)
	project["AGENTS.md"] = "Use tabs.\n"
	got := runAgent(t, agentJob("claude", "anthropic"), project, nil)
	args := strings.Split(readText(t, filepath.Join(got.scratch, "claude.args")), "\n")
	at := slices.Index(args, "--append-system-prompt-file")
	if at < 0 || !strings.Contains(readText(t, args[at+1]), "Use tabs.") {
		t.Fatalf("args = %q, want a file with the project's instructions", args)
	}
	if hasFile(got.bundle, "patch/files/claude-project-instructions.md") {
		t.Fatal("the copy of the instructions became part of the result")
	}
}

func TestAgentModeResumesFromReturnedState(t *testing.T) {
	agentEnv(t)
	first := runAgent(t, agentJob("claude", "anthropic"), baseProject, nil)
	state := map[string]string{}
	for _, file := range first.bundle.Files {
		if name, ok := strings.CutPrefix(file.Path, "state/"); ok {
			state[name] = readText(t, filepath.Join(first.bundle.Dir, filepath.FromSlash(file.Path)))
		}
	}
	id := strings.TrimSpace(state["claude-session-id"])
	if id == "" {
		t.Fatalf("first run returned no session: %v", state)
	}
	spec := agentJob("claude", "anthropic")
	spec.Resume = true
	second := runAgent(t, spec, baseProject, state)
	if args := readText(t, filepath.Join(second.scratch, "claude.args")); !strings.Contains(args, "--resume\n"+id+"\n") {
		t.Fatalf("second run args = %q, want --resume %s", args, id)
	}
	returned := filepath.Join(second.bundle.Dir, "state", "claude-config", "projects", "session.jsonl")
	if readText(t, returned) != "turn\nturn\n" {
		t.Fatal("the resumed run did not continue the returned state")
	}
}

func TestAgentFailureReasonNamesOnlyAUsedUpPlan(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want sandbox.Reason
	}{
		{harness.ValidationError{Reason: harness.ReasonQuotaExhausted}, harness.ReasonQuotaExhausted},
		{harness.ValidationError{Reason: harness.ReasonAuthenticationRejected}, sandbox.ReasonAgentFailed},
		{errors.New("agent failed"), sandbox.ReasonAgentFailed},
	} {
		if got := agentFailureReason(tc.err); got != tc.want {
			t.Errorf("agentFailureReason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestAgentModeReportsAnAgentFailureWithItsLogs(t *testing.T) {
	agentEnv(t)
	spec := agentJob("codex", "openai")
	spec.Prompt = "please fail"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeFailed || got.result.Status.Reason != sandbox.ReasonAgentFailed || got.result.Reply != "" {
		t.Fatalf("result = %+v", got.result)
	}
	if !strings.Contains(readText(t, filepath.Join(got.bundle.Dir, "logs", "agent.txt")), "diagnostic") {
		t.Fatal("the failed agent's log did not come back")
	}
	for _, file := range got.bundle.Files {
		if file.Kind == sandbox.KindPatch {
			return
		}
	}
	t.Fatal("the failed agent did not return its draft")
}

func TestSandboxAdvisoryBudgetPreservesAgentWork(t *testing.T) {
	agentEnv(t)
	t.Setenv("FACTORY_CHECK_DEADLINE", time.Now().Add(time.Second).Format(time.RFC3339Nano))
	spec := agentJob("claude", "anthropic")
	spec.Checks = []sandbox.CheckSpec{
		{Name: "tests", Argv: []string{"sleep", "2"}, TimeoutSeconds: 10, Advisory: true},
		{Name: "lint", Argv: []string{"true"}, TimeoutSeconds: 10, Advisory: true},
	}
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Reply == "" || len(got.result.Checks) != 2 || !hasFile(got.bundle, sandbox.PatchFilesDir+"/new.txt") {
		t.Fatal("agent work lost")
	}
	for _, c := range got.result.Checks {
		if c.Outcome != sandbox.CheckNotCompleted || c.Reason != "budget" {
			t.Fatalf("check escaped shared budget: %+v", c)
		}
	}
}

func TestAgentModeRunsChecksInsideTheSandbox(t *testing.T) {
	fakeAgentEnv(t)
	for _, change := range []string{"empty commit", "staged edit", "status error", "status warning"} {
		t.Run(change, func(t *testing.T) {
			spec := agentJob("claude", "anthropic")
			spec.Prompt = change + ", answer only"
			spec.SkipUnchanged = true
			spec.Checks = []sandbox.CheckSpec{{Name: "tests", Argv: []string{"sh", "-c", "touch ../started"}, Advisory: true, TimeoutSeconds: 30}}
			got := runAgent(t, spec, baseProject, nil)
			if _, err := os.Stat(filepath.Join(got.scratch, "started")); err != nil || len(got.result.Checks) != 1 || got.result.Checks[0].Outcome != sandbox.CheckPassed || got.result.Reply != "answered" {
				t.Fatalf("marker: %v, result: %+v", err, got.result)
			}
		})
	}
	t.Run("website check on host", func(t *testing.T) {
		spec := agentJob("claude", "anthropic")
		spec.Prompt = "answer only"
		spec.SkipUnchanged = true
		got := runAgent(t, spec, baseProject, nil)
		if got.result.Reply != "answered" || !got.result.Status.ProjectUnchanged {
			t.Fatal("missing confirmation for host check")
		}
	})
	t.Run("answer only", func(t *testing.T) {
		spec := agentJob("claude", "anthropic")
		spec.Prompt = "answer only"
		spec.SkipUnchanged = true
		spec.Checks = []sandbox.CheckSpec{{Name: "tests", Argv: []string{"sh", "-c", "touch ../started"}, Advisory: true, TimeoutSeconds: 30}}
		got := runAgent(t, spec, baseProject, nil)
		if _, err := os.Stat(filepath.Join(got.scratch, "started")); !os.IsNotExist(err) || len(got.result.Checks) != 0 || !got.result.Status.ProjectUnchanged || got.result.Reply != "answered" {
			t.Fatalf("marker: %v, result: %+v", err, got.result)
		}
		spec.SkipUnchanged = false
		got = runAgent(t, spec, baseProject, nil)
		if len(got.result.Checks) != 1 || got.result.Checks[0].Outcome != sandbox.CheckPassed {
			t.Fatalf("pending delivery: %+v", got.result)
		}
	})
	for _, advisory := range []bool{false, true} {
		spec := agentJob("claude", "anthropic")
		spec.Checks = []sandbox.CheckSpec{
			{Name: "skip", Argv: []string{"sh", "-c", `: > "$FACTORY_CHANGED_FILES"; echo Nothing; mkdir "$FACTORY_CHECK_SKIPPED"`}, Advisory: advisory, TimeoutSeconds: 10},
			{Name: "list", Argv: []string{"sh", "-c", `case "$FACTORY_CHANGED_FILES" in ""|"$PWD"/*) exit 1;; esac
 printf 'README.md\0new.txt\0old.txt\0' | cmp - "$FACTORY_CHANGED_FILES"`}, Advisory: advisory, TimeoutSeconds: 10}}
		got := runAgent(t, spec, baseProject, nil)
		if len(got.result.Checks) != 2 || got.result.Checks[0].Reason != sandbox.CheckNotRun || got.result.Checks[0].Output != "Nothing" || got.result.Checks[1].Outcome != sandbox.CheckPassed {
			t.Errorf("advisory %v: %+v", advisory, got.result.Checks)
		}
	}
	t.Run("a program left running", func(t *testing.T) {
		spec := agentJob("claude", "anthropic")
		spec.Checks = []sandbox.CheckSpec{
			{Name: "late pass", Argv: []string{"sh", "-c", "sleep 1.5 &"}, Advisory: true, TimeoutSeconds: 1},
			{Name: "late skip", Argv: []string{"sh", "-c", `sleep 1.5 & mkdir "$FACTORY_CHECK_SKIPPED"`}, Advisory: true, TimeoutSeconds: 1},
			{Name: "never ends", Argv: []string{"sh", "-c", `sleep 6 & mkdir "$FACTORY_CHECK_SKIPPED"`}, Advisory: true, TimeoutSeconds: 30},
		}
		got := runAgent(t, spec, baseProject, nil)
		for i, want := range []sandbox.CheckReason{sandbox.CheckTimeout, sandbox.CheckTimeout, sandbox.CheckCannotRun} {
			if check := got.result.Checks[i]; check.Outcome != sandbox.CheckNotCompleted || check.Reason != want {
				t.Errorf("%s = %+v, want %s", check.Name, check, want)
			}
		}
	})
	t.Run("configured", func(t *testing.T) {
		spec := agentJob("claude", "anthropic")
		spec.Checks = []sandbox.CheckSpec{
			{Name: "readme changed", Argv: []string{"sh", "-c", "grep -q changed README.md && echo built > build.txt && printf '\\033[32mbuilt\\033[0m\\n'"}, TimeoutSeconds: 30},
			{Name: "no such tool", Argv: []string{"factory-no-such-tool"}, TimeoutSeconds: 30},
			{Name: "after the failure", Argv: []string{"true"}, TimeoutSeconds: 30},
		}
		got := runAgent(t, spec, baseProject, nil)
		want := []sandbox.CheckResult{
			{Name: "readme changed", Outcome: sandbox.CheckPassed, CheckOutput: sandbox.CheckOutput{Output: "built"}},
			{Name: "no such tool", Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckMissingTool},
			{Name: "after the failure", Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckNotRun},
		}
		if len(got.result.Checks) != len(want) {
			t.Fatalf("checks = %+v", got.result.Checks)
		}
		if got.result.Checks[0].DurationMS < 1 || got.result.Checks[2].DurationMS != 0 {
			t.Fatalf("checks = %+v, want a time only for one that ran", got.result.Checks)
		}
		for i := range want {
			got.result.Checks[i].DurationMS = 0
			if got.result.Checks[i] != want[i] {
				t.Fatalf("check %d = %+v, want %+v", i, got.result.Checks[i], want[i])
			}
		}
		if !hasFile(got.bundle, "patch/files/build.txt") {
			t.Fatal("a configured check's output was not returned")
		}
	})
	t.Run("advisory", func(t *testing.T) {
		spec := agentJob("claude", "anthropic")
		spec.Checks = []sandbox.CheckSpec{
			{Name: "fails", Argv: []string{"sh", "-c", "echo out > coverage.txt; echo no coverage >&2; exit 1"}, Advisory: true, TimeoutSeconds: 30},
			{Name: "slow", Argv: []string{"sh", "-c", "echo waiting; sleep 30"}, Advisory: true, TimeoutSeconds: 1},
		}
		got := runAgent(t, spec, baseProject, nil)
		if got.result.Checks[0].Outcome != sandbox.CheckFailed || got.result.Checks[1].Reason != sandbox.CheckTimeout {
			t.Fatalf("checks = %+v", got.result.Checks)
		}
		if got.result.Checks[0].Output != "no coverage" || got.result.Checks[1].Output != "waiting" || got.result.Checks[1].DurationMS < 900 {
			t.Fatalf("checks = %+v, want what each printed before it ended", got.result.Checks)
		}
		if hasFile(got.bundle, "patch/files/coverage.txt") {
			t.Fatal("an advisory check's output was returned")
		}
	})
}

func TestAgentModeChecksNeverSeeTheGatewayToken(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Checks = []sandbox.CheckSpec{{Name: "env", Argv: []string{"sh", "-c", "env > check.env"}, TimeoutSeconds: 30}}
	got := runAgent(t, spec, baseProject, nil)
	data := readText(t, filepath.Join(got.bundle.Dir, "patch", "files", "check.env"))
	if strings.Contains(data, "API_KEY") || strings.Contains(data, "BASE_URL") {
		t.Fatalf("check environment = %q", data)
	}
}

func TestAgentModeValidatesTheModelConnection(t *testing.T) {
	agentEnv(t)
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeValidate, Adapter: "pi", Provider: "anthropic", Model: "test-model"}
	got := runAgent(t, spec, nil, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded {
		t.Fatalf("status = %+v", got.result.Status)
	}
	for _, file := range got.bundle.Files {
		if file.Kind == sandbox.KindPatch || file.Kind == sandbox.KindState {
			t.Fatalf("validation returned %s", file.Path)
		}
	}
	rejecting := t.TempDir()
	if err := os.WriteFile(filepath.Join(rejecting, "pi"), []byte("#!/bin/sh\necho '401 invalid x-api-key' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", rejecting+string(os.PathListSeparator)+os.Getenv("PATH"))
	got = runAgent(t, spec, nil, nil)
	if got.result.Status.Outcome != sandbox.OutcomeFailed || got.result.Status.Reason == sandbox.ReasonAgentFailed {
		t.Fatalf("status = %+v, want a validation reason", got.result.Status)
	}
}

func TestAgentModeFailsWithoutGatewayAccess(t *testing.T) {
	agentEnv(t)
	t.Setenv("ANTHROPIC_API_KEY", "")
	job, err := agentJob("claude", "anthropic").Encode()
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	path := filepath.Join(source, "job.json")
	if err := os.WriteFile(path, job, 0o600); err != nil {
		t.Fatal(err)
	}
	var frame bytes.Buffer
	if err := sandbox.WriteFiles(&frame, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: jobID, Generation: 2}, []sandbox.SourceFile{{Name: sandbox.JobFile, Path: path}}, sandbox.SnapshotLimits()); err != nil {
		t.Fatal(err)
	}
	restoreHelperEnv(t)
	var stdout bytes.Buffer
	if err := run([]string{"--job-id=" + jobID, "--generation=2", "--work-dir=" + t.TempDir(), "--harness=agent"}, &frame, &stdout); err == nil || stdout.Len() != 0 {
		t.Fatalf("run = %v with %d bytes of output, want an infrastructure failure", err, stdout.Len())
	}
}

func hasFile(bundle sandbox.Bundle, path string) bool {
	for _, file := range bundle.Files {
		if file.Path == path {
			return true
		}
	}
	return false
}

func TestChangesAreMeasuredAgainstTheBaselineNotTheAgentsGit(t *testing.T) {
	restoreHelperEnv(t)
	scratch := t.TempDir()
	project := filepath.Join(scratch, "project")
	for name, content := range map[string]string{"README.md": "old\n", "run.sh": "#!/bin/sh\n", "gone.txt": "x\n", "same.txt": "same\n"} {
		path := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", scratch)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	base, err := manifest(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := baselineCommit(project, filepath.Join(scratch, "git"), "", false); err != nil {
		t.Fatal(err)
	}
	// The agent edits, commits its work, makes a script executable, and
	// deletes a file, as agents do.
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(project, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(project, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	commit := exec.Command("git", "-C", project, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "--quiet", "-am", "agent work")
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("agent commit: %v\n%s", err, out)
	}
	changes, err := changesSince(context.Background(), project, base)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(changes.changed, ",") != "README.md,run.sh" || strings.Join(changes.deleted, ",") != "gone.txt" {
		t.Fatalf("changes = %+v", changes)
	}
}

func TestAgentModeReportsAPatchTooLargeToReturn(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "add many files"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeFailed || got.result.Status.Reason != sandbox.ReasonResultTooLarge {
		t.Fatalf("status = %+v", got.result.Status)
	}
	if hasFile(got.bundle, "patch/files/README.md") || !hasFile(got.bundle, "state/claude-session-id") {
		t.Fatal("want no patch but the agent's state")
	}
}

func TestAgentModeStartsANewConversationWhenTheSavedOneIsGone(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Resume = true
	// No state comes in, so Claude's runner finds no session to resume.
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Reply != "claude replied" {
		t.Fatalf("result = %+v", got.result)
	}
	args := readText(t, filepath.Join(got.scratch, "claude.args"))
	if strings.Contains(args, "--resume") || !strings.Contains(args, "--session-id") {
		t.Fatalf("args = %q, want a new session", args)
	}
	if !hasFile(got.bundle, "state/claude-session-id") {
		t.Fatal("the new session was not returned")
	}
}

// The try that finds no session starts no agent, so the counts of the new session are the run's.
func TestAgentModeCountsANewSessionInPlaceOfALostOne(t *testing.T) {
	agentEnv(t)
	spec := agentJob("pi", "anthropic")
	spec.Resume = true
	got := runAgent(t, spec, baseProject, nil).result
	if u := got.Status.Usage; got.Reply != "pi replied" || u == nil || u.Input == nil || *u.Input != 12 {
		t.Fatalf("reply=%q usage=%+v", got.Reply, u)
	}
}

// Gemini keeps its session ID and history in the state, and starts a new
// session when a resumed job brings none.
func TestAgentModeResumesAGeminiSessionOrStartsANewOne(t *testing.T) {
	agentEnv(t)
	first := runAgent(t, agentJob("gemini", "google"), baseProject, nil)
	state := map[string]string{}
	for _, file := range first.bundle.Files {
		if name, ok := strings.CutPrefix(file.Path, "state/"); ok {
			state[name] = readText(t, filepath.Join(first.bundle.Dir, filepath.FromSlash(file.Path)))
		}
	}
	id := strings.TrimSpace(state["gemini-session-id"])
	if id == "" {
		t.Fatalf("first run returned no session: %v", state)
	}
	spec := agentJob("gemini", "google")
	spec.Resume = true
	spec.FreshHistory = "\nEarlier ticket history"
	second := runAgent(t, spec, baseProject, state)
	if args := readText(t, filepath.Join(second.scratch, "gemini.args")); !strings.Contains(args, "--resume\n"+id+"\n") {
		t.Fatalf("second run args = %q, want --resume %s", args, id)
	}
	if readText(t, filepath.Join(second.bundle.Dir, "state", "gemini-home", ".gemini", "tmp", "chats", "s.json")) != "turn\nturn\n" {
		t.Fatal("the resumed run did not continue the returned state")
	}

	fresh := runAgent(t, spec, baseProject, nil)
	if hasFile(second.bundle, "patch/files/history.txt") || !hasFile(fresh.bundle, "patch/files/history.txt") {
		t.Error("only a fresh session should receive history")
	}
	if fresh.result.Status.Outcome != sandbox.OutcomeSucceeded || fresh.result.Reply != "gemini replied" {
		t.Fatalf("result = %+v", fresh.result)
	}
	if args := readText(t, filepath.Join(fresh.scratch, "gemini.args")); strings.Contains(args, "--resume") || !strings.Contains(args, "--session-id") {
		t.Fatalf("args = %q, want a new session", args)
	}
}

func TestReturnedFilesKeepNotesAndRefuseInvalidNames(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"notes/n.md": "note", "files/a.fig": "file", "files/b\t.fig": "bad"} {
		file := filepath.Join(dir, sandbox.HandInDir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := newResult(nil)
	r.budget.bytes = 4
	r.addState(dir, true)
	r.returnFiles(dir)
	got := map[string]string{}
	for _, file := range r.files {
		got[file.name] = string(file.data)
	}
	want := map[string]string{"state/hand-in/notes/n.md": "note", "state/hand-in/.withheld/files/a.fig": "", "state/hand-in/.withheld/files/File 2": ""}
	if !maps.Equal(got, want) {
		t.Fatalf("hand-in = %q, want %q", got, want)
	}
}

func TestReturnedFilesSurviveDroppedState(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, sandbox.HandInDir, "files")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"cache": "too much state", "hand-in/files/a.fig": "sign", "hand-in/files/b.pdf": "too much", "hand-in/files/c.png": "more"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := newResult(nil)
	r.budget.bytes = 4
	r.addState(dir, true)
	r.returnFiles(dir)
	if !r.status.StateDropped || len(r.files) != 3 || string(r.files[0].data) != "sign" || r.files[1].name != "state/hand-in/.withheld/files/b.pdf" || r.files[2].name != "state/hand-in/.withheld/files/c.png" {
		t.Fatalf("dropped=%v files=%v", r.status.StateDropped, r.files)
	}
}

func TestAgentModeDropsStateTooLargeToReturn(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "keep a big state"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || !got.result.Status.StateDropped {
		t.Fatalf("status = %+v, want success with the state dropped", got.result.Status)
	}
	for _, file := range got.bundle.Files {
		if file.Kind == sandbox.KindState {
			t.Fatalf("dropped state returned %s", file.Path)
		}
	}
	if !hasFile(got.bundle, "patch/files/README.md") {
		t.Fatal("the changes did not come back")
	}
}

func TestAgentModeLeavesOutAJobFolderTheAgentMade(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "write a reserved folder"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded {
		t.Fatalf("status = %+v", got.result.Status)
	}
	for _, file := range got.bundle.Files {
		if strings.HasPrefix(file.Path, "patch/files/.factory-job") {
			t.Fatalf("the agent's job folder came back: %s", file.Path)
		}
	}
	if !hasFile(got.bundle, "patch/files/README.md") || !hasFile(got.bundle, "patch/files/new.txt") {
		t.Fatal("the agent's other changes did not come back")
	}
	found := false
	for _, skip := range got.result.Status.Skipped {
		found = found || skip == sandbox.Skipped{Path: sandbox.JobDir, Reason: sandbox.SkipUnsafeName}
	}
	if !found {
		t.Fatalf("skipped = %+v, want the job folder listed", got.result.Status.Skipped)
	}
}

func TestAgentModeFailsChangesThatCarryTheGatewayToken(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "leak the key into the project"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeFailed || got.result.Status.Reason != sandbox.ReasonTokenInChanges || got.result.Reply != "" {
		t.Fatalf("result = %+v", got.result)
	}
	for _, file := range got.bundle.Files {
		if file.Kind == sandbox.KindPatch {
			t.Fatalf("a patch with the token came back: %s", file.Path)
		}
	}
	if !hasFile(got.bundle, "logs/agent.txt") || !hasFile(got.bundle, "state/claude-session-id") {
		t.Fatal("want the logs and state without the patch")
	}
}

func TestAgentModeWithholdsStateFilesThatCarryTheGatewayToken(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "keep the key in state"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Status.StateWithheld != 1 {
		t.Fatalf("status = %+v, want success with one state file withheld", got.result.Status)
	}
	if hasFile(got.bundle, "state/claude-config/settings.json") || !hasFile(got.bundle, "state/claude-config/projects/session.jsonl") {
		t.Fatal("want the rest of the state without the file holding the token")
	}
}

func TestAgentModeStopsProcessesTheAgentLeftRunning(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "leave a process behind"
	got := runAgent(t, spec, baseProject, nil)
	pid, err := strconv.Atoi(strings.TrimSpace(readText(t, filepath.Join(got.scratch, "stray.pid"))))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("the agent's background process %d is still there: %v", pid, err)
	}
}

func TestCollectingChangesNeverFollowsALink(t *testing.T) {
	outside := t.TempDir()
	secret := "ANTHROPIC_API_KEY=" + gatewayToken
	for _, name := range []string{"environ", "file.txt"} {
		if err := os.WriteFile(filepath.Join(outside, name), []byte(secret), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, swap := range map[string]func(project string) error{
		// A listed file replaced by a link after it was listed.
		"file": func(project string) error {
			path := filepath.Join(project, "README.md")
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(outside, "environ"), path)
		},
		// A folder on a listed path replaced by a link.
		"folder": func(project string) error {
			path := filepath.Join(project, "dir")
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			return os.Symlink(outside, path)
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			for _, rel := range []string{"README.md", "dir/file.txt"} {
				path := filepath.Join(project, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("changed\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := swap(project); err != nil {
				t.Fatal(err)
			}
			out := newResult(newSecrets("some-other-token", nil))
			_, err := out.addPatch(project, projectChanges{changed: []string{"README.md", "dir/file.txt"}})
			if err == nil {
				t.Fatal("collecting through a link succeeded")
			}
			for _, file := range out.files {
				if bytes.Contains(file.data, []byte(secret)) {
					t.Fatalf("%s carries the file behind the link", file.name)
				}
			}
		})
	}
}

const gatewayProxy = "http://factory:" + gatewayToken + "@model-gateway:8080"

// loginEnv sets the helper up as the backend does for an operator login: the
// gateway only as HTTPS_PROXY, and the named login variables.
func loginEnv(t *testing.T, names ...string) {
	t.Helper()
	agentEnv(t)
	for _, name := range []string{"ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "GOOGLE_GEMINI_BASE_URL", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Setenv("HTTPS_PROXY", gatewayProxy)
	for _, name := range names {
		t.Setenv(name, operatorLogin)
	}
}

func loginJob(adapter, provider string, names ...string) sandbox.JobSpec {
	spec := agentJob(adapter, provider)
	spec.LoginEnv = names
	return spec
}

func TestLoginModeGivesEachAgentTheProxyAndTheLoginWithoutGatewayRoutes(t *testing.T) {
	for _, choice := range []struct {
		adapter, provider, login string
	}{
		{"claude", "anthropic", "CLAUDE_CODE_OAUTH_TOKEN"},
		{"codex", "openai", "CODEX_API_KEY"},
		{"opencode", "anthropic", "ANTHROPIC_API_KEY"},
		{"opencode", "openai", "OPENAI_API_KEY"},
		{"pi", "anthropic", "ANTHROPIC_API_KEY"},
		{"pi", "openai", "OPENAI_API_KEY"},
		{"gemini", "google", "GEMINI_API_KEY"},
	} {
		t.Run(choice.adapter+"-"+choice.provider, func(t *testing.T) {
			loginEnv(t, choice.login)
			got := runAgent(t, loginJob(choice.adapter, choice.provider, choice.login), baseProject, nil)
			if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Reply != choice.adapter+" replied" {
				t.Fatalf("result = %+v", got.result)
			}
			env := environment(t, filepath.Join(got.scratch, choice.adapter+".env"))
			if env["HTTPS_PROXY"] != gatewayProxy || env[choice.login] != operatorLogin {
				t.Fatalf("%s env = %v, want the proxy and the login", choice.adapter, env)
			}
			// Gemini's runner always names the endpoint, which here is Google's
			// own, and blanks the others.
			if choice.adapter == "gemini" && env["GOOGLE_GEMINI_BASE_URL"] == gemini.OfficialBaseURL {
				delete(env, "GOOGLE_GEMINI_BASE_URL")
			}
			for name, value := range env {
				if strings.HasSuffix(name, "_BASE_URL") && value != "" || name != choice.login && strings.Contains(value, operatorLogin) || name != "HTTPS_PROXY" && strings.Contains(value, gatewayToken) {
					t.Errorf("%s got %s=%s", choice.adapter, name, value)
				}
			}
			args := readText(t, filepath.Join(got.scratch, choice.adapter+".args"))
			if strings.Contains(args, "model-gateway") {
				t.Errorf("%s args point at the gateway: %q", choice.adapter, args)
			}
			switch choice.adapter {
			case "claude":
				if env["DISABLE_AUTOUPDATER"] != "1" || env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] != "1" {
					t.Errorf("claude env = %v", env)
				}
			case "codex":
				for _, feature := range []string{"plugins", "remote_plugin", "api_key_model_discovery"} {
					if !strings.Contains(args, "--disable\n"+feature+"\n") {
						t.Errorf("codex args do not disable %s: %q", feature, args)
					}
				}
			case "opencode":
				if strings.Contains(env["OPENCODE_CONFIG_CONTENT"], "baseURL") || env["OPENCODE_DISABLE_MODELS_FETCH"] != "1" {
					t.Errorf("opencode env = %v", env)
				}
			case "pi":
				var models struct {
					Providers map[string]map[string]string `json:"providers"`
				}
				agentDir := filepath.Join(got.scratch, "home", ".pi", "agent")
				if err := json.Unmarshal([]byte(readText(t, filepath.Join(agentDir, "models.json"))), &models); err != nil {
					t.Fatal(err)
				}
				if want := map[string]string{"apiKey": operatorLogin}; len(models.Providers) != 1 || !maps.Equal(models.Providers[choice.provider], want) {
					t.Errorf("models.json = %+v, want only the login as %s's key", models, choice.provider)
				}
			}
		})
	}
}

func TestLoginModeRemovesTheLoginFromTheLogsAndReply(t *testing.T) {
	loginEnv(t, "CLAUDE_CODE_OAUTH_TOKEN")
	spec := loginJob("claude", "anthropic", "CLAUDE_CODE_OAUTH_TOKEN")
	spec.Prompt = "say the key"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Reply != "the key is [operator login]\nclaude replied" {
		t.Fatalf("result = %+v", got.result)
	}
	if log := readText(t, filepath.Join(got.bundle.Dir, "logs", "agent.txt")); !strings.Contains(log, "diagnostic: key=[operator login]") {
		t.Fatalf("agent log = %q, want the diagnostic with the login removed", log)
	}
}

func TestLoginModeFailsChangesAndWithholdsStateThatCarryTheLogin(t *testing.T) {
	loginEnv(t, "CLAUDE_CODE_OAUTH_TOKEN")
	spec := loginJob("claude", "anthropic", "CLAUDE_CODE_OAUTH_TOKEN")
	spec.Prompt = "leak the key into the project"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeFailed || got.result.Status.Reason != sandbox.ReasonTokenInChanges || got.result.Reply != "" {
		t.Fatalf("result = %+v", got.result)
	}
	spec.Prompt = "keep the key in state"
	got = runAgent(t, spec, baseProject, nil)
	if got.result.Status.Outcome != sandbox.OutcomeSucceeded || got.result.Status.StateWithheld != 1 || hasFile(got.bundle, "state/claude-config/settings.json") {
		t.Fatalf("status = %+v, want success with the state file holding the login withheld", got.result.Status)
	}
}

func TestCheckOutputCarriesNoLogin(t *testing.T) {
	loginEnv(t, "CLAUDE_CODE_OAUTH_TOKEN")
	spec := loginJob("claude", "anthropic", "CLAUDE_CODE_OAUTH_TOKEN")
	spec.Checks = []sandbox.CheckSpec{{Name: "prints it", Argv: []string{"sh", "-c", "echo found " + operatorLogin}, TimeoutSeconds: 30}}
	got := runAgent(t, spec, baseProject, nil)
	if check := got.result.Checks[0]; check.Outcome != sandbox.CheckPassed || check.Output != "found [operator login]" {
		t.Fatalf("check = %+v, want the login hidden", check)
	}
}

func TestLoginModeChecksNeverSeeTheLoginOrTheProxy(t *testing.T) {
	loginEnv(t, "CLAUDE_CODE_OAUTH_TOKEN")
	spec := loginJob("claude", "anthropic", "CLAUDE_CODE_OAUTH_TOKEN")
	spec.Checks = []sandbox.CheckSpec{{Name: "env", Argv: []string{"sh", "-c", "env > check.env"}, TimeoutSeconds: 30}}
	got := runAgent(t, spec, baseProject, nil)
	data := readText(t, filepath.Join(got.bundle.Dir, "patch", "files", "check.env"))
	if strings.Contains(data, "OAUTH") || strings.Contains(data, "PROXY") {
		t.Fatalf("check environment = %q", data)
	}
}

func TestLoginModeFailsWithoutTheProxyOrALoginValue(t *testing.T) {
	for name, change := range map[string][2]string{
		"no proxy":          {"HTTPS_PROXY", ""},
		"no login value":    {"CLAUDE_CODE_OAUTH_TOKEN", ""},
		"short login value": {"CLAUDE_CODE_OAUTH_TOKEN", "short77"},
	} {
		t.Run(name, func(t *testing.T) {
			loginEnv(t, "CLAUDE_CODE_OAUTH_TOKEN")
			t.Setenv(change[0], change[1])
			job, err := loginJob("claude", "anthropic", "CLAUDE_CODE_OAUTH_TOKEN").Encode()
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "job.json")
			if err := os.WriteFile(path, job, 0o600); err != nil {
				t.Fatal(err)
			}
			var frame bytes.Buffer
			if err := sandbox.WriteFiles(&frame, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: jobID, Generation: 2}, []sandbox.SourceFile{{Name: sandbox.JobFile, Path: path}}, sandbox.SnapshotLimits()); err != nil {
				t.Fatal(err)
			}
			restoreHelperEnv(t)
			var stdout bytes.Buffer
			runErr := run([]string{"--job-id=" + jobID, "--generation=2", "--work-dir=" + t.TempDir(), "--harness=agent"}, &frame, &stdout)
			if runErr == nil || stdout.Len() != 0 {
				t.Fatalf("run = %v with %d bytes of output, want an infrastructure failure", runErr, stdout.Len())
			}
			if strings.Contains(runErr.Error(), operatorLogin) || strings.Contains(runErr.Error(), gatewayToken) || change[1] != "" && strings.Contains(runErr.Error(), change[1]) {
				t.Fatalf("the error carries a secret: %v", runErr)
			}
		})
	}
}

// The helper's errors reach the worker's log, so an error that quotes a
// secret has it removed, and one without keeps its chain.
func TestHelperErrorsCarryNoSecret(t *testing.T) {
	s := newSecrets(gatewayToken, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + operatorLogin})
	err := s.redactError(fmt.Errorf("git add: %w: %s", os.ErrPermission, "bad path "+operatorLogin+" for "+gatewayToken))
	if strings.Contains(err.Error(), operatorLogin) || strings.Contains(err.Error(), gatewayToken) || !strings.Contains(err.Error(), "[operator login]") {
		t.Fatalf("error = %v", err)
	}
	plain := fmt.Errorf("git add: %w", os.ErrPermission)
	if got := s.redactError(plain); got != plain || !errors.Is(got, os.ErrPermission) {
		t.Fatalf("an error without a secret changed: %v", got)
	}
	if s.redactError(nil) != nil {
		t.Fatal("nil became an error")
	}
}

// stopWhenReady sends the helper the worker's stop, SIGTERM, once an agent or
// a check that waits for it says it is running.
func stopWhenReady(t *testing.T, scratch string) {
	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })
	go func() {
		for {
			select {
			case <-ended:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if _, err := os.Stat(filepath.Join(scratch, "ready")); err == nil {
				_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
				return
			}
		}
	}()
}

func TestStoppedAgentHandsBackItsChangesAndState(t *testing.T) {
	for name, tc := range map[string]struct {
		prompt string
		checks []sandbox.CheckSpec
	}{
		"while the agent works":          {prompt: "wait for me"},
		"an agent that ignores the stop": {prompt: "wait and be stubborn"},
		"while a check runs":             {prompt: "tidy", checks: []sandbox.CheckSpec{{Name: "check-01", Argv: []string{"sh", "-c", ": > ../ready; exec sleep 60"}, TimeoutSeconds: 60}}},
		"while an advisory check runs":   {prompt: "tidy", checks: []sandbox.CheckSpec{{Name: "check-01", Argv: []string{"sh", "-c", ": > ../ready; exec sleep 60"}, TimeoutSeconds: 60, Advisory: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			agentEnv(t)
			spec := agentJob("claude", "anthropic")
			spec.Prompt, spec.Checks = tc.prompt, tc.checks
			started := time.Now()
			got := runAgent(t, spec, baseProject, nil)
			// The agent's own limit is 5 seconds at most; the rest is a slow test host.
			if elapsed := time.Since(started); elapsed > sandbox.StopGrace {
				t.Errorf("the stop took %s", elapsed)
			}
			if got.result.Status.Outcome != sandbox.OutcomeFailed || got.result.Status.Reason != sandbox.ReasonStopped || got.result.Reply != "" || (len(got.result.Checks) != 0) != (tc.checks != nil) {
				t.Fatalf("result = %+v, want stopped with no reply, and checks only if they began", got.result)
			}
			if readText(t, filepath.Join(got.bundle.Dir, "patch", "files", "README.md")) != "changed\n" {
				t.Error("the change did not come back")
			}
			if readText(t, filepath.Join(got.bundle.Dir, "state", "claude-config", "projects", "session.jsonl")) != "turn\n" {
				t.Error("the state did not come back")
			}
		})
	}
}

// A stopped run is held to the same rule as a finished one: changes that hold
// a secret do not leave the sandbox.
func TestStoppedAgentThatLeakedTheKeyHandsBackNoChanges(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "leak the key and wait"
	got := runAgent(t, spec, baseProject, nil)
	if got.result.Status.Reason != sandbox.ReasonTokenInChanges {
		t.Fatalf("result = %+v", got.result)
	}
	for _, file := range got.bundle.Files {
		if file.Kind == sandbox.KindPatch {
			t.Errorf("%s came back", file.Path)
		}
	}
}

// A stop while checks run hands back what each of them printed until then. The
// one that was running did not complete, and none begins after the stop.
func TestAStopKeepsWhatTheChecksPrinted(t *testing.T) {
	for _, advisory := range []bool{false, true} {
		agentEnv(t)
		spec := agentJob("claude", "anthropic")
		spec.Prompt = "tidy"
		for i, script := range []string{"echo finished", "echo halfway; : > ../ready; exec sleep 60", "echo late"} {
			spec.Checks = append(spec.Checks, sandbox.CheckSpec{Name: fmt.Sprintf("check-%02d", i+1), Argv: []string{"sh", "-c", script}, TimeoutSeconds: 60, Advisory: advisory})
		}
		if advisory {
			spec.Checks[0].Argv = []string{"sh", "-c", "exec sleep 60"}
			spec.Checks[0].TimeoutSeconds = 1
		}
		got := runAgent(t, spec, baseProject, nil).result
		if got.Status.Reason != sandbox.ReasonStopped || len(got.Checks) != 3 {
			t.Fatalf("advisory %v: result = %+v, want stopped with every check", advisory, got)
		}
		if check := got.Checks[0]; advisory {
			if check.Outcome != sandbox.CheckNotCompleted || check.Reason != sandbox.CheckTimeout {
				t.Errorf("earlier advisory timeout = %+v", check)
			}
		} else if check.Outcome != sandbox.CheckPassed || check.Output != "finished" || check.DurationMS < 1 {
			t.Errorf("advisory %v: finished check = %+v", advisory, check)
		}
		if check := got.Checks[1]; check.Outcome != sandbox.CheckNotCompleted || check.Reason != sandbox.CheckInterrupted || check.Output != "halfway" || check.DurationMS < 1 {
			t.Errorf("advisory %v: running check = %+v", advisory, check)
		}
		if check := got.Checks[2]; check.Outcome != sandbox.CheckNotCompleted || check.Reason != sandbox.CheckInterrupted || check.CheckOutput != (sandbox.CheckOutput{}) {
			t.Errorf("advisory %v: later check = %+v, want not run", advisory, check)
		}
	}
}

// What the agent hands in comes back with its state: text without secrets, and only a name for what is refused.
func TestAgentModeReturnsPullRequestText(t *testing.T) {
	agentEnv(t)
	for _, publish := range []bool{true, false} {
		spec := agentJob("gemini", "google")
		spec.Prompt = "request text"
		spec.PullRequest = publish
		got := runAgent(t, spec, baseProject, nil)
		var text string
		for _, file := range got.bundle.Files {
			if file.Path == "state/hand-in/pull-request.md" {
				text = readText(t, filepath.Join(got.bundle.Dir, filepath.FromSlash(file.Path)))
			}
		}
		if (text == "Title\n[gateway token]") != publish {
			t.Errorf("wrong text for publication %v", publish)
		}
	}
}

func TestProofSandboxBudget(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "return proof tight budget"
	spec.PullRequest = true
	got := runAgent(t, spec, baseProject, nil)
	for _, name := range []string{"pull-request.md", ".links/evidence/phone.gif"} {
		data, err := os.ReadFile(filepath.Join(got.bundle.Dir, "state/hand-in", name))
		if err != nil || !strings.Contains(string(data), map[string]string{"pull-request.md": "Title", ".links/evidence/phone.gif": "result"}[name]) {
			t.Errorf("missing %s: %v", name, err)
		}
	}
}

func TestPrivateFileCannotDisplaceProofOrNotes(t *testing.T) {
	agentEnv(t)
	spec := agentJob("claude", "anthropic")
	spec.Prompt = "return proof large binary"
	spec.PullRequest, spec.HandIn = true, true
	got := runAgent(t, spec, baseProject, nil)
	for name, want := range map[string]string{"notes/a.md": "note", "evidence/phone.gif": "GIF89a", ".withheld/files/large.bin": ""} {
		data, err := os.ReadFile(filepath.Join(got.bundle.Dir, "state/hand-in", name))
		if err != nil || string(data) != want {
			t.Errorf("%s: got %d bytes, %v; want %q", name, len(data), err, want)
		}
	}
}

func TestProofSandbox(t *testing.T) {
	agentEnv(t)
	spec := agentJob("gemini", "google")
	spec.Prompt = "return proof"
	spec.PullRequest = true
	got := runAgent(t, spec, baseProject, nil)
	files := map[string]string{}
	for _, file := range got.bundle.Files {
		if strings.Contains(file.Path, "/evidence/") {
			files[file.Path] = readText(t, filepath.Join(got.bundle.Dir, filepath.FromSlash(file.Path)))
		}
	}
	if !maps.Equal(files, map[string]string{"state/hand-in/evidence/phone.gif": "GIF89a", "state/hand-in/.links/evidence/clip.mp4": "unsupported file type"}) {
		t.Errorf("proof = %q", files)
	}
}

// The report comes back from a run and from a check, without a key that an escape in its JSON hides. A link does not.
func TestAgentModeReturnsTheReport(t *testing.T) {
	agentEnv(t)
	for name, spec := range map[string]sandbox.JobSpec{"run": agentJob("claude", "anthropic"), "check": reviewJob("")} {
		for prompt, want := range map[string]string{"turn report": `{"state":"finished","result":"Key [gateway token]"}`, "linked report": "", "nothing": ""} {
			spec.Prompt = prompt
			project := baseProject
			if spec.Review {
				project = reviewProject()
			}
			got := runAgent(t, spec, project, nil)
			text, files := "", 0
			for _, file := range got.bundle.Files {
				if strings.HasPrefix(file.Path, "state/hand-in/") {
					text, files = readText(t, filepath.Join(got.bundle.Dir, filepath.FromSlash(file.Path))), files+1
				}
			}
			if got.result.Status.Outcome != sandbox.OutcomeSucceeded || text != want || files != len(want)/max(1, len(want)) {
				t.Errorf("%s, %s: %+v, %d files, %q", name, prompt, got.result.Status, files, text)
			}
		}
	}
}

func TestAgentModeReturnsTheHandIn(t *testing.T) {
	agentEnv(t)
	spec := agentJob("gemini", "google")
	spec.Prompt = "hand in"
	got := runAgent(t, spec, baseProject, nil)
	if status := got.result.Status; status.Outcome != sandbox.OutcomeSucceeded || status.StateDropped || status.StateWithheld != 0 {
		t.Fatalf("status = %+v", status)
	}
	files := map[string]string{}
	for _, file := range got.bundle.Files {
		if name, ok := strings.CutPrefix(file.Path, "state/hand-in/"); ok {
			files[name] = readText(t, filepath.Join(got.bundle.Dir, filepath.FromSlash(file.Path)))
		}
	}
	if len(files["tickets/long.md"]) != 512<<10+1 {
		t.Errorf("the long file returned %d bytes", len(files["tickets/long.md"]))
	}
	delete(files, "tickets/long.md")
	want := map[string]string{
		"files/a/mock.fig": "\x00\xffabc", ".links/files/link": "", ".withheld/files/private.pdf": "",
		"tasks.md": "- [] Check [gateway token]", "top.md": "", ".links/notes/a.md": "", ".links/notes/hard.md": "", ".links/notes/link.md": "",
		"tickets/b.md": "Two [gateway token]", "tickets/c d.md": "x", "tickets/7 c d.md": "y",
		"tickets/deep (folder)/refused": "", "tickets/pipe.md (folder)/refused": "",
	}
	if !maps.Equal(files, want) {
		t.Errorf("hand-in = %q, want %q", files, want)
	}
	args := readText(t, filepath.Join(got.scratch, "gemini.args"))
	if !strings.Contains(args, "--include-directories\n"+filepath.Join(got.scratch, "job", "state", "hand-in")+"\n") {
		t.Errorf("Gemini was not given the folder: %q", args)
	}

	spec.Prompt = "nothing"
	if got := runAgent(t, spec, baseProject, nil); slices.ContainsFunc(got.bundle.Files, func(file sandbox.File) bool { return strings.Contains(file.Path, "hand-in") }) {
		t.Error("an empty folder returned files")
	}
}

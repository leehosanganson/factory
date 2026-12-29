package sandbox_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// readResult frames entries as a sandbox result and reads them back, as the
// worker would.
func readResult(t *testing.T, entries ...rawEntry) sandbox.Bundle {
	t.Helper()
	bundle, err := sandbox.ReadBundle(bytes.NewReader(resultFrame(t, entries...)), resultHeader, sandbox.ResultLimits(), t.TempDir())
	if err != nil {
		t.Fatalf("ReadBundle: %v", err)
	}
	return bundle
}

func executable(name, body string) rawEntry {
	entry := file(name, body)
	entry.header.Mode = 0o755
	return entry
}

func worktree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, ".git", "HEAD"), "ref: refs/heads/main\n", 0o644)
	mustWrite(t, filepath.Join(dir, "README.md"), "old readme", 0o644)
	mustWrite(t, filepath.Join(dir, "old.txt"), "remove me", 0o644)
	mustWrite(t, filepath.Join(dir, "src", "main.go"), "package main\n", 0o644)
	return dir
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestApplyPatchWritesChangedAndAddedFilesAndDeletesRemovedOnes(t *testing.T) {
	dir := worktree(t)
	bundle := readResult(t,
		file("patch/files/README.md", "new readme"),
		executable("patch/files/tools/new.sh", "#!/bin/sh\n"),
		file("patch/deleted.txt", "old.txt\nsrc/main.go\nalready-gone.txt\n"),
		file("logs/agent.txt", "done"),
	)
	if err := sandbox.ApplyPatch(bundle, dir); err != nil {
		t.Fatalf("ApplyPatch: %v", err)
	}
	if got := fileText(t, filepath.Join(dir, "README.md")); got != "new readme" {
		t.Fatalf("README.md = %q", got)
	}
	info, err := os.Stat(filepath.Join(dir, "tools", "new.sh"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("new.sh = %v, %v; want an executable file", info, err)
	}
	for _, gone := range []string{"old.txt", "src/main.go"} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was not deleted: %v", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "src")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the emptied src folder was left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "HEAD")); err != nil {
		t.Errorf("Git metadata disturbed: %v", err)
	}
	if got := fileText(t, filepath.Join(dir, "README.md")); strings.Contains(got, "done") {
		t.Fatal("a log reached the project")
	}
}

func TestApplyPatchReplacesAFileWithAFolder(t *testing.T) {
	dir := worktree(t)
	bundle := readResult(t, file("patch/files/old.txt/inner.txt", "now a folder"), file("patch/deleted.txt", "old.txt\n"))
	if err := sandbox.ApplyPatch(bundle, dir); err != nil {
		t.Fatalf("ApplyPatch: %v", err)
	}
	if got := fileText(t, filepath.Join(dir, "old.txt", "inner.txt")); got != "now a folder" {
		t.Fatalf("inner.txt = %q", got)
	}
}

func TestApplyPatchRefusesUnsafePathsWithoutChangingTheProject(t *testing.T) {
	for name, entries := range map[string][]rawEntry{
		"git metadata":            {file("patch/files/.git/hooks/pre-commit", "#!/bin/sh\nrm -rf /\n")},
		"git metadata, any case":  {file("patch/files/.GiT/config", "[core]\n")},
		"nested git metadata":     {file("patch/files/sub/.git/config", "[core]\n")},
		"HFS+ disguised .git":     {file("patch/files/.g\u200cit/config", "[core]\n")},
		"the reserved job folder": {file("patch/files/.factory-job/job.json", "{}")},
		"delete git metadata":     {file("patch/deleted.txt", ".git/HEAD\n")},
		"delete outside":          {file("patch/deleted.txt", "../outside.txt\n")},
		"delete absolute path":    {file("patch/deleted.txt", "/etc/passwd\n")},
		"delete an empty name":    {file("patch/deleted.txt", "old.txt\n\nREADME.md\n")},
		"write and delete":        {file("patch/files/README.md", "x"), file("patch/deleted.txt", "README.md\n")},
		"unknown patch entry":     {file("patch/changes.diff", "+x\n")},
	} {
		t.Run(name, func(t *testing.T) {
			dir := worktree(t)
			bundle := readResult(t, append(entries, file("patch/files/README.md.new", "should not land"))...)
			if err := sandbox.ApplyPatch(bundle, dir); !errors.Is(err, sandbox.ErrUnsafe) {
				t.Fatalf("ApplyPatch error = %v, want %v", err, sandbox.ErrUnsafe)
			}
			if _, err := os.Lstat(filepath.Join(dir, "README.md.new")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("a refused patch was partly applied")
			}
			if got := fileText(t, filepath.Join(dir, ".git", "HEAD")); got != "ref: refs/heads/main\n" {
				t.Fatalf(".git/HEAD = %q", got)
			}
		})
	}
}

func TestApplyPatchNeverWritesOrDeletesThroughALink(t *testing.T) {
	outside := t.TempDir()
	mustWrite(t, filepath.Join(outside, "victim.txt"), "keep", 0o644)
	for name, test := range map[string]struct {
		prepare func(t *testing.T, dir string)
		entries []rawEntry
	}{
		"write under a symlinked folder": {
			prepare: func(t *testing.T, dir string) { mustSymlink(t, outside, filepath.Join(dir, "docs")) },
			entries: []rawEntry{file("patch/files/docs/victim.txt", "overwritten")},
		},
		"write over a symlink": {
			prepare: func(t *testing.T, dir string) {
				mustSymlink(t, filepath.Join(outside, "victim.txt"), filepath.Join(dir, "link.txt"))
			},
			entries: []rawEntry{file("patch/files/link.txt", "overwritten")},
		},
		"delete under a symlinked folder": {
			prepare: func(t *testing.T, dir string) { mustSymlink(t, outside, filepath.Join(dir, "docs")) },
			entries: []rawEntry{file("patch/deleted.txt", "docs/victim.txt\n")},
		},
		"write over a folder": {
			prepare: func(t *testing.T, dir string) {},
			entries: []rawEntry{file("patch/files/src", "not a folder")},
		},
		"delete a folder": {
			prepare: func(t *testing.T, dir string) {},
			entries: []rawEntry{file("patch/deleted.txt", "src\n")},
		},
		"write into a nested repository": {
			prepare: func(t *testing.T, dir string) {
				mustWrite(t, filepath.Join(dir, "vendor", ".git"), "gitdir: x\n", 0o644)
			},
			entries: []rawEntry{file("patch/files/vendor/lib.go", "package lib\n")},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := worktree(t)
			test.prepare(t, dir)
			bundle := readResult(t, test.entries...)
			if err := sandbox.ApplyPatch(bundle, dir); !errors.Is(err, sandbox.ErrUnsafe) {
				t.Fatalf("ApplyPatch error = %v, want %v", err, sandbox.ErrUnsafe)
			}
			if got := fileText(t, filepath.Join(outside, "victim.txt")); got != "keep" {
				t.Fatalf("file outside the project = %q", got)
			}
			if info, err := os.Stat(filepath.Join(dir, "src")); err != nil || !info.IsDir() {
				t.Fatalf("src folder disturbed: %v", err)
			}
		})
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestReplaceStateKeepsOnlyTheReturnedState(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	mustWrite(t, filepath.Join(stateDir, "stale.txt"), "from an older run", 0o600)
	bundle := readResult(t, file("state/claude-session-id", "abc\n"), file("state/codex-home/sessions/s.jsonl", "{}\n"), file("patch/files/README.md", "x"))
	if err := sandbox.ReplaceState(bundle, stateDir); err != nil {
		t.Fatalf("ReplaceState: %v", err)
	}
	if got := fileText(t, filepath.Join(stateDir, "codex-home", "sessions", "s.jsonl")); got != "{}\n" {
		t.Fatalf("returned state = %q", got)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "stale.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale state kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "README.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a patch file reached the state")
	}
	siblings, err := os.ReadDir(filepath.Dir(stateDir))
	if err != nil || len(siblings) != 1 {
		t.Fatalf("temporary state left beside the state: %v, %v", siblings, err)
	}
}

func status(t *testing.T, value any) rawEntry {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return file("evidence/status.json", string(data))
}

func TestReadResultReturnsTheReplyChecksAndStatus(t *testing.T) {
	bundle := readResult(t,
		status(t, map[string]any{"version": 1, "outcome": "succeeded", "reply_truncated": true, "skipped": []map[string]string{{"path": "passwd", "reason": "symlink"}}}),
		file("evidence/reply.txt", "Fixed the typo."),
		file("evidence/checks.json", `[{"name":"check-01","outcome":"passed"},{"name":"check-02","outcome":"not_completed","reason":"missing_tool"}]`),
	)
	result, err := sandbox.ReadResult(bundle)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if result.Status.Outcome != sandbox.OutcomeSucceeded || !result.Status.ReplyTruncated || result.Reply != "Fixed the typo." {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Checks) != 2 || result.Checks[1].Reason != sandbox.CheckMissingTool || result.Status.Skipped[0].Reason != sandbox.SkipSymlink {
		t.Fatalf("result = %+v", result)
	}
}

func TestReadResultReturnsWhatEachCheckPrinted(t *testing.T) {
	succeeded := status(t, map[string]any{"version": 1, "outcome": "succeeded"})
	checks := file("evidence/checks.json", `[{"name":"check-01","outcome":"passed"},{"name":"check-02","outcome":"failed"}]`)
	result, err := sandbox.ReadResult(readResult(t, succeeded, checks, file("evidence/check-output.json", `[{"duration_ms":12},{"output":"FAIL\n\tone","output_truncated":true,"duration_ms":3400}]`)))
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if result.Checks[0].CheckOutput != (sandbox.CheckOutput{DurationMS: 12}) || result.Checks[1].CheckOutput != (sandbox.CheckOutput{Output: "FAIL\n\tone", OutputTruncated: true, DurationMS: 3400}) {
		t.Fatalf("checks = %+v", result.Checks)
	}
	// An older helper writes no such file.
	result, err = sandbox.ReadResult(readResult(t, succeeded, checks))
	if err != nil || len(result.Checks) != 2 || result.Checks[1].CheckOutput != (sandbox.CheckOutput{}) {
		t.Fatalf("result = %+v, %v", result, err)
	}
	for name, output := range map[string]string{
		"one entry short": `[{"duration_ms":12}]`,
		"terminal codes":  `[{},{"output":"\u001b[31mFAIL"}]`,
		"too long":        `[{},{"output":"` + strings.Repeat("x", 4097) + `"}]`,
		"too many lines":  `[{},{"output":"` + strings.Repeat(`x\n`, 60) + `x"}]`,
		"negative time":   `[{},{"duration_ms":-1}]`,
		"unknown field":   `[{},{"path":"/etc"}]`,
	} {
		if _, err := sandbox.ReadResult(readResult(t, succeeded, checks, file("evidence/check-output.json", output))); !errors.Is(err, sandbox.ErrMalformed) {
			t.Errorf("%s: ReadResult error = %v, want %v", name, err, sandbox.ErrMalformed)
		}
	}
}

func TestReadResultCarriesAnAgentFailure(t *testing.T) {
	bundle := readResult(t, status(t, map[string]any{"version": 1, "outcome": "failed", "reason": "agent_failed"}), file("logs/agent.txt", "model refused"))
	result, err := sandbox.ReadResult(bundle)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if result.Status.Outcome != sandbox.OutcomeFailed || result.Status.Reason != sandbox.ReasonAgentFailed {
		t.Fatalf("status = %+v", result.Status)
	}
}

func TestReadResultCarriesATokenInTheChanges(t *testing.T) {
	bundle := readResult(t, status(t, map[string]any{"version": 1, "outcome": "failed", "reason": "token_in_changes", "state_withheld": 1}))
	result, err := sandbox.ReadResult(bundle)
	if err != nil {
		t.Fatalf("ReadResult: %v", err)
	}
	if result.Status.Reason != sandbox.ReasonTokenInChanges || result.Status.StateWithheld != 1 {
		t.Fatalf("status = %+v", result.Status)
	}
}

func TestReadResultRefusesInvalidEvidence(t *testing.T) {
	for name, entries := range map[string][]rawEntry{
		"no status":            {file("logs/agent.txt", "x")},
		"unknown outcome":      {status(t, map[string]any{"version": 1, "outcome": "great"})},
		"oversized usage":      {status(t, map[string]any{"version": 1, "outcome": "succeeded", "usage": map[string]int{"input": 1000000001}})},
		"free-text reason":     {status(t, map[string]any{"version": 1, "outcome": "failed", "reason": "see /home/me/.env"})},
		"failure no reason":    {status(t, map[string]any{"version": 1, "outcome": "failed"})},
		"unknown field":        {status(t, map[string]any{"version": 1, "outcome": "succeeded", "api_key": "sk"})},
		"unsafe skip path":     {status(t, map[string]any{"version": 1, "outcome": "succeeded", "skipped": []map[string]string{{"path": "../x", "reason": "symlink"}}})},
		"negative withheld":    {status(t, map[string]any{"version": 1, "outcome": "succeeded", "state_withheld": -1})},
		"withheld and dropped": {status(t, map[string]any{"version": 1, "outcome": "succeeded", "state_withheld": 2, "state_dropped": true})},
		"reply with a failure": {
			status(t, map[string]any{"version": 1, "outcome": "failed", "reason": "agent_failed"}), file("evidence/reply.txt", "hi"),
		},
		"unknown check outcome": {
			status(t, map[string]any{"version": 1, "outcome": "succeeded"}), file("evidence/checks.json", `[{"name":"c","outcome":"skipped"}]`),
		},
		"reason on a passed check": {
			status(t, map[string]any{"version": 1, "outcome": "succeeded"}), file("evidence/checks.json", `[{"name":"c","outcome":"passed","reason":"timeout"}]`),
		},
		"reply with control characters": {
			status(t, map[string]any{"version": 1, "outcome": "succeeded"}), file("evidence/reply.txt", "\x1b]0;owned\x07"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := sandbox.ReadResult(readResult(t, entries...)); !errors.Is(err, sandbox.ErrMalformed) {
				t.Fatalf("ReadResult error = %v, want %v", err, sandbox.ErrMalformed)
			}
		})
	}
}

func TestCheckPatchSentRefusesReplacingFilesTheSandboxNeverSaw(t *testing.T) {
	dir := worktree(t)
	mustWrite(t, filepath.Join(dir, ".env"), "SECRET=kept\n", 0o600)
	sent := []sandbox.SourceFile{{Name: "README.md"}, {Name: "old.txt"}, {Name: "src/main.go"}}
	allowed := readResult(t, file("patch/files/README.md", "new readme"), file("patch/files/brand-new.txt", "new"), file("patch/deleted.txt", "old.txt\n"))
	if err := sandbox.CheckPatchSent(allowed, dir, sent); err != nil {
		t.Fatalf("a patch over sent files and new paths was refused: %v", err)
	}
	for name, entries := range map[string][]rawEntry{
		"write an unsent file":  {file("patch/files/.env", "SECRET=replaced\n")},
		"delete an unsent file": {file("patch/deleted.txt", ".env\n")},
	} {
		t.Run(name, func(t *testing.T) {
			if err := sandbox.CheckPatchSent(readResult(t, entries...), dir, sent); !errors.Is(err, sandbox.ErrUnsafe) {
				t.Fatalf("CheckPatchSent error = %v, want %v", err, sandbox.ErrUnsafe)
			}
			if got := fileText(t, filepath.Join(dir, ".env")); got != "SECRET=kept\n" {
				t.Fatalf(".env = %q", got)
			}
		})
	}
}

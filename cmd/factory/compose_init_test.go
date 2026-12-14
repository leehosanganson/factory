package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// A sandboxed Claude Code never uses the mounted login, so init must not ask
// for one there.
func TestComposeInitAsksForAClaudeLoginOnlyWithoutTheSandbox(t *testing.T) {
	const note = "--claude-credentials"
	for name, sandbox := range map[string][]string{
		"native":    nil,
		"sandboxed": {"--sandbox-image", "sha256:" + strings.Repeat("c", 64), "--docker-gid", "131"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			args := append([]string{"init", "--runtime-dir", filepath.Join(dir, "runtime"), "--env-file", filepath.Join(dir, ".env"), "--harness", "claude"}, sandbox...)
			var out bytes.Buffer
			if err := runCompose(args, &out); err != nil {
				t.Fatal(err)
			}
			if asked := strings.Contains(out.String(), note); asked != (sandbox == nil) {
				t.Fatalf("output asks for %s: %v, want %v\n%s", note, asked, sandbox == nil, out.String())
			}
		})
	}
}

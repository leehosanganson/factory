package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeInitShare(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	args := []string{"init", "--runtime-dir", filepath.Join(dir, "runtime"), "--env-file", env, "--share", "factory.test"}
	const password = "secret-test-password"
	t.Setenv("FACTORY_ADMIN_PASSWORD", password)
	t.Setenv("FACTORY_ADMIN_USERNAME", "owner")
	t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", "")
	t.Setenv("FACTORY_PUBLIC", "0")
	t.Setenv("FACTORY_UI_HOSTNAME", "factory.test")
	t.Setenv("FACTORY_UI_BIND", "0.0.0.0")
	t.Setenv("FACTORY_UI_PORT", "8450")
	t.Setenv("FACTORY_RUNTIME_DIR", "")
	var out bytes.Buffer
	if err := runCompose(append(args, "--check-share"), &out); err != nil || out.Len() != 0 {
		t.Fatal("preflight should succeed silently")
	}
	if _, err := os.Stat(env); !os.IsNotExist(err) {
		t.Fatal("preflight changed .env")
	}
	if err := runCompose(args, &out); err != nil || !strings.Contains(out.String(), "https://factory.test:8450/ui") || strings.Contains(out.String(), password) {
		t.Fatal("missing address or disclosed a password")
	}
}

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

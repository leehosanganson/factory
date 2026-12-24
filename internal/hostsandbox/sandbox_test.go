package hostsandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateConfigRefusesBroadOrMissingFolders(t *testing.T) {
	home := t.TempDir()
	present := t.TempDir()
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"relative home", Config{Home: "home"}, "absolute"},
		{"relative read-only", Config{ReadOnly: []string{"tools"}}, "absolute"},
		{"root", Config{ReadOnly: []string{"/"}}, "too broad"},
		{"home itself", Config{Home: home, ReadOnly: []string{home}}, "too broad"},
		{"missing", Config{ReadOnly: []string{filepath.Join(present, "nope")}}, "does not exist"},
		{"folder that contains the home", Config{Home: filepath.Join(present, "home"), ReadOnly: []string{present}}, "contains the home folder"},
		{"folder that contains a protected path", Config{Home: home, ReadOnly: []string{present}, Protected: []string{filepath.Join(present, "worker.json")}}, "contains protected path"},
		{"relative protected path", Config{Protected: []string{"worker.json"}}, "absolute"},
		{"protected root", Config{Protected: []string{"/"}}, "too broad"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateConfig(tt.cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("validateConfig(%+v) = %v, want error containing %q", tt.cfg, err, tt.want)
			}
		})
	}
	if err := validateConfig(Config{Home: home, ReadOnly: []string{present}}); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
}

func TestOpenFailsClosedWithoutBubblewrap(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	sb, err := Open(context.Background(), Config{Home: t.TempDir()})
	if err == nil || sb != nil {
		t.Fatalf("Open without bwrap = (%v, %v), want an error and no sandbox", sb, err)
	}
	if !strings.Contains(err.Error(), "bubblewrap") {
		t.Fatalf("error %q does not say what to install", err)
	}
}

func TestNilSandboxRunsUnconfined(t *testing.T) {
	var sb *Sandbox
	cmd := sb.Command(context.Background(), Job{}, "true")
	if cmd.Err != nil || filepath.Base(cmd.Path) != "true" {
		t.Fatalf("nil sandbox command = %q, err %v; want the plain program", cmd.Path, cmd.Err)
	}
}

func TestRelativeJobPathFailsToStart(t *testing.T) {
	sb := &Sandbox{bwrap: "/nonexistent/bwrap"}
	cmd := sb.Command(context.Background(), Job{WorkDir: "work", StateDir: "/state"}, "/bin/true")
	if err := cmd.Start(); err == nil {
		t.Fatal("a relative work folder started a command")
	}
}

func TestHideGitEntryKeepsMainCheckoutOut(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /main/.git/worktrees/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	argv := hideGitEntry(nil, dir)
	want := []string{"--ro-bind", "/dev/null", filepath.Join(dir, ".git")}
	if strings.Join(argv, " ") != strings.Join(want, " ") {
		t.Fatalf("file .git argv = %v, want %v", argv, want)
	}
	if err := os.Remove(filepath.Join(dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	argv = hideGitEntry(nil, dir)
	if strings.Join(argv, " ") != "--tmpfs "+filepath.Join(dir, ".git") {
		t.Fatalf("folder .git argv = %v, want an empty tmpfs", argv)
	}
}

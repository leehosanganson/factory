package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLauncherIsTheDefaultOnlyWithoutATerminal(t *testing.T) {
	t.Setenv("FACTORY_IMAGE_ROLE", "")
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	if !launcherByDefault(stdin, stdout) {
		t.Fatal("a double-click (no terminal, no image role) should start Factory")
	}
	if launcherByDefault(strings.NewReader(""), stdout) {
		t.Fatal("a non-file input keeps the existing no-argument behaviour")
	}
	t.Setenv("FACTORY_IMAGE_ROLE", "worker")
	if launcherByDefault(stdin, stdout) {
		t.Fatal("a container image role must not start the launcher")
	}
}

func TestNoArgumentDoubleClickRoutesToStart(t *testing.T) {
	t.Setenv("FACTORY_IMAGE_ROLE", "")
	t.Setenv("FACTORY_IMAGE_TAG", "dev")
	t.Setenv("FACTORY_HOME", filepath.Join(t.TempDir(), "home"))
	t.Setenv("PATH", t.TempDir())
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	err = run(nil, stdin, stdout, stdout)
	if err == nil || !strings.Contains(err.Error(), "Docker is not installed") {
		t.Fatalf("run with no arguments and no terminal = %v, want the launcher's Docker check", err)
	}
}

func TestLauncherCommandsRejectExtraArguments(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{{"start", "now"}, {"stop", "--volumes"}, {"status", "x"}} {
		if err := run(args, strings.NewReader(""), &out, &out); err == nil || !strings.Contains(err.Error(), "usage: factory "+args[0]) {
			t.Fatalf("run(%v) = %v, want usage error", args, err)
		}
	}
}

func TestLauncherCommandsRespectImageRoles(t *testing.T) {
	t.Setenv("FACTORY_IMAGE_ROLE", "controller")
	var out bytes.Buffer
	if err := run([]string{"start"}, strings.NewReader(""), &out, &out); err == nil || !strings.Contains(err.Error(), "controller image only supports") {
		t.Fatalf("start inside the controller image = %v, want the role restriction", err)
	}
}

func TestLauncherHelpListsTheCommands(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"help"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"factory start", "factory stop", "factory status"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help lacks %q", want)
		}
	}
}

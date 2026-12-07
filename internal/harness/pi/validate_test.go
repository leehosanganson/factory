package pi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidationHasNoToolsOrSessionAndUsesSelectedModel(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "pi")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/probe-args\"\n"
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	if err := (Runner{Executable: exe, Provider: "local", Model: "safe-model"}).Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "probe-args"))
	args := string(data)
	for _, flag := range []string{"--no-tools", "--no-session", "--no-extensions", "--no-mcp", "--provider\nlocal", "--model\nsafe-model"} {
		if !strings.Contains(args, flag) {
			t.Fatalf("missing %s: %s", flag, args)
		}
	}
}

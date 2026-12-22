package main

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallCommands(t *testing.T) {
	t.Setenv("FACTORY_HOME", filepath.Join(t.TempDir(), "server"))
	t.Setenv("FACTORY_IMAGE_TAG", "dev")
	var out bytes.Buffer
	for _, action := range []string{"upgrade", "rollback"} {
		if err := run([]string{"server", action, "--help"}, nil, &out, io.Discard); err != nil || !strings.Contains(out.String(), "factory server "+action) {
			t.Fatal(err, out.String())
		}
		out.Reset()
	}
	if err := run([]string{"install", "--help"}, nil, &out, io.Discard); err != nil || !strings.Contains(out.String(), "--sandbox on|off") {
		t.Fatalf("help: %s %v", out.String(), err)
	}
	for _, args := range []string{"install --unknown", "install --sandbox maybe", "install --share=", "install --public", "install --share off --public", "install --harness unknown", "install extra", "server uninstall --volumes", "server upgrade --yes", "server rollback --force"} {
		if err := run(strings.Fields(args), nil, io.Discard, io.Discard); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	for _, action := range []string{"status", "stop", "logs", "uninstall", "upgrade", "rollback"} {
		if err := run([]string{"server", action}, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "factory install") {
			t.Errorf("%s: %v", action, err)
		}
	}
}

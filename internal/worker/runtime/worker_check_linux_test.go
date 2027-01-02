package runtime

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// In the real sandbox an agent cannot read a login or write outside its own folder, not even for --version.
func TestWorkerCheckStartsAgentsInTheHostSandbox(t *testing.T) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil && os.Getenv("HOSTSANDBOX_REQUIRE") != "1" {
		t.Skip("bubblewrap is not installed")
	}
	f := newCheckFixture(t)
	// Not in /tmp: the sandbox has its own, which would hide everything by itself.
	root, err := os.MkdirTemp("/var/tmp", "factory-check-")
	if err != nil {
		t.Skipf("no /var/tmp folder for the fixture: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	f.bin, f.home = filepath.Join(root, "bin"), filepath.Join(root, "home")
	login, written := filepath.Join(f.home, ".codex", "auth.json"), filepath.Join(root, "written")
	for path, text := range map[string]string{login: "{}", filepath.Join(f.bin, "git"): "", filepath.Join(f.bin, "bash"): ""} {
		mustWrite(t, path, text, 0o700)
	}
	t.Setenv("HOME", f.home)
	t.Setenv("PATH", f.bin+":"+filepath.Dir(bwrap)+":"+os.Getenv("PATH")+":/run/current-system/sw/bin:/usr/bin:/bin")
	f.program(t, "codex", "echo x >"+written+"\n[ -e "+login+" ] && exit 1\necho codex-cli 0.180.0")
	delete(f.config.HarnessProfiles, "claude")
	setup := f.config.HarnessProfiles["codex"]
	setup.Executable = filepath.Join(f.bin, "codex")
	f.config.HarnessProfiles["codex"] = setup
	if _, err := openHostSandbox(t.Context(), f.config); err != nil && os.Getenv("HOSTSANDBOX_REQUIRE") != "1" {
		t.Skipf("host sandbox cannot run on this machine: %v", err)
	}
	f.in.HostSandbox = nil
	if point := pointOf(t, f.check(t), "agents", "Codex"); point.Found != "0.180.0" {
		t.Errorf("got %+v", point)
	}
	if _, err := os.Stat(written); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the agent wrote outside its folder: %v", err)
	}
}

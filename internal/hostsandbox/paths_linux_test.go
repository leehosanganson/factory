//go:build linux

package hostsandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A shown folder is mounted at the path as written, so a protected path in it must be hidden there, whatever links lead
// to the folder.
func TestProtectedPathsAreHiddenBehindLinkedFolders(t *testing.T) {
	fx := newFixture(t)
	root := filepath.Dir(fx.home)
	for link, target := range map[string]string{filepath.Join(fx.home, ".local"): "data/local", filepath.Join(root, "srv"): "data/srv"} {
		if err := os.MkdirAll(filepath.Join(root, target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, target), link); err != nil {
			t.Fatal(err)
		}
	}
	inTools := writeFile(t, filepath.Join(fx.home, ".local/bin/worker/secret"), "SECRET-TOOLS\n")
	besideAgent := writeFile(t, filepath.Join(root, "srv/worker/secret"), "SECRET-AGENT\n")
	agent := writeFile(t, filepath.Join(root, "srv/agent"), "#!/bin/sh\necho ran\ncat "+inTools+" "+besideAgent+" "+root+"/data/*/worker/secret "+root+"/data/local/bin/worker/secret\ntrue\n")
	// The Worker's config can name the file by either path.
	for name, protected := range map[string][]string{
		"as written": {inTools, besideAgent},
		"real path":  {realPath(inTools), realPath(besideAgent)},
	} {
		sb := openSandbox(t, Config{Home: fx.home, Protected: protected})
		out, err := sb.Command(context.Background(), Job{WorkDir: fx.wt, StateDir: fx.state, Executable: agent}, agent).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ran") || strings.Contains(string(out), "SECRET") {
			t.Errorf("%s: %q, %v", name, out, err)
		}
	}
}

// The host can put a new file in place of a protected one while an agent runs, as every editor and secret manager does,
// or create one that was not there before.
func TestProtectedFileReplacedOrCreatedDuringARunStaysHidden(t *testing.T) {
	fx := newFixture(t)
	folder := filepath.Join(fx.home, ".local/bin/worker")
	replaced, created := writeFile(t, filepath.Join(folder, "secret"), "SECRET-OLD\n"), filepath.Join(folder, "later")
	target := writeFile(t, filepath.Join(fx.home, ".local/bin/other/target"), "SECRET-OLD\n")
	link := filepath.Join(fx.worker, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	script := "touch ready; until test -e go; do sleep 0.02; done; cat " + replaced + " " + created + " " + target + "; rm ready go; true"
	for name, want := range map[string]int{"protected": 0, "not protected": 3} {
		cfg := Config{Home: fx.home}
		if want == 0 {
			cfg.Protected = []string{replaced, created, link}
		}
		var out strings.Builder
		cmd := openSandbox(t, cfg).Command(context.Background(), fx.job(), fx.sh, "-c", script)
		cmd.Dir, cmd.Stdout, cmd.Stderr = fx.wt, &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the program did not start", func() bool { _, err := os.Stat(filepath.Join(fx.wt, "ready")); return err == nil })
		for _, path := range []string{replaced, target} {
			if err := os.Rename(writeFile(t, path+".new", "SECRET-NEW\n"), path); err != nil {
				t.Fatal(err)
			}
		}
		writeFile(t, created, "SECRET-NEW\n")
		writeFile(t, filepath.Join(fx.wt, "go"), "")
		if err := cmd.Wait(); err != nil || strings.Count(out.String(), "SECRET") != want {
			t.Errorf("%s: %q, %v", name, out.String(), err)
		}
		if err := os.Remove(created); err != nil {
			t.Fatal(err)
		}
	}
}

// Nothing can hide a file that sits directly in a shown folder for good, and hiding its folder can take away what the
// agent needs. The Worker must say so before it takes work, and again when it changes later.
func TestProtectedPathThatCannotStayHiddenIsRefused(t *testing.T) {
	fx := newFixture(t)
	openSandbox(t, fx.cfg)
	bin := filepath.Join(fx.home, ".local/bin")
	agent := writeFile(t, filepath.Join(fx.worker, "app/agent"), "#!/bin/sh\n")
	for name, tt := range map[string]struct{ protected, shown string }{
		"file in a tool folder":       {writeFile(t, filepath.Join(bin, "worker.json"), ""), bin},
		"folder in a tool folder":     {filepath.Dir(writeFile(t, filepath.Join(bin, "projects/x"), "")), bin},
		"missing file":                {filepath.Join(bin, "missing"), bin},
		"missing folder and file":     {filepath.Join(bin, "missing/file"), bin},
		"file in a system folder":     {"/etc/factory-no-such-secret", "/etc"},
		"file beside the agent":       {writeFile(t, filepath.Join(fx.worker, "app/secret"), ""), filepath.Dir(agent)},
		"folder that holds the agent": {fx.worker, filepath.Dir(agent)},
		"folder that holds the tools": {filepath.Join(fx.home, ".local"), bin},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := Config{Home: fx.home, Protected: []string{tt.protected}, Programs: []string{agent}}
			sb, err := Open(context.Background(), cfg)
			if err == nil || sb != nil || !strings.Contains(err.Error(), tt.protected) || !strings.Contains(err.Error(), tt.shown) || !strings.Contains(err.Error(), "move") {
				t.Fatalf("Open = %v, want an error that names %s and %s", err, tt.protected, tt.shown)
			}
		})
	}
	// The folder is made after the Worker started.
	secret := filepath.Join(fx.worker, "tools/secret")
	sb := openSandbox(t, Config{Home: fx.home, Protected: []string{secret}})
	tool := writeFile(t, filepath.Join(fx.worker, "tools/tool"), "#!/bin/sh\n")
	if err := sb.Command(context.Background(), Job{WorkDir: fx.wt, StateDir: fx.state, Executable: tool}, tool).Run(); err == nil || !strings.Contains(err.Error(), secret) {
		t.Fatalf("Run = %v, want an error that names %s", err, secret)
	}
}

// A check program is one file of any folder, so nothing beside it is shown. An agent program keeps its folder.
func TestCheckShowsOnlyItsProgram(t *testing.T) {
	fx := newFixture(t)
	root := filepath.Dir(fx.home)
	beside := writeFile(t, filepath.Join(root, "opt/tools/token"), "SECRET-BESIDE\n")
	besideReal := writeFile(t, filepath.Join(root, "opt/real/token"), "SECRET-BESIDE\n")
	program := writeFile(t, filepath.Join(root, "opt/real/check"), "#!/bin/sh\necho ran\ncat "+beside+" "+besideReal+"\ntrue\n")
	link := filepath.Join(root, "opt/tools/check")
	if err := os.Symlink("../real/check", link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(link)+":"+os.Getenv("PATH"))
	run := func(sb *Sandbox, job Job, name string) string {
		t.Helper()
		out, err := sb.Command(context.Background(), job, name).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ran") {
			t.Fatalf("%s: %q, %v", name, out, err)
		}
		return string(out)
	}
	job := Job{WorkDir: fx.wt, StateDir: fx.state}
	sb := openSandbox(t, fx.cfg)
	for _, name := range []string{program, link, "check"} {
		if out := run(sb, job, name); strings.Contains(out, "SECRET") {
			t.Errorf("check %s shows its folder: %q", name, out)
		}
	}
	more := fx.cfg
	more.ReadOnly = []string{filepath.Dir(link), filepath.Dir(program)}
	if out := run(openSandbox(t, more), job, "check"); strings.Count(out, "SECRET") != 2 {
		t.Errorf("read_only does not show the folders: %q", out)
	}
	job.Executable = link
	if out := run(sb, job, link); strings.Count(out, "SECRET") != 2 {
		t.Errorf("the agent program does not see its folder: %q", out)
	}
}

// A home folder that is a link into a system folder shows there too.
func TestHomeFolderIsHiddenInASystemFolder(t *testing.T) {
	fx := newFixture(t)
	folders := systemFolders
	t.Cleanup(func() { systemFolders = folders })
	systemFolders = append(folders[:len(folders):len(folders)], filepath.Dir(fx.home))
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(fx.home, link); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(fx.home, ".ssh/id_test")
	if out, _ := runSh(t, openSandbox(t, Config{Home: link}), fx.job(), fx.sh, "cat "+key); strings.Contains(out, "SECRET") {
		t.Fatalf("the home folder shows at its real path: %q", out)
	}
}

// The NixOS module writes the Worker's config straight into the Nix store, where nobody can replace it.
func TestConfigInTheNixStoreIsHidden(t *testing.T) {
	files, _ := filepath.Glob(nixStore + "/*.json")
	if len(files) == 0 {
		t.Skip("this machine has no JSON file in a Nix store")
	}
	fx := newFixture(t)
	out, err := runSh(t, openSandbox(t, Config{Home: fx.home, Protected: files[:1]}), fx.job(), fx.sh, "test ! -s "+files[0]+" && echo empty")
	if err != nil || out != "empty\n" {
		t.Fatalf("%q, %v", out, err)
	}
}

// The guides put the Worker's files at these places, and none of them may be refused.
func TestDocumentedSetupIsAccepted(t *testing.T) {
	fx := newFixture(t)
	root := filepath.Dir(fx.home)
	folders := systemFolders
	t.Cleanup(func() { systemFolders = folders })
	systemFolders = append(folders[:len(folders):len(folders)], filepath.Join(root, "etc"))
	var protected []string
	for _, path := range []string{"etc/factory/remote-worker.json", "run/secrets/factory-remote-worker", "srv/factory/checkouts/widget/x", "var/lib/factory-worker/w/state/results/x"} {
		protected = append(protected, writeFile(t, filepath.Join(root, path), "SECRET\n"))
	}
	protected[2], protected[3] = filepath.Dir(protected[2]), filepath.Dir(protected[3])
	agent := writeFile(t, filepath.Join(root, "srv/factory/bin/agent"), "#!/bin/sh\nfind "+root+" -type f -exec cat {} + 2>/dev/null | grep ^SECRET\necho ran\n")
	sb := openSandbox(t, Config{Home: filepath.Join(root, "var/lib/factory-worker/w"), Protected: protected, Programs: []string{agent}})
	out, err := sb.Command(context.Background(), Job{WorkDir: fx.wt, StateDir: fx.state, Executable: agent}, agent).CombinedOutput()
	if err != nil || string(out) != "ran\n" {
		t.Fatalf("%q, %v", out, err)
	}
}

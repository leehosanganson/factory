package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChanged(t *testing.T) {
	if os.Getenv("TEST_CHANGED_CHILD") == "1" {
		main()
		return
	}
	dir := t.TempDir()
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test User", "-c", "user.email=test@example.org"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	write := func(file, data string) {
		t.Helper()
		name := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(fail bool, want ...string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestChanged$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "TEST_CHANGED_CHILD=1")
		out, err := cmd.CombinedOutput()
		if (err != nil) != fail {
			t.Fatalf("unexpected result: %v\n%s", err, out)
		}
		for _, s := range want {
			if !strings.Contains(string(out), s) {
				t.Fatalf("missing %q in %s", s, out)
			}
		}
	}
	const mod = "module example.org/m\n\ngo 1.24\n"
	const test = "package p\nimport \"testing\"\nfunc TestNearby(t *testing.T) {}\n"
	git("init", "-b", "main")
	write("go.mod", mod)
	write("internal/api/a.go", "package p\n")
	write("internal/api/a_test.go", test)
	write("internal/api/other_test.go", "package p\nimport \"testing\"\nfunc TestUnrelated(t *testing.T) { t.Fatal() }\n")
	write("internal/caller/p.go", "package p\nimport _ \"example.org/m/internal/api\"\n")
	write("internal/old/p.go", "package p\n")
	write("internal/old/p_test.go", test)
	git("add", ".")
	git("commit", "-m", "start")
	git("switch", "-c", "work")
	check(false, "No affected unit tests")
	write("docs/a.md", "text")
	check(false, "No affected unit tests")
	write("internal/old/testdata/a file.txt", "fixture")
	check(false, "TestNearby", "internal/old")
	git("rm", "internal/old/p_test.go")
	git("mv", "internal/old", "internal/new")
	git("commit", "-m", "move package and delete test")
	check(false, "internal/new", "no test files")
	write("internal/api/a.go", "package p\nconst A = 1\n")
	check(false, "TestNearby", "internal/caller", "internal/new", "left to GitHub")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	write("internal/api/a.go", "package p\n")
	write("go.mod", mod+"\n")
	check(false, "internal/caller", "internal/api", "0 nearby tests")
	write("go.mod", mod)
	write("internal/new/fail_test.go", "package p\nimport \"testing\"\nfunc TestSelected(t *testing.T) { t.Fatal() }\n")
	check(true, "FAIL: TestSelected")
	write("internal/new/fail_test.go", "package p\nvar _ = missingName\n")
	check(true, "undefined: missingName")
}

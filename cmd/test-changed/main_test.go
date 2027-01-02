package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChanged(t *testing.T) {
	if os.Getenv("TEST_CHANGED_CHILD") == "1" {
		main()
		return
	}
	dir := t.TempDir()
	classifier, err := os.ReadFile("../../.github/workflows/classify-ci-changes.sh")
	if err != nil {
		t.Fatal(err)
	}
	var list string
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
	checkWith := func(t *testing.T, fail bool, want ...string) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestChanged$")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "TEST_CHANGED_CHILD=1")
		cmd.Env = slices.DeleteFunc(cmd.Env, func(s string) bool { return strings.HasPrefix(s, "FACTORY_CHANGED_FILES=") })
		if list != "" {
			cmd.Env = append(cmd.Env, "FACTORY_CHANGED_FILES="+list)
		}
		out, err := cmd.CombinedOutput()
		if !fail && slices.Contains(want, "No tests were run") {
			if cmd.ProcessState.ExitCode() != 77 {
				t.Fatalf("want skip exit 77: %v\n%s", err, out)
			}
		} else if (err != nil) != fail || cmd.ProcessState.ExitCode() == 77 {
			t.Fatalf("unexpected result: %v\n%s", err, out)
		}
		for _, s := range want {
			if !strings.Contains(string(out), s) {
				t.Fatalf("missing %q in %s", s, out)
			}
		}
		return string(out)
	}
	check := func(fail bool, want ...string) { t.Helper(); checkWith(t, fail, want...) }
	const mod = "module example.org/m\n\ngo 1.24\n"
	const test = "package p\nimport \"testing\"\nfunc TestNearby(t *testing.T) {}\n"
	write("go.mod", mod)
	write(".github/workflows/classify-ci-changes.sh", string(classifier))
	write("internal/api/openapi_core_test.go", test)
	write("internal/jobs/ticket_migration_test.go", test)
	write("internal/jobs/other_test.go", strings.Replace(test, "TestNearby", "TestNamed", 1)+"// 0034_tickets.sql\n")
	write("internal/jobs/mixed_test.go", strings.Replace(test, "TestNearby", "TestSomeMigration", 1)+"func TestUnrelated(t *testing.T){t.Fatal()}\n")
	write("internal/empty/empty_test.go", "package p\n")
	write("internal/web/a.go", "package p\n")
	write("internal/web/dashboard_required.go", "//go:build dashboard\n\npackage p\nvar _ = missingTaggedName\n")
	write("internal/web/other.go", "//go:build other\n\npackage p\n")
	list = filepath.Join(t.TempDir(), "changes")
	for _, tc := range []struct {
		name, file string
		fail       bool
		want       []string
	}{
		{"empty", "", false, []string{"No tests were run"}},
		{"openapi", "docs/openapi/rest-api-v1.json", false, []string{"TestNearby"}},
		{"migration", "internal/jobs/migrations/0034_tickets.sql", false, []string{"TestNearby", "TestNamed", "TestSomeMigration"}},
		{"empty test file", "internal/empty/empty_test.go", false, []string{"No tests were run"}},
		{"tagged", "internal/web/dashboard_required.go", true, []string{"missingTaggedName", "No tests were run"}},
		{"frontend without packages", "frontend/src/a.ts", false, []string{"packages missing", "No tests were run"}},
		{"unsupported", "internal/web/other.go", false, []string{"other.go", "only on GitHub", "No tests were run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.file
			if data != "" {
				data += "\x00"
			}
			if err := os.WriteFile(list, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			checkWith(t, tc.fail, tc.want...)
		})
	}
	list = dir
	t.Run("unreadable", func(t *testing.T) { checkWith(t, true, "No tests were run", "FACTORY_CHANGED_FILES") })
	list = ""
	dir = t.TempDir()
	git("init", "-b", "main")
	write(".github/workflows/classify-ci-changes.sh", string(classifier))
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
	t.Run("unknown baseline", func(t *testing.T) {
		checkWith(t, true, "No tests were run", "origin/main")
	})
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	check(false, "No tests were run")
	write("docs/a.md", "text")
	check(false, "No tests were run")
	write("internal/old/testdata/a file.txt", "fixture")
	check(false, "TestNearby", "internal/old")
	git("rm", "internal/old/p_test.go")
	git("mv", "internal/old", "internal/new")
	git("commit", "-m", "move package and delete test")
	check(false, "internal/new", "no test files", "No tests were run")
	write("internal/api/a.go", "package p\nconst A = 1\n")
	out := checkWith(t, false, "TestNearby", "internal/caller", "internal/new", "left to GitHub")
	if small, large, importer := strings.Index(out, "internal/new"), strings.Index(out, "internal/api"), strings.Index(out, "internal/caller"); small > large || large > importer {
		t.Fatalf("the nearest tests must run first: %s", out)
	}
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	write("internal/api/a.go", "package p\n")
	write("go.mod", mod+"\n")
	check(false, "internal/caller", "internal/api", "0 nearby tests", "No tests were run")
	write("go.mod", mod)
	write("internal/new/fail_test.go", "package p\nimport \"testing\"\nfunc TestSelected(t *testing.T) { t.Fatal() }\n")
	check(true, "FAIL: TestSelected")
	write("internal/new/fail_test.go", "package p\nvar _ = missingName\n")
	check(true, "undefined: missingName")
}

func TestReport(t *testing.T) {
	const head = "package p\nimport \"testing\"\n"
	for _, tc := range []struct {
		name, code  string
		want, after string
		tested      bool
	}{
		{"passes", "func TestGood(t *testing.T) { t.Log(`noise`) }\nfunc TestLater(t *testing.T) { t.Skip(`noise`) }\n", "ok  \texample.org/m", "", true},
		{"fails before others pass", "func TestBad(t *testing.T) { t.Run(`part`, func(t *testing.T) { t.Fatal(`wrong colour`) }) }\nfunc TestGood(t *testing.T) { t.Log(`noise`) }\n", "wrong colour", "--- FAIL: TestBad", true},
		{"panics", "func TestBad(t *testing.T) { panic(`wrong colour`) }\n", "panic: wrong colour", "--- FAIL: TestBad", true},
		{"stops without a result", "import \"os\"\nfunc TestBad(t *testing.T) { println(`wrong colour`); os.Exit(3) }\n", "wrong colour", "wrong colour", true},
		{"many fail", "import \"fmt\"\nfunc TestBad(t *testing.T) { for i := range 30 { t.Run(fmt.Sprint(i), func(t *testing.T) { t.Fatal(`wrong colour`) }) } }\nfunc TestLast(t *testing.T) { t.Fatal() }\n", "wrong colour", "and 23 more\n", true},
		{"does not compile", "var _ = missingName\n", "undefined: missingName", "undefined: missingName", false},
		{"has no tests", "", "no tests to run", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, data := range map[string]string{"go.mod": "module example.org/m\n\ngo 1.24\n", "a_test.go": head + tc.code + "var _ testing.TB\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("go", "test", "-buildvcs=false", "-json")
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOWORK=off", "GOPROXY=off")
			data, _ := cmd.Output()
			var out strings.Builder
			tested, err := report(strings.NewReader("plain line\n"+string(data)), &out)
			if err != nil || tested != tc.tested {
				t.Fatalf("tested %v, %v\n%s", tested, err, out.String())
			}
			got := out.String()
			before, last, found := strings.Cut(got, "\nAll failed: ")
			if strings.Contains(got, "noise") || strings.Contains(got, "TestGood\n---") || strings.Count(got, "wrong colour") > 30 {
				t.Fatalf("output of passing tests or repeated failures: %s", got)
			}
			if !strings.HasPrefix(got, "plain line\n") || !strings.Contains(before, tc.want) || found != (tc.after != "") || !strings.Contains(got, tc.after) ||
				strings.Contains(tc.code, "TestBad") && !strings.Contains(last, "example.org/m TestBad") {
				t.Fatalf("got %s", got)
			}
		})
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestReportShowsAFailureBeforeTheOthersEnd(t *testing.T) {
	var out strings.Builder
	events := strings.NewReader(`{"Action":"pass","Package":"a","Test":"TestA"}
{"Action":"output","Package":"b","Test":"TestB","Output":"wrong colour\n"}
{"Action":"fail","Package":"b","Test":"TestB"}
{"Action":"output","Package":"c","Output":"ok  \tc\n"}
`)
	waiting := readerFunc(func([]byte) (int, error) {
		if got := out.String(); got != "\nFailed: b TestB\nwrong colour\nok  \tc\n" {
			t.Errorf("while other tests run: %q", got)
		}
		return 0, io.EOF
	})
	if _, err := report(io.MultiReader(events, waiting), &out); err != nil || strings.Count(out.String(), "wrong colour") != 1 {
		t.Fatalf("%v: %s", err, out.String())
	}
}

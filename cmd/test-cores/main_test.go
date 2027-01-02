package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A test that no computer runs would pass without being tried.
func TestEveryTestRunsOnExactlyOneComputer(t *testing.T) {
	for count := range 12 {
		var tests []string
		for i := range count {
			tests = append(tests, fmt.Sprintf("Test%02d", i))
		}
		for parts := 1; parts <= 4; parts++ {
			var all []string
			for number := 1; number <= parts; number++ {
				all = append(all, share(tests, number, parts)...)
			}
			slices.Sort(all)
			if !slices.Equal(all, tests) {
				t.Fatalf("%d parts run %v, want %v", parts, all, tests)
			}
		}
	}
}

// A computer with one name more in its list still has the same tests of the others.
func TestShareDependsOnTheNameAlone(t *testing.T) {
	tests := []string{"TestA", "TestB", "TestC", "TestD", "TestE"}
	for number := 1; number <= 2; number++ {
		want := share(tests, number, 2)
		got := slices.DeleteFunc(share(append([]string{"TestDebug"}, tests...), number, 2), func(name string) bool { return name == "TestDebug" })
		if !slices.Equal(got, want) {
			t.Fatalf("part %d runs %v, want %v", number, got, want)
		}
	}
}

// TestSameAnswerAsGoTest runs a small package with and without the helper: the same tests run once, a failed or a
// stopped test fails the package, and the coverage is the same.
func TestSameAnswerAsGoTest(t *testing.T) {
	dir, temp := t.TempDir(), t.TempDir()
	helper := filepath.Join(dir, "test-cores")
	if out, err := exec.Command("go", "build", "-o", helper, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var source strings.Builder
	source.WriteString("package small\n\nimport (\"fmt\"; \"os\"; \"testing\")\n\n")
	for i := range 11 {
		fmt.Fprintf(&source, "func TestPart%02d(t *testing.T) { if Small(%d) != %d { t.Fatal() } }\n", i, i, i%3)
	}
	source.WriteString("func ExampleSmall() { fmt.Print(Small(1)) // Output: 1\n}\nfunc FuzzSmall(f *testing.F) { f.Add(4); f.Fuzz(func(t *testing.T, n int) { if Small(n) != 1 { t.Fatal() } }) }\n")
	source.WriteString("func TestGroup(t *testing.T) { t.Run(\"one\", func(*testing.T) {}); t.Run(\"two\", func(*testing.T) {}) }\n")
	source.WriteString("func TestStops(t *testing.T) { if os.Getenv(\"STOP\") == \"exit\" { os.Exit(3) }; if os.Getenv(\"STOP\") == \"fail\" { t.Fatal(\"wanted to fail\") } }\n")
	for name, text := range map[string]string{
		"go.mod":        "module small\n\ngo 1.26\n",
		"small.go":      "package small\n\nfunc Small(n int) int {\n\tif n > 99 {\n\t\treturn 99\n\t}\n\tif n%3 == 0 {\n\t\treturn 0\n\t}\n\treturn n % 3\n}\n",
		"small_test.go": source.String(),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	test := func(stop string, args ...string) (string, error) {
		cmd := exec.Command("go", append([]string{"test", "-count=1"}, args...)...)
		cmd.Dir = dir
		// A temporary folder of its own, because this test can hold a slot itself.
		cmd.Env = append(os.Environ(), "TMPDIR="+temp, "GOTMPDIR="+temp, "STOP="+stop, "FACTORY_TEST_PROCESSES=3", "FACTORY_TEST_PART=", "FACTORY_TEST_POSTGRES_URL=", "FACTORY_REQUIRE_POSTGRES_TEST=1", "GOFLAGS=")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	passed := func(out string) []string {
		var names []string
		for line := range strings.Lines(out) {
			if name, ok := strings.CutPrefix(line, "--- PASS: "); ok {
				names = append(names, strings.Fields(name)[0])
			}
		}
		slices.Sort(names)
		return names
	}
	coverage := func(name string) []string {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(body)), "\n")
		slices.Sort(lines)
		return lines
	}
	plain, err := test("", "-v", "-coverprofile=plain.out")
	if err != nil {
		t.Fatal(plain)
	}
	split, err := test("", "-v", "-coverprofile=split.out", "-exec", helper)
	if err != nil {
		t.Fatal(split)
	}
	if got, want := passed(split), passed(plain); len(want) < 15 || !slices.Equal(got, want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
	if got, want := coverage("split.out"), coverage("plain.out"); !slices.Equal(got, want) {
		t.Fatalf("coverage %v, want %v", got, want)
	}
	for _, stop := range []string{"fail", "exit"} {
		if out, err := test(stop, "-exec", helper); err == nil || !strings.Contains(out, "FAIL\tsmall") || stop == "fail" && !strings.Contains(out, "wanted to fail") {
			t.Fatalf("%s: %v\n%s", stop, err, out)
		}
	}
	if out, err := test("", "-v", "-run=TestGroup/two", "-exec", helper); err != nil || !strings.Contains(out, "TestGroup/two") || strings.Contains(out, "TestGroup/one") {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, none := range []string{"TestNobody", "TestNobody/one"} {
		if out, err := test("", "-run="+none, "-exec", helper); err == nil || !strings.Contains(out, "no test has the wanted name") {
			t.Fatalf("%s: %v\n%s", none, err, out)
		}
	}
}

// A coverage file that was cut off would hide code without tests.
func TestJoinedCoverageRefusesIncompleteFiles(t *testing.T) {
	const whole = "mode: set\na/b.go:1.2,3.4 2 1\na/b.go:5.1,6.2 1 0\n"
	const other = "mode: set\na/b.go:1.2,3.4 2 0\na/b.go:5.1,6.2 1 1\n"
	got, err := joinCoverage([][]byte{[]byte(whole), []byte(other)})
	if want := "mode: set\na/b.go:1.2,3.4 2 1\na/b.go:5.1,6.2 1 1\n"; err != nil || string(got) != want {
		t.Fatalf("%v %q", err, got)
	}
	for _, bad := range []string{"", "mode: set", "mode: count\na/b.go:1.2,3.4 2 1\na/b.go:5.1,6.2 1 0\n", "mode: set\na/b.go:1.2,3.4 2 1\n", "mode: set\na/b.go:1.2,3.4 2 1\na/b.go:5.1,6.2 1", "mode: set\na/b.go:1.2,3.4 2 1\na/b.go:5.1\n", whole + "a/b.go:5.1,6.2 1 0\n", "mode: set\na/b.go:1.2,3.4 2 7\na/b.go:5.1,6.2 1 0\n", whole + "a/c.go:1.1,2.2 1 0\n"} {
		if got, err := joinCoverage([][]byte{[]byte(whole), []byte(bad)}); err == nil {
			t.Fatalf("%q was joined: %q", bad, got)
		}
	}
}

// Go stops a package one minute after its limit and then shows no test. A late group with the whole limit for itself
// would never say which of its tests hangs.
func TestALateGroupNamesTheTestThatHangs(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"go.mod":        "module small\n\ngo 1.26\n",
		"small_test.go": "package small\n\nimport (\"os\"; \"os/exec\"; \"testing\")\n\nfunc TestHangs(*testing.T) { left := exec.Command(\"sleep\", \"30\"); left.Stdout = os.Stdout; _ = left.Start(); select {} }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	program := filepath.Join(dir, "small.test")
	build := exec.Command("go", "test", "-c", "-o", program, ".")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	began := time.Now()
	out, err := runGroup(program, []string{"-test.timeout=10m0s"}, []string{"TestHangs"}, began.Add(-11*time.Minute), slots{filepath.Join(dir, "slot")}, "", dir)
	if err == nil || !strings.Contains(string(out), "timed out after 1s") || !strings.Contains(string(out), "TestHangs (") || time.Since(began) > 20*time.Second {
		t.Fatalf("%v\n%s", err, out)
	}
	// Without a limit there is none, and no group gets more than the limit.
	for _, limit := range []string{"0s", "500ms", "10m0s"} {
		if got := timeLeft(limit, time.Now()); got != limit {
			t.Errorf("a limit of %s became %s", limit, got)
		}
	}
}

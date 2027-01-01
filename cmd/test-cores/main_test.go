package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

// TestSameAnswerAsGoTest runs a small package with and without the helper: the same tests run once, a failed or a
// stopped test fails the package, and the coverage is the same.
func TestSameAnswerAsGoTest(t *testing.T) {
	dir, temp := t.TempDir(), t.TempDir()
	helper := filepath.Join(dir, "test-cores")
	if out, err := exec.Command("go", "build", "-o", helper, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var source strings.Builder
	source.WriteString("package small\n\nimport (\"os\"; \"testing\")\n\n")
	for i := range 11 {
		fmt.Fprintf(&source, "func TestPart%02d(t *testing.T) { if Small(%d) != %d { t.Fatal() } }\n", i, i, i%3)
	}
	source.WriteString("func ExampleSmall() { println(); _ = Small(1) }\n")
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
		cmd.Env = append(os.Environ(), "TMPDIR="+temp, "GOTMPDIR="+temp, "STOP="+stop, "FACTORY_TEST_PROCESSES=3", "FACTORY_TEST_PART=", "FACTORY_TEST_POSTGRES_URL=", "FACTORY_REQUIRE_POSTGRES_TEST=", "GOFLAGS=")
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
	if got, want := passed(split), passed(plain); len(want) < 12 || !slices.Equal(got, want) {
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
}

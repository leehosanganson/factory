package runtime

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// fakeToolPath puts an executable named after each tool on PATH and returns
// the directory, so detection sees exactly these tools and no others.
func fakeToolPath(t *testing.T, tools ...string) {
	t.Helper()
	bin := t.TempDir()
	for _, tool := range tools {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

func writeProjectFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func detectedIDs(checks []detectedCheck) map[string][]string {
	got := make(map[string][]string)
	for _, check := range checks {
		got[check.ID] = check.Argv
	}
	return got
}

func TestDetectChecksFromProjectFiles(t *testing.T) {
	const stub = `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`
	for _, tc := range []struct {
		name  string
		files map[string]string
		tools []string
		want  map[string][]string
	}{
		{
			name:  "go module runs vet and tests when go is on PATH",
			files: map[string]string{"go.mod": "module example\n"},
			tools: []string{"go"},
			want: map[string][]string{
				restjobs.VerificationCheckVet:   {"go", "vet", "./..."},
				restjobs.VerificationCheckTests: {"go", "test", "./..."},
			},
		},
		{
			name:  "go module without go on PATH yields nothing",
			files: map[string]string{"go.mod": "module example\n"},
		},
		{
			name:  "package scripts need node_modules",
			files: map[string]string{"package.json": `{"scripts":{"test":"jest","lint":"eslint ."}}`},
			tools: []string{"npm"},
		},
		{
			name:  "package scripts run when node_modules exists",
			files: map[string]string{"package.json": `{"scripts":{"test":"jest","lint":"eslint ."}}`, "node_modules/.keep": ""},
			tools: []string{"npm"},
			want: map[string][]string{
				restjobs.VerificationCheckTests: {"npm", "run", "test"},
				restjobs.VerificationCheckLint:  {"npm", "run", "lint"},
			},
		},
		{
			name:  "npm default test stub is ignored",
			files: map[string]string{"package.json": stub, "node_modules/.keep": ""},
			tools: []string{"npm"},
		},
		{
			name:  "pnpm lockfile selects pnpm",
			files: map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`, "node_modules/.keep": "", "pnpm-lock.yaml": ""},
			tools: []string{"pnpm", "npm"},
			want:  map[string][]string{restjobs.VerificationCheckTests: {"pnpm", "run", "test"}},
		},
		{
			name:  "yarn lockfile without yarn on PATH yields nothing",
			files: map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`, "node_modules/.keep": "", "yarn.lock": ""},
			tools: []string{"npm"},
		},
		{
			name:  "yarn lockfile selects yarn",
			files: map[string]string{"package.json": `{"scripts":{"test":"vitest"}}`, "node_modules/.keep": "", "yarn.lock": ""},
			tools: []string{"yarn"},
			want:  map[string][]string{restjobs.VerificationCheckTests: {"yarn", "run", "test"}},
		},
		{
			name:  "makefile targets with a tool on PATH",
			files: map[string]string{"Makefile": "build:\n\tgo build\n\ntest: build\n\tgo test\n\ncheck:\n\ttrue\n"},
			tools: []string{"make"},
			want: map[string][]string{
				restjobs.VerificationCheckTests: {"make", "test"},
				restjobs.VerificationCheckLint:  {"make", "check"},
			},
		},
		{
			name:  "changed tests beat test and the module, keep quick check",
			files: map[string]string{"Makefile": "test:\ntest-changed:\ncheck:\n\tgo vet ./...\n", "go.mod": "module example\n"},
			tools: []string{"make", "go"},
			want: map[string][]string{
				restjobs.VerificationCheckTests: {"make", "test-changed"},
				restjobs.VerificationCheckLint:  {"make", "check"},
				restjobs.VerificationCheckVet:   {"go", "vet", "./..."},
			},
		},
		{
			name:  "changed tests alone are enough",
			files: map[string]string{"Makefile": "test-changed:\n"},
			tools: []string{"make"},
			want:  map[string][]string{restjobs.VerificationCheckTests: {"make", "test-changed"}},
		},
		{
			name:  "legacy check still runs even with a test prerequisite",
			files: map[string]string{"Makefile": "test:\ncheck: test\n"},
			tools: []string{"make"},
			want: map[string][]string{
				restjobs.VerificationCheckTests: {"make", "test"},
				restjobs.VerificationCheckLint:  {"make", "check"},
			},
		},
		{
			name:  "makefile without matching targets yields nothing",
			files: map[string]string{"Makefile": "build:\n\tgo build\n.PHONY: test\ntest:=1\n"},
			tools: []string{"make"},
		},
		{
			name:  "makefile without make on PATH yields nothing",
			files: map[string]string{"Makefile": "test:\n\tgo test\n"},
		},
		{
			name:  "makefile lint target beats check",
			files: map[string]string{"Makefile": "lint:\n\ttrue\ncheck:\n\ttrue\n"},
			tools: []string{"make"},
			want:  map[string][]string{restjobs.VerificationCheckLint: {"make", "lint"}},
		},
		{
			name:  "makefile beats go module for the same ID",
			files: map[string]string{"Makefile": "test:\n\tmake-specific\n", "go.mod": "module example\n"},
			tools: []string{"make", "go"},
			want: map[string][]string{
				restjobs.VerificationCheckTests: {"make", "test"},
				restjobs.VerificationCheckVet:   {"go", "vet", "./..."},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeToolPath(t, tc.tools...)
			dir := t.TempDir()
			writeProjectFiles(t, dir, tc.files)
			got := detectedIDs(detectChecks(dir))
			if len(tc.want) == 0 && len(got) != 0 || len(tc.want) != 0 && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("detected checks = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectChecksAvoidsFullSuiteThroughCheck(t *testing.T) {
	fakeToolPath(t, "make", "npm", "node")
	for _, rule := range []string{
		"check:\nifeq (1,1)\n\tnpm test\nendif",
		"check:\ninclude checks.mk",
		"define suite\ncheck:\n\ttrue\nendef",
		"check:\n\t$(RUN)",
		"check:\n\techo \"Step #1\"; npm test",
		"check:\n\t# $(shell npm test)\n\ttrue",
		"lint:\n\t$(RUN)",
		"check:\n\tnpm run lint", "check: test", "check:\n\t$(MAKE) test", "check:\n\tgo test ./...", "check: all\nall: test", "check:\n\ttrue\n\n\tnpm test"} {
		dir := t.TempDir()
		writeProjectFiles(t, dir, map[string]string{"Makefile": "test:\ntest-changed:\n" + rule + "\n", "package.json": `{"scripts":{"lint":"npm test"}}`, "node_modules/.keep": ""})
		got := detectedIDs(detectChecks(dir))
		if !reflect.DeepEqual(got, map[string][]string{restjobs.VerificationCheckTests: {"make", "test-changed"}}) {
			t.Errorf("%q: got %v", rule, got)
		}
	}
}

func TestDetectChecksIsCappedStableAndUniquePerID(t *testing.T) {
	fakeToolPath(t, "go", "make", "npm")
	dir := t.TempDir()
	writeProjectFiles(t, dir, map[string]string{
		"go.mod":             "module example\n",
		"Makefile":           "test:\n\ttrue\nlint:\n\ttrue\ncheck:\n\ttrue\n",
		"package.json":       `{"scripts":{"test":"vitest","lint":"eslint ."}}`,
		"node_modules/.keep": "",
	})
	checks := detectChecks(dir)
	if len(checks) > maxDetectedChecks {
		t.Fatalf("detected %d checks, cap is %d", len(checks), maxDetectedChecks)
	}
	seen := make(map[string]bool)
	var ids []string
	for _, check := range checks {
		if seen[check.ID] {
			t.Fatalf("duplicate ID %q in %v", check.ID, checks)
		}
		seen[check.ID] = true
		ids = append(ids, check.ID)
	}
	if want := []string{restjobs.VerificationCheckTests, restjobs.VerificationCheckLint, restjobs.VerificationCheckVet}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("order = %v, want %v", ids, want)
	}
	if got := detectChecks(dir); !reflect.DeepEqual(got, checks) {
		t.Fatal("detection is not deterministic")
	}
}

func TestDetectChecksDoesNotReadThroughALinkAnAgentLeft(t *testing.T) {
	fakeToolPath(t, "make", "npm", "node")
	outside, worktree := t.TempDir(), t.TempDir()
	writeProjectFiles(t, outside, map[string]string{"Makefile": "test:\n\ttrue\n", "package.json": `{"scripts":{"test":"node test.js"}}`})
	if len(detectChecks(outside)) == 0 {
		t.Fatal("the files outside the worktree name no check, so this test shows nothing")
	}
	for _, name := range []string{"Makefile", "package.json"} {
		if err := os.Symlink(filepath.Join(outside, name), filepath.Join(worktree, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got := detectChecks(worktree); len(got) != 0 {
		t.Fatalf("checks were read from outside the worktree: %+v", got)
	}
}

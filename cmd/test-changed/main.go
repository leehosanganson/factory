// Command test-changed runs the unit tests affected by the current branch and worktree.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"maps"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
)

func output(name string, args ...string) []byte {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		log.Fatalf("No tests were run: %s %v: %v", name, args, err)
	}
	return out
}

// testEvent is a line of `go test -json`.
type testEvent struct{ Action, Package, ImportPath, Test, Output string }

// report prints each package that passed with the names of its tests, and each failure as soon as it is known, so that
// a check stopped by its time limit still shows it. The output of passing tests is left out, because agents read this.
// The names of the failed tests come last, for a check that keeps only the end.
func report(in io.Reader, out io.Writer) (tested bool, err error) {
	held, passed := map[string][]byte{}, map[string][]string{}
	var names []string
	lines := bufio.NewReader(in)
	for {
		line, readErr := lines.ReadBytes('\n')
		var event testEvent
		if json.Unmarshal(line, &event) != nil || event.Action == "" {
			_, _ = out.Write(line)
		}
		if event.Test == "" && (strings.HasPrefix(event.Output, "?") || strings.HasPrefix(event.Output, "testing: warning: ")) {
			fmt.Fprint(out, event.Output)
		}
		if event.Test == "" && strings.HasPrefix(event.Output, "ok ") {
			fmt.Fprint(out, event.Output)
			if tests := passed[event.Package]; len(tests) > 0 {
				fmt.Fprintf(out, "Passed %d: %s\n", len(tests), shortList(tests, 20))
			}
		}
		source := event.Package + event.ImportPath + " " + event.Test
		switch event.Action {
		case "output", "build-output":
			held[source] = append(held[source], event.Output...)
		case "run":
			tested = true
		case "pass", "skip":
			delete(held, source)
			if event.Action == "pass" && event.Test != "" && !strings.Contains(event.Test, "/") {
				passed[event.Package] = append(passed[event.Package], event.Test)
			}
		case "fail", "build-fail":
			// Tests that a panic or an exit stopped have no result of their own; they fail with their package.
			for _, stopped := range slices.Sorted(maps.Keys(held)) {
				if stopped == source || event.Test == "" && strings.HasPrefix(stopped, source) {
					names = append(names, strings.TrimSpace(stopped))
					fmt.Fprintf(out, "\nFailed: %s\n%s", names[len(names)-1], held[stopped])
					delete(held, stopped)
				}
			}
		}
		if readErr != nil {
			if len(names) > 0 {
				fmt.Fprintf(out, "\nAll failed: %s\n", shortList(names, 10))
			}
			if readErr == io.EOF {
				readErr = nil
			}
			return tested, readErr
		}
	}
}

func shortList(names []string, limit int) string {
	if more := len(names) - limit; more > 0 {
		return strings.Join(names[:limit], ", ") + fmt.Sprintf(", and %d more", more)
	}
	return strings.Join(names, ", ")
}

// run counts actual test starts, not files or compile checks.
func run(name string, args ...string) bool {
	fmt.Println(name, strings.Join(args, " "))
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		log.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	tested := false
	if slices.Contains(args, "-json") {
		tested, err = report(stdout, os.Stdout)
	} else {
		_, err = io.Copy(os.Stdout, stdout)
	}
	if err != nil {
		log.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		if name == "go" && args[0] == "vet" {
			log.Fatalf("No tests were run: tagged compilation failed: %v", err)
		}
		log.Fatal(err)
	}
	return tested
}

func changedPaths() []byte {
	if list, ok := os.LookupEnv("FACTORY_CHANGED_FILES"); ok {
		if list == "" {
			log.Fatal("No tests were run: FACTORY_CHANGED_FILES is unavailable. Check origin/main and its history to establish the starting point.")
		}
		data, err := os.ReadFile(list)
		if err != nil || (len(data) > 0 && data[len(data)-1] != 0) {
			log.Fatal("No tests were run: cannot read a complete list from FACTORY_CHANGED_FILES.")
		}
		return data
	}
	base, err := exec.Command("git", "merge-base", "refs/remotes/origin/main", "HEAD").Output()
	if err != nil {
		log.Fatal("No tests were run: fetch origin/main and its history to establish the starting point.")
	}
	paths := output("git", "diff", "--no-renames", "--name-only", "-z", strings.TrimSpace(string(base)), "--")
	return append(paths, output("git", "ls-files", "--others", "--exclude-standard", "-z")...)
}

func main() {
	log.SetFlags(0)
	paths := changedPaths()
	if len(paths) == 0 {
		fmt.Println("No tests were run: no files changed.")
		os.Exit(77)
	}
	classifier := exec.Command("bash", ".github/workflows/classify-ci-changes.sh", "local")
	classifier.Stdin = bytes.NewReader(paths)
	out, err := classifier.Output()
	groups := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if err != nil || len(groups) != bytes.Count(paths, []byte{0}) {
		log.Fatal("No tests were run: the CI classifier could not classify the changes.")
	}
	var files []string
	var web, module bool
	for i, file := range strings.Split(strings.TrimSuffix(string(paths), "\x00"), "\x00") {
		flags, consumers, _ := strings.Cut(groups[i], "\t")
		if strings.Contains(flags, "web=true") && strings.HasPrefix(file, "frontend/") {
			web = true
		}
		if !strings.Contains(flags, "server=true") {
			continue
		}
		switch {
		case file == "go.mod" || file == "go.sum":
			module = true
		case strings.HasPrefix(file, "internal/"), strings.HasPrefix(file, "cmd/"), strings.HasSuffix(file, ".go"):
			files = append(files, file)
		default:
			files = append(files, strings.Fields(consumers)...)
		}
	}
	tested := false
	if module || len(files) > 0 {
		tested = testGo(files, module)
	}
	if _, err := os.Stat("frontend/node_modules"); web && os.IsNotExist(err) {
		fmt.Println("frontend: packages missing; its unit tests are left to GitHub.")
		web = false
	}
	if web {
		// Node.js runs the script itself, so a Worker without pnpm or a network can do it.
		if err := os.Chdir("frontend"); err != nil {
			log.Fatal(err)
		}
		run("node", "--run", "test:unit")
	} else if !tested {
		fmt.Println("No tests were run: no matching local unit tests for these changes.")
		os.Exit(77)
	}
}

type pkg struct {
	ImportPath                                string
	Module                                    struct{ Path string }
	Imports, TestImports, XTestImports        []string
	TestGoFiles, XTestGoFiles, IgnoredGoFiles []string
}

func testGo(files []string, module bool) bool {
	data := output("go", "list", "-buildvcs=false", "-json=ImportPath,Module,Imports,TestImports,XTestImports,TestGoFiles,XTestGoFiles,IgnoredGoFiles", "./...")
	packages := make(map[string]pkg)
	var modulePath string
	for dec := json.NewDecoder(bytes.NewReader(data)); dec.More(); {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			log.Fatal(err)
		}
		modulePath = p.Module.Path
		dir := strings.TrimPrefix(p.ImportPath, modulePath+"/")
		if p.ImportPath == p.Module.Path {
			dir = "."
		}
		packages[dir] = p
	}
	changed := make(map[string][]string)
	production := make(map[string]bool)
	for _, file := range files {
		dir := path.Dir(file)
		// Fixtures and embedded files belong to the enclosing package. Keep
		// deleted Go directories too, so stale importers still get tested.
		fixture := strings.Contains(file, "/testdata/")
		if fixture || !strings.HasSuffix(file, ".go") {
			for dir != "." && packages[dir].ImportPath == "" {
				dir = path.Dir(dir)
			}
		}
		if !fixture && strings.HasSuffix(file, ".go") && (packages[dir].ImportPath == "" || slices.Contains(packages[dir].IgnoredGoFiles, path.Base(file))) {
			if source, err := os.ReadFile(file); err == nil {
				checkVariant(file, source)
				continue
			}
		}
		changed[dir] = append(changed[dir], file)
		if !strings.HasSuffix(file, "_test.go") && !fixture {
			production[path.Join(modulePath, dir)] = true
		}
	}
	var changedPackages, importers, buildOnly []string
	args := []string{"test", "-buildvcs=false", "-short", "-json", "-skip", "^TestDockerIntegration|^TestGarage$"}
	var cores []string
	tested := false
	// The nearest tests run first, for a caller with little time: small changed packages, then the nearby tests of the
	// large ones, then the packages that only import a changed one.
	var large []string
	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		p := packages[dir]
		affected := module || len(changed[dir]) > 0
		for _, dep := range slices.Concat(p.Imports, p.TestImports, p.XTestImports) {
			if production[dep] {
				affected = true
			}
		}
		if !affected {
			continue
		}
		// Even in short mode the CLI and server tests start many processes.
		switch dir {
		case "internal/api", "internal/jobs", "internal/server/runtime", "internal/web", "internal/worker/runtime", "cmd/factory":
			large = append(large, dir)
		default:
			if len(changed[dir]) > 0 {
				changedPackages = append(changedPackages, p.ImportPath)
			} else {
				importers = append(importers, p.ImportPath)
			}
		}
	}
	if len(changedPackages) > 0 {
		tested = run("go", append(args, changedPackages...)...)
	}
	for _, dir := range large {
		p := packages[dir]
		names := nearbyTests(dir, p, changed[dir])
		fmt.Printf("%s: %d nearby tests selected; remaining tests left to GitHub.\n", dir, len(names))
		if len(names) == 0 {
			buildOnly = append(buildOnly, p.ImportPath)
			continue
		}
		if cores == nil {
			cores = useAllCores()
		}
		tested = run("go", append(append(args, cores...), "-run", "^("+strings.Join(names, "|")+")$", p.ImportPath)...) || tested
	}
	if len(buildOnly) > 0 {
		run("go", append([]string{"test", "-buildvcs=false", "-json", "-run", "^$"}, buildOnly...)...)
	}
	if len(importers) > 0 {
		tested = run("go", append(args, importers...)...) || tested
	}
	return tested
}

// useAllCores builds the helper that divides the tests of one package over the cores, beside this program. Without it
// they run one after another.
func useAllCores() []string {
	program, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	helper := program + "-cores"
	if _, err := os.Stat("cmd/test-cores"); err != nil {
		return []string{}
	}
	run("go", "build", "-buildvcs=false", "-o", helper, "./cmd/test-cores")
	return []string{"-exec", helper}
}

func checkVariant(file string, source []byte) {
	for _, tag := range []string{"dashboard", "e2efake"} {
		if !bytes.HasPrefix(source, []byte("//go:build "+tag+"\n")) {
			continue
		}
		if tag == "dashboard" && bytes.Contains(source, []byte("//go:embed assets/")) {
			for _, asset := range []string{"index.html", "dashboard.js", "dashboard.css"} {
				if _, err := os.Stat(path.Join(path.Dir(file), "assets", asset)); err != nil {
					fmt.Printf("%s: dashboard assets missing; checked only on GitHub.\n", file)
					return
				}
			}
		}
		run("go", "vet", "-buildvcs=false", "-tags="+tag, "./"+path.Dir(file))
		return
	}
	fmt.Printf("%s: excluded by local build constraints; checked only on GitHub.\n", file)
}

func nearbyTests(dir string, p pkg, files []string) []string {
	var names []string
	for _, test := range slices.Concat(p.TestGoFiles, p.XTestGoFiles) {
		stem := strings.TrimSuffix(test, "_test.go")
		match, migrationOnly := false, false
		var source []byte
		for _, file := range files {
			base := strings.TrimSuffix(path.Base(file), path.Ext(file))
			if strings.HasPrefix(file, "internal/jobs/migrations/") {
				base = "sqlite_store"
			} else if strings.HasPrefix(file, "internal/jobs/postgres_migrations/") {
				base = "postgres_store"
			}
			if file == path.Join(dir, test) || base == stem || strings.HasPrefix(stem, base+"_") {
				match = true
				break
			}
			if (base == "sqlite_store" || base == "postgres_store") && strings.HasSuffix(file, ".sql") {
				if source == nil {
					var err error
					source, err = os.ReadFile(path.Join(dir, test))
					if err != nil {
						log.Fatal(err)
					}
				}
				if strings.Contains(stem, "migration") || bytes.Contains(source, []byte(path.Base(file))) {
					match = true
					break
				}
				migrationOnly = bytes.Contains(source, []byte("Migration"))
			}
		}
		if !match && !migrationOnly {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path.Join(dir, test), nil, parser.SkipObjectResolution)
		if err != nil {
			log.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") && fn.Name.Name != "TestMain" {
				if match || strings.Contains(fn.Name.Name, "Migration") {
					names = append(names, fn.Name.Name)
				}
			}
		}
	}
	return names
}

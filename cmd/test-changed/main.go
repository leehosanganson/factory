// Command test-changed runs the unit tests affected by the current branch and worktree.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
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
		log.Fatalf("%s %v: %v", name, args, err)
	}
	return out
}

func run(name string, args ...string) {
	fmt.Println(name, strings.Join(args, " "))
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		log.Fatal(err)
	}
}

func baseCommit() string {
	if exec.Command("git", "show-ref", "--verify", "--quiet", "refs/remotes/origin/main").Run() == nil {
		return strings.TrimSpace(string(output("git", "merge-base", "origin/main", "HEAD")))
	}
	// The oldest branch reflog entry records where the branch was created.
	branch, _ := exec.Command("git", "symbolic-ref", "-q", "HEAD").Output()
	if len(branch) > 0 {
		entries := strings.Fields(string(output("git", "reflog", "show", "--format=%H", strings.TrimSpace(string(branch)))))
		if len(entries) > 0 {
			return entries[len(entries)-1]
		}
	}
	fmt.Println("No origin/main or branch reflog; comparing with HEAD")
	return "HEAD"
}

func main() {
	log.SetFlags(0)
	// Like classify-ci-changes.sh, keep both sides of renames and split only on NUL.
	paths := output("git", "diff", "--no-renames", "--name-only", "-z", baseCommit(), "--")
	paths = append(paths, output("git", "ls-files", "--others", "--exclude-standard", "-z")...)
	var files []string
	var web, module bool
	for _, file := range strings.Split(string(paths), "\x00") {
		switch {
		case strings.HasPrefix(file, "frontend/"):
			web = true
		case file == "go.mod" || file == "go.sum":
			module = true
		case strings.HasSuffix(file, ".go"), strings.HasPrefix(file, "internal/"), strings.HasPrefix(file, "cmd/"):
			files = append(files, file)
		}
	}
	var tested bool
	if module || len(files) > 0 {
		tested = testGo(files, module)
	}
	if web {
		run("npm", "--offline", "--prefix", "frontend", "run", "test:unit")
	} else if !tested {
		fmt.Println("No affected unit tests to run.")
	}
}

type pkg struct {
	ImportPath                         string
	Module                             struct{ Path string }
	Imports, TestImports, XTestImports []string
	TestGoFiles, XTestGoFiles          []string
}

func testGo(files []string, module bool) bool {
	data := output("go", "list", "-json=ImportPath,Module,Imports,TestImports,XTestImports,TestGoFiles,XTestGoFiles", "./...")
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
		changed[dir] = append(changed[dir], file)
		if !strings.HasSuffix(file, "_test.go") && !fixture {
			production[path.Join(modulePath, dir)] = true
		}
	}
	var regular, buildOnly []string
	args := []string{"test", "-short", "-v", "-skip", "^TestDockerIntegration|^TestGarage$"}
	tested := false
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
		tested = true
		// Even in short mode the CLI and server tests start many processes.
		switch dir {
		case "internal/api", "internal/jobs", "internal/server/runtime", "internal/web", "cmd/factory":
		default:
			regular = append(regular, p.ImportPath)
			continue
		}
		names := nearbyTests(dir, p, changed[dir])
		fmt.Printf("%s: %d nearby tests selected; remaining tests left to GitHub.\n", dir, len(names))
		if len(names) == 0 {
			buildOnly = append(buildOnly, p.ImportPath)
			continue
		}
		run("go", append(args, "-run", "^("+strings.Join(names, "|")+")$", p.ImportPath)...)
	}
	if len(buildOnly) > 0 {
		run("go", append([]string{"test", "-run", "^$"}, buildOnly...)...)
	}
	if len(regular) > 0 {
		run("go", append(args, regular...)...)
	}
	return tested
}

func nearbyTests(dir string, p pkg, files []string) []string {
	var names []string
	for _, test := range slices.Concat(p.TestGoFiles, p.XTestGoFiles) {
		stem := strings.TrimSuffix(test, "_test.go")
		for _, file := range files {
			base := strings.TrimSuffix(path.Base(file), path.Ext(file))
			if strings.HasPrefix(file, "internal/jobs/migrations/") {
				base = "sqlite_store"
			} else if strings.HasPrefix(file, "internal/jobs/postgres_migrations/") {
				base = "postgres_store"
			}
			if file != path.Join(dir, test) && base != stem && !strings.HasPrefix(stem, base+"_") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path.Join(dir, test), nil, parser.SkipObjectResolution)
			if err != nil {
				log.Fatal(err)
			}
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") && fn.Name.Name != "TestMain" {
					names = append(names, fn.Name.Name)
				}
			}
			break
		}
	}
	return names
}

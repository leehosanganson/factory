package borders

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/leehosanganson/factory/"

// allowed names every package under internal/ and the packages of Factory it may import. Tests may import more.
// Adding a name here lets one part depend on another, so say why in the pull request.
//
// server/runtime starts the Controller and worker/runtime does the work of a Worker. The first may use the second,
// because a server can run jobs itself. Never the other way round.
//
// Three links are here only because they exist today. Do not build on them:
//   - worker and worker/runtime -> server: the Worker uses the server's configuration types, and its loaders of
//     certificates and secrets.
//   - worker/runtime -> api: the Worker uses the types of some messages from the API handler, and its functions
//     FitTicketHistory and ValidHarnessChoice.
//   - web -> api: the web package calls the API handler directly.
var allowed = map[string][]string{
	"agentmcp":           {"projectsfolder"},
	"api":                {"checkoutput", "filestore", "harness", "issue/poller", "jobs", "livepage", "projectsfolder", "provider", "secretscan", "server", "webpush"},
	"checkoutput":        {"jobs", "workflow"},
	"client":             {"jobs"},
	"coveragegate":       {},
	"factory":            {"issue", "workflow"},
	"filestore":          {},
	"gateway":            {},
	"harness":            {"modelusage"},
	"harness/a2api":      {"harness"},
	"harness/claude":     {"harness", "hostsandbox", "workflow"},
	"harness/codex":      {"harness", "hostsandbox", "workflow"},
	"harness/gemini":     {"harness", "hostsandbox", "workflow"},
	"harness/opencode":   {"harness", "hostsandbox", "workflow"},
	"harness/pi":         {"harness", "hostsandbox", "workflow"},
	"hostsandbox":        {},
	"issue":              {},
	"issue/poller":       {"issue", "jobs", "provider", "server"},
	"jobs":               {"modelusage", "projectsfolder", "secretscan"},
	"launcher":           {"localstack", "stackbackup"},
	"livegithub":         {"provider"},
	"livepage":           {},
	"localstack":         {"server", "web"},
	"modelusage":         {},
	"netguard":           {},
	"postgrestest":       {},
	"projectsfolder":     {},
	"provider":           {"jobs", "netguard"},
	"sandbox":            {"harness", "jobs"},
	"secretscan":         {},
	"server":             {"filestore", "gateway", "jobs", "sandbox", "webresearch"},
	"server/runtime":     {"api", "filestore", "jobs", "provider", "server", "web", "worker", "worker/runtime", "workflow", "workspace"},
	"stackbackup":        {"jobs", "localstack"},
	"web":                {"agentmcp", "api", "jobs", "server"},
	"webpush":            {},
	"webresearch":        {"netguard"},
	"worker":             {"checkoutput", "harness", "jobs", "provider", "sandbox", "secretscan", "server", "workflow", "workspace"},
	"worker/runtime":     {"api", "checkoutput", "gateway", "harness", "harness/a2api", "harness/claude", "harness/codex", "harness/gemini", "harness/opencode", "harness/pi", "hostsandbox", "jobs", "projectsfolder", "provider", "sandbox", "secretscan", "server", "webresearch", "worker", "workers", "workflow", "workspace"},
	"worker/runtimetest": {"jobs", "postgrestest", "server", "worker"},
	"workflow":           {"hostsandbox"},
	"workspace":          {},
}

func TestPackagesKeepTheirBorders(t *testing.T) {
	imports := readImports(t, "../..")
	for pkg, found := range imports {
		names, ok := allowed[pkg]
		if !ok {
			t.Errorf("internal/%s is new: add it to allowed in internal/borders/borders_test.go with the packages it may import", pkg)
			continue
		}
		for name, file := range found {
			if !slices.Contains(names, name) {
				t.Errorf("%s: internal/%s must not import %s (see internal/borders/borders_test.go)", file, pkg, name)
			}
		}
		for _, name := range names {
			if _, used := found[name]; !used {
				t.Errorf("internal/%s no longer imports %s: remove it from allowed", pkg, name)
			}
		}
	}
	for pkg := range allowed {
		if _, ok := imports[pkg]; !ok {
			t.Errorf("internal/%s is gone: remove it from allowed", pkg)
		}
	}
}

// readImports maps each package under internal/ to the Factory packages it imports, each with one file that does. It
// reads the files themselves, so files for other systems count too.
func readImports(t *testing.T, root string) map[string]map[string]string {
	t.Helper()
	imports := map[string]map[string]string{}
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == "testdata" {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(filepath.Join(root, "internal"), path)
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(filepath.Dir(relative))
		if imports[pkg] == nil {
			imports[pkg] = map[string]string{}
		}
		for _, spec := range file.Imports {
			name, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if local, ok := strings.CutPrefix(name, module); ok {
				imports[pkg][strings.TrimPrefix(local, "internal/")] = "internal/" + filepath.ToSlash(relative)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return imports
}

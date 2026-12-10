package launcher

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOptionsProjectsDirDefaultsUnderHomeFactory(t *testing.T) {
	options, err := OptionsFromEnv(func(string) string { return "" }, "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(userHome, ".factory", "projects"); options.ProjectsDir != want {
		t.Fatalf("ProjectsDir = %q, want %q", options.ProjectsDir, want)
	}
}

func TestOptionsProjectsDirOverrideMustBeAbsolute(t *testing.T) {
	absolute := filepath.Join(t.TempDir(), "my-projects")
	options, err := OptionsFromEnv(func(key string) string {
		if key == "FACTORY_PROJECTS_DIR" {
			return absolute + string(filepath.Separator)
		}
		return ""
	}, "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if options.ProjectsDir != absolute {
		t.Fatalf("ProjectsDir = %q, want %q", options.ProjectsDir, absolute)
	}
	_, err = OptionsFromEnv(func(key string) string {
		if key == "FACTORY_PROJECTS_DIR" {
			return "relative/projects"
		}
		return ""
	}, "v1.2.3")
	if err == nil {
		t.Fatal("a relative FACTORY_PROJECTS_DIR was accepted")
	}
}

// A folder the user recorded in .env must survive a start with no FACTORY_PROJECTS_DIR
// in the process environment, and the process value must still win when it is set.
func TestResolveProjectsDirKeepsRecordedFolderAcrossStarts(t *testing.T) {
	custom := filepath.Join(t.TempDir(), "my-projects")
	envPath := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envPath, []byte("FACTORY_PROJECTS_DIR="+custom+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	defaultOptions := Options{ProjectsDir: filepath.Join(t.TempDir(), "default")}

	if got := resolveProjectsDir(defaultOptions, readEnv(envPath)["FACTORY_PROJECTS_DIR"]); got != custom {
		t.Fatalf("restart replaced the recorded folder: got %q, want %q", got, custom)
	}
	if got := resolveProjectsDir(defaultOptions, ""); got != defaultOptions.ProjectsDir {
		t.Fatalf("no recorded value should use the default: got %q", got)
	}
	explicit := Options{ProjectsDir: filepath.Join(t.TempDir(), "from-env"), projectsDirFromProcess: true}
	if got := resolveProjectsDir(explicit, custom); got != explicit.ProjectsDir {
		t.Fatalf("process environment should win over .env: got %q", got)
	}
	if got := resolveProjectsDir(defaultOptions, "relative/path"); got != defaultOptions.ProjectsDir {
		t.Fatalf("a relative recorded value must not be used: got %q", got)
	}
}

func TestEnsureProjectsRootCreatesMissingFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "projects")
	if err := ensureProjectsRoot(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("projects folder not created: %v", err)
	}
	if err := ensureProjectsRoot(dir); err != nil {
		t.Fatalf("second call on an existing folder failed: %v", err)
	}
}

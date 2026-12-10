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

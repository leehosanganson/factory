package launcher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setDockerFallback replaces the fallback directories for one test. Passing no
// directories keeps a machine's real Docker install out of the test.
func setDockerFallback(t *testing.T, dirs ...string) {
	t.Helper()
	saved := dockerFallbackDirs
	dockerFallbackDirs = dirs
	t.Cleanup(func() { dockerFallbackDirs = saved })
}

// printPathScript prints the PATH it was started with, so a test can see
// whether the child received the fallback directory.
const printPathScript = "#!/bin/sh\necho \"$PATH\"\n"

func TestDockerFallbackIsUsedOnlyWhenPATHLacksDocker(t *testing.T) {
	fallback := t.TempDir()
	writeExecutable(t, filepath.Join(fallback, "docker"), printPathScript)
	setDockerFallback(t, fallback)

	t.Run("PATH without docker uses the fallback and prepends it for the child", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		path, dir, found := findDocker()
		if !found || dir != fallback || path != filepath.Join(fallback, "docker") {
			t.Fatalf("findDocker = %q, %q, %v; want the fallback docker", path, dir, found)
		}
		output, err := dockerCommand(context.Background(), nil, "version").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(output)); !strings.HasPrefix(got, fallback+string(os.PathListSeparator)) {
			t.Fatalf("child PATH = %q, want the fallback first", got)
		}
	})

	t.Run("docker on PATH wins and the child PATH is unchanged", func(t *testing.T) {
		onPath := t.TempDir()
		writeExecutable(t, filepath.Join(onPath, "docker"), printPathScript)
		t.Setenv("PATH", onPath)
		path, dir, found := findDocker()
		if !found || dir != "" || path != filepath.Join(onPath, "docker") {
			t.Fatalf("findDocker = %q, %q, %v; want the docker on PATH", path, dir, found)
		}
		output, err := dockerCommand(context.Background(), []string{"PATH=" + onPath}, "version").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(output)); got != onPath {
			t.Fatalf("child PATH = %q, want %q", got, onPath)
		}
	})
}

func TestDockerIsMissingWhenNoDirectoryHasIt(t *testing.T) {
	setDockerFallback(t, t.TempDir())
	t.Setenv("PATH", t.TempDir())
	if _, _, found := findDocker(); found {
		t.Fatal("findDocker found docker where none is installed")
	}
	if check := CheckDocker(context.Background()); check.State != DockerMissing {
		t.Fatalf("state = %s, want missing", check.State)
	}
}

func TestPrependPathAddsToAnExistingOrEmptyPATH(t *testing.T) {
	env := prependPath([]string{"HOME=/h", "PATH=/usr/bin:/bin"}, "/opt/docker")
	if got := env[1]; got != "PATH=/opt/docker:/usr/bin:/bin" {
		t.Fatalf("PATH = %q", got)
	}
	if got := prependPath([]string{"PATH="}, "/opt/docker"); got[0] != "PATH=/opt/docker" {
		t.Fatalf("empty PATH became %q, want no trailing separator", got[0])
	}
	if got := prependPath([]string{"HOME=/h"}, "/opt/docker"); got[1] != "PATH=/opt/docker" {
		t.Fatalf("missing PATH became %q", got[1])
	}
}

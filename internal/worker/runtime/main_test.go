package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The Worker reads the sign-in of its agents, so the tests get an empty home folder and no real value.
func TestMain(m *testing.M) {
	if os.Getenv("FACTORY_PROBE_PLAN") != "" {
		os.Exit(m.Run()) // the program of an agent in the host sandbox
	}
	home, err := os.MkdirTemp("", "factory-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Some tests run Go, which keeps its files in the home folder.
	if os.Getenv("GOCACHE") == "" {
		if dir, err := os.UserCacheDir(); err == nil {
			os.Setenv("GOCACHE", filepath.Join(dir, "go-build"))
		}
	}
	if real, err := os.UserHomeDir(); err == nil && os.Getenv("GOPATH") == "" {
		os.Setenv("GOPATH", filepath.Join(real, "go"))
	}
	os.Setenv("HOME", home)
	for _, name := range ownSignInVariables {
		os.Unsetenv(name)
	}
	for _, file := range ownSignInFiles {
		os.Unsetenv(file.variable)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

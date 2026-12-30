package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestCheckCacheConcurrent(t *testing.T) {
	t.Setenv("FACTORY_CHECK_CACHE_BYTES", "2")
	root := t.TempDir()
	run := func(script string) error {
		plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Advisory: true, Argv: []string{"sh", "-ec", script}}}}
		evidence, err := runRemoteCheckPlan(t.Context(), t.TempDir(), plan, root)
		if err == nil && evidence.Checks[0].Outcome != restjobs.VerificationPassed {
			t.Errorf("check: %+v", evidence.Checks)
		}
		return err
	}
	file := filepath.Join(root, "xdg", "busy")
	ready, release := filepath.Join(t.TempDir(), "ready"), filepath.Join(t.TempDir(), "release")
	done := make(chan error, 1)
	go func() {
		done <- run(`echo busy > "$XDG_CACHE_HOME/busy"; touch ` + ready + `; while ! test -f ` + release + `; do sleep .01; done; test -f "$XDG_CACHE_HOME/busy"`)
	}()
	for count := 0; count < 500; count++ {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	err := run(`test -f "$XDG_CACHE_HOME/busy"`)
	mustWrite(t, release, "", 0600)
	if first := <-done; first != nil || err != nil {
		t.Fatal(first, err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("idle file still present: %v", err)
	}
	if err := run(`test ! -f "$XDG_CACHE_HOME/busy"; echo busy > "$XDG_CACHE_HOME/busy"`); err != nil {
		t.Fatal(err)
	}
}

func TestCheckCacheDiskError(t *testing.T) {
	if diskFullOutput.MatchString("FAIL: TestENOSPCHandling") || !diskFullOutput.MatchString("npm error code ENOSPC") {
		t.Fatal("disk errors must match a whole diagnostic, not part of a test name")
	}
	plan := remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckTests, Advisory: true, Argv: []string{"sh", "-c", "echo 'write: no space left on device'; exit 1"}}}}
	evidence, err := runRemoteCheckPlan(t.Context(), t.TempDir(), plan, t.TempDir())
	if err != nil || evidence.Checks[0].Outcome != restjobs.VerificationNotCompleted || evidence.Checks[0].Detail != "The computer has too little space to run this check." {
		t.Fatalf("%+v %v", evidence.Checks, err)
	}
}

func TestCheckCacheLimit(t *testing.T) {
	for _, setting := range []string{"", "0", "bad", "-1"} {
		t.Setenv("FACTORY_CHECK_CACHE_BYTES", setting)
		if checkCacheLimit(1000) != 100 || checkCacheLimit(1<<40) != 8<<30 {
			t.Fatal("wrong default for", setting)
		}
	}
	t.Setenv("FACTORY_CHECK_CACHE_BYTES", "25")
	if checkCacheLimit(1000) != 25 {
		t.Fatal("override ignored")
	}
}

func testCheckCache(t *testing.T, path string) *checkCache {
	t.Helper()
	cache, err := openCheckCache(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cache.dir.Close() })
	return cache
}

func TestCheckCacheEviction(t *testing.T) {
	root := t.TempDir()
	module := filepath.Join(root, aliasDirectory("one"), "go-mod", "example.org", "lib@v1.0.0")
	old := filepath.Join(root, aliasDirectory("two"), "npm", "old")
	recent := filepath.Join(root, aliasDirectory("two"), "go-build", "fresh")
	newest := filepath.Join(root, "xdg", "newest")
	for index, path := range []string{filepath.Join(module, "sub", "a"), old, filepath.Join(module, "b"), recent, newest} {
		mustWrite(t, path, "abcd", 0444)
		if err := os.Chtimes(path, time.Unix(int64(index+10), 0), time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{filepath.Join(module, "sub"), module, filepath.Dir(module)} {
		if err := os.Chmod(dir, 0555); err != nil {
			t.Fatal(err)
		}
	}
	cache := testCheckCache(t, root)
	for _, step := range []struct {
		limit      int64
		keepModule bool
	}{{17, true}, {10, false}} {
		if err := cache.trim(t.Context(), step.limit, 0); err != nil {
			t.Fatal(err)
		}
		for path, keep := range map[string]bool{old: false, recent: true, newest: true, module: step.keepModule, filepath.Join(module, "sub", "a"): step.keepModule, filepath.Join(module, "b"): step.keepModule} {
			if _, err := os.Stat(path); (keep && err != nil) || (!keep && !os.IsNotExist(err)) {
				t.Fatalf("%s keep=%v: %v", path, keep, err)
			}
		}
	}
}

func TestCheckCacheLinks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "check-cache")
	outside := t.TempDir()
	target := filepath.Join(outside, "keep")
	mustWrite(t, target, "outside", 0400)
	cache := testCheckCache(t, root)
	if err := cache.trim(t.Context(), 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "go-build")); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareCheckCaches(root, t.TempDir()); err == nil {
		t.Fatal("accepted symlinked tool cache")
	}
	if err := cache.trim(t.Context(), 1, 0); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "check-cache")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := openCheckCache(link); err == nil {
		t.Fatal("followed cache root link")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "outside" {
		t.Fatal("link target changed", err)
	}
}

func TestCheckCachePressure(t *testing.T) {
	for _, enough := range []bool{true, false} {
		root := t.TempDir()
		cache := testCheckCache(t, root)
		file := filepath.Join(root, "npm", "entry")
		mustWrite(t, file, "cached", 0600)
		cache.space = func(*os.File) (int64, int64, error) {
			if _, err := os.Stat(file); enough && os.IsNotExist(err) {
				return 1000, 50, nil
			}
			return 1000, 1, nil
		}
		err := cache.before(t.Context())
		if (enough && err != nil) || (!enough && !errors.Is(err, syscall.ENOSPC)) {
			t.Fatalf("enough=%v: %v", enough, err)
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("cache not reclaimed: %v", err)
		}
	}
}

func TestCheckCacheRetry(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "npm", "entry")
	mustWrite(t, file, "cached", 0600)
	t.Setenv("FACTORY_CHECK_CACHE_BYTES", "1")
	logs := captureLog(t)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	cache := testCheckCache(t, root)
	cache.clean(ctx, 1, 0)
	cache.finish(ctx)
	if _, err := os.Stat(file); err != nil || strings.Count(logs.String(), "check cache cleanup incomplete") != 1 {
		t.Fatalf("interrupted: %v %q", err, logs.String())
	}
	leftover := filepath.Join(root, ".discarded-module", "partial")
	mustWrite(t, leftover, "old", 0444)
	testCheckCache(t, root).finish(t.Context())
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("partial module left behind: %v", err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("retry did not clean: %v", err)
	}
}

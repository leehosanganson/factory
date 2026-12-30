package restworkspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const freshJob = "00000000-0000-4000-8000-000000000010"

func freshAttempt(t *testing.T, m *Manager) (Workspace, error) {
	t.Helper()
	p, err := BeginFreshTicket(m.root, testJobID, freshJob)
	if err != nil {
		return Workspace{}, err
	}
	defer p.Close()
	maker, err := New(Config{RepositoryRoot: m.repoRoot, ResultsRoot: p.Root, RunGit: m.runGit})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := maker.CreateContext(t.Context(), testJobID)
	if err != nil {
		return Workspace{}, err
	}
	return p.Publish(t.Context(), ws, 0)
}

func TestFreshHidden(t *testing.T) {
	for _, stop := range []string{"init", "fetch", "checkout"} {
		t.Run(stop, func(t *testing.T) {
			now := time.Now()
			stopped := errors.New("interrupted")
			m, _, root := testManager(t, &now, func(ctx context.Context, dir string, args ...string) error {
				if err := runGit(ctx, dir, args...); err != nil {
					return err
				}
				if slices.Contains(args, stop) {
					return stopped
				}
				return nil
			})
			if _, err := freshAttempt(t, m); !errors.Is(err, stopped) {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("left %v: %v", entries, err)
			}
			m.runGit = runGit
			ws, err := freshAttempt(t, m)
			if err != nil || ws.WorktreePath != filepath.Join(root, testJobID, "worktree") {
				t.Fatalf("retry: %v %v", ws, err)
			}
		})
	}
}

func TestFreshRecovery(t *testing.T) {
	for _, stop := range []string{"clone", "identity", "synced", "between", "rename failed", "installed", "low before", "low after", "stat failed"} {
		t.Run(stop, func(t *testing.T) {
			now := time.Now()
			m, repo, root := testManager(t, &now, nil)
			old, err := m.Create(testJobID)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(old.WorktreePath, "draft"), []byte("private"), 0600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, testJobID)
			kept := filepath.Join(root, ".kept-"+testJobID+"-"+freshJob)
			wantDraft := dir
			defer func() { freshStatfs = unix.Statfs }()
			low := func(string, *unix.Statfs_t) error { return nil }
			if stop == "low before" {
				freshStatfs = low
			}
			if stop == "stat failed" {
				freshStatfs = func(string, *unix.Statfs_t) error { return os.ErrPermission }
			}
			p, err := BeginFreshTicket(root, testJobID, freshJob)
			if stop == "low before" || stop == "stat failed" {
				if err == nil {
					t.Fatal("accepted unavailable disk")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				maker, err := New(Config{RepositoryRoot: repo, ResultsRoot: p.Root})
				if err != nil {
					t.Fatal(err)
				}
				if stop == "clone" {
					gitTest(t, repo, "clone", repo, filepath.Join(p.Root, "review"))
				} else {
					ws, err := maker.Create(testJobID)
					if err != nil {
						t.Fatal(err)
					}
					staged := filepath.Join(p.Root, testJobID)
					switch stop {
					case "identity":
						err = os.Link(filepath.Join(staged, sourceRevisionName), filepath.Join(staged, sourceRevisionName+".tmp"))
					case "between":
						err = os.Rename(dir, kept)
						wantDraft = kept
					case "rename failed":
						// A Unix directory cannot be renamed out of a read-only parent.
						if os.Geteuid() == 0 {
							t.Skip("root bypasses permissions")
						}
						if err := os.Chmod(p.Root, 0500); err != nil {
							t.Fatal(err)
						}
						if _, err := p.Publish(t.Context(), ws, 0); !errors.Is(err, os.ErrPermission) {
							t.Fatal("rename did not fail", err)
						}
						err = os.Chmod(p.Root, 0700)
					case "low after":
						freshStatfs = low
						if _, err := p.Publish(t.Context(), ws, 0); !errors.Is(err, ErrFreshSpace) {
							t.Fatal("accepted full disk", err)
						}
					case "installed":
						_, err = p.Publish(t.Context(), ws, 0)
						wantDraft = kept
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				// Simulate the process exit: release the lock without running deferred cleanup.
				if err := p.lock.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if b, err := os.ReadFile(filepath.Join(wantDraft, "worktree", "draft")); err != nil || string(b) != "private" {
				t.Fatal("original lost", err)
			}
			freshStatfs = unix.Statfs
			if stop != "installed" {
				if _, err := freshAttempt(t, m); err != nil {
					t.Fatal(err)
				}
			} else if err := CleanPreparations(root, ""); err != nil {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 2 {
				t.Fatalf("left %v: %v", entries, err)
			}
			if b, err := os.ReadFile(filepath.Join(kept, "worktree", "draft")); err != nil || string(b) != "private" {
				t.Fatal("kept draft lost", err)
			}
			if _, err := m.RetainedWorkspace(testJobID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFreshCleanup(t *testing.T) {
	now := time.Now()
	_, _, root := testManager(t, &now, nil)
	p, err := BeginFreshTicket(root, testJobID, freshJob)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	draft := filepath.Join(outside, "draft")
	if err := os.WriteFile(draft, nil, 0600); err != nil {
		t.Fatal(err)
	}
	name := filepath.Dir(p.Root)
	if err := os.Mkdir(name+"1", 0700); err != nil {
		t.Fatal(err)
	}
	for path, target := range map[string]string{name + "2": outside, filepath.Join(name+"1", filepath.Base(p.Root)): outside, filepath.Join(p.Root, "nested"): outside} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	if err := CleanPreparations(root, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Root); err != nil {
		t.Fatal("live preparation lost")
	}
	p.lock.Close()
	if err := CleanPreparations(root, freshJob); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Root); err != nil {
		t.Fatal("cleaned another ticket")
	}
	if err := CleanPreparations(root, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("abandoned preparation remains")
	}
	for _, path := range []string{name + "1", name + "2", draft} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal("unowned file lost", err)
		}
	}
}

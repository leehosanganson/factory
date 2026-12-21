package restserver

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSecretFileAllowed(t *testing.T) {
	const euid = 1000
	for _, tc := range []struct {
		name       string
		mode       os.FileMode
		uid        uint32
		viaSymlink bool
		want       bool
	}{
		{"own private file", 0o600, euid, false, true},
		{"own owner-read-only file", 0o400, euid, false, true},
		{"own file not owner-readable", 0o200, euid, false, false},
		{"own group-readable file", 0o640, euid, false, false},
		{"own world-readable file", 0o644, euid, false, false},
		{"own private file via symlink", 0o600, euid, true, false},
		{"other user's private file", 0o600, 1001, false, false},
		{"other user's file via symlink", 0o400, 1001, true, false},
		{"root Kubernetes default mode via symlink", 0o644, 0, true, true},
		{"root 0400 via symlink", 0o400, 0, true, true},
		{"root 0440 via symlink", 0o440, 0, true, true},
		{"root 0644 direct", 0o644, 0, false, true},
		{"root group-writable", 0o664, 0, true, false},
		{"root world-writable", 0o646, 0, true, false},
		{"root directory", os.ModeDir | 0o555, 0, true, false},
		{"root FIFO", os.ModeNamedPipe | 0o444, 0, false, false},
		{"own FIFO", os.ModeNamedPipe | 0o600, euid, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := secretFileAllowed(tc.mode, tc.uid, euid, tc.viaSymlink); got != tc.want {
				t.Fatalf("secretFileAllowed(%v, %d, %d, %t) = %t, want %t", tc.mode, tc.uid, euid, tc.viaSymlink, got, tc.want)
			}
		})
	}
}

func TestOpenSecretFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: every test file is root-owned")
	}
	const content = "secret-file-content"
	write := func(t *testing.T, dir string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, "secret")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string) string
		ok    bool
	}{
		{"owner-private file", func(t *testing.T, dir string) string { return write(t, dir, 0o600) }, true},
		{"owner-read-only file", func(t *testing.T, dir string) string { return write(t, dir, 0o400) }, true},
		{"group-writable own file", func(t *testing.T, dir string) string { return write(t, dir, 0o620) }, false},
		{"world-readable own file", func(t *testing.T, dir string) string { return write(t, dir, 0o644) }, false},
		{"symlink to own private file", func(t *testing.T, dir string) string {
			target := write(t, dir, 0o600)
			link := filepath.Join(dir, "link")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, false},
		{"directory", func(t *testing.T, dir string) string {
			path := filepath.Join(dir, "directory")
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return path
		}, false},
		{"FIFO", func(t *testing.T, dir string) string {
			path := filepath.Join(dir, "fifo")
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}, false},
		{"root-owned file", func(t *testing.T, dir string) string {
			// /etc/hostname or /etc/passwd is a root-owned, world-readable,
			// non-writable file on Linux and macOS.
			for _, path := range []string{"/etc/passwd", "/etc/hostname"} {
				var stat syscall.Stat_t
				if syscall.Stat(path, &stat) == nil && stat.Uid == 0 && stat.Mode&0o022 == 0 && stat.Mode&syscall.S_IFMT == syscall.S_IFREG {
					return path
				}
			}
			t.Skip("no root-owned read-only regular file available")
			return ""
		}, true},
		{"symlink to root-owned file", func(t *testing.T, dir string) string {
			for _, path := range []string{"/etc/passwd", "/etc/hostname"} {
				var stat syscall.Stat_t
				if syscall.Stat(path, &stat) == nil && stat.Uid == 0 && stat.Mode&0o022 == 0 && stat.Mode&syscall.S_IFMT == syscall.S_IFREG {
					link := filepath.Join(dir, "link")
					if err := os.Symlink(path, link); err != nil {
						t.Fatal(err)
					}
					return link
				}
			}
			t.Skip("no root-owned read-only regular file available")
			return ""
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := tc.setup(t, t.TempDir())
			file, info, err := OpenSecretFile(path)
			if !tc.ok {
				if err == nil {
					file.Close()
					t.Fatal("unsafe secret file accepted")
				}
				if strings.Contains(err.Error(), path) || strings.Contains(err.Error(), content) {
					t.Fatalf("error leaks path or content: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenSecretFile: %v", err)
			}
			defer file.Close()
			if !info.Mode().IsRegular() {
				t.Fatalf("mode = %v", info.Mode())
			}
			if _, err := io.ReadAll(file); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A Kubernetes Secret volume projects key -> ..data/key and
// ..data -> ..<timestamp>. Reached through those links, a file owned by the
// test user (not root) must be refused: only root-owned targets may be linked.
func TestOpenSecretFileRefusesKubernetesLayoutOwnedByUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: the file would be root-owned and accepted")
	}
	mount := t.TempDir()
	if err := os.Mkdir(filepath.Join(mount, "..2026_12_21_00_00_00.000000000"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(mount, "..2026_12_21_00_00_00.000000000", "api-key")
	if err := os.WriteFile(target, []byte("kubernetes-api-key"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("..2026_12_21_00_00_00.000000000", filepath.Join(mount, "..data")); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(mount, "api-key")
	if err := os.Symlink(filepath.Join("..data", "api-key"), key); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenSecretFile(key); !errors.Is(err, ErrUnsafeSecretFile) {
		t.Fatalf("user-owned Kubernetes-style secret err = %v, want ErrUnsafeSecretFile", err)
	}
	if _, err := LoadAPIKey(key); err == nil || !strings.Contains(err.Error(), "Kubernetes Secret") || strings.Contains(err.Error(), key) {
		t.Fatalf("LoadAPIKey err = %v", err)
	}
	// The same file opened directly passes the owner rule.
	if file, _, err := OpenSecretFile(target); err != nil {
		t.Fatalf("direct open of private file: %v", err)
	} else {
		file.Close()
	}
}

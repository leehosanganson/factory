//go:build linux

package hostsandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// systemFolders are mounted read-only at the same paths. A symbolic link on the host stays a link in the sandbox.
// Nix's daemon socket lives under /nix/var, so only the store and the profile links are mounted from /nix. /run is never
// mounted as a whole; see runPieces.
var systemFolders = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/run/current-system", "/nix/store", "/nix/var/nix/profiles"}

// toolFolders are the parts of the operator's home that hold installed programs, relative to the home folder. Each one
// is a tool folder, not a parent: ~/.cargo keeps credentials.toml beside bin, ~/go keeps the module cache beside bin,
// and ~/.local/share keeps other programs' data, so none of those parents are mounted.
var toolFolders = []string{
	".nvm",
	".npm-global/bin",
	".npm-global/lib",
	".local/bin",
	".local/share/pipx/venvs",
	".local/share/pipx/shared",
	".local/pipx/venvs",
	".cargo/bin",
	".rustup/toolchains",
	".volta/bin",
	".volta/tools",
	"go/bin",
	".nix-profile",
}

func open(cfg Config) (*Sandbox, error) {
	if err := refuseRoot(os.Geteuid()); err != nil {
		return nil, err
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, errors.New("host_sandbox needs bubblewrap: install the bubblewrap package so bwrap is on PATH, or turn host_sandbox off")
	}
	abs, err := filepath.Abs(bwrap)
	if err != nil {
		return nil, err
	}
	protected, err := resolveProtected(cfg.Protected)
	if err != nil {
		return nil, err
	}
	return &Sandbox{bwrap: abs, home: filepath.Clean(cfg.Home), readOnly: append([]string(nil), cfg.ReadOnly...), protected: protected}, nil
}

// refuseRoot stops a Worker that runs as root: bubblewrap would keep root's rights inside the sandbox, enough to read
// root-only system files and to undo the hiding.
func refuseRoot(uid int) error {
	if uid == 0 {
		return errors.New("host_sandbox cannot confine agents while the Worker runs as root: run the Worker as an ordinary user, or turn host_sandbox off")
	}
	return nil
}

// argv returns the bubblewrap options for job, without the program to run. The order matters: system and tool folders
// come first, the protected paths are hidden next, and the job's own folders are mounted after them, so a job folder can
// sit inside a protected folder without the protection covering it.
func (s *Sandbox) argv(job Job) ([]string, error) {
	for _, p := range append([]string{job.WorkDir, job.StateDir}, job.ReadWrite...) {
		if p != "" && !filepath.IsAbs(p) {
			return nil, fmt.Errorf("sandbox path %q must be absolute", p)
		}
	}
	if job.WorkDir == "" || job.StateDir == "" {
		return nil, errors.New("sandbox job needs a work folder and a state folder")
	}
	writable := append([]string{job.WorkDir, job.StateDir}, job.ReadWrite...)
	for _, p := range s.protected {
		for _, w := range writable {
			if within(p, w) {
				return nil, fmt.Errorf("protected path %q would sit inside a folder the job can write", p)
			}
		}
	}
	programs, err := s.programFolders(job.Executable, writable)
	if err != nil {
		return nil, err
	}
	argv := []string{
		"--die-with-parent", "--unshare-pid", "--unshare-ipc", "--unshare-uts",
		"--tmpfs", "/", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
	}
	for _, dir := range systemFolders {
		argv = appendReadOnly(argv, dir)
	}
	for _, file := range runPieces() {
		argv = appendReadOnly(argv, file)
	}
	if s.home != "" && s.home != "/" {
		argv = append(argv, "--tmpfs", s.home)
		for _, rel := range toolFolders {
			argv = appendReadOnly(argv, filepath.Join(s.home, rel))
		}
	}
	for _, dir := range s.readOnly {
		argv = appendReadOnly(argv, dir)
	}
	for _, dir := range programs {
		argv = appendReadOnly(argv, dir)
	}
	for _, p := range s.protected {
		argv = appendHidden(argv, p)
	}
	argv = append(argv, "--bind", job.WorkDir, job.WorkDir)
	argv = append(argv, "--bind", job.StateDir, job.StateDir)
	for _, p := range job.ReadWrite {
		if _, err := os.Lstat(p); err == nil {
			argv = append(argv, "--bind", p, p)
		}
	}
	for _, p := range job.ReadOnly {
		argv = appendReadOnly(argv, p)
	}
	// Last, because a later mount of the same folder would show .git again.
	argv = hideGitEntry(argv, job.WorkDir)
	return append(argv, "--chdir", job.WorkDir), nil
}

// runPieces are the few /run paths name lookup needs: the file /etc/resolv.conf points at when it points into /run, as
// on systemd-resolved hosts. Nothing else under /run is mounted, so sockets such as the session bus stay out.
func runPieces() []string {
	target, err := filepath.EvalSymlinks("/etc/resolv.conf")
	if err != nil || !within(target, "/run") {
		return nil
	}
	return []string{target}
}

// appendReadOnly mounts dir read-only at the same path, or recreates it as a link when the host has a link there.
// Missing paths are skipped.
func appendReadOnly(argv []string, dir string) []string {
	info, err := os.Lstat(dir)
	if err != nil {
		return argv
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(dir)
		if err != nil {
			return argv
		}
		return append(argv, "--symlink", target, dir)
	}
	return append(argv, "--ro-bind", dir, dir)
}

// appendHidden hides an existing protected path. A folder becomes an empty tmpfs and a file becomes an empty
// read-only file. The paths were resolved when the sandbox opened, so a symbolic link is never hidden in place of its
// target.
func appendHidden(argv []string, p string) []string {
	info, err := os.Lstat(p)
	if err != nil {
		return argv
	}
	if info.IsDir() {
		return append(argv, "--tmpfs", p)
	}
	return append(argv, "--ro-bind", "/dev/null", p)
}

// hideGitEntry replaces the worktree's .git with nothing an agent can use. A worktree's .git is a file pointing at the
// main checkout, so it becomes /dev/null. A plain repository's .git folder becomes an empty tmpfs. Either way the
// main checkout's objects, hooks and config are not mounted, and whatever the agent writes there is discarded.
func hideGitEntry(argv []string, workDir string) []string {
	git := filepath.Join(workDir, ".git")
	info, err := os.Lstat(git)
	if err != nil {
		return argv
	}
	if info.IsDir() {
		return append(argv, "--tmpfs", git)
	}
	return append(argv, "--ro-bind", "/dev/null", git)
}

// programFolders returns the folders to mount so the program can load: the one that names it and, for a link, the one
// that holds it. A program inside a folder the job can write needs none, and must get none: the job could have made it
// a link, and its target's folder would be mounted. A folder that holds the home folder is refused, because mounting it
// would show everything in there.
func (s *Sandbox) programFolders(executable string, writable []string) ([]string, error) {
	if executable == "" {
		return nil, nil
	}
	if !filepath.IsAbs(executable) {
		return nil, errors.New("sandbox executable must be an absolute path")
	}
	for _, dir := range writable {
		if within(filepath.Clean(executable), filepath.Clean(dir)) {
			return nil, nil
		}
	}
	dirs := []string{filepath.Dir(filepath.Clean(executable))}
	if real, err := filepath.EvalSymlinks(executable); err == nil && filepath.Dir(real) != dirs[0] {
		dirs = append(dirs, filepath.Dir(real))
	}
	for _, dir := range dirs {
		if dir == "/" || s.home != "" && (within(s.home, dir) || within(realPath(s.home), dir)) {
			return nil, fmt.Errorf("sandbox executable %q must not sit in / or in a folder that holds the home folder", executable)
		}
	}
	return dirs, nil
}

// resolveProtected returns the real path of each protected path, so a symbolic link to a secret is hidden at its
// target. A path that does not exist yet is kept as given, and hidden once it exists.
func resolveProtected(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		real, err := filepath.EvalSymlinks(p)
		if errors.Is(err, os.ErrNotExist) {
			out = append(out, filepath.Clean(p))
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("host_sandbox protected path %q: %w", p, err)
		}
		out = append(out, strings.TrimSuffix(real, "/"))
	}
	return out, nil
}

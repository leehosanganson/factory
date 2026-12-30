//go:build linux

package hostsandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// neededFolders are the parts of the system folders that programs do not work without. Hiding one to cover a protected
// path is refused.
var neededFolders = []string{"/etc/ssl/certs", "/etc/pki", "/etc/ca-certificates", "/usr/bin", "/usr/lib", "/usr/lib64", "/usr/share", "/usr/local/bin", "/usr/local/lib"}

// nixStore holds files that nobody can change or replace, and that every user can read.
const nixStore = "/nix/store"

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
	launcher, err := os.Executable()
	if err != nil {
		return nil, err
	}
	sb := &Sandbox{bwrap: abs, home: filepath.Clean(cfg.Home), readOnly: cfg.ReadOnly, protected: cfg.Protected, launcher: launcher, socketsClosed: closesAbstractSockets(), socketList: "/proc/net/unix"}
	if cfg.Home == "" {
		sb.home = ""
	}
	return sb, nil
}

// refuseRoot stops a Worker that runs as root: bubblewrap would keep root's rights inside the sandbox, enough to read
// root-only system files and to undo the hiding.
func refuseRoot(uid int) error {
	if uid == 0 {
		return errors.New("host_sandbox cannot confine agents while the Worker runs as root: run the Worker as an ordinary user, or turn host_sandbox off")
	}
	return nil
}

// mount is one read-only entry of the sandbox: a file or folder of the host at the same path or, when the host has a link
// there, that link.
type mount struct {
	path string // as written; it is the path in the sandbox
	real string // the path on the host without links
	link bool
}

// appendMounts adds the paths that exist and are not in mounts yet. An empty path is none.
func appendMounts(mounts []mount, paths ...string) []mount {
	for _, p := range paths {
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		info, err := os.Lstat(p)
		real, realErr := filepath.EvalSymlinks(p)
		if err != nil || realErr != nil || slices.ContainsFunc(mounts, func(m mount) bool { return m.path == p }) {
			continue
		}
		mounts = append(mounts, mount{path: p, real: real, link: info.Mode()&os.ModeSymlink != 0})
	}
	return mounts
}

func mountArgs(mounts []mount) []string {
	var argv []string
	for _, m := range mounts {
		if m.link {
			argv = append(argv, "--symlink", m.real, m.path)
		} else {
			argv = append(argv, "--ro-bind", m.path, m.path)
		}
	}
	return argv
}

// argv returns the bubblewrap options for job, without the program to run. The order matters: system and tool folders
// come first, the protected paths are hidden next, and the job's own folders are mounted after them, so a job folder can
// sit inside a protected folder without the protection covering it.
func (s *Sandbox) argv(job Job, check string) ([]string, error) {
	writable := append([]string{job.WorkDir, job.StateDir}, job.ReadWrite...)
	for _, p := range append(writable, job.ReadOnly...) {
		if p != "" && !filepath.IsAbs(p) {
			return nil, fmt.Errorf("sandbox path %q must be absolute", p)
		}
	}
	if job.WorkDir == "" || job.StateDir == "" {
		return nil, errors.New("sandbox job needs a work folder and a state folder")
	}
	for _, p := range s.protected {
		for _, place := range places(p) {
			for _, own := range append(writable, job.ReadOnly...) {
				if own != "" && within(place, realPath(own)) {
					return nil, fmt.Errorf("protected path %q would sit inside a folder the job can use", p)
				}
			}
		}
	}
	system, home, err := s.mounts(job.Executable, check, writable)
	if err != nil {
		return nil, err
	}
	needed := neededFolders
	if check != "" && !inAny(check, writable) {
		needed = append(slices.Clone(needed), check)
	}
	hidden, err := s.hide(slices.Concat(system, home), needed)
	if err != nil {
		return nil, err
	}
	argv := []string{
		"--info-fd", "4", "--block-fd", "5",
		"--die-with-parent", "--unshare-pid", "--unshare-ipc", "--unshare-uts",
		"--tmpfs", "/", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
	}
	argv = append(argv, mountArgs(system)...)
	if s.home != "" && s.home != "/" {
		argv = append(argv, "--tmpfs", s.home)
		// A system folder can show the home folder at a second path when a link leads to it.
		for _, m := range system {
			if real := realPath(s.home); !m.link && within(real, m.real) {
				argv = append(argv, "--tmpfs", m.path+strings.TrimPrefix(real, m.real))
			}
		}
	}
	argv = append(argv, mountArgs(home)...)
	argv = append(argv, hidden...)
	mode := "--bind"
	if s.readOnlyWorktree {
		mode = "--ro-bind"
	}
	argv = append(argv, mode, job.WorkDir, job.WorkDir)
	argv = append(argv, "--bind", job.StateDir, job.StateDir)
	for _, p := range job.ReadWrite {
		if _, err := os.Lstat(p); err == nil {
			argv = append(argv, "--bind", p, p)
		}
	}
	argv = append(argv, mountArgs(appendMounts(nil, job.ReadOnly...))...)
	// Last, because a later mount of the same folder would show .git again.
	argv = hideGitEntry(argv, job.WorkDir)
	return append(argv, "--ro-bind", s.launcher, launchPath, "--chdir", job.WorkDir), nil
}

// launchStep is the start of the command line inside the sandbox, before the program.
func (s *Sandbox) launchStep() ([]string, error) {
	if s.socketsClosed {
		return []string{launchPath, launchClosed}, nil
	}
	if err := refuseOpenDesktop(s.socketList); err != nil {
		return nil, err
	}
	return []string{launchPath, launchOpen}, nil
}

// mounts are the read-only parts of the sandbox: those of the system, and those that come after the home folder is
// hidden. agent and check are the program to run; one of them is empty.
func (s *Sandbox) mounts(agent, check string, writable []string) (system, home []mount, err error) {
	system = appendMounts(nil, systemFolders...)
	system = appendMounts(system, runPieces()...)
	count := len(system)
	all := system
	if s.home != "" && s.home != "/" {
		for _, rel := range toolFolders {
			all = appendMounts(all, filepath.Join(s.home, rel))
		}
	}
	for _, dir := range s.readOnly {
		all = appendMounts(all, dir, realPath(dir))
	}
	if agent != "" {
		folders, err := s.programFolders(agent, writable)
		if err != nil {
			return nil, nil, err
		}
		all = appendMounts(all, folders...)
	}
	if check != "" {
		all = append(all, checkMounts(all, check, writable)...)
	}
	return all[:count], all[count:], nil
}

// hide returns the options that hide every protected path a mounted folder would show. A mount over one file does not
// last: it goes away when the host puts a new file in its place, and a path that does not exist yet has nothing to
// mount over. So the folder that holds the path is covered with an empty one, and a path that sits directly in a mounted
// folder is refused.
func (s *Sandbox) hide(mounts []mount, alsoNeeded []string) ([]string, error) {
	var argv []string
	needed := appendMounts(slices.Clone(mounts), alsoNeeded...)
	for _, p := range s.protected {
		for _, place := range places(p) {
			for _, m := range mounts {
				if m.link || !within(place, m.real) && !within(m.real, place) {
					continue
				}
				folder := place
				if m.path != nixStore {
					folder = parentFolder(place, m.real)
				}
				if folder == "" {
					return nil, fmt.Errorf("protected path %q is directly in %q, which the sandbox shows to agents, so it cannot stay hidden: move it to a folder of its own", p, m.path)
				}
				for _, n := range needed {
					if within(n.real, folder) {
						return nil, fmt.Errorf("hiding protected path %q would also hide %q, which agents need: move one of them", p, n.path)
					}
				}
				argv = appendHidden(argv, folder, m.path+strings.TrimPrefix(folder, m.real))
			}
		}
	}
	return argv, nil
}

// parentFolder is the nearest folder that holds place and lies below top, or "" when there is none. When place itself
// holds top, it is place.
func parentFolder(place, top string) string {
	if within(top, place) {
		if place == top {
			return ""
		}
		return place
	}
	for dir := filepath.Dir(place); dir != top; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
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

// appendHidden covers the host's path at its place in the sandbox: a folder with an empty one, and a file, which happens
// only in the Nix store, with an empty file.
func appendHidden(argv []string, path, shown string) []string {
	info, err := os.Lstat(path)
	if err != nil {
		return argv
	}
	if info.IsDir() {
		return append(argv, "--tmpfs", shown)
	}
	return append(argv, "--ro-bind", "/dev/null", shown)
}

// Keep linked worktrees opaque. Only a marked private repository supplies history.
func hideGitEntry(argv []string, workDir string) []string {
	git := filepath.Join(workDir, ".git")
	info, err := os.Lstat(git)
	if err != nil {
		return argv
	}
	if info.IsDir() {
		return mountGitHistory(append(argv, "--tmpfs", git), git)
	}
	return append(argv, "--ro-bind", "/dev/null", git)
}

// programFolders returns the folders to mount so the agent program can load: the one that names it and, for a link, the
// one that holds it. A program inside a folder the job can write needs none, and must get none: the job could have made it
// a link, and its target's folder would be mounted. A folder that holds the home folder is refused, because mounting it
// would show everything in there.
func (s *Sandbox) programFolders(executable string, writable []string) ([]string, error) {
	if inAny(executable, writable) {
		return nil, nil
	}
	dirs := []string{filepath.Dir(filepath.Clean(executable)), filepath.Dir(realPath(executable))}
	for _, dir := range append(dirs, realPath(dirs[0])) {
		if dir == "/" || s.home != "" && (within(s.home, dir) || within(realPath(s.home), dir)) {
			return nil, fmt.Errorf("sandbox executable %q must not sit in / or in a folder that holds the home folder", executable)
		}
	}
	return append(dirs, realPath(dirs[0])), nil
}

// checkMounts are the program file of a check and the file it links to, unless mounts already show them. Unlike an agent
// program, a check can come from any folder, and what sits beside it was not meant for agents. A program inside a folder
// the job can write needs no mount; see programFolders.
func checkMounts(mounts []mount, program string, writable []string) []mount {
	program = filepath.Clean(program)
	real, err := filepath.EvalSymlinks(program)
	if err != nil || inAny(program, writable) {
		return nil
	}
	var out []mount
	for _, m := range []mount{{path: program, real: real, link: program != real}, {path: real, real: real}} {
		if !slices.ContainsFunc(mounts, func(shown mount) bool { return within(m.path, shown.path) }) {
			out = append(out, m)
		}
	}
	return slices.Compact(out)
}

func inAny(path string, folders []string) bool {
	return slices.ContainsFunc(folders, func(dir string) bool { return within(filepath.Clean(path), filepath.Clean(dir)) })
}

func mountGitHistory(argv []string, git string) []string {
	marker, err := os.Lstat(filepath.Join(git, "factory-history"))
	if err != nil || !marker.Mode().IsRegular() {
		return argv
	}
	for _, name := range []string{"HEAD", "index", "packed-refs", "shallow"} {
		path := filepath.Join(git, name)
		if file, err := os.Lstat(path); err == nil && file.Mode().IsRegular() {
			argv = append(argv, "--ro-bind", path, path)
		}
	}
	refs := filepath.Join(git, "refs")
	if dir, err := os.Lstat(refs); err == nil && dir.IsDir() {
		argv = append(argv, "--ro-bind", refs, refs)
	}
	// Mount object buckets separately to exclude objects/info/alternates.
	objects := filepath.Join(git, "objects")
	if dir, err := os.Lstat(objects); err == nil && dir.IsDir() {
		entries, _ := os.ReadDir(objects)
		for _, entry := range entries {
			name := entry.Name()
			bucket := len(name) == 2 && strings.Trim(name, "0123456789abcdef") == ""
			if entry.IsDir() && (name == "pack" || bucket) {
				path := filepath.Join(objects, name)
				argv = append(argv, "--ro-bind", path, path)
			}
		}
	}
	return append(argv, "--remount-ro", git)
}

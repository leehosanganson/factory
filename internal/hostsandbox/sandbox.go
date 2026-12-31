// Package hostsandbox runs an agent or a project check as a normal program on this machine, inside an
// operating-system sandbox that keeps it to its own work folder. It is the host counterpart of the Docker sandbox:
// the agent uses the tools and logins already on the machine, but cannot see other projects, the Worker's own
// files, other Threads, or other people's logins.
//
// The sandbox is platform-specific behind Open and Command. Linux uses bubblewrap (bwrap). Other platforms fail in
// Open, so no Sandbox exists there and nothing runs unconfined by mistake.
package hostsandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Config is the operator's sandbox choice for this Worker.
type Config struct {
	// Home is the operator's home folder. Its contents are hidden, except the tool folders the sandbox mounts read-only.
	Home string
	// ReadOnly lists extra folders to mount read-only. Each must exist and be absolute, and none may be "/", Home, or a
	// folder that contains Home or any Protected path.
	ReadOnly []string
	// Protected lists paths the program must not see at all: the Worker's config and secret files, its projects and
	// repository checkouts, and the results folder that holds every job's worktree and state. When one lies in a folder
	// the sandbox shows, the folder that holds it is hidden, and Open refuses a path for which that is not possible.
	// Each job's own folders are mounted after that, so a job folder may sit inside a protected folder, but a protected
	// path may not sit inside one.
	Protected []string
	// Programs lists the agent programs, so that Open can refuse a protected path beside one before any job runs. One
	// that is not installed is skipped.
	Programs []string
}

// Job describes what one program may use inside the sandbox.
type Job struct {
	// WorkDir is the job's worktree. It is writable at the same path, with Git metadata hidden or read-only.
	WorkDir string
	// StateDir is the Thread's own state folder. It is writable; no other state is mounted.
	StateDir string
	// ReadWrite lists more paths the program may write. Missing paths are skipped. Prefer ReadOnly for logins.
	ReadWrite []string
	// ReadOnly lists more paths the program may read but not change, mounted at the same path. Missing paths are skipped.
	ReadOnly []string
	// Executable is the agent program. Its folder is mounted read-only so the program can load. It is empty for a check:
	// then only the program file itself is mounted.
	Executable string
}

// Sandbox is an opened host sandbox. A nil *Sandbox runs commands unconfined; callers choose that only when the
// operator has not turned the sandbox on.
type Sandbox struct {
	readOnlyWorktree bool
	bwrap            string
	home             string
	readOnly         []string
	protected        []string
	launcher         string // the Factory program, for the last step inside the sandbox
	// socketsClosed is set when the kernel can keep programs from abstract Unix sockets. Otherwise socketList, the
	// kernel's list of sockets, is read before each command.
	socketsClosed bool
	socketList    string
}

// ReadOnlyWorktree returns a per-run copy. Agent state stays writable.
func (s Sandbox) ReadOnlyWorktree() *Sandbox { s.readOnlyWorktree = true; return &s }

// AbstractSocketsOpen reports that programs in the sandbox can reach the abstract Unix sockets of this machine, because
// its kernel is too old to close them.
func (s *Sandbox) AbstractSocketsOpen() bool {
	return !s.socketsClosed
}

// Open checks that the sandbox can run on this machine and returns it. It fails closed: an error means the caller must
// not run agents or checks.
func Open(ctx context.Context, cfg Config) (*Sandbox, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	sb, err := open(cfg)
	if err != nil {
		return nil, err
	}
	if err := sb.probe(ctx, cfg.Programs); err != nil {
		return nil, err
	}
	return sb, nil
}

// probe runs a small command in the sandbox and checks what it would show for each program.
func (s *Sandbox) probe(ctx context.Context, programs []string) error {
	folder, err := os.MkdirTemp("", "factory-sandbox-probe-")
	if err != nil {
		return errors.New("host sandbox probe could not create a folder")
	}
	defer os.RemoveAll(folder)
	work := filepath.Join(folder, "work")
	state := filepath.Join(folder, "state")
	if err := errors.Join(os.Mkdir(work, 0o700), os.Mkdir(state, 0o700)); err != nil {
		return errors.New("host sandbox probe could not create a folder")
	}
	for _, program := range append([]string{""}, programs...) {
		if program, err = findProgram(program, work); err != nil {
			continue
		}
		if _, err := s.argv(Job{WorkDir: work, StateDir: state, Executable: program}, ""); err != nil {
			return err
		}
	}
	var stderr bytes.Buffer
	cmd := s.Command(ctx, Job{WorkDir: work, StateDir: state}, "sh", "-c", "exit 0")
	cmd.Stderr = &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &exit) || strings.TrimSpace(stderr.String()) == "":
		return fmt.Errorf("host sandbox cannot start on this machine: %w", err)
	default:
		return fmt.Errorf("host sandbox cannot start on this machine: %s. Allow unprivileged user namespaces for bubblewrap (on Ubuntu 24.04 this may need an AppArmor profile for bwrap), or turn host_sandbox off", boundedText(stderr.String()))
	}
}

// Command returns the command that runs name with args inside the sandbox, for job. A bare name is found on the host PATH
// first; a relative path such as ./test.sh is found inside the sandbox, from job.WorkDir. The caller sets Dir and Env as usual; Dir should be job.WorkDir. An invalid job or a missing sandbox
// binary makes Start fail, it never runs unconfined.
//
// The command gets its own process group, so a stop kills the group. Callers must keep the SysProcAttr set here: in the
// sandbox it also starts a session of its own, which takes the Worker's terminal away from the program. bubblewrap's
// --new-session would do that too, but it leaves the group, and a stop at the very start would miss the program.
func (s *Sandbox) Command(ctx context.Context, job Job, name string, args ...string) *Cmd {
	cmd, err := s.command(ctx, job, name, args, "")
	if err != nil {
		// The callers replace this error with a general one, so the reason is only here.
		log.Printf("host sandbox did not run a program: %v", err)
		cmd = &Cmd{Cmd: exec.CommandContext(ctx, s.bwrap, name)}
		cmd.Err = err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: s == nil, Setsid: s != nil}
	return cmd
}

func (s *Sandbox) command(ctx context.Context, job Job, name string, args []string, lookup string) (*Cmd, error) {
	if s == nil {
		return &Cmd{Cmd: exec.CommandContext(ctx, name, args...)}, nil
	}
	check := ""
	var err error
	if job.Executable == "" {
		check, err = findProgram(name, job.WorkDir)
	} else {
		job.Executable, err = findProgram(job.Executable, job.WorkDir)
	}
	if err != nil {
		return nil, err
	}
	options, err := s.argv(job, check)
	if err != nil {
		return nil, err
	}
	launch, err := s.launchStep()
	if err != nil {
		return nil, err
	}
	if lookup != "" {
		launch[1] += lookupSuffix
		name = lookup
	}
	argv := append([]string{"--args", "3", "--"}, launch...)
	argv = append(append(argv, name), args...)
	return &Cmd{Cmd: exec.CommandContext(ctx, s.bwrap, argv...), options: options}, nil
}

// findProgram is the absolute path of name, which may be a bare name on PATH or a path relative to workDir.
func findProgram(name, workDir string) (string, error) {
	if name == "" || filepath.IsAbs(name) {
		return name, nil
	}
	if strings.ContainsRune(name, filepath.Separator) {
		return filepath.Join(workDir, name), nil
	}
	found, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("sandbox cannot find %q: %w", name, err)
	}
	return filepath.Abs(found)
}

func validateConfig(cfg Config) error {
	if cfg.Home != "" && !filepath.IsAbs(cfg.Home) {
		return errors.New("host_sandbox home must be an absolute path")
	}
	home := filepath.Clean(cfg.Home)
	for _, p := range cfg.Protected {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("host_sandbox protected path %q must be absolute", p)
		}
		if clean := filepath.Clean(p); clean == "/" || (cfg.Home != "" && clean == home) {
			return fmt.Errorf("host_sandbox protected path %q is too broad", p)
		}
	}
	for _, dir := range cfg.ReadOnly {
		if err := validateFolder(dir, cfg.Home); err != nil {
			return fmt.Errorf("host_sandbox read_only folder %q: %w", dir, err)
		}
		clean := realPath(dir)
		if cfg.Home != "" && within(realPath(home), clean) {
			return fmt.Errorf("host_sandbox read_only folder %q contains the home folder", dir)
		}
		for _, p := range cfg.Protected {
			for _, place := range places(p) {
				if within(place, clean) {
					return fmt.Errorf("host_sandbox read_only folder %q contains protected path %q", dir, p)
				}
			}
		}
	}
	return nil
}

func validateFolder(dir, home string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("must be an absolute path")
	}
	clean := filepath.Clean(dir)
	if clean == "/" || (home != "" && clean == filepath.Clean(home)) {
		return errors.New("is too broad to mount")
	}
	if _, err := os.Stat(clean); err != nil {
		return errors.New("does not exist")
	}
	return nil
}

// realPath is p without links. The part of p that does not exist is kept as written.
func realPath(p string) string {
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	if p == filepath.Dir(p) {
		return p
	}
	return filepath.Join(realPath(filepath.Dir(p)), filepath.Base(p))
}

// places are the paths on the host, without links in their folders, where the content of p is or can appear: p itself
// and, while that is a link, the path it points to.
func places(p string) []string {
	var out []string
	for range 40 {
		p = filepath.Clean(p)
		place := filepath.Join(realPath(filepath.Dir(p)), filepath.Base(p))
		out = append(out, place)
		target, err := os.Readlink(place)
		if err != nil {
			break
		}
		if p = target; !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(place), target)
		}
	}
	return out
}

// within reports whether p is dir or lies inside it. Both must be clean absolute paths.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func boundedText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		s = s[:400]
	}
	return s
}

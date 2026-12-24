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
	// repository checkouts, and the results folder that holds every job's worktree and state. They are hidden after the
	// system and tool folders are mounted. Each job's own folders are mounted after them, so a job folder may sit inside
	// a protected folder, but a protected path may not sit inside one.
	Protected []string
}

// Job describes what one program may use inside the sandbox.
type Job struct {
	// WorkDir is the job's worktree. It is writable at the same path, and its .git entry is hidden.
	WorkDir string
	// StateDir is the Thread's own state folder. It is writable; no other state is mounted.
	StateDir string
	// ReadWrite lists more paths the program may write. Missing paths are skipped. Prefer ReadOnly for logins.
	ReadWrite []string
	// ReadOnly lists more paths the program may read but not change, mounted at the same path. Missing paths are skipped.
	ReadOnly []string
	// Executable is the host path of the program. Its folder is mounted read-only so the program can load.
	Executable string
}

// Sandbox is an opened host sandbox. A nil *Sandbox runs commands unconfined; callers choose that only when the
// operator has not turned the sandbox on.
type Sandbox struct {
	bwrap     string
	home      string
	readOnly  []string
	protected []string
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
	probe, err := os.MkdirTemp("", "factory-sandbox-probe-")
	if err != nil {
		return nil, errors.New("host sandbox probe could not create a folder")
	}
	defer os.RemoveAll(probe)
	work := filepath.Join(probe, "work")
	state := filepath.Join(probe, "state")
	if err := errors.Join(os.Mkdir(work, 0o700), os.Mkdir(state, 0o700)); err != nil {
		return nil, errors.New("host sandbox probe could not create a folder")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return nil, errors.New("host sandbox probe needs sh on PATH")
	}
	shPath, err := filepath.Abs(sh)
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd := sb.Command(ctx, Job{WorkDir: work, StateDir: state, Executable: shPath}, shPath, "-c", "exit 0")
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("host sandbox cannot start on this machine: %s. Allow unprivileged user namespaces for bubblewrap (on Ubuntu 24.04 this may need an AppArmor profile for bwrap), or turn host_sandbox off", boundedText(stderr.String()))
	}
	return sb, nil
}

// Command returns the command that runs name with args inside the sandbox, for job. An empty job.Executable is name. A
// bare name is found on the host PATH first; a relative path such as ./test.sh is found inside the sandbox, from
// job.WorkDir. The caller sets Dir and Env as usual; Dir should be job.WorkDir. An invalid job or a missing sandbox
// binary makes Start fail, it never runs unconfined.
//
// The command gets its own process group, so a stop kills the group. Callers must keep the SysProcAttr set here: in the
// sandbox it also starts a session of its own, which takes the Worker's terminal away from the program. bubblewrap's
// --new-session would do that too, but it leaves the group, and a stop at the very start would miss the program.
func (s *Sandbox) Command(ctx context.Context, job Job, name string, args ...string) *exec.Cmd {
	cmd, err := s.command(ctx, job, name, args)
	if err != nil {
		cmd = exec.CommandContext(ctx, s.bwrap, name)
		cmd.Err = err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: s == nil, Setsid: s != nil}
	return cmd
}

func (s *Sandbox) command(ctx context.Context, job Job, name string, args []string) (*exec.Cmd, error) {
	if s == nil {
		return exec.CommandContext(ctx, name, args...), nil
	}
	if job.Executable == "" {
		job.Executable = name
	}
	if !filepath.IsAbs(job.Executable) {
		if strings.ContainsRune(job.Executable, filepath.Separator) {
			job.Executable = filepath.Join(job.WorkDir, job.Executable)
		} else if found, err := exec.LookPath(job.Executable); err == nil {
			job.Executable = found
		} else {
			return nil, fmt.Errorf("sandbox cannot find %q: %w", job.Executable, err)
		}
	}
	argv, err := s.argv(job)
	if err != nil {
		return nil, err
	}
	argv = append(argv, "--", name)
	return exec.CommandContext(ctx, s.bwrap, append(argv, args...)...), nil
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
			if within(realPath(p), clean) {
				return fmt.Errorf("host_sandbox read_only folder %q contains protected path %q", dir, p)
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

// realPath is the resolved path when the path exists, and the cleaned path otherwise.
func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// within reports whether p is dir or lies inside it. Both must be clean absolute paths.
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func boundedText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "no message from bubblewrap"
	}
	if len(s) > 400 {
		s = s[:400]
	}
	return s
}

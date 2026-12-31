package hostsandbox

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const lookupSuffix = "-lookup"

// CheckProgram reuses the original check's mounts, not the candidate's: mounting
// a host binary for this probe could make a missing command appear available.
func (s *Sandbox) CheckProgram(ctx context.Context, job Job, env []string, check, program string) (missing bool, goVersion string) {
	if program == "" || filepath.Base(program) != program {
		return false, ""
	}
	var status string
	if s == nil {
		for _, entry := range env {
			if path, ok := strings.CutPrefix(entry, "PATH="); ok {
				status = programStatus(program, path, job.WorkDir)
			}
		}
	} else {
		cmd, err := s.command(ctx, job, check, nil, program)
		if err != nil {
			return false, ""
		}
		var out bytes.Buffer
		cmd.Dir, cmd.Env, cmd.Stdout = job.WorkDir, env, &out
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if cmd.Run() != nil {
			return false, ""
		}
		status = out.String()
	}
	if status == "missing" {
		return true, ""
	}
	version, _ := strings.CutPrefix(status, "go")
	return false, version
}

func programStatus(program, path, workdir string) string {
	if path == "" {
		return ""
	}
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			return ""
		}
		candidate := filepath.Join(dir, program)
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if program != "go" {
			return ""
		}
		if _, err := exec.LookPath(candidate); err != nil {
			return ""
		}
		return installedGoVersion(candidate, workdir)
	}
	return "missing"
}

// Read the distribution metadata instead of invoking a wrapper or triggering
// automatic toolchain selection in the project.
func installedGoVersion(candidate, workdir string) string {
	binary, err := filepath.EvalSymlinks(candidate)
	if err != nil || filepath.Base(filepath.Dir(binary)) != "bin" || filepath.Base(binary) != "go" {
		return ""
	}
	root := filepath.Dir(filepath.Dir(binary))
	if root == workdir || strings.HasPrefix(root, workdir+"/") {
		return ""
	}
	file, err := os.OpenFile(filepath.Join(root, "VERSION"), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(file, 32))
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(string(data), "\n")
	if !strings.HasPrefix(first, "go") {
		return ""
	}
	return first
}

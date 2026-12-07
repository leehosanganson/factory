package pi

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Validate makes one tool-free, ephemeral model request. Diagnostics never leave
// the Worker. The provider endpoint and credentials remain Pi-local.
func (r Runner) Validate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if r.Provider == "" || r.Model == "" {
		return errors.New("provider and model required")
	}
	cmd := exec.CommandContext(ctx, r.Executable, "-p", "--no-session", "--no-tools", "--no-extensions", "--no-skills", "--no-mcp", "--no-prompt-templates", "--provider", r.Provider, "--model", r.Model, "--thinking", "off", "Reply only OK.")
	dir, err := os.MkdirTemp("", "factory-model-check-")
	if err != nil {
		return errors.New("validation unavailable")
	}
	defer os.RemoveAll(dir)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "PI_CODING_AGENT_DIR=" + os.Getenv("PI_CODING_AGENT_DIR")}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("model connection validation failed")
	}
	return nil
}

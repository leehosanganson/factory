package hostsandbox

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
)

// Cmd is a command made by Sandbox.Command. Start, Wait, Run and CombinedOutput replace those of exec.Cmd: they also end
// the sandbox's first process, and with it everything in the sandbox, before Wait returns.
type Cmd struct {
	*exec.Cmd
	// options are bubblewrap's. They go through a pipe, so the command line, which the program can read, does not hold
	// the paths in them. They are nil for a command without a sandbox.
	options []string
	// first is process 1 of the sandbox. The kernel ends every process of the sandbox when it ends.
	first atomic.Pointer[os.Process]
}

// Start starts the command. In a sandbox, the program does not run before the Worker holds the sandbox's first process.
func (c *Cmd) Start() error {
	if c.options == nil || c.Err != nil {
		return c.Cmd.Start()
	}
	if cancel := c.Cancel; cancel != nil {
		c.Cancel = func() error {
			err := cancel()
			c.killFirst()
			return err
		}
	}
	c.Env = withoutBuildVCS(c.Env)
	return c.startSandbox()
}

// withoutBuildVCS adds -buildvcs=false to GOFLAGS, keeping other flags. The sandbox hides .git, so "go build" would stop
// with "error obtaining VCS status". A nil env means the Worker's own, which the command would inherit.
func withoutBuildVCS(env []string) []string {
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+1)
	flags := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "GOFLAGS="); ok {
			flags = v
			continue
		}
		out = append(out, kv)
	}
	if flags != "" {
		flags += " "
	}
	return append(out, "GOFLAGS="+flags+"-buildvcs=false")
}

// Wait waits for the command, and then until no process of the sandbox is left. The process group and the parent-death
// signal of bubblewrap are not enough for that: a program that may trace the first process could take it out of both.
func (c *Cmd) Wait() error {
	err := c.Cmd.Wait()
	c.endFirst()
	return err
}

func (c *Cmd) Run() error {
	if err := c.Start(); err != nil {
		return err
	}
	return c.Wait()
}

func (c *Cmd) CombinedOutput() ([]byte, error) {
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	return out.Bytes(), err
}

func (c *Cmd) killFirst() {
	if first := c.first.Load(); first != nil {
		_ = first.Kill()
	}
}

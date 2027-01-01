package pi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	"github.com/leehosanganson/factory/internal/workflow"
)

// shutdownGrace is how long a stopped Pi may take to end its tools and MCP servers. They run in groups of their own, so
// only Pi can end them, and it kills an MCP server that ignores its closed input and SIGTERM after 2.5 seconds.
const shutdownGrace = 3 * time.Second

type Runner struct {
	Executable string
	Provider   string
	Model      string
	// ExtraEnv adds variables, such as a sandbox's proxy, to the environment
	// Pi runs with. Pi's own variables take precedence.
	ExtraEnv []string
	// Sandbox, when set, runs the agent inside the host sandbox, which confines
	// it to its job's folders. Nil runs it unconfined.
	Sandbox *hostsandbox.Sandbox
}

// removeStalePiSessions deletes leftover thread transcripts in stateDir. Only
// regular files matching the transcript pattern are removed; anything else is kept.
func removeStalePiSessions(stateDir string) error {
	matches, err := filepath.Glob(filepath.Join(stateDir, "*_thread.jsonl"))
	if err != nil {
		return err
	}
	for _, path := range matches {
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// job is the host sandbox's view of one run: its worktree, its Thread state, and the agent program.
func (r Runner) job(workDir, stateDir string, readOnly ...string) hostsandbox.Job {
	return hostsandbox.Job{WorkDir: workDir, StateDir: stateDir, ReadOnly: append(loginPaths(), readOnly...), Executable: r.Executable}
}

// loginPaths is Pi's sign-in file and its list of AI servers, in the Worker's own agent folder (PI_CODING_AGENT_DIR).
// Without the list, Pi does not know a server of the operator's own. The folder is not mounted: its settings,
// extensions and packages would load in later runs. Without PI_CODING_AGENT_DIR nothing is mounted, so Pi cannot read
// the operator's own ~/.pi.
func loginPaths() []string {
	agent := os.Getenv("PI_CODING_AGENT_DIR")
	if agent == "" {
		return nil
	}
	return []string{filepath.Join(agent, "auth.json"), filepath.Join(agent, "models.json")}
}

// Run captures Pi print-mode stdout only. The task goes through stdin so Pi
// cannot interpret its contents as an option or an @file argument.
// On cancellation Pi gets a chance to clean up tool groups it tracks. The
// fallback only targets Pi's original group, not arbitrary detached descendants.
func (r Runner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	args := []string{"-p"}
	if task.TextOnly {
		// A reply keeps nothing, so it has no state folder: in the sandbox its throwaway work folder serves.
		task.StateDir = task.WorkDir
		args = append(args, "--no-extensions", "--no-skills", "--no-mcp", "--no-prompt-templates", "--no-tools", "--no-session", "--no-context-files")
	} else {
		// Pi loads the extensions, skills and MCP servers in the agent folder of the Worker's owner. --no-approve leaves
		// out a project's own (.pi and .agents/skills), which could run anything as the Worker.
		args = append(args, "--mode", "json", "--session-dir", task.StateDir, "--no-approve")
		if task.Resume {
			matches, err := filepath.Glob(filepath.Join(task.StateDir, "*_thread.jsonl"))
			if err != nil || len(matches) != 1 {
				return harness.Reply{}, fmt.Errorf("retained Pi %w", harness.ErrSessionUnavailable)
			}
			info, err := os.Lstat(matches[0])
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return harness.Reply{}, fmt.Errorf("retained Pi %w", harness.ErrSessionUnavailable)
			}
			args = append(args, "--session", matches[0])
		} else {
			// A fresh session must not sit beside an unusable retained transcript.
			if err := removeStalePiSessions(task.StateDir); err != nil {
				return harness.Reply{}, err
			}
			args = append(args, "--session-id", "thread")
		}
	}
	if r.Provider != "" && r.Model != "" {
		args = append(args, "--provider", r.Provider, "--model", r.Model)
	}
	cmd := r.Sandbox.Command(ctx, r.job(task.WorkDir, task.StateDir, task.NotesDir), r.Executable, args...)
	cmd.Dir = task.WorkDir
	cmd.Stdin = strings.NewReader(task.Prompt)
	cmd.Env = environment(r.ExtraEnv)
	cmd.Cancel = func() error {
		group := -cmd.Process.Pid
		if err := syscall.Kill(group, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		// WaitDelay can only kill the leader. Keep escalation in Cancel so it
		// still runs if Pi exits while other members of its group remain.
		for end := time.Now().Add(shutdownGrace); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if errors.Is(syscall.Kill(group, 0), syscall.ESRCH) {
				return nil
			}
		}
		if err := syscall.Kill(group, syscall.SIGKILL); !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	output := workflow.NewBoundedOutputWriter(ctx, nil, task.ReplyLimit)
	cmd.Stdout = output
	var stream harness.JSONLines
	failure := ""
	if !task.TextOnly {
		stream.Event = events(task.OnStep, task.Usage, func(text, reason string) {
			failure = reason
			output = workflow.NewBoundedOutputWriter(ctx, nil, task.ReplyLimit)
			_, _ = output.Write([]byte(text))
		})
		cmd.Stdout = &stream
	}
	cmd.Stderr = task.Log
	stderr := &harness.BoundedCapture{Max: maxDiagnosticBytes}
	if task.TextOnly {
		// Without events, Pi prints an error here and only the answer on stdout.
		cmd.Stderr = stderr
		if task.Log != nil {
			cmd.Stderr = io.MultiWriter(task.Log, stderr)
		}
	}
	runErr := harness.RunStarted(cmd, task.Started)
	stream.Flush()
	if runErr != nil {
		if ctx.Err() != nil {
			return harness.Reply{}, ctx.Err()
		}
		if isQuotaExhausted(failure + stderr.String()) {
			return harness.Reply{}, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}
		}
		return harness.Reply{}, errors.New("Pi did not complete successfully")
	}
	if failure != "" {
		if task.Log != nil {
			_, _ = fmt.Fprintln(task.Log, failure)
		}
		if isQuotaExhausted(failure) {
			return harness.Reply{}, harness.ValidationError{Reason: harness.ReasonQuotaExhausted}
		}
		return harness.Reply{}, errors.New("Pi did not complete successfully")
	}
	raw := strings.ToValidUTF8(strings.TrimSuffix(output.String(), workflow.OutputTruncatedMarker), "")
	reply := strings.TrimSpace(workflow.TerminalSafeText(raw))
	return harness.Reply{Text: reply, Truncated: reply != "" && output.Truncated()}, nil
}

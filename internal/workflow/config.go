package workflow

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Config describes the agent process used for each run.
type Config struct {
	Command                string
	Args                   []string
	PipelineChecks         [][]string
	ParallelImplementation *ParallelImplementationConfig
	StateDir               string
	AgentTimeout           string
}

// DefaultConfig returns a copy of the built-in pi command adapter.
func DefaultConfig() Config {
	return Config{
		Command:      "pi",
		Args:         []string{"-p", "--no-session", "--append-system-prompt", "{system_prompt}", "{task}"},
		AgentTimeout: "60m",
	}
}

// Validate checks config fields before they can influence a child process or file path.
func (c Config) Validate() error {
	if _, err := c.AgentTimeoutDuration(); err != nil {
		return err
	}
	if strings.TrimSpace(c.Command) == "" {
		return fmt.Errorf("command must not be empty")
	}
	if strings.ContainsRune(c.Command, 0) {
		return fmt.Errorf("command contains NUL")
	}
	var taskCount, systemPromptCount int
	for i, arg := range c.Args {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("argument %d contains NUL", i)
		}
		taskCount += strings.Count(arg, "{task}")
		systemPromptCount += strings.Count(arg, "{system_prompt}")
	}
	taskCount += strings.Count(c.Command, "{task}")
	systemPromptCount += strings.Count(c.Command, "{system_prompt}")
	if taskCount != 1 {
		return fmt.Errorf("command and arguments must contain {task} exactly once (found %d)", taskCount)
	}
	if systemPromptCount != 1 {
		return fmt.Errorf("command and arguments must contain {system_prompt} exactly once (found %d)", systemPromptCount)
	}
	if err := ValidatePipelineChecks(c.PipelineChecks); err != nil {
		return err
	}
	if c.ParallelImplementation != nil {
		if c.ParallelImplementation.MaxConcurrency < 0 || c.ParallelImplementation.MaxConcurrency > maxParallelSubtasks {
			return fmt.Errorf("parallel_implementation.max_concurrency must be between 0 and %d", maxParallelSubtasks)
		}
	}
	if c.StateDir != "" && !filepath.IsAbs(c.StateDir) {
		return fmt.Errorf("state_dir must be absolute")
	}
	return nil
}

func ValidatePipelineChecks(checks [][]string) error {
	for i, check := range checks {
		if len(check) == 0 {
			return fmt.Errorf("pipeline check %d must not be empty", i)
		}
		if strings.TrimSpace(check[0]) == "" {
			return fmt.Errorf("pipeline check %d executable must not be empty", i)
		}
		for j, arg := range check {
			if strings.ContainsRune(arg, 0) {
				return fmt.Errorf("pipeline check %d argument %d contains NUL", i, j)
			}
		}
	}
	return nil
}

func (c Config) AgentTimeoutDuration() (time.Duration, error) {
	if c.AgentTimeout == "" {
		return 60 * time.Minute, nil
	}
	duration, err := time.ParseDuration(c.AgentTimeout)
	if err != nil {
		return 0, fmt.Errorf("agent_timeout must be a valid duration: %w", err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("agent_timeout must be positive")
	}
	return duration, nil
}

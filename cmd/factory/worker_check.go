package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	restserver "github.com/leehosanganson/factory/internal/server"
	workerruntime "github.com/leehosanganson/factory/internal/worker/runtime"
)

// imageWorkerConfig is where an image of the Worker has its config.
const imageWorkerConfig = "/etc/factory/remote-worker.json"

const workerCheckUsage = "usage: factory worker check [--config <absolute-path>] [--json]"

// runWorkerCheck says what this computer has and what it lacks to work for Factory. It changes nothing.
func runWorkerCheck(args []string, out io.Writer) error {
	w, err := newWorkerService(out)
	if err != nil {
		return err
	}
	path, asJSON := "", false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--json" && !asJSON:
			asJSON = true
		case args[i] == "--config" && path == "" && i+1 < len(args) && filepath.IsAbs(args[i+1]):
			i++
			path = args[i]
		default:
			return errors.New(workerCheckUsage)
		}
	}
	// The sandbox logs what a program said, and that is not for this output.
	before := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(before)

	in := workerruntime.WorkerCheckInput{Image: os.Getenv("FACTORY_IMAGE_ROLE") == "remote-worker"}
	switch {
	case path != "":
	case in.Image:
		path = imageWorkerConfig
	default:
		path = w.config
	}
	config, err := restserver.LoadRemoteWorkerConfig(path)
	if err == nil {
		in.Config = &config
	} else if _, missing := os.Lstat(path); !errors.Is(missing, os.ErrNotExist) {
		in.Invalid = true
	}
	if path == w.config && !in.Image {
		w.useServiceEnvironment(in.Config == nil && !in.Invalid)
	}
	ctx, stop := foregroundContext()
	defer stop()
	result, err := workerruntime.CheckWorker(ctx, in)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return errors.New("stopped before the check was complete")
	}
	if asJSON {
		encoder := json.NewEncoder(out)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(result)
	} else {
		err = sayWorkerCheck(out, result)
	}
	if err != nil {
		return err
	}
	if !result.Works {
		return errors.New("this Worker is not ready")
	}
	return nil
}

// useServiceEnvironment looks with the PATH and the folders that the service gives the Worker, which can differ from those
// of the shell. Without a service the Worker has only what the shell gives it, unless joining would still make one.
func (w workerService) useServiceEnvironment(willJoin bool) {
	unit, err := os.ReadFile(w.unit)
	if err != nil || !strings.HasPrefix(string(unit), workerHeader) {
		if willJoin && runtime.GOOS == "linux" {
			useAgentFolders()
		}
		return
	}
	// A key that only this shell has is no key of the service.
	for _, name := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR", "CODEX_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY", "PI_CODING_AGENT_DIR"} {
		_ = os.Unsetenv(name)
	}
	for line := range strings.Lines(string(unit)) {
		if quoted, ok := strings.CutPrefix(strings.TrimSpace(line), "Environment="); ok {
			if entry, err := strconv.Unquote(quoted); err == nil {
				name, value, _ := strings.Cut(strings.ReplaceAll(entry, "%%", "%"), "=")
				_ = os.Setenv(name, value)
			}
		}
	}
}

func sayWorkerCheck(out io.Writer, result workerruntime.WorkerCheck) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Profile: %s %s\n", result.Profile, result.Version)
	part := ""
	for _, point := range result.Points {
		if point.Part != part {
			part = point.Part
			fmt.Fprintf(&text, "\n%s%s\n", strings.ToUpper(part[:1]), part[1:])
		}
		fmt.Fprintf(&text, "  %-8s %s: %s.\n", point.State, point.Name, point.Words)
		if point.Fix != "" {
			fmt.Fprintf(&text, "           Fix: %s\n", point.Fix)
		}
	}
	if result.Works {
		words := "Ready to take work with"
		if !result.Sandbox {
			words = "Works without a sandbox, with"
		}
		fmt.Fprintf(&text, "\n%s %s.\n", words, strings.Join(result.Agents, ", "))
	}
	_, err := io.WriteString(out, text.String())
	return err
}

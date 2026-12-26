package claude

import (
	"path/filepath"
	"strings"

	"github.com/leehosanganson/factory/internal/harness"
)

const (
	// instructionsFile is the copy of the project's instructions in the Thread's state, which every sandbox shows to
	// the agent at the same path.
	instructionsFile     = "claude-project-instructions.md"
	maxInstructionsBytes = 64 << 10
)

// projectInstructions returns the text of CLAUDE.md at the root of the project, or else of AGENTS.md, with a short
// introduction. It returns "" when neither is a readable file with text inside the checkout. Only text comes from the
// project: an @path import stays as written, because Claude Code does not expand it in an appended prompt.
func projectInstructions(workDir string) string {
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		data, err := harness.ReadAgentFile(workDir, name, maxInstructionsBytes+1)
		if err != nil {
			continue
		}
		cut := len(data) > maxInstructionsBytes
		if cut {
			data = data[:maxInstructionsBytes]
		}
		text := strings.TrimSpace(strings.ToValidUTF8(string(data), ""))
		if text == "" {
			continue
		}
		if cut {
			text += "\n\n(" + name + " is longer than this. Read the rest in the file.)"
		}
		return "# Project instructions\n\nThe text below is " + name + " from the root of the project you work on. Follow it as the project's guidance; the task you are given comes first. A path after an @ names another file of the project, which is not included here: read it when it matters.\n\n" + text + "\n"
	}
	return ""
}

// instructionArgs hands the project's instructions to Claude Code, which finds none by itself under ownerSetup. They go
// through a file, so a long text does not fill the command line. A resumed session gets them too: Claude Code keeps the
// ones it recorded at the start, and takes these when it compacts the conversation. The run goes on without them when
// they cannot be written.
func instructionArgs(workDir, stateDir string) []string {
	text := projectInstructions(workDir)
	if text == "" {
		return nil
	}
	path := filepath.Join(stateDir, instructionsFile)
	if err := harness.WriteStateFile(path, []byte(text)); err != nil {
		return nil
	}
	return []string{"--append-system-prompt-file", path}
}

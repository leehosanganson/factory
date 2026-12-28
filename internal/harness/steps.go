package harness

import (
	"bytes"
	"regexp"
)

const (
	StepReading   = "reading"
	StepEditing   = "editing"
	StepRunning   = "running"
	StepTesting   = "testing"
	StepSearching = "searching"
	StepPlanning  = "planning"
	StepHelping   = "helping"
	StepWorking   = "working"
	StepThinking  = "thinking"
)

func ValidStep(code string) bool {
	switch code {
	case StepReading, StepEditing, StepRunning, StepTesting, StepSearching, StepPlanning, StepHelping, StepWorking, StepThinking:
		return true
	}
	return false
}

// Match programs at command boundaries, not mentions in arguments or file names.
var testCommand = regexp.MustCompile(`(?:^|[;&|\n])\s*(?:[A-Za-z_][A-Za-z0-9_]*=\S+\s+)*(?:(?:npx|bunx|uv run|pnpm exec)\s+)?(?:[^\s;&|]*/)?(?:(?:go|cargo|make|npm|yarn|pnpm|bun|dotnet|gradle|gradlew|mvn)\s+(?:run\s+)?test|(?:python3?\s+-m\s+)?(?:pytest|unittest)|playwright\s+test|vitest|jest|node\s+--test)(?:$|[\s;&|])`)

func ToolStep(code, command string) string {
	if code == "" {
		return StepWorking
	}
	if code == StepRunning && testCommand.MatchString(command) {
		return StepTesting
	}
	return code
}

// JSONLines drains stdout even when an event is malformed or too large. The
// adapter decodes each complete line before the buffer is reused.
type JSONLines struct {
	Event func([]byte)
	line  []byte
	skip  bool
}

func (s *JSONLines) Write(p []byte) (int, error) {
	const maxLine = 2 << 20
	n := len(p)
	for len(p) > 0 {
		part, rest, complete := bytes.Cut(p, []byte{'\n'})
		if len(s.line)+len(part) > maxLine {
			s.skip = true
		}
		if !s.skip {
			s.line = append(s.line, part...)
		}
		if complete {
			s.Flush()
		}
		p = rest
	}
	return n, nil
}

func (s *JSONLines) Flush() {
	if !s.skip && len(s.line) > 0 {
		s.Event(s.line)
	}
	s.line = s.line[:0]
	s.skip = false
}

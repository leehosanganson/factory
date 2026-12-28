package pi

import (
	"encoding/json"
	"github.com/leehosanganson/factory/internal/harness"
	"strings"
)

var toolSteps = map[string]string{
	"read":                harness.StepReading,
	"ls":                  harness.StepReading,
	"find":                harness.StepReading,
	"grep":                harness.StepReading,
	"search":              harness.StepReading,
	"list":                harness.StepReading,
	"edit":                harness.StepEditing,
	"write":               harness.StepEditing,
	"bash":                harness.StepRunning,
	"shell":               harness.StepRunning,
	"web_search":          harness.StepSearching,
	"fetch_content":       harness.StepSearching,
	"get_search_content":  harness.StepSearching,
	"source_check":        harness.StepSearching,
	"web_fetch":           harness.StepSearching,
	"todo":                harness.StepPlanning,
	"plan":                harness.StepPlanning,
	"subagent":            harness.StepHelping,
	"subagent_supervisor": harness.StepHelping,
}

func events(onStep func(string), reply func(string)) func([]byte) {
	active := 0
	return func(line []byte) {
		var event struct {
			Type, ToolName string
			Args           struct{ Command string }
			Message        struct {
				Role    string
				Content []struct{ Type, Text string }
			}
		}
		if json.Unmarshal(line, &event) != nil {
			return
		}
		if event.Type == "message_end" && event.Message.Role == "assistant" {
			var text strings.Builder
			for _, block := range event.Message.Content {
				if block.Type == "text" {
					text.WriteString(block.Text)
					text.WriteByte('\n')
				}
			}
			reply(text.String())
		}
		if onStep == nil {
			return
		}
		switch event.Type {
		case "agent_start":
			onStep(harness.StepThinking)
		case "tool_execution_start":
			active++
			onStep(harness.ToolStep(toolSteps[event.ToolName], event.Args.Command))
		case "tool_execution_end":
			active = max(0, active-1)
			if active == 0 {
				onStep(harness.StepThinking)
			}
		}
	}
}

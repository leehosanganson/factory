package pi

import (
	"encoding/json"
	"strings"

	"github.com/leehosanganson/factory/internal/harness"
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

// events gives the text of each answer to reply. In JSON mode Pi ends with status 0 even when the model failed or its
// answer was cut short, so the reason comes with the text. A retry ends with a new answer, so the last one counts.
func events(onStep func(string), usage *harness.UsageLog, reply func(text, failure string)) func([]byte) {
	active := 0
	return func(line []byte) {
		var event struct {
			Type, ToolName string
			Args           struct{ Command string }
			Message        struct {
				Role, StopReason, ErrorMessage string
				Model, Usage                   json.RawMessage
				Content                        []struct{ Type, Text string }
			}
		}
		if json.Unmarshal(line, &event) != nil {
			return
		}
		if event.Type == "message_end" && event.Message.Role == "assistant" {
			var counts struct{ Input, CacheRead, Output *int64 }
			// Malformed telemetry must not lose the answer or its failure status.
			var model string
			_ = json.Unmarshal(event.Message.Model, &model)
			if err := json.Unmarshal(event.Message.Usage, &counts); err == nil || event.Message.Usage == nil {
				usage.Add(harness.Usage{Model: model, Input: counts.Input, Cached: counts.CacheRead, Output: counts.Output})
			} else {
				usage.Add(harness.Usage{})
			}
			var text strings.Builder
			for _, block := range event.Message.Content {
				if block.Type == "text" {
					text.WriteString(block.Text)
					text.WriteByte('\n')
				}
			}
			failure := ""
			switch reason := event.Message.StopReason; reason {
			case "error", "aborted":
				if failure = event.Message.ErrorMessage; failure == "" {
					failure = "Request " + reason
				}
			case "length":
				failure = "Response was truncated: the model reached its output token limit."
			}
			reply(text.String(), failure)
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

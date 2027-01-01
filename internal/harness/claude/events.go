package claude

import (
	"encoding/json"
	"strings"

	"github.com/leehosanganson/factory/internal/harness"
)

var toolSteps = map[string]string{
	"Read":          harness.StepReading,
	"Glob":          harness.StepReading,
	"Grep":          harness.StepReading,
	"LS":            harness.StepReading,
	"Edit":          harness.StepEditing,
	"Write":         harness.StepEditing,
	"MultiEdit":     harness.StepEditing,
	"NotebookEdit":  harness.StepEditing,
	"Bash":          harness.StepRunning,
	"PowerShell":    harness.StepRunning,
	"WebSearch":     harness.StepSearching,
	"WebFetch":      harness.StepSearching,
	"TodoWrite":     harness.StepPlanning,
	"EnterPlanMode": harness.StepPlanning,
	"ExitPlanMode":  harness.StepPlanning,
	"TaskCreate":    harness.StepPlanning,
	"TaskUpdate":    harness.StepPlanning,
	"TaskList":      harness.StepPlanning,
	"TaskGet":       harness.StepPlanning,
	"Agent":         harness.StepHelping,
	"Task":          harness.StepHelping,
	"TeamCreate":    harness.StepHelping,
	"SendMessage":   harness.StepHelping,
}

func events(onStep func(string), usage *harness.UsageLog, reply func(string)) func([]byte) {
	active := 0
	var model string
	return func(line []byte) {
		var event struct {
			Type, Subtype string
			Result        *string
			Message       struct {
				Content []struct {
					Type, Name string
					Input      struct{ Command string }
				}
			}
		}
		if json.Unmarshal(line, &event) != nil {
			return
		}
		switch event.Type {
		case "system":
			if event.Subtype == "init" {
				var init struct{ Model string }
				if json.Unmarshal(line, &init) == nil {
					model = init.Model
				}
			}
		case "result":
			// The result already totals the turn. Assistant messages would double count it.
			var result struct {
				Model      string
				ModelUsage map[string]json.RawMessage
				Usage      struct {
					Input  *int64 `json:"input_tokens"`
					Cached *int64 `json:"cache_read_input_tokens"`
					Output *int64 `json:"output_tokens"`
				}
			}
			if json.Unmarshal(line, &result) == nil {
				if result.Model != "" {
					model = result.Model
				} else if len(result.ModelUsage) == 1 {
					for id := range result.ModelUsage {
						model = id
					}
				} else if len(result.ModelUsage) > 1 {
					model = ""
				}
				usage.Add(harness.Usage{Model: model, Input: result.Usage.Input, Cached: result.Usage.Cached, Output: result.Usage.Output})
			}
		}
		if event.Type == "result" && event.Result != nil {
			reply(*event.Result)
			return
		}
		if onStep == nil {
			return
		}
		if event.Type == "system" && event.Subtype == "init" {
			onStep(harness.StepThinking)
		}
		for _, block := range event.Message.Content {
			switch {
			case event.Type == "assistant" && block.Type == "tool_use":
				active++
				onStep(harness.ToolStep(toolSteps[block.Name], block.Input.Command))
			case event.Type == "user" && block.Type == "tool_result":
				active = max(0, active-1)
				if active == 0 {
					onStep(harness.StepThinking)
				}
			}
		}
	}
}

// limitReader finds out from Claude Code's events whether a run failed because the plan's limit is used up. An error
// result holds the service's message; an answer and a tool's output are never read.
type limitReader struct {
	rejected, reached bool
}

func (l *limitReader) read(line []byte) {
	var event struct {
		Type, Result string
		IsError      bool `json:"is_error"`
		Limit        struct {
			Status       string
			UsingOverage bool `json:"isUsingOverage"`
		} `json:"rate_limit_info"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	switch event.Type {
	case "rate_limit_event":
		l.rejected = event.Limit.Status == "rejected" && !event.Limit.UsingOverage
	case "result":
		// A rejected request can be followed by another error, which then ends the run.
		l.reached = event.IsError && (isQuotaExhausted(event.Result) || l.rejected && strings.Contains(strings.ToLower(event.Result), "limit") && !harness.ShortLimit(event.Result))
	}
}

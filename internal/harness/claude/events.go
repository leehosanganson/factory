package claude

import (
	"encoding/json"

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

func events(onStep func(string), reply func(string)) func([]byte) {
	active := 0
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

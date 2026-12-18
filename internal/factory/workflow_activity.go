package factory

import (
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/workflow"
)

type workflowActivityEvent struct {
	Type    string
	Stage   string
	Message string
}

func workflowProgressSummary(events []workflowActivityEvent, activeStage string) string {
	if !validWorkflowStage(activeStage) {
		return "Workflow in progress"
	}
	activity := stageProgressFallback(activeStage)
	for _, event := range events {
		if event.Stage != activeStage {
			continue
		}
		switch event.Type {
		case "stage.started":
			activity = stageProgressFallback(activeStage)
		case "stage.status":
			if status := workflowStatusSummary(event.Message); status != "" {
				activity = activeStage + " · " + status
			}
		case "stage.completed":
			activity = activeStage + " completed"
		case "stage.failed":
			activity = activeStage + " failed"
		}
	}
	return activity
}

func stageProgressFallback(stage string) string {
	if validWorkflowStage(stage) {
		return stage + " in progress"
	}
	return "Workflow in progress"
}

func validWorkflowStage(stage string) bool { return workflow.IsWorkflowStage(stage) }

func workflowStatusSummary(message string) string {
	fields := strings.Fields(message)
	if len(fields) > 0 && strings.HasPrefix(fields[0], "stage=") {
		fields = fields[1:]
	}
	if len(fields) > 0 {
		if _, err := time.Parse(time.RFC3339, fields[0]); err == nil {
			fields = fields[1:]
		}
	}
	return sanitizeSecondaryStatus(strings.Join(fields, " "))
}

func jobWorkflowProgress(events []SessionEvent) string {
	var stage string
	var stageEvents []workflowActivityEvent
	for _, event := range events {
		fields := strings.Fields(event.Message)
		eventStage := ""
		if len(fields) > 0 && strings.HasPrefix(fields[0], "stage=") {
			eventStage = strings.TrimPrefix(fields[0], "stage=")
		}
		if event.Type == "stage.started" && validWorkflowStage(eventStage) {
			stage = eventStage
			stageEvents = append(stageEvents, workflowActivityEvent{Type: event.Type, Stage: stage, Message: event.Message})
			continue
		}
		if eventStage == stage && validWorkflowStage(stage) {
			stageEvents = append(stageEvents, workflowActivityEvent{Type: event.Type, Stage: stage, Message: event.Message})
		}
	}
	if !validWorkflowStage(stage) {
		return ""
	}
	return workflowProgressSummary(stageEvents, stage)
}

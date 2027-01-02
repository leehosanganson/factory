package workflow

import (
	"embed"
	"fmt"
	"slices"
	"strings"
)

//go:embed prompts/*.md
var embeddedPrompts embed.FS

var promptStages = append(slices.Clone(workflowStages), "status")

func LoadPrompt(stage string) (string, error) {
	if !slices.Contains(promptStages, stage) {
		return "", fmt.Errorf("unknown prompt stage %q", stage)
	}
	content, err := embeddedPrompts.ReadFile("prompts/" + stage + ".md")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(content)), nil
}

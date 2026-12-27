package restjobs

import "strings"

// AgentBrief is what an admin wrote about an agent: its name, its responsibility and how it should behave. A claim
// keeps the brief it started with.
type AgentBrief struct {
	Name         string `json:"name,omitempty"`
	Role         string `json:"role,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// Prompt is the text that goes before everything else the agent is told. It is empty when the agent has neither a
// responsibility nor instructions, so the prompt of such an agent does not change at all.
func (b AgentBrief) Prompt() string {
	if b.Role == "" && b.Instructions == "" {
		return ""
	}
	var out strings.Builder
	out.WriteString("You are one of the agents of a team that works in Factory.")
	if b.Name != "" {
		out.WriteString(" Your name is \"" + b.Name + "\".")
	}
	if b.Role != "" {
		out.WriteString(" Your responsibility: " + b.Role)
	}
	out.WriteString("\n\n")
	if b.Instructions != "" {
		out.WriteString("An admin of the team wrote how you should work:\n\n" + b.Instructions + "\n\n")
	}
	out.WriteString("This adds to your own setup and the project's rules, and does not replace them. The work itself follows.\n\n")
	return out.String()
}

package restserver

import (
	"regexp"
	"strings"
)

const MaxCapabilities = 32

type CapabilityDeclaration struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Check string `json:"check"`
	Name  string `json:"name,omitempty"`
}

var capabilityLabel = regexp.MustCompile(`^[\pL\pN\pM ._+#()&'-]{1,64}$`)
var executableName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

// ValidCapability checks the public fields both locally and at the Controller boundary.
func ValidCapability(id, kind, label string) bool {
	return remoteWorkerProfileNamePattern.MatchString(id) && (kind == "tool" || kind == "skill") && strings.TrimSpace(label) == label && capabilityLabel.MatchString(label)
}

func validDeclarations(profile RemoteHarnessConfig) bool {
	if len(profile.Capabilities) > MaxCapabilities || profile.Adapter == "" && len(profile.Capabilities) > 0 {
		return false
	}
	seen := map[string]bool{}
	for _, c := range profile.Capabilities {
		if seen[c.ID] || !ValidCapability(c.ID, c.Kind, c.Label) {
			return false
		}
		seen[c.ID] = true
		switch c.Check {
		case "declared":
			if c.Name != "" {
				return false
			}
		case "executable":
			if c.Kind != "tool" || !executableName.MatchString(c.Name) {
				return false
			}
		case "skill":
			if c.Kind != "skill" || !remoteWorkerProfileNamePattern.MatchString(c.Name) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

package restapi

import (
	"fmt"
	"strings"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (h *Handler) contribution(id, agent string) projectsfolder.Contribution {
	c := projectsfolder.Contribution{Person: id, Agent: agent}
	if name := h.personName(id); name != id && projectsfolder.ValidHistoryName(name) {
		c.Name = name
	}
	if agent != "" {
		c.Label = h.sharedAgentLabel(agent)
	}
	return c
}

func (h *Handler) pageCredits(id, agent string) string {
	return projectsfolder.EncodeContributors([]projectsfolder.Contribution{h.contribution(id, agent)})
}

type pageVersion struct {
	projectsfolder.Version
	FullWho string `json:"full_who,omitempty"`
}

func (h *Handler) pageVersion(v projectsfolder.Version, reader string, hideSubject bool) pageVersion {
	credits := projectsfolder.DecodeContributors(v.Credits)
	v.Credits = ""
	if hideSubject {
		v.Description = "Saved version"
	} else {
		// Old subjects were written from the point of view of the person saving.
		if strings.HasPrefix(v.Description, "You edited ") {
			v.Description = "Edited " + strings.TrimPrefix(v.Description, "You edited ")
		}
		if strings.HasPrefix(v.Description, "You restored ") {
			v.Description = "Restored " + strings.TrimPrefix(v.Description, "You restored ")
		}
	}
	if v.Who != "Factory" {
		v.Who = projectsfolder.BeforeNames
	}
	var names []string
	for _, c := range credits {
		name := h.personName(c.Person)
		if name == c.Person {
			name = c.Name
		}
		if !projectsfolder.ValidHistoryName(name) || name == c.Person || strings.EqualFold(name, "You") {
			name = "Someone"
		}
		if c.Person == reader {
			name = "You"
		}
		if c.Agent != "" {
			label := h.sharedAgentLabel(c.Agent)
			if label == "" {
				label = c.Label
			}
			if label == "" {
				label = "An agent"
			}
			name = label + ", kept by " + name
		}
		names = append(names, name)
	}
	result := pageVersion{Version: v}
	switch len(names) {
	case 0:
	case 1:
		result.Who = names[0]
	case 2:
		result.Who = strings.Join(names, " and ")
	default:
		result.FullWho = strings.Join(names, "; ")
		result.Who = fmt.Sprintf("%s, %s and %d other", names[0], names[1], len(names)-2)
		if len(names) > 3 {
			result.Who += "s"
		}
	}
	return result
}

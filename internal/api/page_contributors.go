package restapi

import (
	"fmt"
	"strings"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (h *Handler) contribution(id, agent string) projectsfolder.Contribution {
	c := projectsfolder.Contribution{Person: id, Agent: agent}
	if name := h.PersonName(id); name != id && projectsfolder.ValidHistoryName(name) {
		c.Name = name
	}
	if agent != "" && agent != automaticAgentID {
		c.Label = agentLabel(agent, h.agentStatuses())
	}
	return c
}

func (h *Handler) pageCredits(id, agent string) string {
	return projectsfolder.EncodeContributors([]projectsfolder.Contribution{h.contribution(id, agent)})
}

// pageMaker is one person who wrote in a version, or the agent whose changes that person approved.
type pageMaker struct {
	Name  string `json:"name"`
	Agent string `json:"agent,omitempty"`
	// Direct is true for a connected agent that wrote for a person itself; Name then names both.
	Direct bool `json:"direct,omitempty"`
}

type pageVersion struct {
	projectsfolder.Version
	Makers []pageMaker `json:"makers,omitempty"`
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
	var makers []pageMaker
	statuses := h.agentStatuses()
	for _, c := range credits {
		name := h.PersonName(c.Person)
		if name == c.Person {
			name = c.Name
		}
		if !projectsfolder.ValidHistoryName(name) || name == c.Person || strings.EqualFold(name, "You") {
			name = "Someone"
		}
		if c.Person == reader {
			name = "you"
		}
		maker := pageMaker{Name: name}
		switch {
		case c.Direct:
			name = c.Label + ", for " + name
			maker.Name, maker.Direct = name, true
		case c.Agent != "":
			label := agentLabel(c.Agent, statuses)
			if label == "" {
				label = c.Label
			}
			if label == "" || c.Agent == automaticAgentID {
				label = "An agent"
			}
			maker.Agent = label
			name = label + ", approved by " + name
		}
		names = append(names, name)
		makers = append(makers, maker)
	}
	result := pageVersion{Version: v, Makers: makers}
	switch len(names) {
	case 0:
	case 1:
		result.Who = names[0]
	case 2:
		result.Who = strings.Join(names, " and ")
	default:
		result.Who = fmt.Sprintf("%s, %s and %d other", names[0], names[1], len(names)-2)
		if len(names) > 3 {
			result.Who += "s"
		}
	}
	return result
}

package restjobs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxCriteria  = 30
	criterionGap = 1024
)

var ErrCriterionConflict = errors.New("criterion revision changed")

type Criterion struct {
	ID, Text                 string
	Checked                  bool
	CheckedBy, CheckedByKind string
	CheckedAt                time.Time
	Revision                 int64
	position                 int64
	createdBy, createdByKind string
	createdAt, updatedAt     time.Time
}

// The idempotency record includes the original checklist even after edits.
type threadAdmission struct {
	Request
	Criteria []string `json:"criteria,omitempty"`
}

type CriteriaSummary struct {
	Open  int `json:"open"`
	Total int `json:"total"`
}

func SummarizeCriteria(lines []Criterion) *CriteriaSummary {
	if len(lines) == 0 {
		return nil
	}
	summary := &CriteriaSummary{Total: len(lines)}
	for _, line := range lines {
		if !line.Checked {
			summary.Open++
		}
	}
	return summary
}

type CriterionChange struct {
	ID           string
	Text         *string
	Checked      *bool
	Revision     int64
	Above, Below string
	Delete       bool
	// Agent is the connected agent acting for the authorized person, if any.
	Agent string
}

func criterionText(s string) (string, error) {
	if !utf8.ValidString(s) || strings.ContainsAny(s, "\x00\r\n\v\f\u0085\u2028\u2029") {
		return "", ErrInvalidInput
	}
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > 500 {
		return "", ErrInvalidInput
	}
	return s, nil
}

func normalizeCriteria(input []string) ([]string, error) {
	if len(input) > maxCriteria {
		return nil, ErrInvalidInput
	}
	var out []string
	for _, s := range input {
		text, err := criterionText(s)
		if err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, nil
}

func initialCriteria(input []string, person, agent string) ([]Criterion, error) {
	var lines []Criterion
	for _, text := range input {
		var err error
		lines, _, err = (CriterionChange{Text: &text, Agent: agent}).apply(lines, person)
		if err != nil {
			return nil, err
		}
	}
	return lines, nil
}

func criterionIndex(lines []Criterion, id string) int {
	return slices.IndexFunc(lines, func(c Criterion) bool { return c.ID == id })
}

// changer is who makes the change: the agent, or the person.
func (c CriterionChange) changer(person string) Changer {
	if c.Agent != "" {
		return Changer{ChangerAgent, c.Agent}
	}
	return Changer{ChangerPerson, person}
}

// apply works on a private copy while the store holds the ticket lock.
func (c CriterionChange) apply(lines []Criterion, person string) ([]Criterion, Criterion, error) {
	var line Criterion
	now := time.Now().UTC().Truncate(time.Microsecond)
	changer := c.changer(person)
	by, kind := changer.ID, changer.Kind
	moving := c.Above != "" || c.Below != ""
	if c.Above != "" && c.Below != "" {
		return nil, line, ErrInvalidInput
	}
	if c.ID == "" {
		if len(lines) >= maxCriteria || c.Text == nil || c.Checked != nil || c.Delete || c.Revision != 0 {
			return nil, line, ErrInvalidInput
		}
		text, err := criterionText(*c.Text)
		if err != nil {
			return nil, line, err
		}
		id, err := newJobID()
		if err != nil {
			return nil, line, err
		}
		line = Criterion{ID: id, Text: text, Revision: 1, createdAt: now, createdBy: by, createdByKind: kind, updatedAt: now}
	} else {
		i := criterionIndex(lines, c.ID)
		if i < 0 {
			return nil, line, ErrNotFound
		}
		line = lines[i]
		if c.Delete {
			return slices.Delete(lines, i, i+1), line, nil
		}
		if !moving {
			if c.Revision < 1 || c.Text == nil && c.Checked == nil {
				return nil, line, ErrInvalidInput
			}
			if line.Revision != c.Revision {
				return nil, line, ErrCriterionConflict
			}
			if c.Text != nil {
				text, err := criterionText(*c.Text)
				if err != nil {
					return nil, line, err
				}
				line.Text = text
			}
			if c.Checked != nil {
				line.Checked = *c.Checked
			}
			if lines[i].Checked && line.Text != lines[i].Text {
				line.Checked = false
			}
			if line == lines[i] {
				return lines, line, nil
			}
			if line.Checked {
				line.CheckedBy, line.CheckedByKind, line.CheckedAt = by, kind, now
			} else {
				line.CheckedBy, line.CheckedByKind, line.CheckedAt = "", "", time.Time{}
			}
			line.Revision++
			line.updatedAt = now
			lines[i] = line
			return lines, line, nil
		}
		if c.Above == c.ID || c.Below == c.ID || c.Text != nil || c.Checked != nil {
			return nil, line, ErrInvalidInput
		}
		lines = slices.Delete(lines, i, i+1)
	}
	at := len(lines)
	if moving {
		at = criterionIndex(lines, c.Above+c.Below)
		if at < 0 {
			return nil, Criterion{}, ErrNotFound
		}
		if c.Below != "" {
			at++
		}
	}
	lines = slices.Insert(lines, at, line)
	if c.ID != "" {
		if (at == 0 || lines[at-1].position < line.position) && (at == len(lines)-1 || line.position < lines[at+1].position) {
			return lines, line, nil
		}
		line.Revision++
		line.updatedAt = now
	}
	var left int64
	if at > 0 {
		left = lines[at-1].position
	}
	right := left + 2*criterionGap
	if at+1 < len(lines) {
		right = lines[at+1].position
	}
	if right-left <= 1 {
		for i := range lines {
			lines[i].position = int64(i+1) * criterionGap
		}
		line.position = lines[at].position
	} else {
		line.position = left + (right-left)/2
	}
	lines[at] = line
	return lines, line, nil
}

func (m *LocalManager) ThreadCriteria(_ context.Context, id string) ([]Criterion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.threads[id]; t != nil {
		return slices.Clone(t.criteria), nil
	}
	return nil, nil
}

func (m *LocalManager) ChangeCriterionAs(id, actor string, operator bool, change CriterionChange) (Criterion, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return Criterion{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.changeThreadLocked(id, actor, operator)
	if err != nil {
		return Criterion{}, err
	}
	next, line, err := change.apply(slices.Clone(t.criteria), actor)
	if err == nil && !slices.Equal(next, t.criteria) {
		t.criteria = next
		t.mark(change.changer(actor))
		m.touchThreadLocked(id)
	}
	return line, err
}

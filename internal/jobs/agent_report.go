package restjobs

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The states of an agent's report. They describe its turn and never approve or complete anything.
const (
	ReportFinished = "finished"
	ReportPartial  = "partial"
	ReportNeedsYou = "needs_you"
)

// MaxAgentReportBytes bounds the file an agent hands in. The longest valid report is smaller, also with escapes.
const MaxAgentReportBytes = 96 << 10

// AgentReport is what an agent hands in about its turn. Its limits count Unicode characters.
type AgentReport struct {
	State   string `json:"state"`
	Result  string `json:"result,omitempty"`
	Left    string `json:"left,omitempty"`
	Details string `json:"details,omitempty"`
	// Blocker, Tried, Need, Steps, Choices and Pick belong to ReportNeedsYou. Need is the question people see first.
	Blocker string         `json:"blocker,omitempty"`
	Tried   string         `json:"tried,omitempty"`
	Need    string         `json:"need,omitempty"`
	Steps   string         `json:"steps,omitempty"`
	Choices []AnswerChoice `json:"choices,omitempty"`
	// Pick is the position, from 1, of the choice the agent prefers. It selects nothing.
	Pick int `json:"pick,omitempty"`
}

// AnswerChoice is one possible answer to a question. It is only text: nothing starts or is allowed by it.
type AnswerChoice struct {
	Label   string `json:"label"`
	Meaning string `json:"meaning"`
}

// FactoryQuestion is the same for a question that Factory asks by itself. It has no preference.
type FactoryQuestion struct {
	Happened string         `json:"happened"`
	Need     string         `json:"need"`
	Choices  []AnswerChoice `json:"choices"`
}

// ParseAgentReport reads a report strictly and returns nil for anything else, so that nobody guesses what it meant.
// clean removes what people may not see from each decoded field; an escape in the JSON cannot hide a secret from it.
// Choices that are too few, too many, alike or outside their limits leave an ordinary question.
func ParseAgentReport(data []byte, clean func(string) string) *AgentReport {
	if len(data) > MaxAgentReportBytes || !utf8.Valid(data) || !uniqueCheckFields(json.NewDecoder(bytes.NewReader(data))) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	// A wrong type in choices or pick costs only these, so they are decoded apart.
	var read *struct {
		AgentReport
		Choices json.RawMessage `json:"choices"`
		Pick    json.RawMessage `json:"pick"`
	}
	if decoder.Decode(&read) != nil || read == nil {
		return nil
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil
	}
	r := &read.AgentReport
	choicesOK, pickOK := decodeStrict(read.Choices, &r.Choices), decodeStrict(read.Pick, &r.Pick)
	ok := true
	text := func(value *string, limit int, required bool) {
		*value = reportLine(*value)
		ok = ok && utf8.RuneCountInString(*value) <= limit
		*value = cutRunes(reportLine(clean(*value)), limit)
		ok = ok && (*value != "" || !required)
	}
	asks := r.State == ReportNeedsYou
	text(&r.Result, 240, !asks)
	text(&r.Left, 160, r.State == ReportPartial)
	text(&r.Blocker, 160, asks)
	text(&r.Tried, 160, asks)
	text(&r.Need, 120, asks)
	text(&r.Steps, 240, false)
	r.Details = reportText(r.Details)
	ok = ok && utf8.RuneCountInString(r.Details) <= 4000
	r.Details = cutRunes(reportText(clean(r.Details)), 4000)
	switch r.State {
	case ReportFinished, ReportPartial:
		ok = ok && choicesOK && pickOK && r.Blocker+r.Tried+r.Need+r.Steps == "" && len(r.Choices) == 0 && r.Pick == 0
	case ReportNeedsYou:
	default:
		ok = false
	}
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for i := range r.Choices {
		c := &r.Choices[i]
		text(&c.Label, 60, true)
		text(&c.Meaning, 160, true)
		ok = ok && !seen[strings.ToLower(c.Label)]
		seen[strings.ToLower(c.Label)] = true
	}
	if !ok || !choicesOK || len(r.Choices) < 2 || len(r.Choices) > 5 {
		r.Choices, r.Pick = nil, 0
	}
	if r.Pick < 0 || r.Pick > len(r.Choices) {
		r.Pick = 0
	}
	return r
}

// decodeStrict reads an optional value without unknown fields. It reports whether the value is missing or has its type.
func decodeStrict(data json.RawMessage, value any) bool {
	if len(data) == 0 {
		return true
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value) == nil
}

// reportLine is value on one line, without control characters.
func reportLine(value string) string {
	return strings.Join(strings.FieldsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

func reportText(value string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, value))
}

// cutRunes cuts only what a hidden secret made longer.
func cutRunes(value string, limit int) string {
	if runes := []rune(value); len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

func (r *AgentReport) valid() bool {
	if r == nil {
		return true
	}
	data, err := json.Marshal(r)
	if err != nil {
		return false
	}
	same := ParseAgentReport(data, func(text string) string { return text })
	again, err := json.Marshal(same)
	return err == nil && bytes.Equal(data, again)
}

func (r *AgentReport) clone() *AgentReport {
	if r == nil {
		return nil
	}
	copied := *r
	copied.Choices = slices.Clone(r.Choices)
	return &copied
}

// Words is the report as text, for a run whose agent said nothing else.
func (r *AgentReport) Words() string {
	var parts []string
	for _, part := range []string{r.Result, r.Left, r.Blocker, r.Need} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n\n")
}

// words is what the agent said: its answer, or its report when it gave no answer.
func (e *VerificationEvidence) words() string {
	if strings.TrimSpace(e.Reply) == "" && e.Report != nil {
		return e.Report.Words()
	}
	return e.Reply
}

// SettleReport makes the report and the question of a run agree. A report that needs a person asks its question. One
// that says something else beside a question is dropped, because the question is certain and the report is not.
func (e *VerificationEvidence) SettleReport(status Status) {
	switch {
	case e.Report == nil:
	case status == StatusCanceled:
		e.Report = nil
	case status != StatusSucceeded:
	case e.Report.State == ReportNeedsYou:
		e.AwaitingAnswer = &AwaitingAnswer{Question: e.Report.Need}
	case e.AwaitingAnswer != nil:
		e.Report = nil
	}
}

// factoryAsks is a question of Factory itself. text is the whole of it in one piece.
func factoryAsks(text, happened, need string, choices ...AnswerChoice) *AwaitingAnswer {
	return &AwaitingAnswer{Question: text, Factory: &FactoryQuestion{Happened: happened, Need: need, Choices: choices}}
}

func askNext(happened, need string, choices ...AnswerChoice) *AwaitingAnswer {
	return factoryAsks(happened+" "+need, happened, need, choices...)
}

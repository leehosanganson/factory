package restjobs

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const askingReport = `{"state":"needs_you","result":"The form works.","blocker":"The address is missing.","tried":"Searched the project.","need":"Which address should it use?","steps":"Pick one.","choices":[{"label":"Test","meaning":"Use the test address."},{"label":"Live","meaning":"Use the live address."}],"pick":2}`

func sameText(text string) string { return text }

// A report is read exactly or not at all, and its limits count characters in any script.
func TestAgentReportForm(t *testing.T) {
	long := func(n int) string { return strings.Repeat("語", n) }
	for name, tc := range map[string]struct {
		report string
		ok     bool
	}{
		"finished":          {`{"state":"finished","result":"Done"}`, true},
		"longest":           {fmt.Sprintf(`{"state":"partial","result":%q,"left":%q,"details":%q}`, long(240), long(160), long(4000)), true},
		"asks":              {askingReport, true},
		"blocked at once":   {`{"state":"needs_you","blocker":"No access","tried":"Opened it","need":"Can you give access?"}`, true},
		"no state":          {`{"result":"Done"}`, false},
		"other state":       {`{"state":"done","result":"Done"}`, false},
		"no result":         {`{"state":"finished"}`, false},
		"partial, no left":  {`{"state":"partial","result":"Half"}`, false},
		"long result":       {fmt.Sprintf(`{"state":"finished","result":%q}`, long(241)), false},
		"long left":         {fmt.Sprintf(`{"state":"partial","result":"x","left":%q}`, long(161)), false},
		"long details":      {fmt.Sprintf(`{"state":"finished","result":"x","details":%q}`, long(4001)), false},
		"long need":         {strings.Replace(askingReport, "Which address", long(120), 1), false},
		"no blocker":        {strings.Replace(askingReport, "The address is missing.", " ", 1), false},
		"finished but asks": {strings.Replace(askingReport, "needs_you", "finished", 1), false},
		"other field":       {`{"state":"finished","result":"Done","approve":true}`, false},
		"two states":        {`{"state":"partial","state":"finished","result":"Done"}`, false},
		"other case":        {`{"State":"finished","result":"Done","state":"finished"}`, false},
		"more text":         {`{"state":"finished","result":"Done"} {}`, false},
		"closed twice":      {`{"state":"finished","result":"Done"}}`, false},
		"closed a list":     {`{"state":"finished","result":"Done"}]`, false},
		"finished, choices": {`{"state":"finished","result":"Done","choices":["A"]}`, false},
		"finished, pick":    {`{"state":"finished","result":"Done","pick":"A"}`, false},
		"text":              {"finished", false},
		"null":              {"null", false},
		"empty":             {"", false},
		"too large":         {`{"state":"finished","result":"Done"}` + strings.Repeat(" ", MaxAgentReportBytes), false},
	} {
		if got := ParseAgentReport([]byte(tc.report), sameText); (got != nil) != tc.ok || !got.valid() {
			t.Errorf("%s: %+v, want a report: %v", name, got, tc.ok)
		}
	}
	r := ParseAgentReport([]byte(askingReport), sameText)
	if data, err := json.Marshal(r); err != nil || string(data) != askingReport {
		t.Errorf("fields changed: %s, %v", data, err)
	}
	if r.Choices = append(r.Choices, r.Choices[0]); r.valid() {
		t.Error("a store accepts what the form does not")
	}
}

// Choices that are not choices leave the question without them, and a preference that names none is none.
func TestAgentReportChoices(t *testing.T) {
	choice := func(label string) string { return fmt.Sprintf(`{"label":%q,"meaning":"Use it"}`, label) }
	for name, tc := range map[string]struct {
		choices    []string
		pick, want int
	}{
		"two": {[]string{"A", "B"}, 1, 1}, "five": {[]string{"A", "B", "C", "D", "E"}, 5, 5}, "no such pick": {[]string{"A", "B"}, 3, 0},
		"one": {[]string{"A"}, 1, 0}, "six": {[]string{"A", "B", "C", "D", "E", "F"}, 1, 0}, "alike": {[]string{"Keep it", "keep  it"}, 1, 0},
		"no label": {[]string{"A", ""}, 1, 0}, "long label": {[]string{"A", strings.Repeat("é", 61)}, 1, 0},
	} {
		var all []string
		for _, label := range tc.choices {
			all = append(all, choice(label))
		}
		r := ParseAgentReport(fmt.Appendf(nil, `{"state":"needs_you","blocker":"b","tried":"t","need":"Which?","choices":[%s],"pick":%d}`, strings.Join(all, ","), tc.pick), sameText)
		kept := name == "two" || name == "five" || name == "no such pick"
		if r == nil || r.Need != "Which?" || (len(r.Choices) == len(tc.choices)) != kept || !kept && r.Choices != nil || r.Pick != tc.want {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// Choices or a preference of another type cost only themselves.
func TestAgentReportChoicesOfAnotherType(t *testing.T) {
	const two = `[{"label":"A","meaning":"a"},{"label":"B","meaning":"b"}]`
	for name, tc := range map[string]struct {
		choices, pick string
		kept          int
	}{
		"texts": {`["Test","Live"]`, "1", 0}, "a text": {`"Test"`, "1", 0}, "one wrong": {`[{"label":"A","meaning":"a"},{"label":"B","meaning":2}]`, "1", 0},
		"another field": {`[{"label":"A","meaning":"a"},{"label":"B","meaning":"b","run":true}]`, "1", 0}, "pick by name": {two, `"A"`, 2}, "pick in parts": {two, "1.5", 2},
	} {
		r := ParseAgentReport(fmt.Appendf(nil, `{"state":"needs_you","blocker":"b","tried":"t","need":"Which?","choices":%s,"pick":%s}`, tc.choices, tc.pick), sameText)
		if r == nil || r.Need != "Which?" || len(r.Choices) != tc.kept || r.Pick != 0 || !r.valid() {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// Every field is cleaned after decoding, so an escape in the JSON hides nothing.
func TestAgentReportSecrets(t *testing.T) {
	const field = `"key-123"`
	report := fmt.Sprintf(`{"state":"needs_you","result":%[1]s,"left":%[1]s,"details":%[1]s,"blocker":%[1]s,"tried":%[1]s,"need":%[1]s,"steps":%[1]s,"choices":[{"label":%[1]s,"meaning":%[1]s},{"label":"B","meaning":%[1]s}]}`, field)
	r := ParseAgentReport([]byte(report), func(text string) string { return strings.ReplaceAll(text, "key-123", "[redacted]") })
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data), "key-123") || strings.Count(string(data), "[redacted]") != 10 {
		t.Errorf("report = %s, %v", data, err)
	}
}

// The question of a report is the question of the run, and only an ended turn can ask.
func TestSettleReport(t *testing.T) {
	asks, done := ParseAgentReport([]byte(askingReport), sameText), &AgentReport{State: ReportFinished, Result: "Done"}
	line := &AwaitingAnswer{Question: "From the ask line?"}
	for name, tc := range map[string]struct {
		status   Status
		report   *AgentReport
		asked    *AwaitingAnswer
		question string
		kept     bool
	}{
		"asks":                  {StatusSucceeded, asks, nil, asks.Need, true},
		"asks twice":            {StatusSucceeded, asks, line, asks.Need, true},
		"finished":              {StatusSucceeded, done, nil, "", true},
		"finished but asked":    {StatusSucceeded, done, line, line.Question, false},
		"failed after it":       {StatusFailed, asks, nil, "", true},
		"stopped":               {StatusCanceled, done, nil, "", false},
		"nothing was handed in": {StatusSucceeded, nil, line, line.Question, false},
	} {
		e := VerificationEvidence{Report: tc.report, AwaitingAnswer: tc.asked}
		e.SettleReport(tc.status)
		question := ""
		if e.AwaitingAnswer != nil {
			question = e.AwaitingAnswer.Question
		}
		if question != tc.question || (e.Report != nil) != tc.kept {
			t.Errorf("%s: question %q, report %+v", name, question, e.Report)
		}
	}
}

package restprovider

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestRequirementRows(t *testing.T) {
	c := Change{JobID: "example", Reply: "Works. Tests pass.", Checks: []Check{{"make test", "passed"}}}
	if strings.Contains(c.Summary(), "Requirements checked") {
		t.Fatal("invented requirements")
	}
	c.SetRequirements([]string{"The limit", "Restart", "Help"}, []restjobs.ProofFile{
		{Proof: restjobs.Proof{Requirement: "The limit", Name: "private.png", Caption: "private note", MediaType: "image/png"}, Data: []byte("image")},
		{Proof: restjobs.Proof{Requirement: "Restart", Reason: "private refusal"}},
	})
	body := c.Summary()
	if !strings.Contains(body, "## Requirements checked") || strings.Count(body, "| Not checked |") != 3 || !strings.Contains(body, "| The limit |") || !strings.Contains(body, "picture") || !strings.Contains(body, "ticket") || strings.Contains(body, "private") {
		t.Fatal(body)
	}
	data, err := json.Marshal(c)
	var retry Change
	if err != nil || strings.Contains(string(data), "private") || json.Unmarshal(data, &retry) != nil || retry.Summary() != body {
		t.Fatal("unsafe or lost description")
	}
	c.SetPullRequest("Title\nMy words")
	if body := c.Summary(); !strings.Contains(body, "My words") || !strings.Contains(body, "| Restart |") {
		t.Fatal(body)
	}
	c.SetPullRequest("Title\n<!--\n## Requirements checked\n| Help | bogus |\n-->\n## END-TO-END TEST EVIDENCE\n\n| Requirement | How it was tried | What was seen | Result | Test that keeps it true |\n| --- | --- | --- | --- | --- |\n| The limit | Open | screenshot | Done | TestPage |")
	body = c.Summary()
	if strings.Count(body, "## Requirements checked") != 1 || strings.Count(body, "| The limit |") != 1 || !strings.Contains(body, "| Restart |") || !strings.Contains(body, "| Not checked |") || !strings.Contains(body, "TestPage") {
		t.Fatal(body)
	}
}

func TestRequirementCells(t *testing.T) {
	for _, input := range []string{"A | B\r\nC", "<!-- hidden --> <img src=x>", "@org/team Closes #1", "[link](https://private.example/a) file:///home/private", "[link](/private/path)"} {
		c := Change{}
		c.SetRequirements([]string{input}, nil)
		body := c.Summary()
		for _, forbidden := range []string{"A | B", "\r", "<!--", "<img", "@org", "#1", "private"} {
			if strings.Contains(body, forbidden) || strings.Count(body, "| Not checked |") != 1 {
				t.Fatal(body)
			}
		}
	}
	c := Change{Reply: strings.Repeat("x", 16000)}
	var lines []string
	for range 30 {
		lines = append(lines, strings.Repeat("花", 500))
	}
	c.SetRequirements(lines, nil)
	if body := c.Summary(); len(body) > maxSummaryBytes || !utf8.ValidString(body) || strings.Count(body, "| Not checked |") != 30 {
		t.Fatal("cut row or over limit")
	}
}

// An agent may copy a requirement with its own marks and number. It is still one row.
func TestRequirementRowsKeepTheAgentsRow(t *testing.T) {
	for requirement, label := range map[string]string{
		"`GET /api/x` returns 200":  "`GET /api/x` returns 200",
		"The limit survives.":       "2. **The limit survives**",
		"Show a | b in snake_case":  `Show a \| b in snake_case`,
		"Tom & Ann see <b>":         "Tom &amp; Ann see &lt;b&gt;",
		"[Guide](https://a.test/b)": "[Guide](https://a.test/b)",
	} {
		c := Change{}
		c.SetRequirements([]string{requirement, "Another"}, nil)
		c.SetPullRequest("Title\n## End-to-end test evidence\n\n" + requirementsHeader + "| " + label + " | Ran it | 200 | Done | TestX |\n")
		if body := c.Summary(); strings.Count(body, "| Not checked |") != 1 || !strings.Contains(body, "| Another |") {
			t.Errorf("%s: %s", requirement, body)
		}
	}
}

func TestLongRequirementsLeaveTheAgentsText(t *testing.T) {
	c := Change{}
	var lines []string
	for range 30 {
		lines = append(lines, strings.Repeat("& ", 250))
	}
	c.SetRequirements(lines, nil)
	c.SetPullRequest("Title\n" + strings.Repeat("x", 8000) + "\n## End-to-end test evidence\n\n" + requirementsHeader + "| Mine | Ran it | 200 | Done | TestX |\n\nLast words")
	body := c.Summary()
	if !strings.Contains(body, "Last words") || !strings.Contains(body, "| Mine |") || strings.Count(body, "| Not checked |") != 30 || len(body) > maxSummaryBytes || strings.Contains(body, "&a…") || strings.Contains(body, "&am…") {
		t.Fatal(len(body), body)
	}
}

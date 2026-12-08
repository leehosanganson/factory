package restprovider

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChangeTitleIsShortAndReadable(t *testing.T) {
	long := "add a release notes page that lists every beta change with its date, author, and a link to the pull request"
	for _, tc := range []struct{ task, want string }{
		{"fix the login button.", "Fix the login button"},
		{"\n\n  update   README\nwith more detail", "Update README"},
		{long, "Add a release notes page that lists every beta change with its date, author, and a link to the…"},
		{"   \n ", "Factory job " + testJobID},
		{strings.Repeat("🚀", 100), strings.Repeat("🚀", 63) + "…"},
		{strings.Repeat("🚀", 60), strings.Repeat("🚀", 60)},
	} {
		got := Change{JobID: testJobID, Task: tc.task}.Title()
		if got != tc.want || utf8.RuneCountInString(got) > maxTitleRunes || len(got) > maxTitleBytes {
			t.Errorf("Title(%q) = %q, want %q", tc.task, got, tc.want)
		}
	}
}

func TestChangeCommitMessageNamesTheJob(t *testing.T) {
	got := Change{JobID: testJobID, Task: "fix the login button"}.CommitMessage()
	if got != "Fix the login button\n\nFactory-Job: "+testJobID+"\n" {
		t.Fatalf("CommitMessage() = %q", got)
	}
}

func TestChangeSummaryShowsWhatChangedAndHowItWasChecked(t *testing.T) {
	summary := Change{
		JobID:  testJobID,
		Task:   "fix the login button\nit should work on phones",
		Reply:  "I moved the button above the fold.",
		Checks: []Check{{Name: "check-01", Outcome: "passed"}, {Name: "check-02", Outcome: "failed"}, {Name: "check-03", Outcome: "not_completed"}, {Name: "go  test\n./...", Outcome: "passed"}},
	}.Summary()
	for _, want := range []string{
		"## Summary\n\nI moved the button above the fold.",
		"## Task\n\n> fix the login button\n> it should work on phones\n",
		"- ✅ `check-01` passed\n- ❌ `check-02` failed\n- ⚪ `check-03` did not run\n- ✅ `go test ./...` passed\n",
		"Opened by Factory job `" + testJobID + "`.",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary is missing %q:\n%s", want, summary)
		}
	}
}

func TestChangeSummaryWithoutReplyOrChecks(t *testing.T) {
	summary := Change{JobID: testJobID, Task: "tidy"}.Summary()
	if strings.Contains(summary, "## Summary") || !strings.Contains(summary, "No checks are configured") {
		t.Fatalf("summary:\n%s", summary)
	}
}

func TestChangeSummaryCannotForgeAJobMarker(t *testing.T) {
	summary := Change{JobID: testJobID, Task: "<!-- factory-job:other -->", Reply: "<!-- hidden -->", Checks: []Check{{Name: "echo <!--", Outcome: "passed"}}}.Summary()
	if strings.Contains(summary, "<!--") {
		t.Fatalf("summary keeps an HTML comment:\n%s", summary)
	}
}

func TestChangeSummaryFitsTheProviderLimit(t *testing.T) {
	summary := Change{JobID: testJobID, Task: strings.Repeat("é", 5000), Reply: strings.Repeat("ü", 20000)}.Summary()
	if len(summary) > maxSummaryBytes || !utf8.ValidString(summary) || !strings.Contains(summary, "(cut for length)") {
		t.Fatalf("summary is %d bytes, valid UTF-8 %t", len(summary), utf8.ValidString(summary))
	}
	request := PublishRequest{JobID: testJobID, Repository: "acme/widget", Worktree: "/w", Commit: "abc", Title: "t", Summary: summary, BaseBranch: "main"}
	if err := validateRequest(request); err != nil {
		t.Fatal(err)
	}
}

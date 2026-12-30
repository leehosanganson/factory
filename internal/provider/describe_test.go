package restprovider

import (
	"strings"
	"testing"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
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

func TestChangeTitleCutsAtAWordBoundary(t *testing.T) {
	for _, tc := range []struct{ task, want string }{
		// The title window's last space is early, before the long word. The cut must stop at that space, not inside the word.
		{"abcdefghi abcdefghi abcdefghi " + strings.Repeat("y", 150), "Abcdefghi abcdefghi abcdefghi…"},
		{"Improve the pull request title and body Factory opens. Factory is a Go stdlib CLI + local REST job server (React frontend in frontend/). Read AGENTS.md, README.md, and docs/features/ first.", "Improve the pull request title and body Factory opens. Factory is a Go stdlib CLI + local REST job…"},
	} {
		if got := (Change{JobID: testJobID, Task: tc.task}).Title(); got != tc.want {
			t.Errorf("Title() = %q, want %q", got, tc.want)
		}
	}
}

func TestChangeTitleDoesNotCutToAShortPrefixOrInsideALongWord(t *testing.T) {
	for _, tc := range []struct{ name, task, want string }{
		// "a" alone would be the whole title; the long word is cut at its own window instead.
		{"short first word", "a " + strings.Repeat("x", 120), "A " + strings.Repeat("x", 97) + "…"},
		// The window keeps "Fix " and then cuts inside the path, which has no word boundary to keep.
		{"short prefix before a path", "Fix " + strings.Repeat("p", 150), "Fix " + strings.Repeat("p", 95) + "…"},
		// Trimming the punctuation leaves nothing, so the title must not become a bare ellipsis.
		{"empty prefix after trim", ". " + strings.Repeat("x", 150), ". " + strings.Repeat("x", 97) + "…"},
	} {
		if got := (Change{JobID: testJobID, Task: tc.task}).Title(); got != tc.want {
			t.Errorf("%s: Title() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestChangeTitleKeepsRunesWholeAndWithinLimits(t *testing.T) {
	for _, tc := range []struct{ task, want string }{
		// One long word with no space has no word boundary, so it is cut at a whole rune.
		{"Z" + strings.Repeat("x", 300), "Z" + strings.Repeat("x", 98) + "…"},
		{"Ü" + strings.Repeat("ü", 300), "Ü" + strings.Repeat("ü", 98) + "…"},
	} {
		got := (Change{JobID: testJobID, Task: tc.task}).Title()
		if got != tc.want || !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxTitleRunes || len(got) > maxTitleBytes {
			t.Errorf("Title() = %q, want %q", got, tc.want)
		}
	}
	// Multibyte words separated by spaces are cut only between words.
	got := (Change{JobID: testJobID, Task: "Fix " + strings.Repeat("é ", 80)}).Title()
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) > maxTitleRunes || len(got) > maxTitleBytes || !strings.HasSuffix(got, "…") {
		t.Fatalf("Title() = %q breaks the limits or a rune", got)
	}
	for _, word := range strings.Fields(strings.TrimSuffix(got, "…")) {
		if word != "Fix" && word != "é" {
			t.Fatalf("Title() = %q cuts inside the word %q", got, word)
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
		"- ✅ `check-01` passed\n- ❌ `check-02` failed\n- ⚪ `check-03` did not finish\n- ✅ `go test ./...` passed\n",
		"Opened by Factory job `" + testJobID + "`.",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary is missing %q:\n%s", want, summary)
		}
	}
}

func TestChangeSummaryShowsWhatChangedBeforeChecks(t *testing.T) {
	summary := Change{
		JobID:  testJobID,
		Task:   "add a greeting and a logo",
		Files:  []restjobs.ChangedFile{{Path: "hello.txt", Added: 3}, {Path: "README.md", Added: 1, Deleted: 1}, {Path: "logo.png", Binary: true}},
		Checks: []Check{{Name: "check-01", Outcome: "passed"}},
	}.Summary()
	want := "## What changed\n\nChanged 3 files: added 3 lines to `hello.txt`, added 1 line and removed 1 line from `README.md`, changed the binary file `logo.png`.\n\n## Checks\n\n"
	if !strings.Contains(summary, want) {
		t.Fatalf("summary does not show what changed before the checks:\n%s", summary)
	}
}

func TestChangeSummaryWhatChangedNamesFilesLikeTheResultPage(t *testing.T) {
	summary := Change{
		JobID: testJobID,
		Task:  "rename a file",
		Files: []restjobs.ChangedFile{{Path: "we`ird\nname <!-- x.go", Added: 1}},
	}.Summary()
	want := "Changed 1 file: added 1 line to `we'ird name &lt;!-- x.go`.\n"
	if !strings.Contains(summary, want) || strings.Count(summary, "`we'ird") != 1 {
		t.Fatalf("summary does not name the file safely:\n%s", summary)
	}
	if strings.Contains(summary, "<!--") {
		t.Fatalf("summary keeps an HTML comment from a file name:\n%s", summary)
	}
}

func TestChangeSummaryWhatChangedSaysAtLeastWhenTruncated(t *testing.T) {
	summary := Change{JobID: testJobID, Task: "tidy", Files: []restjobs.ChangedFile{{Path: "a.go", Added: 1}}, FilesTruncated: true}.Summary()
	if !strings.Contains(summary, "## What changed\n\nChanged at least 1 file: added 1 line to `a.go`.\n") {
		t.Fatalf("summary does not say the list is cut short:\n%s", summary)
	}
}

func TestChangeSummaryOmitsWhatChangedWithoutFiles(t *testing.T) {
	if summary := (Change{JobID: testJobID, Task: "tidy"}).Summary(); strings.Contains(summary, "## What changed") {
		t.Fatalf("summary has a What changed section with no changed files:\n%s", summary)
	}
}

func TestChangeSummaryWithoutReplyOrChecks(t *testing.T) {
	summary := Change{JobID: testJobID, Task: "tidy"}.Summary()
	if strings.Contains(summary, "## Summary") || !strings.Contains(summary, "No checks are set up for this project. Test the change yourself before merging.") {
		t.Fatalf("summary:\n%s", summary)
	}
}

func TestChangeSummaryExplainsWhyNoChecksRan(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{"The project owner chose to check this change themselves.", "The project owner chose to check this change themselves. Test the change yourself before merging.\n"},
		{"Factory found no web pages (.html files) to check.", "Factory found no web pages (.html files) to check. Test the change yourself before merging.\n"},
		{"", "No checks are set up for this project. Test the change yourself before merging.\n"},
	} {
		summary := Change{JobID: testJobID, Task: "tidy", NoChecksReason: tc.reason}.Summary()
		if !strings.Contains(summary, "## Checks\n\n"+tc.want) || strings.Contains(summary, "configured for this Worker") {
			t.Errorf("reason %q: summary does not say why no checks ran:\n%s", tc.reason, summary)
		}
	}
}

func TestChangeSummaryNamesTheWebsiteCheckAndIgnoresTheReasonWhenChecksRan(t *testing.T) {
	summary := Change{
		JobID:          testJobID,
		Task:           "publish the pages",
		NoChecksReason: "The project owner chose to check this change themselves.",
		Checks:         []Check{{Name: "Website pages and links (3 pages)", Outcome: "passed"}},
	}.Summary()
	if !strings.Contains(summary, "- ✅ `Website pages and links (3 pages)` passed\n") {
		t.Fatalf("summary does not name the website check:\n%s", summary)
	}
	if strings.Contains(summary, "chose to check") || strings.Contains(summary, "Test the change yourself") {
		t.Fatalf("summary gives a no-check reason although checks ran:\n%s", summary)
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

func TestChangeSummaryNamesTheSourceIssueSoGitHubLinksIt(t *testing.T) {
	summary := Change{JobID: testJobID, Task: "fix the footer", SourceRepository: "acme/issues", IssueNumber: 12, Files: []restjobs.ChangedFile{{Path: "a.txt", Added: 1}}}.Summary()
	if !strings.Contains(summary, "> fix the footer\n\nFrom issue acme/issues#12.\n\n## What changed") {
		t.Fatalf("summary does not name the source issue after the task:\n%s", summary)
	}
	for _, word := range []string{"Closes", "Fixes", "Resolves"} {
		if strings.Contains(summary, word) {
			t.Fatalf("summary uses %q, which would close the issue on merge:\n%s", word, summary)
		}
	}
}

func TestChangeSummaryLeavesOutAnInvalidOrMissingIssue(t *testing.T) {
	for _, change := range []Change{
		{JobID: testJobID, Task: "tidy"},
		{JobID: testJobID, Task: "tidy", SourceRepository: "acme/issues"},
		{JobID: testJobID, Task: "tidy", SourceRepository: "not a repo", IssueNumber: 3},
		{JobID: testJobID, Task: "tidy", SourceRepository: "acme/issues", IssueNumber: -1},
	} {
		if summary := change.Summary(); strings.Contains(summary, "From issue") {
			t.Fatalf("summary names an issue for %+v:\n%s", change, summary)
		}
	}
}

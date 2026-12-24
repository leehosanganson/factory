package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func mustDigestWindow(t *testing.T, query string, now time.Time) digestWindow {
	t.Helper()
	values, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	window, err := parseDigestWindow(values, now)
	if err != nil {
		t.Fatalf("parseDigestWindow(%q): %v", query, err)
	}
	return window
}

func TestDigestWindowFollowsViewerTimeZone(t *testing.T) {
	// 2026-12-07 is a Monday. In Tokyo, that week starts at 15:00 UTC on Sunday 2026-12-06.
	window := mustDigestWindow(t, "week_start=2026-12-07&tz=Asia/Tokyo", time.Time{})
	for _, tc := range []struct {
		at   string
		want bool
	}{
		{"2026-12-06T14:59:59Z", false},
		{"2026-12-06T15:00:00Z", true},
		{"2026-12-13T14:59:59Z", true},
		{"2026-12-13T15:00:00Z", false},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := window.contains(at); got != tc.want {
			t.Errorf("Tokyo week contains %s = %v, want %v", tc.at, got, tc.want)
		}
	}
	if window.location.String() != "Asia/Tokyo" || window.start.Format(digestDateLayout) != "2026-12-07" || window.end.Format(digestDateLayout) != "2026-12-14" {
		t.Errorf("window = %s to %s in %s", window.start, window.end, window.location)
	}
}

func TestDigestWindowAcrossDaylightSavingChange(t *testing.T) {
	// New York springs forward on 2026-03-08, inside the week Mon 2026-03-02 to Mon 2026-03-09. That week is
	// 23 hours short in absolute time, so its end is 04:00 UTC, not 05:00 UTC.
	ny := mustDigestWindow(t, "week_start=2026-03-02&tz=America/New_York", time.Time{})
	if got, want := ny.start.UTC().Format(time.RFC3339), "2026-03-02T05:00:00Z"; got != want {
		t.Errorf("New York start = %s, want %s", got, want)
	}
	if got, want := ny.end.UTC().Format(time.RFC3339), "2026-03-09T04:00:00Z"; got != want {
		t.Errorf("New York end = %s, want %s", got, want)
	}
	// London springs forward on 2026-03-29, inside the week Mon 2026-03-23 to Mon 2026-03-30.
	london := mustDigestWindow(t, "week_start=2026-03-23&tz=Europe/London", time.Time{})
	if got, want := london.start.UTC().Format(time.RFC3339), "2026-03-23T00:00:00Z"; got != want {
		t.Errorf("London start = %s, want %s", got, want)
	}
	if got, want := london.end.UTC().Format(time.RFC3339), "2026-03-29T23:00:00Z"; got != want {
		t.Errorf("London end = %s, want %s", got, want)
	}
	if got := london.end.Format(digestDateLayout); got != "2026-03-30" {
		t.Errorf("London end day = %s, want 2026-03-30", got)
	}
}

func TestDigestWindowDefaultsToCurrentMondayWeekInViewerZone(t *testing.T) {
	// Sunday 2026-12-06 13:00 UTC is already Monday 2026-12-07 02:00 in Auckland (UTC+13).
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	window := mustDigestWindow(t, "tz=Pacific/Auckland", now)
	if got := window.start.Format(digestDateLayout); got != "2026-12-07" {
		t.Errorf("Auckland default week start = %s, want 2026-12-07", got)
	}
	window = mustDigestWindow(t, "tz=UTC", now)
	if got := window.start.Format(digestDateLayout); got != "2026-11-30" {
		t.Errorf("UTC default week start = %s, want 2026-11-30", got)
	}
	window = mustDigestWindow(t, "", time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	if got := window.start.Format(digestDateLayout); got != "2026-12-07" || window.location.String() != "UTC" {
		t.Errorf("UTC default week = %s in %s, want 2026-12-07 in UTC", got, window.location)
	}
}

func TestDigestWindowRejectsBadInput(t *testing.T) {
	for _, query := range []string{
		"week_start=2026-12-7",
		"week_start=2026-02-30",
		"week_start=2026-12-07&week_start=2026-12-14",
		"tz=Not/AZone",
		"tz=",
		"week_start=2026-12-08",
		"week_start=2026-12-08&tz=Asia/Tokyo",
		"week_start=2026-12-06&tz=Asia/Tokyo",
		"week_start=2026-12-07&tz=Local",
		"tz=Local",
	} {
		values, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseDigestWindow(values, time.Time{}); err == nil {
			t.Errorf("parseDigestWindow(%q) accepted bad input", query)
		}
	}
}

func digestTestWindow(t *testing.T) digestWindow {
	return mustDigestWindow(t, "week_start=2026-12-07&tz=UTC", time.Time{})
}

// digestAllOpen stands in for the rule of who may open a request, which TestDigestCanOpenMatchesTheRequestPage covers.
func digestAllOpen(restjobs.ThreadReaders) bool { return true }

func digestSnapshotFor(jobs map[string][]restjobs.Snapshot) func(string) (restjobs.ThreadSnapshot, error) {
	return func(id string) (restjobs.ThreadSnapshot, error) {
		return restjobs.ThreadSnapshot{Jobs: jobs[id]}, nil
	}
}

func TestDigestGroupsByStatusWithinWindow(t *testing.T) {
	window := digestTestWindow(t)
	inWeek := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	beforeWeek := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	completed := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	justBefore, nextMonday := window.start.Add(-time.Second), window.end
	pullRequest := &restjobs.ProviderOutcome{URL: "https://github.com/acme/widget/pull/7", Number: 7, State: "open"}
	summaries := []restjobs.ThreadSummary{
		{ID: "completed-before", Status: restjobs.ThreadStatusDone, Submitter: "alice", Title: "Finished on Sunday", CreatedAt: beforeWeek, UpdatedAt: inWeek, CompletedAt: &justBefore},
		{ID: "completed-after", Status: restjobs.ThreadStatusDone, Submitter: "alice", Title: "Finished next Monday", CreatedAt: inWeek, UpdatedAt: inWeek, CompletedAt: &nextMonday},
		{ID: "done-by-completion", Status: restjobs.ThreadStatusDone, Submitter: "alice", Title: "Ship login", CreatedAt: beforeWeek, UpdatedAt: inWeek, CompletedAt: &completed},
		{ID: "done-by-update", Status: restjobs.ThreadStatusDone, Submitter: "alice", Title: "Fix footer", CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "done-last-week", Status: restjobs.ThreadStatusDone, Submitter: "alice", Title: "Old", CreatedAt: beforeWeek, UpdatedAt: beforeWeek},
		{ID: "attention", Status: restjobs.ThreadStatusNeedAttention, Submitter: "alice", Title: "Failed check", CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "answer", Status: restjobs.ThreadStatusNeedsAnswer, Submitter: "alice", Title: "Which db?", CreatedAt: beforeWeek, UpdatedAt: inWeek},
		{ID: "working", Status: restjobs.ThreadStatusInProgress, Submitter: "alice", Title: "Refactor", CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "waiting", Status: restjobs.ThreadStatusInProgress, Submitter: "alice", Title: "Queued", CreatedAt: inWeek, UpdatedAt: inWeek, Queued: true},
		{ID: "later", Status: restjobs.ThreadStatusInProgress, Submitter: "alice", Title: "Future", CreatedAt: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), UpdatedAt: inWeek},
	}
	jobs := map[string][]restjobs.Snapshot{
		"done-by-completion": {{ID: "j1", Submitter: "alice", Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "widget"}, Provider: pullRequest}},
		"done-by-update":     {{ID: "j2", Submitter: "alice", Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "widget"}}},
	}
	digest, err := buildDigest(restserver.Principal{ID: "alice", Role: "submitter"}, window, summaries, nil, (&Handler{}).threadOwner, digestAllOpen, digestSnapshotFor(jobs))
	if err != nil {
		t.Fatal(err)
	}
	ids := func(items []digestItem) string {
		var out []string
		for _, item := range items {
			out = append(out, item.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(digest.Finished); got != "done-by-completion" {
		t.Errorf("finished = %s", got)
	}
	if got := ids(digest.Review); got != "done-by-update,done-last-week" {
		t.Errorf("review = %s", got)
	}
	if got := ids(digest.NeedsAttention); got != "attention,answer" {
		t.Errorf("needs attention = %s", got)
	}
	if got := ids(digest.InProgress); got != "working" {
		t.Errorf("in progress = %s", got)
	}
	if got := ids(digest.Waiting); got != "waiting" {
		t.Errorf("waiting = %s", got)
	}
	if digest.Counts != (digestCounts{Finished: 1, Review: 2, NeedsAttention: 2, InProgress: 1, Waiting: 1}) {
		t.Errorf("counts = %+v", digest.Counts)
	}
	first := digest.Finished[0]
	if first.PullRequest == nil || first.PullRequest.URL != pullRequest.URL || first.Project != "widget" || first.FinishedAt == nil || !first.FinishedAt.Equal(completed) {
		t.Errorf("finished item = %+v", first)
	}
	if !digest.NeedsAttention[1].NeedsAnswer || digest.NeedsAttention[0].NeedsAnswer {
		t.Errorf("needs answer flags = %+v", digest.NeedsAttention)
	}
	if digest.WeekStart != "2026-12-07" || digest.WeekEnd != "2026-12-14" || digest.PreviousWeek != "2026-11-30" || digest.NextWeek != "2026-12-14" {
		t.Errorf("week bounds = %s %s %s %s", digest.WeekStart, digest.WeekEnd, digest.PreviousWeek, digest.NextWeek)
	}
}

func TestDigestExposesOwnerOnlyFieldsOnlyToOwner(t *testing.T) {
	window := digestTestWindow(t)
	inWeek := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	summaries := []restjobs.ThreadSummary{
		{ID: "alice-done", Status: restjobs.ThreadStatusDone, Submitter: "alice", Title: "Alice work", CompletedAt: &inWeek, CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "alice-queued", Status: restjobs.ThreadStatusInProgress, Submitter: "alice", Title: "Alice queued", CreatedAt: inWeek, UpdatedAt: inWeek, Queued: true},
	}
	jobs := map[string][]restjobs.Snapshot{
		"alice-done": {{ID: "j1", Submitter: "alice", Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "widget"}, Provider: &restjobs.ProviderOutcome{URL: "https://github.com/acme/widget/pull/1", Number: 1, State: "open"}}},
	}
	operator, err := buildDigest(restserver.Principal{ID: "admin", Role: "operator"}, window, summaries, nil, (&Handler{}).threadOwner, digestAllOpen, digestSnapshotFor(jobs))
	if err != nil {
		t.Fatal(err)
	}
	if len(operator.Finished) != 1 || operator.Finished[0].Title != "Alice work" || operator.Finished[0].Project != "" || operator.Finished[0].PullRequest != nil {
		t.Errorf("operator saw owner-only fields: %+v", operator.Finished)
	}
	if operator.Counts.Waiting != 0 || operator.Counts.InProgress != 1 {
		t.Errorf("operator saw queued state: %+v", operator.Counts)
	}
	owner, err := buildDigest(restserver.Principal{ID: "alice", Role: "submitter"}, window, summaries, nil, (&Handler{}).threadOwner, digestAllOpen, digestSnapshotFor(jobs))
	if err != nil {
		t.Fatal(err)
	}
	if owner.Finished[0].Title != "Alice work" || owner.Finished[0].PullRequest == nil || owner.Counts.Waiting != 1 {
		t.Errorf("owner view = %+v", owner)
	}
}

// A request is the caller's when they sent it or it is assigned to them. For anyone else the field is left out, so a
// request without an owner does not say who sent it.
func TestDigestMarksOnlyTheCallersOwnRequests(t *testing.T) {
	window := digestTestWindow(t)
	inWeek := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	summaries := []restjobs.ThreadSummary{
		{ID: "sent-by-alice", Status: restjobs.ThreadStatusNeedsAnswer, Submitter: "alice", Owner: "bob", Title: "Which cover?", CreatedAt: inWeek, UpdatedAt: inWeek},
		{ID: "sent-by-carol", Status: restjobs.ThreadStatusInProgress, Submitter: "carol", Title: "Tidy", CreatedAt: inWeek, UpdatedAt: inWeek},
	}
	for caller, want := range map[string]string{"alice": "sent-by-alice", "bob": "sent-by-alice", "carol": "sent-by-carol", "admin": "", "": ""} {
		digest, err := buildDigest(restserver.Principal{ID: caller, Role: "operator"}, window, summaries, nil, (&Handler{}).threadOwner, digestAllOpen, digestSnapshotFor(nil))
		if err != nil {
			t.Fatal(err)
		}
		var mine []string
		for _, item := range slices.Concat(digest.NeedsAttention, digest.InProgress) {
			data, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			if value, shown := fields["mine"]; shown {
				if value != true {
					t.Errorf("%q: %s has mine = %v, want it left out", caller, item.ID, value)
				}
				mine = append(mine, item.ID)
			}
			if _, shown := fields["submitter"]; shown {
				t.Errorf("%q: %s names its submitter", caller, item.ID)
			}
		}
		if got := strings.Join(mine, ","); got != want {
			t.Errorf("%q: mine = %q, want %q", caller, got, want)
		}
	}
}

func TestDigestEmptyWeekHasEmptyLists(t *testing.T) {
	digest, err := buildDigest(restserver.Principal{ID: "alice", Role: "submitter"}, digestTestWindow(t), nil, nil, (&Handler{}).threadOwner, digestAllOpen, digestSnapshotFor(nil))
	if err != nil {
		t.Fatal(err)
	}
	if digest.Counts != (digestCounts{}) {
		t.Errorf("counts = %+v", digest.Counts)
	}
	body, err := json.Marshal(digest)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"finished":[]`, `"needs_attention":[]`, `"in_progress":[]`, `"waiting":[]`, `"review":[]`, `"stopped":[]`} {
		if !strings.Contains(string(body), key) {
			t.Errorf("empty week JSON lacks %s: %s", key, body)
		}
	}
}

func TestDigestEndpointFollowsBoardVisibility(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	thread, _, err := manager.AdmitThreadAs("digest-alice", "alice", restjobs.Request{Repository: "widget", Task: "Ship the digest\nprivate digest details"})
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, manager, nil)
	handler.config.DashboardOperatorID = "admin"
	get := func(serve func(http.ResponseWriter, *http.Request), target string) (int, string) {
		response := httptest.NewRecorder()
		serve(response, httptest.NewRequest(http.MethodGet, target, nil))
		return response.Code, response.Body.String()
	}
	submitter := func(id string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			handler.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: id, Role: "submitter"})
		}
	}
	code, body := get(submitter("alice"), "/v1/digest?tz=UTC")
	if code != http.StatusOK || !strings.Contains(body, thread.Thread.ID) || !strings.Contains(body, "Ship the digest") {
		t.Errorf("owner digest = %d %s", code, body)
	}
	code, body = get(submitter("bob"), "/v1/digest?tz=UTC")
	if code != http.StatusOK || strings.Contains(body, thread.Thread.ID) || strings.Contains(body, "Ship the digest") {
		t.Errorf("other submitter digest = %d %s", code, body)
	}
	code, body = get(func(w http.ResponseWriter, r *http.Request) { handler.ServeAsDashboardOperator(w, r) }, "/v1/digest?tz=UTC")
	if code != http.StatusOK || !strings.Contains(body, thread.Thread.ID) || !strings.Contains(body, "Ship the digest") || strings.Contains(body, "private digest details") {
		t.Errorf("operator digest = %d %s", code, body)
	}
	code, body = get(submitter("alice"), "/v1/digest?week_start=2001-01-01&tz=UTC")
	if code != http.StatusOK || !strings.Contains(body, `"finished":[]`) || strings.Contains(body, thread.Thread.ID) {
		t.Errorf("empty past week = %d %s", code, body)
	}
	code, _ = get(submitter("alice"), "/v1/digest?tz=Not/AZone")
	if code != http.StatusBadRequest {
		t.Errorf("bad tz = %d, want 400", code)
	}
	code, _ = get(submitter("alice"), "/v1/digest?limit=5")
	if code != http.StatusBadRequest {
		t.Errorf("unknown parameter = %d, want 400", code)
	}
}

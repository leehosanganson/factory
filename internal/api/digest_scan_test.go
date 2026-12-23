package restapi

import (
	"context"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// pagedThreadStore serves a fixed number of full Thread pages. Only the listing methods are used by the scan.
type pagedThreadStore struct {
	restjobs.ThreadStore
	pages int
	calls int
}

func (s *pagedThreadStore) ListThreads(_ context.Context, _, _ uint64, limit int) (restjobs.ThreadPage, error) {
	s.calls++
	page := restjobs.ThreadPage{SnapshotSequence: 1000, NextSequence: uint64(1000 - s.calls)}
	for i := 0; i < limit; i++ {
		page.Threads = append(page.Threads, restjobs.ThreadSummary{ID: "t"})
	}
	page.HasMore = s.calls < s.pages
	return page, nil
}

func TestDigestScanStopsAtPageCapAndReportsTruncation(t *testing.T) {
	store := &pagedThreadStore{ThreadStore: nil, pages: digestMaxThreadPages + 5}
	summaries, truncated, err := listAllThreadSummaries(context.Background(), (&Handler{manager: store}).viewerOf(restserver.Principal{ID: "admin", Role: "operator"}))
	if err != nil {
		t.Fatalf("listAllThreadSummaries error: %v", err)
	}
	if !truncated {
		t.Fatalf("truncated = false, want true when more pages exist than the cap")
	}
	if want := digestMaxThreadPages * restjobs.MaxThreadListLimit; len(summaries) != want {
		t.Fatalf("len(summaries) = %d, want %d", len(summaries), want)
	}
	if store.calls != digestMaxThreadPages {
		t.Fatalf("store pages read = %d, want %d", store.calls, digestMaxThreadPages)
	}
}

func TestStartOfDigestWeekUsesViewerZoneDay(t *testing.T) {
	// Sunday 23:30 in UTC is already Monday 12:30 in Auckland, so the viewer's current week starts on the next day.
	now := time.Date(2026, 12, 13, 23, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		zone string
		want string
	}{{"UTC", "2026-12-07"}, {"Pacific/Auckland", "2026-12-14"}} {
		location, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatalf("LoadLocation(%s): %v", tc.zone, err)
		}
		if got := startOfDigestWeek(now, location).Format(digestDateLayout); got != tc.want {
			t.Errorf("%s: startOfDigestWeek = %s, want %s", tc.zone, got, tc.want)
		}
	}
}

func TestDigestScanReportsCompleteListing(t *testing.T) {
	store := &pagedThreadStore{ThreadStore: nil, pages: 2}
	summaries, truncated, err := listAllThreadSummaries(context.Background(), (&Handler{manager: store}).viewerOf(restserver.Principal{ID: "admin", Role: "operator"}))
	if err != nil {
		t.Fatalf("listAllThreadSummaries error: %v", err)
	}
	if truncated {
		t.Fatalf("truncated = true, want false when the listing ends before the cap")
	}
	if want := 2 * restjobs.MaxThreadListLimit; len(summaries) != want {
		t.Fatalf("len(summaries) = %d, want %d", len(summaries), want)
	}
}

package restapi

import (
	"context"
	"testing"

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
	summaries, truncated, err := listAllThreadSummaries(context.Background(), store, restserver.Principal{ID: "admin", Role: "operator"})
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

func TestDigestScanReportsCompleteListing(t *testing.T) {
	store := &pagedThreadStore{ThreadStore: nil, pages: 2}
	summaries, truncated, err := listAllThreadSummaries(context.Background(), store, restserver.Principal{ID: "admin", Role: "operator"})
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

package restapi

import (
	"context"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type jobNewsStore interface {
	restjobs.ThreadChangeStore
	JobThreadID(context.Context, string) (string, error)
}

// jobNews tells an open job stream when to read the job again, until ctx ends. It uses the one watch that the
// board streams share, so a quiet job costs only a slow safety read. A job without a Thread, and a store that
// cannot be watched, are read every eventStreamPollInterval instead.
// A bare event, such as AddEvent, does not count as a change of the Thread, so it waits for the safety read.
func (h *Handler) jobNews(ctx context.Context, id string) <-chan struct{} {
	news := make(chan struct{}, 1)
	go func() {
		if !h.watchJob(ctx, id, news) {
			tellEvery(ctx, news, eventStreamPollInterval)
		}
	}()
	return news
}

// watchJob returns true when ctx ended, and false when nothing is left to watch.
func (h *Handler) watchJob(ctx context.Context, id string, news chan<- struct{}) bool {
	store, ok := h.manager.(jobNewsStore)
	if !ok {
		return false
	}
	thread, err := store.JobThreadID(ctx, id)
	if err != nil || thread == "" {
		return false
	}
	feed, sub := h.threadEvents.subscribe(store)
	defer h.threadEvents.unsubscribe(feed, sub)
	safety := time.NewTicker(eventStreamSafetyRead)
	defer safety.Stop()
	// What changed before the watch was ready is not in the feed, so ready asks for one read.
	ready := feed.ready
	for {
		select {
		case <-ctx.Done():
			return true
		case <-feed.done:
			return false
		case <-ready:
			ready = nil
		case <-safety.C:
		case <-sub.signal:
			changed := sub.take(func(restjobs.ThreadReaders) bool { return true })
			if !slices.Contains(changed, thread) {
				continue
			}
		}
		tell(news)
		// A burst of changes is one read.
		select {
		case <-ctx.Done():
			return true
		case <-time.After(eventStreamPollInterval):
		}
	}
}

func tellEvery(ctx context.Context, news chan<- struct{}, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tell(news)
		}
	}
}

func tell(news chan<- struct{}) {
	select {
	case news <- struct{}{}:
	default:
	}
}

package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type cleanupStore struct {
	remoteWorkerStoreFake
	ticket                 restjobs.ThreadSnapshot
	waiting                string
	threadErr, deliveryErr error
	asked                  []string
}

func (s *cleanupStore) GetThread(id string) (restjobs.ThreadSnapshot, error) {
	if s.threadErr != nil {
		return restjobs.ThreadSnapshot{}, s.threadErr
	}
	if id != s.ticket.Thread.ID {
		return restjobs.ThreadSnapshot{}, restjobs.ErrNotFound
	}
	return s.ticket, nil
}

func (s *cleanupStore) JobThreadID(_ context.Context, id string) (string, error) {
	for _, job := range s.ticket.Jobs {
		if job.ID == id {
			return s.ticket.Thread.ID, nil
		}
	}
	return "", nil
}

func (s *cleanupStore) Deliveries(_ context.Context, ids []string) (map[string]restjobs.Delivery, error) {
	s.asked = ids
	if s.waiting == "" {
		return nil, s.deliveryErr
	}
	return map[string]restjobs.Delivery{ids[len(ids)-1]: {State: s.waiting}}, nil
}

// The real store must keep what the Worker's question needs.
var _ remoteCleanupStore = (*restjobs.PostgresStore)(nil)

func TestRemoteCleanup(t *testing.T) {
	const (
		ticket = "00000000-0000-4000-8000-000000000010"
		second = "00000000-0000-4000-8000-000000000011"
	)
	commit := strings.Repeat("a", 40)
	completed := time.Now().UTC().Add(-time.Hour)
	finished := func() *cleanupStore {
		job := func(id string, status restjobs.Status) restjobs.Snapshot {
			return restjobs.Snapshot{ID: id, Request: restjobs.Request{Repository: "widget"}, Status: status}
		}
		s := &cleanupStore{ticket: restjobs.ThreadSnapshot{Thread: restjobs.Thread{ID: ticket, CompletedAt: &completed}, Jobs: []restjobs.Snapshot{job(ticket, restjobs.StatusSucceeded), job(second, restjobs.StatusFailed)}}}
		s.ticket.Jobs[0].Provider = &restjobs.ProviderOutcome{Provider: "github", Commit: commit}
		return s
	}
	ask := func(s *cleanupStore, id string) (int, string) {
		r := remoteRequest(newRemoteWorkerHandler(t, s), "/v1/worker/cleanup", `{"id":"`+id+`"}`, remoteTestSecret)
		return r.Code, r.Body.String()
	}
	for _, id := range []string{ticket, second} {
		s := finished()
		code, body := ask(s, id)
		var answer struct {
			ID          string    `json:"id"`
			Thread      string    `json:"thread_id"`
			Repository  string    `json:"repository"`
			Sent        []string  `json:"sent_commits"`
			CompletedAt time.Time `json:"completed_at"`
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil || code != 200 || answer.ID != id || answer.Thread != ticket || answer.Repository != "widget" || !slices.Equal(answer.Sent, []string{commit}) || !answer.CompletedAt.Equal(completed) {
			t.Fatalf("finished ticket by %s: %d %s", id, code, body)
		}
		if !slices.Equal(s.asked, []string{ticket, second}) {
			t.Fatalf("asked about the deliveries of %v", s.asked)
		}
	}
	s := finished()
	s.ticket.Jobs[0].Provider = nil
	if code, body := ask(s, ticket); code != 200 || !strings.Contains(body, `"sent_commits":[]`) {
		t.Fatalf("nothing sent must be said: %d %s", code, body)
	}
	for name, test := range map[string]struct {
		change func(*cleanupStore)
		want   int
	}{
		"open":              {func(s *cleanupStore) { s.ticket.Thread.CompletedAt = nil }, 204},
		"no run":            {func(s *cleanupStore) { s.ticket.Jobs = nil }, 204},
		"queued":            {func(s *cleanupStore) { s.ticket.Jobs[1].Status = restjobs.StatusQueued }, 204},
		"running":           {func(s *cleanupStore) { s.ticket.Jobs[1].Status = restjobs.StatusRunning }, 204},
		"another project":   {func(s *cleanupStore) { s.ticket.Jobs[1].Request.Repository = "other" }, 204},
		"unknown":           {func(s *cleanupStore) { s.ticket.Thread.ID = second; s.ticket.Jobs = nil }, 204},
		"held":              {func(s *cleanupStore) { s.waiting = "held" }, 204},
		"refused":           {func(s *cleanupStore) { s.waiting = "refused" }, 204},
		"unclear":           {func(s *cleanupStore) { s.waiting = "uncertain" }, 204},
		"being sent":        {func(s *cleanupStore) { s.waiting = "sending" }, 204},
		"being checked":     {func(s *cleanupStore) { s.waiting = "checking" }, 204},
		"unread ticket":     {func(s *cleanupStore) { s.threadErr = errors.New("down") }, 503},
		"unread deliveries": {func(s *cleanupStore) { s.deliveryErr = errors.New("down") }, 503},
	} {
		s := finished()
		test.change(s)
		if code, body := ask(s, ticket); code != test.want {
			t.Errorf("%s: %d %s, want %d", name, code, body, test.want)
		}
	}
	if code, _ := ask(finished(), "../x"); code != 400 {
		t.Errorf("bad ID: %d", code)
	}
	if r := remoteRequest(newRemoteWorkerHandler(t, finished()), "/v1/worker/cleanup", `{"id":"`+ticket+`"}`, "wrong"); r.Code != 401 {
		t.Errorf("without the Worker's secret: %d", r.Code)
	}
}

package restapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type countedReads struct {
	jobNewsManager
	reads atomic.Int32
}

type jobNewsManager interface {
	restjobs.Manager
	jobNewsStore
	RecordStepForAttempt(restjobs.AttemptHandle, restjobs.Step) error
	FinishAttempt(restjobs.AttemptHandle, restjobs.Status) error
}

func (c *countedReads) EventStreamState(ctx context.Context, id string) (restjobs.Snapshot, restjobs.History, error) {
	c.reads.Add(1)
	return c.jobNewsManager.EventStreamState(ctx, id)
}

func TestJobEventStreamReadsOnlyWhenItsTicketChanges(t *testing.T) {
	sqlite, err := restjobs.OpenSQLiteStore(filepath.Join(webhookPrivateDir(t), "news.db"), managerConfig(4, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlite.Close() })
	managers := map[string]jobNewsManager{"memory": newTestManager(t, managerConfig(4, 8, 8)), "sqlite": sqlite}
	if dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL"); dsn != "" {
		managers["postgres"], _ = apiPostgresStore(t, dsn)
	} else if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
		t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
	}
	for name, manager := range managers {
		t.Run(name, func(t *testing.T) {
			store := &countedReads{jobNewsManager: manager}
			boardThread(t, manager, "alice", "one")
			claim, err := manager.ClaimNextAttempt()
			if err != nil {
				t.Fatal(err)
			}
			handler := newTestHandler(t, store, func() bool { return true })
			writer := newSynchronizedStreamRecorder()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+claim.Job.ID+"/events", nil).WithContext(ctx)
			req.Header.Set("Authorization", "Bearer "+testAPIKey)
			done := make(chan struct{})
			go func() { defer close(done); handler.ServeHTTP(writer, req) }()

			// One read opens the stream and one follows once the watch sees every change.
			within(t, func() bool { return store.reads.Load() == 2 })
			boardThread(t, manager, "alice", "two")
			time.Sleep(1500 * time.Millisecond)
			if got := store.reads.Load(); got != 2 {
				t.Fatalf("a quiet job was read %d times, want 2", got)
			}

			if err := manager.RecordStepForAttempt(claim.Attempt, restjobs.Step{Code: "reading", At: time.Now()}); err != nil {
				t.Fatal(err)
			}
			within(t, func() bool { return strings.Contains(writer.String(), `"reading"`) })
			if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("the stream did not end with its job")
			}
			if !strings.Contains(writer.String(), "event: succeeded") || store.reads.Load() > 5 {
				t.Fatalf("reads=%d body=%q", store.reads.Load(), writer.String())
			}
		})
	}
}

// deadFeed is a store whose watch ends at once.
type deadFeed struct{ *countedReads }

func (deadFeed) WatchThreadChanges(context.Context, func(), func([]string) error) error {
	return errors.New("the watch ended")
}

func TestJobEventStreamKeepsReadingWithoutAWatch(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	store := &countedReads{jobNewsManager: manager}
	boardThread(t, manager, "alice", "one")
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequest(http.MethodGet, "/v1/jobs/"+claim.Job.ID+"/events", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	done := make(chan struct{})
	handler := newTestHandler(t, deadFeed{store}, func() bool { return true })
	start := time.Now()
	go func() { defer close(done); handler.ServeHTTP(newSynchronizedStreamRecorder(), req) }()
	within(t, func() bool { return store.reads.Load() >= 4 })
	if took := time.Since(start); took > eventStreamSafetyRead/2 {
		t.Fatalf("four reads took %s", took)
	}
	cancel()
	<-done
}

// within waits longer than waitForTestCondition: SQLite looks for changes once a second.
func within(t *testing.T, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if condition() {
			return
		}
	}
	t.Fatal("not reached within 5 seconds")
}

package restapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newReadinessTestHandler(t *testing.T, probe func(context.Context) error) *Handler {
	t.Helper()
	handler := newTestHandler(t, newTestManager(t, managerConfig(2, 2, 2)), func() bool { return true })
	handler.config.ReadyError = probe
	return handler
}

func TestReadinessParallelBurstOnHealthyServerSucceeds(t *testing.T) {
	var probes atomic.Int32
	handler := newReadinessTestHandler(t, func(context.Context) error {
		probes.Add(1)
		time.Sleep(50 * time.Millisecond)
		return nil
	})

	const burst = 20
	var wg sync.WaitGroup
	results := make(chan string, 2*burst)
	for range burst {
		wg.Add(2)
		go func() {
			defer wg.Done()
			response := request(handler, http.MethodGet, "/readyz", "", false)
			if response.Code != http.StatusOK {
				results <- "readyz " + response.Body.String()
			}
		}()
		go func() {
			defer wg.Done()
			response := request(handler, http.MethodGet, "/v1/jobs/unknown", "", true)
			if response.Code == http.StatusServiceUnavailable {
				results <- "api " + response.Body.String()
			}
		}()
	}
	wg.Wait()
	close(results)
	for failure := range results {
		t.Errorf("parallel request during healthy burst was refused: %s", failure)
	}
	if got := probes.Load(); got > 2*burst {
		t.Fatalf("probes=%d for a burst of %d requests", got, 2*burst)
	}
}

func TestReadinessConcurrentChecksNeverRunTwoProbesAtOnce(t *testing.T) {
	var active, maxActive atomic.Int32
	handler := newReadinessTestHandler(t, func(context.Context) error {
		now := active.Add(1)
		defer active.Add(-1)
		for {
			seen := maxActive.Load()
			if now <= seen || maxActive.CompareAndSwap(seen, now) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		return nil
	})

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			request(handler, http.MethodGet, "/readyz", "", false)
		}()
		go func() {
			defer wg.Done()
			request(handler, http.MethodGet, "/v1/jobs/unknown", "", true)
		}()
	}
	wg.Wait()
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max concurrent probes=%d, want 1", got)
	}
}

func TestReadinessStillReportsRealFailure(t *testing.T) {
	handler := newReadinessTestHandler(t, func(context.Context) error {
		return errors.New("store down")
	})
	if response := request(handler, http.MethodGet, "/readyz", "", false); response.Code != http.StatusServiceUnavailable || strings.TrimSpace(response.Body.String()) != `{"status":"not_ready"}` {
		t.Fatalf("/readyz during failure = %d %s", response.Code, response.Body.String())
	}
	response := request(handler, http.MethodGet, "/v1/jobs/unknown", "", true)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"not_ready"`) {
		t.Fatalf("API during failure = %d %s, want 503 not_ready", response.Code, response.Body.String())
	}
}

func TestReadinessRecoversAfterFailure(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)
	handler := newReadinessTestHandler(t, func(context.Context) error {
		if failing.Load() {
			return errors.New("publisher down")
		}
		return nil
	})
	if response := request(handler, http.MethodGet, "/readyz", "", false); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("failing /readyz = %d, want 503", response.Code)
	}
	failing.Store(false)
	if response := request(handler, http.MethodGet, "/readyz", "", false); response.Code != http.StatusOK {
		t.Fatalf("recovered /readyz = %d %s, want 200", response.Code, response.Body.String())
	}
	if response := request(handler, http.MethodGet, "/v1/jobs/unknown", "", true); response.Code == http.StatusServiceUnavailable {
		t.Fatalf("recovered API still refused: %s", response.Body.String())
	}
}

// Results are not cached: a store that becomes unavailable is seen by the next request.
func TestReadinessEverySequentialRequestProbes(t *testing.T) {
	var probes atomic.Int32
	handler := newReadinessTestHandler(t, func(context.Context) error {
		probes.Add(1)
		return nil
	})
	request(handler, http.MethodGet, "/v1/jobs/unknown", "", true)
	request(handler, http.MethodGet, "/readyz", "", false)
	if got := probes.Load(); got != 2 {
		t.Fatalf("probes=%d for two sequential requests, want 2", got)
	}
}

func TestReadinessCancelledCallerDoesNotFailSharedProbe(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	handler := newReadinessTestHandler(t, func(context.Context) error {
		started <- struct{}{}
		<-release
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(ctx)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		done <- recorder
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("readiness probe did not start")
	}
	cancel()
	select {
	case response := <-done:
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("cancelled /readyz = %d, want 503", response.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled /readyz did not return")
	}

	waiting := make(chan *httptest.ResponseRecorder, 1)
	go func() { waiting <- request(handler, http.MethodGet, "/readyz", "", false) }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if response := <-waiting; response.Code != http.StatusOK {
		t.Fatalf("caller sharing the probe = %d %s, want 200", response.Code, response.Body.String())
	}
}

package webresearch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestResearcher points a Researcher at a fake SearXNG service and a fake
// web, and logs into the returned buffer.
func newTestResearcher(t *testing.T, results string, pages http.Handler, maxPages int) (*Researcher, *fakeWeb, *bytes.Buffer) {
	t.Helper()
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, results)
	}))
	t.Cleanup(search.Close)
	logs := &bytes.Buffer{}
	researcher, err := New(&Config{Enabled: true, Kind: KindSearXNG, SearchURL: search.URL + "/search", MaxSearches: 1, MaxPages: maxPages}, log.New(logs, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	web := newFakeWeb(t, pages)
	researcher.fetcher = web.fetcher(2 * time.Second)
	researcher.now = func() time.Time { return time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC) }
	return researcher, web, logs
}

func TestResearchReadsPagesAndSkipsFailures(t *testing.T) {
	results := `{"results":[
		{"url":"http://good.example/tomatoes","title":"Search title","content":""},
		{"url":"http://good.example/missing","title":"Missing","content":""},
		{"url":"http://inside.example/admin","title":"Inside","content":""},
		{"url":"http://good.example/plain","title":"Plain title","content":""}
	]}`
	pages := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tomatoes":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>Tomato guide</title><p>Water often.</p>")
		case "/plain":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "Plain notes.")
		default:
			http.NotFound(w, r)
		}
	})
	researcher, web, logs := newTestResearcher(t, results, pages, 8)
	web.answer("good.example", publicTestAddress)
	web.answer("inside.example", "192.168.0.10")
	got, err := researcher.Research(context.Background(), "secret tomato query")
	if err != nil {
		t.Fatal(err)
	}
	retrieved := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	want := []Page{
		{URL: "http://good.example/tomatoes", Title: "Tomato guide", Retrieved: retrieved, Text: "Tomato guide\nWater often."},
		{URL: "http://good.example/plain", Title: "Plain title", Retrieved: retrieved, Text: "Plain notes."},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("pages = %+v\nwant %+v", got, want)
	}
	logged := logs.String()
	if !strings.Contains(logged, "results: 4; pages read: 2; pages skipped: 2") || !strings.Contains(logged, "search host: 127.0.0.1") {
		t.Fatalf("log = %q; want the search host and counts", logged)
	}
	for _, private := range []string{"secret", "tomato", "good.example", "inside.example", "/search"} {
		if strings.Contains(logged, private) {
			t.Errorf("log names %q: %q", private, logged)
		}
	}
}

func TestResearchReadsAtMostMaxPages(t *testing.T) {
	results := `{"results":[{"url":"http://good.example/1"},{"url":"http://good.example/2"},{"url":"http://good.example/3"},{"url":"http://good.example/4"}]}`
	requests := 0
	researcher, web, _ := newTestResearcher(t, results, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "page "+r.URL.Path)
	}), 2)
	web.answer("good.example", publicTestAddress)
	got, err := researcher.Research(context.Background(), "query")
	if err != nil || len(got) != 2 || requests != 2 {
		t.Fatalf("pages = %d, requests = %d, err = %v; want 2 and 2", len(got), requests, err)
	}
}

func TestResearchKeepsPagesReadBeforeTheBudgetRunsOut(t *testing.T) {
	results := `{"results":[{"url":"http://good.example/fast"},{"url":"http://good.example/slow"},{"url":"http://good.example/late"}]}`
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	researcher, web, logs := newTestResearcher(t, results, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if r.URL.Path == "/slow" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		fmt.Fprint(w, "page "+r.URL.Path)
	}), 8)
	web.answer("good.example", publicTestAddress)
	researcher.budget = 300 * time.Millisecond
	started := time.Now()
	got, err := researcher.Research(context.Background(), "query")
	if err != nil || len(got) != 1 || got[0].Text != "page /fast" {
		t.Fatalf("pages = %+v, err = %v; want only the fast page", got, err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("research took %s; want it to stop at the budget", elapsed)
	}
	if !strings.Contains(logs.String(), "pages read: 1; pages skipped: 2") {
		t.Fatalf("log = %q", logs.String())
	}
}

func TestResearchReportsSearchFailureWithoutTheQuery(t *testing.T) {
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "not json")
	}))
	t.Cleanup(search.Close)
	logs := &bytes.Buffer{}
	researcher, err := New(&Config{Enabled: true, Kind: KindSearXNG, SearchURL: search.URL, MaxSearches: 1, MaxPages: 2}, log.New(logs, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	_, err = researcher.Research(context.Background(), "private words")
	if !errors.Is(err, errSearchResponse) || strings.Contains(err.Error(), "private") || strings.Contains(logs.String(), "private") {
		t.Fatalf("error = %v, log = %q", err, logs.String())
	}
}

func TestResearchStopsWhenTheCallerCancels(t *testing.T) {
	researcher, web, _ := newTestResearcher(t, `{"results":[{"url":"http://good.example/a"}]}`, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "page")
	}), 2)
	web.answer("good.example", publicTestAddress)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := researcher.Research(ctx, "query"); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want %v", err, context.Canceled)
	}
}

func TestNewRefusesAConfigThatIsOffOrInvalid(t *testing.T) {
	for name, config := range map[string]*Config{
		"absent":   nil,
		"disabled": {Kind: KindSearXNG, SearchURL: "http://searxng/search", MaxSearches: 1, MaxPages: 1},
		"invalid":  {Enabled: true, Kind: "brave", SearchURL: "http://searxng/search", MaxSearches: 1, MaxPages: 1},
	} {
		if _, err := New(config, nil); err == nil {
			t.Errorf("New(%s) accepted the config", name)
		}
	}
}

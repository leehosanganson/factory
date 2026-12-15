package webresearch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func newTestSearcher(t *testing.T, handler http.Handler, maxResults int) *searxngSearcher {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	searchURL, err := ParseSearchURL(server.URL + "/search")
	if err != nil {
		t.Fatal(err)
	}
	return newSearXNGSearcher(searchURL, maxResults, 2*time.Second)
}

func TestSearXNGSearchSendsTheQueryAndReadsResults(t *testing.T) {
	var got url.Values
	var agent string
	searcher := newTestSearcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			http.NotFound(w, r)
			return
		}
		got, agent = r.URL.Query(), r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"query":"x","results":[
			{"url":"https://one.example/a","title":" First  result ","content":"First snippet"},
			{"url":"https://ONE.example/a#section","title":"Same page again","content":""},
			{"url":"ftp://files.example/b","title":"Not web","content":""},
			{"url":"javascript:alert(1)","title":"Script","content":""},
			{"url":"","title":"Empty","content":""},
			{"url":"http://two.example/b","title":"Second","content":"Second snippet","engine":"duckduckgo"},
			{"url":"https://three.example/c","title":"Third","content":""},
			{"url":"https://four.example/d","title":"Fourth","content":""}
		]}`)
	}), 3)
	results, err := searcher.search(context.Background(), "  tomato growing  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.Get("q") != "tomato growing" || got.Get("format") != "json" || agent != "Factory web research" {
		t.Fatalf("query = %v, user agent = %q", got, agent)
	}
	want := []searchResult{
		{URL: "https://one.example/a", Title: "First result", Content: "First snippet"},
		{URL: "http://two.example/b", Title: "Second", Content: "Second snippet"},
		{URL: "https://three.example/c", Title: "Third"},
	}
	if fmt.Sprint(results) != fmt.Sprint(want) {
		t.Fatalf("results = %+v, want %+v", results, want)
	}
}

func TestSearXNGSearchRefusesBadAnswers(t *testing.T) {
	for name, test := range map[string]struct {
		handler http.HandlerFunc
		want    error
	}{
		"bad JSON":        {func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"results":[`) }, errSearchResponse},
		"HTML page":       {func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `<html>Forbidden</html>`) }, errSearchResponse},
		"no results list": {func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"answers":[]}`) }, errSearchResponse},
		"wrong shape":     {func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"results":{"url":"x"}}`) }, errSearchResponse},
		"JSON off":        {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }, errSearchStatus},
		"server error":    {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, errSearchStatus},
	} {
		t.Run(name, func(t *testing.T) {
			searcher := newTestSearcher(t, test.handler, 5)
			if _, err := searcher.search(context.Background(), "query"); !errors.Is(err, test.want) {
				t.Fatalf("search error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestSearXNGSearchDoesNotFollowRedirects(t *testing.T) {
	followed := false
	searcher := newTestSearcher(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			fmt.Fprint(w, `{"results":[]}`)
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}), 5)
	if _, err := searcher.search(context.Background(), "query"); !errors.Is(err, errSearchStatus) {
		t.Fatalf("search error = %v, want %v", err, errSearchStatus)
	}
	if followed {
		t.Fatal("the search client followed a redirect")
	}
}

func TestSearXNGSearchRefusesEmptyOrLongQueries(t *testing.T) {
	searcher := newTestSearcher(t, http.NotFoundHandler(), 5)
	for _, query := range []string{"", "   ", string(make([]byte, maxQueryBytes+1))} {
		if _, err := searcher.search(context.Background(), query); !errors.Is(err, errQuery) {
			t.Errorf("search(%d bytes) error = %v, want %v", len(query), err, errQuery)
		}
	}
}

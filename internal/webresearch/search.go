package webresearch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxQueryBytes caps the search text sent to the search service.
const maxQueryBytes = 1024

// RequestQuery fits a notebook request into one search without splitting a character.
func RequestQuery(task string) string {
	return strings.TrimSpace(capText(strings.TrimSpace(task), maxQueryBytes))
}

// Search errors have fixed text, so the query and the search URL never reach a log.
var (
	errQuery          = errors.New("the search text is empty or too long")
	errSearchFailed   = errors.New("the search service could not be reached")
	errSearchStatus   = errors.New("the search service did not answer with results")
	errSearchResponse = errors.New("the search service sent results Factory could not read")
)

// searchResult is one result from the search service.
type searchResult struct {
	URL     string
	Title   string
	Content string
}

// searxngSearcher asks a SearXNG service for results through its JSON API.
// The operator named the service, so it may be inside their own network and
// is not checked against the public-address rule. It does not follow
// redirects, use a proxy, or keep cookies.
type searxngSearcher struct {
	searchURL  *url.URL
	client     *http.Client
	maxResults int
}

func newSearXNGSearcher(searchURL *url.URL, maxResults int, timeout time.Duration) *searxngSearcher {
	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            (&net.Dialer{Timeout: timeout}).DialContext,
		DisableKeepAlives:      true,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 64 << 10,
	}
	return &searxngSearcher{
		searchURL:  searchURL,
		maxResults: maxResults,
		client: &http.Client{
			Transport: transport,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// search sends one query and returns up to maxResults http or https results,
// without repeats.
func (s *searxngSearcher) search(ctx context.Context, query string) ([]searchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > maxQueryBytes {
		return nil, errQuery
	}
	target := *s.searchURL
	target.RawQuery = url.Values{"q": {query}, "format": {"json"}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errSearchFailed
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		return nil, errSearchFailed
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errSearchStatus
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, response.Body, maxBodyBytes))
	if err != nil {
		return nil, errSearchResponse
	}
	return parseSearXNG(body, s.maxResults)
}

// parseSearXNG reads a SearXNG JSON answer. It keeps http and https results
// with a host, drops repeats of the same link, and stops at limit.
func parseSearXNG(body []byte, limit int) ([]searchResult, error) {
	var payload struct {
		Results *[]struct {
			URL     string `json:"url"`
			Title   string `json:"title"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Results == nil {
		return nil, errSearchResponse
	}
	results := []searchResult{}
	seen := make(map[string]struct{})
	for _, item := range *payload.Results {
		if len(results) >= limit {
			break
		}
		parsed, err := url.Parse(strings.TrimSpace(item.URL))
		if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.Opaque != "" {
			continue
		}
		parsed.Fragment, parsed.RawFragment = "", ""
		parsed.Host = strings.ToLower(parsed.Host)
		key := parsed.String()
		if len(key) > maxURLBytes {
			continue
		}
		if _, repeat := seen[key]; repeat {
			continue
		}
		seen[key] = struct{}{}
		results = append(results, searchResult{
			URL:     key,
			Title:   capText(collapseSpace(strings.ToValidUTF8(item.Title, "")), 512),
			Content: capText(collapseSpace(strings.ToValidUTF8(item.Content, "")), 2048),
		})
	}
	return results, nil
}

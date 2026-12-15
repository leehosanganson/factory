package webresearch

import (
	"context"
	"errors"
	"io"
	"log"
	"time"
)

// researchBudget bounds one research run: the search and all page fetches.
const researchBudget = 60 * time.Second

// Page is one web page the Worker read. Its text came from the web, so it is
// untrusted.
type Page struct {
	URL       string
	Title     string
	Retrieved time.Time
	Text      string
}

// Researcher searches once and reads the result pages.
type Researcher struct {
	searcher *searxngSearcher
	fetcher  *fetcher
	maxPages int
	budget   time.Duration
	logger   *log.Logger
	now      func() time.Time
	host     string
}

// New returns a Researcher for an enabled, valid config. A nil logger logs nothing.
func New(config *Config, logger *log.Logger) (*Researcher, error) {
	if !config.On() {
		return nil, errors.New("web research is not enabled")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	searchURL, err := ParseSearchURL(config.SearchURL)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &Researcher{
		searcher: newSearXNGSearcher(searchURL, config.MaxPages, requestTimeout),
		fetcher:  newFetcher(nil, nil, requestTimeout),
		maxPages: config.MaxPages,
		budget:   researchBudget,
		logger:   logger,
		now:      time.Now,
		host:     searchURL.Hostname(),
	}, nil
}

// Research searches once for query and reads up to the configured number of
// result pages within one overall time budget. A page that cannot be read is
// skipped and counted. When the budget runs out, the pages read so far are
// returned; when ctx itself ends, Research returns its error. The log names
// only the search host and counts, never the query or a page link.
func (r *Researcher) Research(ctx context.Context, query string) ([]Page, error) {
	runCtx, cancel := context.WithTimeout(ctx, r.budget)
	defer cancel()
	results, err := r.searcher.search(runCtx, query)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		r.logger.Printf("web research search failed; search host: %s", r.host)
		return nil, err
	}
	if len(results) > r.maxPages {
		results = results[:r.maxPages]
	}
	pages := make([]Page, 0, len(results))
	skipped := 0
	for _, result := range results {
		if runCtx.Err() != nil {
			skipped++
			continue
		}
		fetched, err := r.fetcher.fetch(runCtx, result.URL)
		if err != nil || fetched.Text == "" {
			skipped++
			continue
		}
		title := fetched.Title
		if title == "" {
			title = result.Title
		}
		pages = append(pages, Page{URL: fetched.URL, Title: title, Retrieved: r.now().UTC(), Text: fetched.Text})
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	r.logger.Printf("web research finished; search host: %s; results: %d; pages read: %d; pages skipped: %d", r.host, len(results), len(pages), skipped)
	return pages, nil
}

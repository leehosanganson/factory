// Package webresearch lets a Worker search the web and read result pages
// before an agent starts, so the pages can become sources. It runs on the
// Worker, never inside the agent sandbox, and only when the operator turns it
// on. Page fetches refuse addresses inside the operator's network.
package webresearch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// KindSearXNG is a self-hosted SearXNG search service read through its JSON
// API. It needs no key.
const KindSearXNG = "searxng"

// Limits for the number of searches and pages in one research run.
const (
	DefaultMaxSearches = 5
	MaxSearchesLimit   = 5
	DefaultMaxPages    = 8
	MaxPagesLimit      = 10
)

const maxSearchURLBytes = 2048

// Config is the operator's web_research block. When the block is absent or
// enabled is false, web research is off. Kind is a closed list so that other
// search services can be added later; only searxng exists now. A kind that
// needs a key will add its own key file field then.
type Config struct {
	Enabled     bool   `json:"enabled"`
	Kind        string `json:"kind,omitempty"`
	SearchURL   string `json:"search_url,omitempty"`
	MaxSearches int    `json:"max_searches,omitempty"`
	MaxPages    int    `json:"max_pages,omitempty"`
}

// configFields are the only keys a web_research block may hold.
var configFields = map[string]struct{}{"enabled": {}, "kind": {}, "search_url": {}, "max_searches": {}, "max_pages": {}}

// UnmarshalJSON reads the block strictly: it refuses unknown keys, null
// values, wrong types, and a block without enabled. Omitted limits take their
// defaults; a limit that is given, even 0, is kept so Validate can refuse it.
func (c *Config) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return errors.New("web_research must be an object")
	}
	for key, raw := range fields {
		if _, ok := configFields[key]; !ok {
			return fmt.Errorf("web_research has an unknown field %q", key)
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("web_research.%s must not be null", key)
		}
	}
	if _, ok := fields["enabled"]; !ok {
		return errors.New("web_research.enabled is required")
	}
	var decoded struct {
		Enabled     bool   `json:"enabled"`
		Kind        string `json:"kind"`
		SearchURL   string `json:"search_url"`
		MaxSearches *int   `json:"max_searches"`
		MaxPages    *int   `json:"max_pages"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return errors.New("web_research has a field of the wrong type")
	}
	*c = Config{Enabled: decoded.Enabled, Kind: decoded.Kind, SearchURL: decoded.SearchURL, MaxSearches: DefaultMaxSearches, MaxPages: DefaultMaxPages}
	if decoded.MaxSearches != nil {
		c.MaxSearches = *decoded.MaxSearches
	}
	if decoded.MaxPages != nil {
		c.MaxPages = *decoded.MaxPages
	}
	return nil
}

// Validate refuses a block that cannot run safely. An enabled block needs a
// known kind, a search URL, and limits in range. A disabled block may leave
// fields out, but any field it gives must still be valid.
func (c Config) Validate() error {
	switch c.Kind {
	case KindSearXNG:
	case "":
		if c.Enabled {
			return errors.New("web_research.kind is required; use searxng")
		}
	default:
		return errors.New("web_research.kind must be searxng")
	}
	if c.SearchURL != "" || c.Enabled {
		if _, err := ParseSearchURL(c.SearchURL); err != nil {
			return err
		}
	}
	if c.Enabled || c.MaxSearches != 0 {
		if c.MaxSearches < 1 || c.MaxSearches > MaxSearchesLimit {
			return fmt.Errorf("web_research.max_searches must be between 1 and %d", MaxSearchesLimit)
		}
	}
	if c.Enabled || c.MaxPages != 0 {
		if c.MaxPages < 1 || c.MaxPages > MaxPagesLimit {
			return fmt.Errorf("web_research.max_pages must be between 1 and %d", MaxPagesLimit)
		}
	}
	return nil
}

// On reports whether web research is configured and turned on.
func (c *Config) On() bool { return c != nil && c.Enabled }

// ParseSearchURL checks the operator's search URL: an http or https URL with
// a host and no user name, password, query, or fragment. It may name a
// private address, because the operator may run the search service inside
// their own network.
func ParseSearchURL(raw string) (*url.URL, error) {
	invalid := errors.New("web_research.search_url must be an http or https URL with a host and no user name, query, or fragment")
	if raw == "" || len(raw) > maxSearchURLBytes || strings.ContainsAny(raw, " \t\r\n\x00\\") {
		return nil, invalid
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Opaque != "" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.Contains(raw, "#") {
		return nil, invalid
	}
	return parsed, nil
}

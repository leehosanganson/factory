package webresearch

import (
	"encoding/json"
	"testing"
)

func TestConfigReadsBlockAndFillsDefaults(t *testing.T) {
	var config Config
	if err := json.Unmarshal([]byte(`{"enabled":true,"kind":"searxng","search_url":"http://searxng:8080/search"}`), &config); err != nil {
		t.Fatal(err)
	}
	want := Config{Enabled: true, Kind: KindSearXNG, SearchURL: "http://searxng:8080/search", MaxSearches: DefaultMaxSearches, MaxPages: DefaultMaxPages}
	if config != want {
		t.Fatalf("config = %+v, want %+v", config, want)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if !config.On() {
		t.Fatal("On() = false for an enabled block")
	}
	var absent *Config
	if absent.On() {
		t.Fatal("On() = true for an absent block")
	}
}

func TestConfigRefusesBadBlocks(t *testing.T) {
	for name, document := range map[string]string{
		"enabled missing":         `{"kind":"searxng","search_url":"http://searxng/search"}`,
		"unknown field":           `{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","api_key_file":"/run/key"}`,
		"null value":              `{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_pages":null}`,
		"enabled is a string":     `{"enabled":"true","kind":"searxng","search_url":"http://searxng/search"}`,
		"max_pages is a string":   `{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_pages":"8"}`,
		"max_pages is a fraction": `{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_pages":2.5}`,
		"block is an array":       `[]`,
		"block is null":           `null`,
	} {
		t.Run(name, func(t *testing.T) {
			var config Config
			if err := json.Unmarshal([]byte(document), &config); err == nil {
				if err := config.Validate(); err == nil {
					t.Fatalf("accepted %s", document)
				}
			}
		})
	}
}

func TestConfigValidateFailsClosed(t *testing.T) {
	enabled := func(change func(*Config)) Config {
		config := Config{Enabled: true, Kind: KindSearXNG, SearchURL: "https://search.example/search", MaxSearches: 5, MaxPages: 8}
		change(&config)
		return config
	}
	for name, config := range map[string]Config{
		"kind missing":              enabled(func(c *Config) { c.Kind = "" }),
		"kind unknown":              enabled(func(c *Config) { c.Kind = "brave" }),
		"search_url missing":        enabled(func(c *Config) { c.SearchURL = "" }),
		"search_url ftp":            enabled(func(c *Config) { c.SearchURL = "ftp://search.example/" }),
		"search_url user":           enabled(func(c *Config) { c.SearchURL = "https://user:pw@search.example/search" }),
		"search_url query":          enabled(func(c *Config) { c.SearchURL = "https://search.example/search?q=x" }),
		"search_url empty query":    enabled(func(c *Config) { c.SearchURL = "https://search.example/search?" }),
		"search_url fragment":       enabled(func(c *Config) { c.SearchURL = "https://search.example/search#top" }),
		"search_url no host":        enabled(func(c *Config) { c.SearchURL = "https:///search" }),
		"search_url relative":       enabled(func(c *Config) { c.SearchURL = "/search" }),
		"search_url space":          enabled(func(c *Config) { c.SearchURL = "https://search.example/a b" }),
		"max_pages zero":            enabled(func(c *Config) { c.MaxPages = 0 }),
		"max_pages above cap":       enabled(func(c *Config) { c.MaxPages = MaxPagesLimit + 1 }),
		"max_pages negative":        enabled(func(c *Config) { c.MaxPages = -1 }),
		"max_searches zero":         enabled(func(c *Config) { c.MaxSearches = 0 }),
		"max_searches above cap":    enabled(func(c *Config) { c.MaxSearches = MaxSearchesLimit + 1 }),
		"disabled with bad kind":    {Kind: "google"},
		"disabled with bad url":     {SearchURL: "file:///etc/passwd"},
		"disabled with bad maximum": {MaxPages: 99},
	} {
		t.Run(name, func(t *testing.T) {
			if err := config.Validate(); err == nil {
				t.Fatalf("Validate(%+v) accepted a bad block", config)
			}
		})
	}
	for name, config := range map[string]Config{
		"disabled and empty":        {},
		"disabled with defaults":    {MaxSearches: DefaultMaxSearches, MaxPages: DefaultMaxPages},
		"private search address":    enabled(func(c *Config) { c.SearchURL = "http://10.0.0.5:8888/search" }),
		"loopback search address":   enabled(func(c *Config) { c.SearchURL = "http://127.0.0.1:8080" }),
		"page cap at limit":         enabled(func(c *Config) { c.MaxPages = MaxPagesLimit }),
		"one page and one search":   enabled(func(c *Config) { c.MaxPages, c.MaxSearches = 1, 1 }),
		"disabled with full values": enabled(func(c *Config) { c.Enabled = false }),
	} {
		t.Run(name, func(t *testing.T) {
			if err := config.Validate(); err != nil {
				t.Fatalf("Validate(%+v) = %v, want valid", config, err)
			}
		})
	}
}

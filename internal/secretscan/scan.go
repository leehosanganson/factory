// Package secretscan is the only boundary that handles Betterleaks matches.
package secretscan

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/betterleaks/betterleaks/v2/config"
	"github.com/betterleaks/betterleaks/v2/scan"
)

const (
	MaxFile     = 4 << 20
	MaxTotal    = 32 << 20
	Timeout     = 30 * time.Second
	maxFindings = 20
)

type Piece struct {
	Path  string
	First int
	Text  string
	Old   string // text the reader already has: its findings do not count again
}
type Finding struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	Line int    `json:"line"`
}
type Result struct {
	Findings []Finding `json:"findings"`
	Total    int       `json:"findings_total"`
	Checked  bool      `json:"checked"`
}

// Incomplete is a check that did not finish. Its list is empty, never null.
func Incomplete() Result { return Result{Findings: []Finding{}} }

func (r Result) Clean() bool { return r.Checked && r.Total == 0 }
func (r Result) Valid() bool {
	if r.Clean() || r.Total < 0 || len(r.Findings) != min(maxFindings, r.Total) {
		return false
	}
	for _, f := range r.Findings {
		switch f.Kind {
		case "GitHub token", "Private key", "Password", "Secret":
		default:
			return false
		}
		if f.Line < 1 || f.Path == "" || safePath(f.Path) != f.Path {
			return false
		}
	}
	return true
}

// ScanString reports detection errors only to its logger. Discard every byte
// and fail closed for all concurrent calls if a detection error occurs.
type errorSink struct{ atomic.Uint64 }

func (s *errorSink) Write(b []byte) (int, error) { s.Add(1); return len(b), nil }

var failures errorSink
var scanner = sync.OnceValue(func() *scan.Scanner {
	cfg, err := config.Default()
	if err != nil {
		return nil
	}
	// Never apply source exclusions (vendor, node_modules, SVG, etc.).
	cfg.PrefilterExpr = ""
	logger := slog.New(slog.NewTextHandler(&failures, &slog.HandlerOptions{Level: slog.LevelError}))
	s, err := scan.New(cfg, scan.WithLogger(logger), scan.WithWorkers(2), scan.WithAllowSignatures(), scan.WithPrecompile())
	if err != nil {
		return nil
	}
	return s
})
var slots = make(chan struct{}, 2)

// Identify images by their contents: a text file named image.png is still text.
func BinaryImage(data string) bool {
	return strings.HasPrefix(data, "\x89PNG") || strings.HasPrefix(data, "\xff\xd8\xff") || strings.HasPrefix(data, "GIF87a") || strings.HasPrefix(data, "GIF89a") || strings.HasPrefix(data, "RIFF") && len(data) >= 12 && data[8:12] == "WEBP"
}

func Scan(parent context.Context, pieces []Piece) Result {
	ctx, cancel := context.WithTimeout(parent, Timeout)
	defer cancel()
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return Incomplete()
	}
	done := make(chan Result, 1)
	go func() {
		defer func() { <-slots }()
		done <- check(ctx, pieces)
	}()
	select {
	case r := <-done:
		return r
	case <-ctx.Done():
		return Incomplete()
	}
}

type knownKey struct{}

// WithKnown makes every Scan with the returned context also find these texts, each as a secret of no special kind.
func WithKnown(parent context.Context, texts []string) context.Context {
	return context.WithValue(parent, knownKey{}, slices.DeleteFunc(slices.Clone(texts), func(text string) bool { return text == "" }))
}

// Known are the texts of WithKnown.
func Known(ctx context.Context) []string {
	known, _ := ctx.Value(knownKey{}).([]string)
	return known
}

// KnownMatch is a known text and its line, from 0.
type KnownMatch struct {
	Line int
	Text string
}

// FindKnown finds the known texts that old does not have as often, at most one for each line. It stops when ctx ends.
func FindKnown(ctx context.Context, text, old string) []KnownMatch {
	var matches []KnownMatch
	lines := map[int]bool{}
	for _, known := range Known(ctx) {
		had := strings.Count(old, known)
		line := 0
		for from := 0; ctx.Err() == nil; {
			at := strings.Index(text[from:], known)
			if at < 0 {
				break
			}
			line += strings.Count(text[from:from+at], "\n")
			if had--; had < 0 && !lines[line] {
				lines[line] = true
				matches = append(matches, KnownMatch{line, known})
			}
			line += strings.Count(known, "\n")
			from += at + len(known)
		}
	}
	return matches
}

// KnownIn reports whether r holds a known text. It reads r in pieces, so its size does not matter.
func KnownIn(ctx context.Context, r io.Reader) (bool, error) {
	longest := 1
	for _, known := range Known(ctx) {
		longest = max(longest, len(known))
	}
	data := make([]byte, longest-1+64<<10)
	for kept := 0; ; {
		n, err := io.ReadFull(r, data[kept:])
		now := data[:kept+n]
		for _, known := range Known(ctx) {
			if bytes.Contains(now, []byte(known)) {
				return true, nil
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return false, ctx.Err()
		}
		if err != nil {
			return false, err
		}
		kept = copy(data, now[len(now)-longest+1:])
	}
}

func check(ctx context.Context, pieces []Piece) Result {
	r := Incomplete()
	before := failures.Load()
	s := scanner()
	if s == nil {
		return r
	}
	remaining := MaxTotal
	for _, p := range pieces {
		remaining -= len(p.Text) + len(p.Old)
		if remaining < 0 || len(p.Text) > MaxFile || len(p.Old) > MaxFile || ctx.Err() != nil {
			return r
		}
		old := map[[2]string]int{}
		if p.Old != "" {
			for _, m := range s.ScanString(p.Old) {
				old[[2]string{m.RuleID, m.Match.Value}]++
			}
		}
		pathFor := func() string {
			path := safePath(p.Path)
			if len(s.ScanString(p.Path)) > 0 || len(s.ScanString(path)) > 0 || len(FindKnown(ctx, p.Path, "")) > 0 {
				return "File name"
			}
			return path
		}
		found := map[int]bool{}
		for _, m := range s.ScanString(p.Text) {
			if key := [2]string{m.RuleID, m.Match.Value}; old[key] > 0 {
				old[key]--
				continue
			}
			line := max(1, m.Location.StartLine) - 1
			found[line] = true
			r.Total++
			if len(r.Findings) == maxFindings {
				continue
			}
			kind := "Secret"
			switch {
			case strings.HasPrefix(m.RuleID, "github-"):
				kind = "GitHub token"
			case strings.HasSuffix(m.RuleID, "private-key"):
				kind = "Private key"
			case strings.HasSuffix(m.RuleID, "password"):
				kind = "Password"
			}
			r.Findings = append(r.Findings, Finding{kind, pathFor(), max(1, p.First) + line})
		}
		for _, match := range FindKnown(ctx, p.Text, p.Old) {
			if found[match.Line] {
				continue // one finding for a value that a rule also knows
			}
			r.Total++
			if len(r.Findings) < maxFindings {
				r.Findings = append(r.Findings, Finding{"Secret", pathFor(), max(1, p.First) + match.Line})
			}
		}
	}
	r.Checked = ctx.Err() == nil && before == failures.Load()
	return r
}

func safePath(path string) string {
	var b strings.Builder
	for _, c := range path {
		if !unicode.IsPrint(c) {
			c = '?'
		}
		if b.Len()+len(string(c)) > 240 {
			break
		}
		b.WriteRune(c)
	}
	return b.String()
}

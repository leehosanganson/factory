// Package modelusage holds the bounded part of a harness report shared by Workers and run storage.
package modelusage

import "regexp"

// Input excludes cache hits. A reported zero is distinct from an absent counter.
type Report struct {
	Model  string `json:"model,omitempty"`
	Input  *int64 `json:"input,omitempty"`
	Cached *int64 `json:"cached,omitempty"`
	Output *int64 `json:"output,omitempty"`
}

var modelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)

func (r *Report) Valid() bool {
	if r == nil {
		return true
	}
	if *r == (Report{}) || r.Model != "" && !modelID.MatchString(r.Model) {
		return false
	}
	for _, n := range []*int64{r.Input, r.Cached, r.Output} {
		if n != nil && (*n < 0 || *n > 1_000_000_000) {
			return false
		}
	}
	return true
}

func (r *Report) Clone() *Report {
	if r == nil {
		return nil
	}
	copyCount := func(n *int64) *int64 {
		if n == nil {
			return nil
		}
		return new(*n)
	}
	return &Report{Model: r.Model, Input: copyCount(r.Input), Cached: copyCount(r.Cached), Output: copyCount(r.Output)}
}

// Plus never presents a partial sum as a complete total. A mixed run has no single model.
func (r Report) Plus(other Report) Report {
	if r.Model != other.Model {
		r.Model = ""
	}
	r.Input = sum(r.Input, other.Input)
	r.Cached = sum(r.Cached, other.Cached)
	r.Output = sum(r.Output, other.Output)
	return r
}

func sum(a, b *int64) *int64 {
	// Keep aggregate counts exact in JSON clients, too.
	if a == nil || b == nil || *b > (1<<53-1)-*a {
		return nil
	}
	return new(*a + *b)
}

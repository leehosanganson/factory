package main

import (
	"fmt"
	"slices"
	"testing"
)

// A test that no computer runs would pass without being tried.
func TestEveryTestRunsOnExactlyOneComputer(t *testing.T) {
	for count := range 12 {
		var tests []string
		for i := range count {
			tests = append(tests, fmt.Sprintf("Test%02d", i))
		}
		for parts := 1; parts <= 4; parts++ {
			var all []string
			for number := 1; number <= parts; number++ {
				all = append(all, share(tests, number, parts)...)
			}
			slices.Sort(all)
			if !slices.Equal(all, tests) {
				t.Fatalf("%d parts run %v, want %v", parts, all, tests)
			}
		}
	}
}

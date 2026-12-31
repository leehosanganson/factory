package projectsfolder

import (
	"slices"
	"strings"
)

// maxMergeEdits bounds the time and memory of one comparison. Beyond it, the reviewer chooses.
const maxMergeEdits = 2000

// MergeNoteText joins two edits of the same note line by line. It does not need Git, which the
// Controller's image does not have. ok is false when the reviewer must choose: both sides changed
// the same or neighbouring lines, both moved one line to different places, the texts differ too much, or the result is too large.
func MergeNoteText(original, current, proposed string) (text string, ok bool) {
	switch {
	case current == original || current == proposed:
		return proposed, true
	case proposed == original:
		return current, true
	}
	base, ours, theirs := noteLines(original), noteLines(current), noteLines(proposed)
	inOurs, ok := matchLines(base, ours)
	if !ok {
		return "", false
	}
	inTheirs, ok := matchLines(base, theirs)
	if !ok {
		return "", false
	}
	var merged strings.Builder
	count := map[string]int{}
	o, a, b := 0, 0, 0
	for {
		// Up to the next line that both sides kept, at most one side may differ from the original.
		next := o
		for next < len(base) && (inOurs[next] < 0 || inTheirs[next] < 0) {
			next++
		}
		endA, endB := len(ours), len(theirs)
		if next < len(base) {
			endA, endB = inOurs[next], inTheirs[next]
		}
		was, mine, other := base[o:next], ours[a:endA], theirs[b:endB]
		switch {
		case slices.Equal(mine, was):
			mine = other
		case !slices.Equal(other, was) && !slices.Equal(mine, other):
			return "", false
		}
		for _, line := range mine {
			merged.WriteString(line)
			count[line]++
		}
		if next == len(base) {
			return merged.String(), merged.Len() <= MaxPageBytes && !movedTwice(base, ours, theirs, inOurs, inTheirs, count)
		}
		merged.WriteString(base[next])
		count[base[next]]++
		o, a, b = next+1, endA+1, endB+1
	}
}

// movedTwice reports whether a line that both sides took from its place is in the joined text more
// often than on either side: each side put it somewhere else.
func movedTwice(base, ours, theirs []string, inOurs, inTheirs []int, count map[string]int) bool {
	mine, other := map[string]int{}, map[string]int{}
	for _, line := range ours {
		mine[line]++
	}
	for _, line := range theirs {
		other[line]++
	}
	for i, line := range base {
		if inOurs[i] < 0 && inTheirs[i] < 0 && strings.TrimSpace(line) != "" && count[line] > max(mine[line], other[line]) {
			return true
		}
	}
	return false
}

func noteLines(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// matchLines returns, for each line of from, its place in to, or -1 when it is gone. It finds the
// fewest edits (Myers' algorithm) and gives up after maxMergeEdits.
func matchLines(from, to []string) ([]int, bool) {
	match := make([]int, len(from))
	for i := range match {
		match[i] = -1
	}
	start := 0
	for start < len(from) && start < len(to) && from[start] == to[start] {
		match[start] = start
		start++
	}
	n, m := len(from), len(to)
	for n > start && m > start && from[n-1] == to[m-1] {
		n, m = n-1, m-1
		match[n] = m
	}
	from, to = from[start:n], to[start:m]
	n, m = len(from), len(to)
	// far[d][k+d] is the furthest line of from reached with d edits on diagonal k = x - y.
	var far [][]int32
	reach := func(d, k int) (x int, down bool) {
		if d == 0 {
			return 0, false
		}
		last := far[d-1]
		at := func(k int) int { return int(last[k+d-1]) }
		if k == -d || k != d && at(k-1) < at(k+1) {
			return at(k + 1), true
		}
		return at(k-1) + 1, false
	}
	for d := 0; d <= maxMergeEdits; d++ {
		row := make([]int32, 2*d+1)
		for k := -d; k <= d; k += 2 {
			x, _ := reach(d, k)
			for x < n && x-k >= 0 && x-k < m && from[x] == to[x-k] {
				x++
			}
			row[k+d] = int32(x)
			if x < n || x-k < m {
				continue
			}
			for x = n; ; d-- {
				before, down := reach(d, k)
				for ; x > before; x-- {
					match[start+x-1] = start + x - 1 - k
				}
				if d == 0 {
					return match, true
				}
				if down {
					k++
				} else {
					k, x = k-1, x-1
				}
			}
		}
		far = append(far, row)
	}
	return nil, false
}

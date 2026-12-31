package projectsfolder

import (
	"strconv"
	"strings"
	"testing"
)

func TestMergeNoteText(t *testing.T) {
	t.Setenv("PATH", "") // The Controller's image has no Git.
	many := func(mark string) string {
		var b strings.Builder
		for i := range 3 * maxMergeEdits {
			b.WriteString(mark + strconv.Itoa(i) + "\n")
		}
		return b.String()
	}
	half := strings.Repeat("w", MaxPageBytes/2) + "\n"
	for _, c := range []struct {
		name, original, current, proposed, want string
		ok                                      bool
	}{
		{"only the person", "a\nb\n", "a\nB\n", "a\nb\n", "a\nB\n", true},
		{"only the agent", "a\nb\n", "a\nb\n", "a\nB\n", "a\nB\n", true},
		{"both the same", "a\nb\nc\n", "a\nB\nc\n", "a\nB\nc\n", "a\nB\nc\n", true},
		{"apart", "a\nb\nc\n", "A\nb\nc\n", "a\nb\nC\n", "A\nb\nC\n", true},
		{"same line", "a\nb\nc\n", "a\nX\nc\n", "a\nY\nc\n", "", false},
		{"neighbours", "a\nb\nc\n", "A\nb\nc\n", "a\nB\nc\n", "", false},
		{"one part the same, one apart", "a\nb\nc\nd\ne\n", "A\nb\nc\nd\nE\n", "A\nb\nC\nd\ne\n", "A\nb\nC\nd\nE\n", true},
		{"added at both ends", "b\n", "a\nb\n", "b\nc\n", "a\nb\nc\n", true},
		{"both added at one place", "a\nb\n", "a\nx\nb\n", "a\ny\nb\n", "", false},
		{"removed and changed", "a\nb\nc\n", "a\nc\n", "a\nB\nc\n", "", false},
		{"removed and added apart", "a\nb\nc\nd\n", "a\nc\nd\n", "a\nb\nc\nd\ne\n", "a\nc\nd\ne\n", true},
		{"repeated lines", "\n\na\n\n\nb\n\n", "\n\nA\n\n\nb\n\n", "\n\na\n\n\nB\n\n", "\n\nA\n\n\nB\n\n", true},
		{"one line moved to two places", "a\nb\nc\nd\ne\n", "b\nc\na\nd\ne\n", "b\nc\nd\ne\na\n", "", false},
		{"one line moved, another changed", "a\nb\nc\nd\ne\n", "b\na\nc\nd\ne\n", "a\nb\nc\nd\nE\n", "b\na\nc\nd\nE\n", true},
		{"no last newline", "a\nb\nc", "A\nb\nc", "a\nb\nc\nd", "A\nb\nc\nd", true},
		{"both start an empty note", "", "a\n", "b\n", "", false},
		{"cleared and changed", "a\n", "", "b\n", "", false},
		{"too many edits", "x\n" + many("o") + "y\n", "x\n" + many("p") + "y\n", "x\n" + many("o") + "Y\n", "", false},
		{"too large together", "m\n", half + "m\n", "m\n" + half, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			text, ok := MergeNoteText(c.original, c.current, c.proposed)
			if ok != c.ok || ok && text != c.want {
				t.Fatalf("got %.80q, %v; want %.80q, %v", text, ok, c.want, c.ok)
			}
		})
	}
}

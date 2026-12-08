package restjobs

import (
	"strings"
	"testing"
)

func TestThreadTitleUsesFirstNonEmptyLineAndCapsRunes(t *testing.T) {
	long := strings.Repeat("é", ThreadTitleMaxRunes+5)
	for _, tc := range []struct {
		name string
		jobs []Snapshot
		want string
	}{
		{name: "no jobs", want: ""},
		{name: "blank task", jobs: []Snapshot{{Request: Request{Task: " \n\t\n"}}}, want: ""},
		{name: "first non-empty line trimmed", jobs: []Snapshot{{Request: Request{Task: "\n  Fix login  \r\nmore detail"}}}, want: "Fix login"},
		{name: "only the first Job counts", jobs: []Snapshot{{Request: Request{Task: "  "}}, {Request: Request{Task: "later"}}}, want: ""},
		{name: "rune-safe cap with ellipsis", jobs: []Snapshot{{Request: Request{Task: long}}}, want: strings.Repeat("é", ThreadTitleMaxRunes-1) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ThreadTitle(tc.jobs); got != tc.want {
				t.Fatalf("ThreadTitle() = %q, want %q", got, tc.want)
			}
		})
	}
}

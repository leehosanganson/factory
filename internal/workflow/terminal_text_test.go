package workflow

import (
	"strings"
	"testing"
)

func TestAnUnterminatedTerminalStringEndsAtItsLine(t *testing.T) {
	long := strings.Repeat("x", maxStringEscapeBytes+1)
	for _, tc := range []struct{ name, text, want string }{
		{"title", "\x1b]0;title\nnext", "\nnext"},
		{"title before a carriage return", "\x1b]0;title\r\nnext", "\nnext"},
		{"device control string", "\x1bPpayload\nnext", "\nnext"},
		{"one-character forms", "\u009d0;title\nnext \u0090payload\nlast", "\nnext \nlast"},
		{"another code comes first", "\x1b]0;title\x1b[31mred\x1b[0m", "0;titlered"},
		{"a long line", "\x1b]" + long + " next", long + " next"},
		{"terminated by a bell", "\x1b]0;title\atext", "text"},
		{"terminated by a string terminator", "\x1b]8;;https://example.test/\x1b\\link\x1b]8;;\x1b\\", "link"},
	} {
		if got := TerminalSafeText(tc.text); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

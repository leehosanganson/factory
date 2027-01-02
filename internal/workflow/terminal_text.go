package workflow

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func TerminalSafeText(text string) string {
	var clean strings.Builder
	for i := 0; i < len(text); {
		if text[i] == '\x1b' {
			i = skipEscape(text, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == 0x9b || r == 0x9d || r == 0x9c || r == 0x90 || r == 0x98 || r == 0x9e || r == 0x9f {
			i = skipC1(text, i, r, size)
			continue
		}
		i += size
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			clean.WriteRune(r)
		}
	}
	return clean.String()
}

func skipEscape(line string, start int) int {
	if start+1 >= len(line) {
		return len(line)
	}
	kind := line[start+1]
	if kind == ']' || kind == 'P' || kind == 'X' || kind == '^' || kind == '_' {
		return skipStringEscape(line, start+2, kind == ']')
	}
	if kind == '[' {
		for i := start + 2; i < len(line); i++ {
			if line[i] >= 0x40 && line[i] <= 0x7e {
				return i + 1
			}
		}
		return len(line)
	}
	return start + 2
}

// maxStringEscapeBytes is longer than the titles and links programs send in a
// terminal string. A longer one is taken for text whose terminator is missing.
const maxStringEscapeBytes = 1 << 10

// skipStringEscape returns where the terminal string that starts at
// start ends. One that is not terminated ends at its line's end, so it cannot
// hide the lines after it. When another escape or maxStringEscapeBytes comes
// first, nothing of it is hidden: what follows is then cleaned like any other
// text, and a secret in it stays whole for the caller to find.
func skipStringEscape(line string, start int, bellTerminates bool) int {
	for i := start; i < len(line); i++ {
		switch {
		case bellTerminates && line[i] == '\a':
			return i + 1
		case line[i] == '\x1b' && i+1 < len(line) && line[i+1] == '\\':
			return i + 2
		case line[i] == '\n' || line[i] == '\r':
			return i
		case line[i] == '\x1b' || i-start >= maxStringEscapeBytes:
			return start
		}
	}
	return len(line)
}

func skipC1(line string, start int, kind rune, size int) int {
	if kind == 0x9d || kind == 0x90 || kind == 0x98 || kind == 0x9e || kind == 0x9f {
		return skipStringEscape(line, start+size, kind == 0x9d)
	}
	if kind == 0x9b {
		for i := start + size; i < len(line); i++ {
			if line[i] >= 0x40 && line[i] <= 0x7e {
				return i + 1
			}
		}
		return len(line)
	}
	return start + 1
}

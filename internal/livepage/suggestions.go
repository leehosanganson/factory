package livepage

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// LineSuggestions turns the change from before to after into suggestions on before: one per run of
// changed lines, each cut down to the whole words that differ. Differences nobody can see make no
// suggestion. Positions are UTF-16 code units.
func LineSuggestions(before, after string) []SuggestionInput {
	return lineReplacements(before, keepUnseen(before, after), wholeWordSuggestion)
}

// wholeWordSuggestion is the replacement of removed, at from, by added, without the whole words and
// other characters both start or end with.
func wholeWordSuggestion(from int, removed, added string) SuggestionInput {
	a, b := []rune(removed), []rune(added)
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	for splitsWord(a, prefix) || splitsWord(b, prefix) {
		prefix--
	}
	suffix := 0
	for suffix < min(len(a), len(b))-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	for splitsWord(a, len(a)-suffix) || splitsWord(b, len(b)-suffix) {
		suffix--
	}
	from += utf16Len(string(a[:prefix]))
	return SuggestionInput{From: from, To: from + utf16Len(string(a[prefix:len(a)-suffix])), Insert: string(b[prefix : len(b)-suffix])}
}

// unspaced lists the scripts written without spaces between words, where a run of letters can be a
// whole sentence.
var unspaced = []*unicode.RangeTable{
	unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Bopomofo, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar, unicode.Tibetan,
}

func inWord(r rune) bool {
	return unicode.In(r, unicode.L, unicode.N, unicode.M) && !unicode.In(r, unspaced...)
}

func joinsWord(r rune) bool { return strings.ContainsRune("'’-‐‑", r) }

// splitsWord reports whether position at in text is inside a word, a character people see as one
// (an accent, a joined emoji, a flag), or a run of one Markdown mark such as **.
func splitsWord(text []rune, at int) bool {
	if at <= 0 || at >= len(text) {
		return false
	}
	last, next := text[at-1], text[at]
	switch {
	case inWord(last) && inWord(next):
		return true
	case inWord(last) && joinsWord(next):
		return at+1 < len(text) && inWord(text[at+1])
	case joinsWord(last) && inWord(next):
		return at > 1 && inWord(text[at-2])
	case last == next && strings.ContainsRune("*_~`#", next):
		return true
	case unicode.Is(unicode.M, next) || unicode.Is(unicode.Join_Control, last) || unicode.Is(unicode.Join_Control, next):
		return true
	case next >= 0x1F3FB && next <= 0x1F3FF: // A skin tone.
		return true
	case unicode.Is(unicode.Regional_Indicator, next):
		// Two indicators make one flag.
		start := at
		for start > 0 && unicode.Is(unicode.Regional_Indicator, text[start-1]) {
			start--
		}
		return (at-start)%2 == 1
	}
	return false
}

// keepUnseen is after with before's own spaces at the end of a line and its own end of the page,
// wherever nobody can see that they differ.
func keepUnseen(before, after string) string {
	a, ending := splitEnding(before)
	b, _ := splitEnding(after)
	if len(a) == 0 && len(b) == 0 {
		return before
	}
	if len(a) == 0 || len(b) == 0 {
		return after
	}
	code := codeLines(b)
	// Line i of before is line j of after, or was changed into it.
	keep := func(i, j int) {
		line := trimEnd(b[j]) + a[i][len(trimEnd(a[i])):]
		next := ""
		if j+1 < len(b) {
			next = b[j+1]
		}
		if code[j] || endMeaning(line, next) == endMeaning(b[j], next) {
			b[j] = line
		}
	}
	i, j := 0, 0
	for _, hunk := range append(lineHunks(trimEnds(a), trimEnds(b)), lineHunk{len(a), len(a), len(b), len(b)}) {
		for ; i < hunk.aFrom; i, j = i+1, j+1 {
			keep(i, j)
		}
		// Spaces after the last changed words would otherwise make the words before them look changed.
		if hunk.aFrom < hunk.aTo && hunk.bFrom < hunk.bTo {
			keep(hunk.aTo-1, hunk.bTo-1)
		}
		i, j = hunk.aTo, hunk.bTo
	}
	return strings.Join(b, "\n") + ending
}

func trimEnd(line string) string { return strings.TrimRight(line, " \t\r") }

func trimEnds(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = trimEnd(line)
	}
	return out
}

// splitEnding is the lines of text up to the last one with something on it, and the text after them.
func splitEnding(text string) ([]string, string) {
	lines := strings.Split(text, "\n")
	last := len(lines)
	for last > 0 && trimEnd(lines[last-1]) == "" {
		last--
	}
	lines = slices.Clip(lines[:last])
	return lines, text[len(strings.Join(lines, "\n")):]
}

// The line patterns follow frontend/src/markdown-lines.ts, which reads the page people see.
var (
	fenceStart = regexp.MustCompile("^\\s{0,3}(`{3,}|~{3,})")
	quoteStart = regexp.MustCompile(`^\s{0,3}>\s?`)
	blockStart = regexp.MustCompile("^\\s{0,3}(#{1,6}[ \\t]|`{3}|~{3}|>)|^\\s*([-*+]|\\d{1,9}[.)])\\s|^ {0,3}(-{3,}|\\*{3,}|_{3,})[ \\t]*$")
	// oneLine is a heading, a rule or a table row, which ends with its line.
	oneLine = regexp.MustCompile(`^\s{0,3}#{1,6}[ \t]|^ {0,3}(-{3,}|\*{3,}|_{3,})[ \t]*$|^\s*\|`)
	// bareMark is a line with only a heading, list or task mark, which the space after it makes a mark.
	bareMark = regexp.MustCompile(`^[\s>]*(#{1,6}|([-*+]|\d{1,9}[.)])( \[[ xX]\])?)$`)
)

// codeLines tells which lines are in fenced code, with its first and last line.
func codeLines(lines []string) []bool {
	code := make([]bool, len(lines))
	marker := ""
	for i, line := range lines {
		if marker != "" {
			code[i] = true
			if strings.TrimSpace(line) == marker {
				marker = ""
			}
		} else if match := fenceStart.FindStringSubmatch(line); match != nil {
			code[i] = true
			marker = match[1]
		}
	}
	return code
}

// endMeaning is what the spaces at the end of a line outside code mean in Markdown: "mark" when they
// complete the mark that is alone on the line, "break" for a line break, or nothing. next is the
// line after it.
func endMeaning(line, next string) string {
	text := trimEnd(line)
	spaces := strings.TrimRight(line[len(text):], "\r")
	if spaces != "" && bareMark.MatchString(text) {
		return "mark"
	}
	// The page reads at most 8 quotes inside each other.
	for depth := 0; depth < 8 && quoteStart.MatchString(text) && quoteStart.MatchString(next); depth++ {
		text = quoteStart.ReplaceAllString(text, "")
		next = quoteStart.ReplaceAllString(next, "")
	}
	if text == "" || trimEnd(next) == "" || !strings.HasSuffix(spaces, "  ") || oneLine.MatchString(text) || blockStart.MatchString(next) {
		return ""
	}
	return "break"
}

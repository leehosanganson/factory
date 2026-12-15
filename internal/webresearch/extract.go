package webresearch

import (
	"html"
	"strings"
	"unicode/utf8"
)

// maxTextBytes caps the text kept from one page.
const maxTextBytes = 200 << 10

// skippedElements hold code, styles, or markup that is not page text.
var skippedElements = map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true, "math": true, "iframe": true, "object": true}

// blockElements start a new line, so headings, paragraphs, list items, and
// table rows stay apart.
var blockElements = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "br": true, "caption": true, "dd": true, "div": true, "dl": true, "dt": true,
	"figcaption": true, "figure": true, "footer": true, "form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true, "ol": true, "p": true, "pre": true, "section": true, "summary": true,
	"table": true, "tbody": true, "tfoot": true, "thead": true, "tr": true, "ul": true,
}

// htmlText turns an HTML page into plain text. It drops scripts, styles,
// comments, and tags, keeps the title and the text of headings, paragraphs,
// list items, table cells, and links, puts each block on its own line, and
// collapses white space. The text starts with the title and is capped at
// maxTextBytes.
func htmlText(document string) (title, text string) {
	document = strings.ToValidUTF8(document, "")
	lower := asciiLower(document)
	var out strings.Builder
	for i := 0; i < len(document); {
		next := strings.IndexByte(document[i:], '<')
		if next < 0 {
			writeText(&out, document[i:])
			break
		}
		writeText(&out, document[i:i+next])
		i += next
		switch {
		case strings.HasPrefix(document[i:], "<!--"):
			i = skipPast(document, i+4, "-->")
		case strings.HasPrefix(document[i:], "<!"), strings.HasPrefix(document[i:], "<?"):
			i = skipPast(document, i+2, ">")
		default:
			name, closing, end, ok := parseTag(lower, i)
			if !ok {
				out.WriteByte('<')
				i++
				continue
			}
			i = end
			switch {
			case closing:
				if blockElements[name] {
					out.WriteByte('\n')
				}
			case skippedElements[name]:
				i = skipElement(lower, i, name)
			case name == "title":
				closeAt := closeTagIndex(lower, i, name)
				if title == "" {
					title = collapseSpace(html.UnescapeString(document[i:closeAt]))
				}
				i = skipElement(lower, i, name)
			case name == "li":
				out.WriteString("\n- ")
			case name == "td" || name == "th":
				out.WriteByte(' ')
			case blockElements[name]:
				out.WriteByte('\n')
			}
		}
	}
	text = normalizeLines(out.String())
	if title != "" {
		text = title + "\n" + text
	}
	return capText(title, 1024), capText(strings.TrimSpace(text), maxTextBytes)
}

// plainText collapses white space in a text/plain page and caps it.
func plainText(document string) string {
	return capText(normalizeLines(strings.ToValidUTF8(document, "")), maxTextBytes)
}

// writeText adds a run of page text. Line breaks in the source are spaces;
// only block elements start a new line.
func writeText(out *strings.Builder, raw string) {
	if raw == "" {
		return
	}
	out.WriteString(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r == '\f' || r == '\v' {
			return ' '
		}
		return r
	}, html.UnescapeString(raw)))
}

// parseTag reads the tag that starts at lower[start] == '<'. It returns the
// lowercase name, whether it is a closing tag, and the index after its '>'.
func parseTag(lower string, start int) (name string, closing bool, end int, ok bool) {
	j := start + 1
	if j < len(lower) && lower[j] == '/' {
		closing = true
		j++
	}
	nameStart := j
	for j < len(lower) && (lower[j] >= 'a' && lower[j] <= 'z' || j > nameStart && lower[j] >= '0' && lower[j] <= '9') {
		j++
	}
	if j == nameStart {
		return "", false, 0, false
	}
	name = lower[nameStart:j]
	for j < len(lower) {
		switch lower[j] {
		case '"', '\'':
			quote := strings.IndexByte(lower[j+1:], lower[j])
			if quote < 0 {
				return name, closing, len(lower), true
			}
			j += quote + 2
		case '>':
			return name, closing, j + 1, true
		default:
			j++
		}
	}
	return name, closing, len(lower), true
}

// closeTagIndex finds where the closing tag of name starts, or the end.
func closeTagIndex(lower string, from int, name string) int {
	index := strings.Index(lower[from:], "</"+name)
	if index < 0 {
		return len(lower)
	}
	return from + index
}

// skipElement returns the index after the closing tag of name.
func skipElement(lower string, from int, name string) int {
	closeAt := closeTagIndex(lower, from, name)
	return skipPast(lower, closeAt, ">")
}

// skipPast returns the index after the next marker at or after from, or the end.
func skipPast(document string, from int, marker string) int {
	if from >= len(document) {
		return len(document)
	}
	index := strings.Index(document[from:], marker)
	if index < 0 {
		return len(document)
	}
	return from + index + len(marker)
}

// asciiLower lowercases ASCII letters only, so byte offsets match the input.
func asciiLower(value string) string {
	data := []byte(value)
	for i, c := range data {
		if c >= 'A' && c <= 'Z' {
			data[i] = c + 'a' - 'A'
		}
	}
	return string(data)
}

func collapseSpace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// normalizeLines collapses white space in each line and drops empty lines.
func normalizeLines(value string) string {
	lines := strings.Split(value, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if line = collapseSpace(line); line != "" {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// capText cuts value to at most limit bytes without splitting a character.
func capText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

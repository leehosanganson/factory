package webresearch

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHTMLTextKeepsReadableTextAndDropsCode(t *testing.T) {
	document := `<!DOCTYPE html>
<HTML><HEAD><Title> Garden   &amp; Home </Title>
<style>body { color: red }</style>
<script type="text/javascript">var hidden = "<p>not text</p>";</script>
</HEAD>
<body>
<!-- a comment with <p>hidden</p> -->
<noscript><p>Turn on scripts</p></noscript>
<h1>Growing   tomatoes</h1>
<p>Tomatoes need <a href="/sun" title="a > b">full sun</a> and
   water.</p>
<ul><li>Stake them</li><li>Prune &lt;suckers&gt;</li></ul>
<table><tr><th>Month</th><th>Task</th></tr><tr><td>May</td><td>Plant</td></tr></table>
<svg><text>chart label</text></svg>
<div>Caf&eacute; &#8212; done</div>
</body></HTML>`
	title, text := htmlText(document)
	if title != "Garden & Home" {
		t.Fatalf("title = %q", title)
	}
	want := strings.Join([]string{
		"Garden & Home",
		"Growing tomatoes",
		"Tomatoes need full sun and water.",
		"- Stake them",
		"- Prune <suckers>",
		"Month Task",
		"May Plant",
		"Café — done",
	}, "\n")
	if text != want {
		t.Fatalf("text =\n%s\nwant\n%s", text, want)
	}
	for _, hidden := range []string{"color", "hidden", "not text", "Turn on scripts", "chart label", "comment"} {
		if strings.Contains(text, hidden) {
			t.Errorf("text kept %q", hidden)
		}
	}
}

func TestHTMLTextHandlesBrokenMarkup(t *testing.T) {
	for document, want := range map[string]string{
		"<p>a < b and 3<4</p>":            "a < b and 3<4",
		"<p>open tag <b class='x":         "open tag",
		"<p>before<script>never closed":   "before",
		"text <!-- unclosed comment":      "text",
		"<p>one</p><p>two</p>":            "one\ntwo",
		"plain words only":                "plain words only",
		"<P>Upper</P><BR>case<LI>item":    "Upper\ncase\n- item",
		"<p>bad utf8 \xff\xfe here</p>":   "bad utf8 here",
		"<scripts>kept</scripts> visible": "kept visible",
	} {
		if _, got := htmlText(document); got != want {
			t.Errorf("htmlText(%q) = %q, want %q", document, got, want)
		}
	}
}

func TestPageTextIsCapped(t *testing.T) {
	long := strings.Repeat("é", maxTextBytes)
	_, text := htmlText("<p>" + long + "</p>")
	if len(text) > maxTextBytes || !utf8.ValidString(text) || len(text) < maxTextBytes-4 {
		t.Fatalf("html text is %d bytes, valid=%t; want a valid cut at %d", len(text), utf8.ValidString(text), maxTextBytes)
	}
	plain := plainText(long)
	if len(plain) > maxTextBytes || !utf8.ValidString(plain) {
		t.Fatalf("plain text is %d bytes, valid=%t", len(plain), utf8.ValidString(plain))
	}
}

func TestPlainTextCollapsesWhiteSpace(t *testing.T) {
	if got := plainText("  first\tline  \r\n\n\n second   line \n"); got != "first line\nsecond line" {
		t.Fatalf("plainText = %q", got)
	}
}

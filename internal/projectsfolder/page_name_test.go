package projectsfolder

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// humanNames are page file names a person writes. Each holds something that Git, a web address, Markdown or a shell
// could read as more than a letter.
var humanNames = []string{
	"Opening hours.md", "Café – Plan (2027).md", "100% [draft] #1.md", "日本語.md", "Q&A + Tom's list!.md", "Mr. Smith; notes, v1.2.md",
}

func TestPageNameRule(t *testing.T) {
	joined := string([]rune{0x1f469, 0x1f3fd, emojiJoiner, 0x1f373})
	valid := append([]string{
		"plan.md", "plan-2026.md", "a_b.c.md", "x.md", "_index.md", "(old).md", "#1.md", "Straße.md", "مرحبا.md", "Команда.md", "हिन्दी.md",
		"5 € & more.md", "Party " + string(rune(0x1f389)) + ".md", joined + ".md", "Love " + string([]rune{0x2764, emojiStyle}) + ".md",
		"Step 1" + string([]rune{emojiStyle, keycapMark}) + ".md", "icon.md", "console.md", "com10.md", "Community.md",
		strings.Repeat("a", 120) + ".md", strings.Repeat("é", 100) + ".md",
	}, humanNames...)
	for _, file := range valid {
		if !ValidPagePath("pages/"+file) || !ValidNewPagePath("pages/"+file) {
			t.Errorf("%q is refused", file)
		}
	}
	hidden := func(r rune) string { return "a" + string(r) + "b.md" }
	refused := []string{
		"", ".md", "..md", "...md", ". .md", " a.md", ".a.md", "-a.md", "~a.md", "a .md", "Plan..md", "a.MD", "a.txt", "a", "a/b.md", `a\b.md`, "a:b.md",
		"a*.md", "a?.md", `"a".md`, "<a>.md", "a|b.md", "a\nb.md", "a\tb.md", "a\x00b.md", "a\x1b[31mb.md", "a\xffb.md",
		norm.NFD.String("Café.md"), string([]rune{0x212b}) + ".md",
		hidden(0x202e), hidden(0x200b), hidden(0x200c), hidden(0x200e), hidden(0x2066), hidden(0xfeff), hidden(0x00ad), hidden(0x034f), hidden(0x3164), hidden(0x2800),
		hidden(0x00a0), hidden(0x2009), hidden(0x3000), hidden(0x2028), hidden(0x2029), hidden(0xe000), hidden(0x85), hidden(0xe0041), hidden(0x0378),
		hidden(emojiJoiner), hidden(emojiStyle), string([]rune{0x1f469, emojiJoiner}) + ".md",
		"CON.md", "Nul.md", "AUX.notes.md", "Com1.md", "LPT9.md",
		"id_Plan.md", "ID_rsa.md", "My.ENV.md", "Key.Pem.md", "a b.npmrc.md",
		strings.Repeat("a", 121) + ".md", strings.Repeat("é", 101) + ".md", strings.Repeat("日", 67) + ".md",
	}
	for _, file := range refused {
		if ValidPagePath("pages/"+file) || ValidNewPagePath("pages/"+file) {
			t.Errorf("%q is accepted", file)
		}
	}
	for _, path := range []string{"Opening hours.md", "Pages/Opening hours.md", "pages/sub/Opening hours.md", "/pages/Opening hours.md", "pages/../Opening hours.md"} {
		if ValidPagePath(path) {
			t.Errorf("%q is accepted", path)
		}
	}
	// These were page names before, so a page that has one stays a page. Factory makes no new ones.
	for _, file := range []string{"con.md", "com1.md", "plan..md", "aux.notes.md"} {
		if !ValidPagePath("pages/"+file) || ValidNewPagePath("pages/"+file) {
			t.Errorf("%q: valid %v, valid for a new page %v; want true and false", file, ValidPagePath("pages/"+file), ValidNewPagePath("pages/"+file))
		}
	}
}

func TestPageFileName(t *testing.T) {
	long := strings.Repeat("日", 80)
	for _, tc := range []struct {
		title   string
		attempt int
		want    string
	}{
		{"Opening hours", 1, "Opening hours.md"},
		{"Opening hours", 2, "Opening hours 2.md"},
		{"Opening hours.md", 3, "Opening hours 3.md"},
		{norm.NFD.String("Café – Plan (2027)"), 1, "Café – Plan (2027).md"},
		{"100% [draft] #1", 1, "100% [draft] #1.md"},
		{"日本語", 1, "日本語.md"},
		{"  Tea \t and\n cake  ", 1, "Tea and cake.md"},
		{"Kitchen: costs 9/10 at 10:30?", 1, "Kitchen costs 9-10 at 10-30.md"},
		{`..\..\etc/passwd`, 1, "etc-passwd.md"},
		{"-rf ~", 1, "rf ~.md"},
		{"The end...", 1, "The end.md"},
		{"a" + string(rune(0x202e)) + "b", 1, "ab.md"},
		{"Cook " + string([]rune{0x1f469, emojiJoiner, 0x1f373}), 1, "Cook " + string([]rune{0x1f469, emojiJoiner, 0x1f373}) + ".md"},
		{"con", 1, "Page con.md"},
		{"con", 2, "con 2.md"},
		{"id_card", 1, "Page id_card.md"},
		{"my.env", 1, "Untitled.md"},
		{"???", 1, "Untitled.md"},
		{"", 2, "Untitled 2.md"},
		{strings.Repeat("a", 200), 1, strings.Repeat("a", 120) + ".md"},
		{strings.Repeat("a", 200), 12, strings.Repeat("a", 117) + " 12.md"},
		{long, 1, strings.Repeat("日", 66) + ".md"},
		{long, 2, strings.Repeat("日", 66) + " 2.md"},
	} {
		if got := PageFileName(tc.title, tc.attempt); got != tc.want {
			t.Errorf("PageFileName(%q, %d) = %q, want %q", tc.title, tc.attempt, got, tc.want)
		}
	}
}

func TestPageLinksToHumanNames(t *testing.T) {
	pages := map[string]string{}
	links := map[string][]string{
		"Opening hours.md":           {"[Hours](Opening%20hours.md)", "[Hours](<Opening hours.md>)", "[Hours](./Opening%20hours.md#monday)", "[[Opening hours]]", "[[opening hours#Monday|Hours]]"},
		"Café – Plan (2027).md":      {"[Plan](Caf%C3%A9%20%E2%80%93%20Plan%20%282027%29.md)", "[Plan](Caf%C3%A9%20%E2%80%93%20Plan%20(2027).md)", "[Plan](<Café – Plan (2027).md>)", "[Plan](<" + norm.NFD.String("Café – Plan (2027).md") + ">)"},
		"100% [draft] #1.md":         {"[Draft](100%25%20%5Bdraft%5D%20%231.md)", "[Draft](<100%25 [draft] %231.md>)", "[Draft](<100% [draft] #1.md>)", "[[100% [draft] #1]]"},
		"日本語.md":                     {"[Japanese](日本語.md)", "[Japanese](%E6%97%A5%E6%9C%AC%E8%AA%9E.md)"},
		"Q&A + Tom's list!.md":       {"[Q](Q%26A%20%2B%20Tom's%20list!.md)", "[Q](<Q&A + Tom's list!.md>)"},
		"Mr. Smith; notes, v1.2.md":  {"[Smith](Mr.%20Smith%3B%20notes%2C%20v1.2.md)"},
		"plain.md":                   {"[Plain](plain.md)", `[Plain](plain.md "A title")`, "[Plain](./plain.md#a-(b))"},
		"Nothing links here (1).md":  {},
		"Opening.md":                 {},
		"Q&A.md":                     {},
		"Something (else) at all.md": {},
	}
	i := 0
	want := map[string][]string{}
	for file, lines := range links {
		pages["pages/"+file] = "Text\n"
		for _, line := range lines {
			i++
			from := "from " + strings.Repeat("i", i) + ".md"
			pages["pages/"+from] = "Before\n\nSee " + line + " for it.\n"
			want[file] = append(want[file], from)
		}
	}
	notes := pagesOf(pages)
	for file := range links {
		got := notes.linksTo(t, "pages/"+file)
		var from []string
		for _, match := range got {
			from = append(from, match.File)
			if !strings.HasPrefix(match.Snippet, "See ") || !strings.HasSuffix(match.Snippet, " for it.") || strings.Contains(match.Snippet, "](") {
				t.Errorf("%s: snippet %q", file, match.Snippet)
			}
		}
		slices.Sort(from)
		slices.Sort(want[file])
		if !slices.Equal(from, want[file]) {
			t.Errorf("%s is linked from %q, want %q", file, from, want[file])
		}
	}
}

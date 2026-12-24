package livepage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"
)

// change is a suggestion as people read it: the struck words and the new ones.
type change struct{ deleted, insert string }

func changesOf(before string, inputs []SuggestionInput) []change {
	doc := utf16.Encode([]rune(before))
	var out []change
	for _, input := range inputs {
		out = append(out, change{string(utf16.Decode(doc[input.From:input.To])), input.Insert})
	}
	return out
}

func TestSuggestionsReplaceWholeWords(t *testing.T) {
	for _, c := range []struct {
		name, before, after string
		want                []change
	}{
		{"shared ending", "We basically ask.", "We mostly ask.", []change{{"basically", "mostly"}}},
		{"changed ending", "The plan is new.", "The plans is new.", []change{{"plan", "plans"}}},
		{"changed start", "It is likely.", "It is unlikely.", []change{{"likely", "unlikely"}}},
		{"number", "Page 41 of it", "Page 43 of it", []change{{"41", "43"}}},
		{"accent", "Meet at the cafe today", "Meet at the café today", []change{{"cafe", "café"}}},
		{"accent as its own character", "Meet at the cafe today", "Meet at the café today", []change{{"cafe", "café"}}},
		{"another script", "Встреча в среду утром", "Встреча в субботу утром", []change{{"среду", "субботу"}}},
		{"Korean", "회의는 월요일", "회의가 월요일", []change{{"회의는", "회의가"}}},
		{"apostrophe", "We don't know", "We don't, know", []change{{"", ","}}},
		{"inside an apostrophe word", "We can't go", "We can go", []change{{"can't", "can"}}},
		{"hyphen", "A well-known tool", "A well-made tool", []change{{"well-known", "well-made"}}},
		{"dash is not a hyphen", "Tea - hot", "Tea - cold", []change{{"hot", "cold"}}},
		{"emoji", "Go 👍 now", "Go 👎 now", []change{{"👍", "👎"}}},
		{"emoji skin tone", "Go 👍 now", "Go 👍🏽 now", []change{{"👍", "👍🏽"}}},
		{"joined emoji", "By 👩‍💻 today", "By 👨‍💻 today", []change{{"👩‍💻", "👨‍💻"}}},
		{"flag", "In 🇫🇷🇩🇪 now", "In 🇫🇷🇩🇰 now", []change{{"🇩🇪", "🇩🇰"}}},
		{"Chinese", "我们星期一开会讨论计划。", "我们星期二开会讨论计划。", []change{{"一", "二"}}},
		{"Japanese", "会議は月曜日です。", "会議は火曜日です。", []change{{"月", "火"}}},
		{"Thai", "ประชุมวันจันทร์ตอนเช้า", "ประชุมวันอังคารตอนเช้า", []change{{"จันทร์", "อังคาร"}}},
		{"Latin word in Chinese", "我们用Golang写", "我们用Gleam写", []change{{"Golang", "Gleam"}}},
		{"inside bold", "It is **basically** free", "It is **mostly** free", []change{{"basically", "mostly"}}},
		{"bold added", "It is free now", "It is **free** now", []change{{"free", "**free**"}}},
		{"bold to italic", "It is **free** now", "It is *free* now", []change{{"**free**", "*free*"}}},
		{"heading level", "## Plan", "### Plan", []change{{"##", "###"}}},
		{"link text", "See [habits](habits.md).", "See [habit](habits.md).", []change{{"habits", "habit"}}},
		{"link address", "See [habits](habits.md).", "See [habits](habit.md).", []change{{"habits", "habit"}}},
		{"inline code", "Run `make tests` now", "Run `make test` now", []change{{"tests", "test"}}},
		{"table cell", "| Item | Cost |\n| --- | --- |\n| Tiles | 840 |\n", "| Item | Cost |\n| --- | --- |\n| Tiles | 850 |\n", []change{{"840", "850"}}},
		{"task", "- [ ] Buy tiles", "- [x] Buy tiles", []change{{" ", "x"}}},
		{"two neighbours", "A big red door", "A small blue door", []change{{"big red", "small blue"}}},
		{"word added", "Monday meeting", "Monday morning meeting", []change{{"", "morning "}}},
		{"word removed", "the big plan", "the plan", []change{{"big ", ""}}},
		{"words joined", "every day", "everyday", []change{{"every day", "everyday"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := LineSuggestions(c.before, c.after)
			if !slices.Equal(changesOf(c.before, got), c.want) {
				t.Fatalf("changes %q, want %q", changesOf(c.before, got), c.want)
			}
			if rebuilt := applyInputs(t, c.before, got); rebuilt != c.after {
				t.Fatalf("rebuilt %q, want %q", rebuilt, c.after)
			}
		})
	}
}

func TestSuggestionsLeaveOutWhatNobodySees(t *testing.T) {
	for _, c := range []struct {
		name, before, after string
		want                []change
		// kept is the page after every suggestion is kept: the agent's words with the person's own
		// spaces and end of the page.
		kept string
	}{
		{"final newline added", "One.", "One.\n", nil, "One."},
		{"final newline removed", "One.\n\n", "One.", nil, "One.\n\n"},
		{"word and final newline", "Old one.", "New one.\n", []change{{"Old", "New"}}, "New one."},
		{"new last paragraph", "One.", "One.\n\nTwo.\n", []change{{"", "\n\nTwo."}}, "One.\n\nTwo."},
		{"new last paragraph after a newline", "One.\n", "One.\n\nTwo.", []change{{"", "\nTwo.\n"}}, "One.\n\nTwo.\n"},
		{"last paragraph removed", "One.\n\nTwo.", "One.\n", []change{{"\n\nTwo.", ""}}, "One."},
		{"trailing spaces", "One. \nTwo\t\n\nThree", "One.\nTwo\n  \nThree   ", nil, "One. \nTwo\t\n\nThree"},
		{"line endings", "One.\nTwo.\n", "One.\r\nTwo.\r\n", nil, "One.\nTwo.\n"},
		{"word before trailing spaces", "We basically ask for less. ", "We mostly ask for less.", []change{{"basically", "mostly"}}, "We mostly ask for less. "},
		{"line break", "One\nTwo", "One  \nTwo", []change{{"", "  "}}, "One  \nTwo"},
		{"line break removed", "One  \nTwo", "One\nTwo", []change{{"  ", ""}}, "One\nTwo"},
		{"line break in a quote", "> One\n> Two", "> One  \n> Two", []change{{"", "  "}}, "> One  \n> Two"},
		{"wider line break", "One  \nTwo", "One    \nTwo", nil, "One  \nTwo"},
		{"spaces before a blank line", "One  \n\nTwo", "One\n\nTwo", nil, "One  \n\nTwo"},
		// The person's two spaces would become a line break without the blank line.
		{"blank line removed", "One  \n\nTwo", "One\nTwo", []change{{"  \n", ""}}, "One\nTwo"},
		{"heading", "# One\nTwo", "# One  \nTwo", nil, "# One\nTwo"},
		{"list items", "- One\n- Two", "- One  \n- Two", nil, "- One\n- Two"},
		{"table", "| A | B |\n| --- | --- |\n| 1 | 2 |", "| A | B |  \n| --- | --- |  \n| 1 | 2 |", nil, "| A | B |\n| --- | --- |\n| 1 | 2 |"},
		{"code", "```\na\nb\n```\nEnd", "```\na  \nb\n```  \nEnd", nil, "```\na\nb\n```\nEnd"},
		{"an empty item", "- One\n-\n- Two", "- One\n- \n- Two", []change{{"", " "}}, "- One\n- \n- Two"},
		{"blank page", "\n", "\n\n", nil, "\n"},
		{"first text", "", "One.\n", []change{{"", "One.\n"}}, "One.\n"},
		{"all text removed", "One.\n", "", []change{{"One.\n", ""}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := LineSuggestions(c.before, c.after)
			if !slices.Equal(changesOf(c.before, got), c.want) {
				t.Fatalf("changes %q, want %q", changesOf(c.before, got), c.want)
			}
			if kept := applyInputs(t, c.before, got); kept != c.kept {
				t.Fatalf("kept %q, want %q", kept, c.kept)
			}
		})
	}
}

// seen is a page as people see it, for texts without code, tables or empty items: no newlines at its
// end, and spaces at the end of a line only where they break the line.
func seen(text string) string {
	lines := strings.Split(strings.TrimRight(text, " \n"), "\n")
	for i, line := range lines {
		words := strings.TrimRight(line, " ")
		breaks := strings.HasSuffix(line, "  ") && words != "" && !strings.HasPrefix(words, "#") &&
			i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" && !strings.HasPrefix(lines[i+1], "- ") && !strings.HasPrefix(lines[i+1], "#")
		if lines[i] = words; breaks {
			lines[i] += "↵"
		}
	}
	return strings.Join(lines, "\n")
}

// Every pair of these pages is a change an agent could make. Keeping all its suggestions shows
// exactly the agent's page, dropping them leaves the person's, and no suggestion cuts a word.
func TestKeepingAllShowsTheAgentsPageAndDroppingAllThePersons(t *testing.T) {
	pages := []string{
		"",
		"\n\n",
		"# Plan\n\nWe basically ask for less of it.",
		"# Plan\n\nWe mostly ask for less of it.\n",
		"# Plan  \n\nWe mostly ask for less of it. \n\n\n",
		"# Plan\n\nWe mostly  \nask for less of it.\n",
		"# Plan\nWe mostly\nask for less of it",
		"## Plans\n\nWe **mostly** ask for *less* of it.\n\nA new end.\n",
		"- Buy tiles\n- Paint the hall\n- Call Zoë 👩‍💻 on Monday\n",
		"- Buy grey tiles  \n- Call Zoé 👨‍💻 on Tuesday\n- Paint the hallway\n",
		"我们星期一开会。\n\nSee [habits](habits.md) and `make test`.\n",
		"我们星期二开会。  \n\nSee [habit](habits.md) and `make tests`.",
	}
	word := func(r rune) bool { return (unicode.IsLetter(r) || unicode.IsNumber(r)) && !unicode.Is(unicode.Han, r) }
	cutsWord := func(text []uint16, at int) bool {
		before, after := []rune(string(utf16.Decode(text[:at]))), []rune(string(utf16.Decode(text[at:])))
		return len(before) > 0 && len(after) > 0 && word(before[len(before)-1]) && word(after[0])
	}
	for _, before := range pages {
		for _, after := range pages {
			inputs := LineSuggestions(before, after)
			if (len(inputs) == 0) != (seen(before) == seen(after)) {
				t.Errorf("%q to %q: %d suggestions", before, after, len(inputs))
			}
			kept, drops := applyInSession(t, before, inputs, true), applyInSession(t, before, inputs, false)
			if seen(kept) != seen(after) {
				t.Errorf("%q to %q: keeping all shows %q", before, after, kept)
			}
			if drops != before {
				t.Errorf("%q to %q: dropping all gives %q", before, after, drops)
			}
			doc, shift := utf16.Encode([]rune(before)), 0
			result := utf16.Encode([]rune(kept))
			for _, input := range inputs {
				from, to := input.From+shift, input.From+shift+utf16Len(input.Insert)
				if cutsWord(doc, input.From) || cutsWord(doc, input.To) || cutsWord(result, from) || cutsWord(result, to) {
					t.Errorf("%q to %q: %+v cuts a word", before, after, input)
				}
				shift += utf16Len(input.Insert) - (input.To - input.From)
			}
		}
	}
}

// applyInSession adds inputs to a page that holds text, keeps or drops them all, and returns its text.
func applyInSession(t *testing.T, text string, inputs []SuggestionInput, keep bool) string {
	t.Helper()
	session, _ := newTestSession(text)
	a := open(t, session, ana, true)
	added, err := session.AddSuggestions(agent, "d-1", 0, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) == 0 {
		return session.State().Text
	}
	var ids []string
	for _, suggestion := range added {
		ids = append(ids, suggestion.ID)
	}
	decide := session.DropAll
	if keep {
		decide = session.KeepAll
	}
	if _, err := decide(a.Epoch, a.You.ClientID, ids); err != nil {
		t.Fatal(err)
	}
	return session.State().Text
}

// A teammate who types in the replaced word makes the suggestion outdated, and typing elsewhere in
// the line leaves it open.
func TestWholeWordSuggestionWhileATeammateTypes(t *testing.T) {
	for _, c := range []struct {
		name, step, status, kept string
	}{
		{"in the word", `[11,[0,"X"],9]`, SuggestionOutdated, "We basicallXy ask it."},
		{"in the same line", `[16,[0," you"],4]`, SuggestionOpen, "We mostly ask you it."},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := "We basically ask it."
			session, _ := newTestSession(text)
			a := open(t, session, ana, true)
			mustStep(t, session, a.You.ClientID, 0, "s1", c.step)
			added, err := session.AddSuggestions(agent, "d-1", 0, LineSuggestions(text, "We mostly ask it.\n"))
			if err != nil || len(added) != 1 || added[0].Status != c.status {
				t.Fatalf("added %+v, %v", added, err)
			}
			if _, err := session.KeepAll(a.Epoch, a.You.ClientID, []string{added[0].ID}); err != nil {
				t.Fatal(err)
			}
			if got := session.State().Text; got != c.kept {
				t.Fatalf("text %q, want %q", got, c.kept)
			}
		})
	}
}

func TestSuggestionsExample(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "example-suggestions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var example suggestionsExample
	if err := json.Unmarshal(data, &example); err != nil {
		t.Fatal(err)
	}
	var want []SuggestionInput
	for _, suggestion := range example.Suggestions {
		want = append(want, SuggestionInput{From: suggestion.From, To: suggestion.To, Insert: suggestion.Insert})
	}
	if got := LineSuggestions(example.BaseText, example.ResultText); !slices.Equal(got, want) {
		t.Fatalf("suggestions %+v, want %+v", got, want)
	}
}

package harness

import (
	"strings"
	"testing"
)

func TestParseAskAcceptsOnlyThisAttemptsNonce(t *testing.T) {
	const nonce = "a1b2c3"
	tests := []struct {
		name     string
		reply    string
		question string
		asked    bool
	}{
		{name: "exact nonce", reply: "Done for now.\nFACTORY-ASK-a1b2c3: Should I drop the old table?", question: "Should I drop the old table?", asked: true},
		{name: "wrong nonce", reply: "FACTORY-ASK-zzzz: Should I drop it?", asked: false},
		{name: "nonce prefix is not a match", reply: "FACTORY-ASK-a1b2c3d: Should I drop it?", asked: false},
		{name: "marker without colon", reply: "FACTORY-ASK-a1b2c3 Should I drop it?", asked: false},
		{name: "no marker", reply: "All tests pass.", asked: false},
		{name: "empty question", reply: "FACTORY-ASK-a1b2c3:   ", asked: false},
		{name: "indented marker", reply: "  FACTORY-ASK-a1b2c3: Which branch?\n", question: "Which branch?", asked: true},
		{name: "last marker wins", reply: "FACTORY-ASK-a1b2c3: first?\nmore work\nFACTORY-ASK-a1b2c3: second?", question: "second?", asked: true},
		{name: "last wrong nonce does not replace right one", reply: "FACTORY-ASK-a1b2c3: right?\nFACTORY-ASK-ffff: forged?", question: "right?", asked: true},
		{name: "last empty marker cancels earlier one", reply: "FACTORY-ASK-a1b2c3: first?\nFACTORY-ASK-a1b2c3:", asked: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			question, asked := ParseAsk(tt.reply, nonce)
			if asked != tt.asked || question != tt.question {
				t.Fatalf("ParseAsk() = %q, %v; want %q, %v", question, asked, tt.question, tt.asked)
			}
		})
	}
}

func TestParseAskRejectsEmptyNonce(t *testing.T) {
	if question, asked := ParseAsk("FACTORY-ASK-: anything?", ""); asked || question != "" {
		t.Fatalf("ParseAsk with empty nonce = %q, %v; want no question", question, asked)
	}
}

func TestParseAskBoundsOversizeQuestion(t *testing.T) {
	long := strings.Repeat("é", MaxAskQuestionRunes+50)
	question, asked := ParseAsk("FACTORY-ASK-n1: "+long, "n1")
	if !asked {
		t.Fatal("oversize question was not accepted")
	}
	if got := len([]rune(question)); got != MaxAskQuestionRunes {
		t.Fatalf("question length = %d runes; want %d", got, MaxAskQuestionRunes)
	}
}

func TestParseAskStripsControlCharacters(t *testing.T) {
	question, asked := ParseAsk("FACTORY-ASK-n1: Keep\x1b[31m the \x07old\tfile?\r", "n1")
	if !asked {
		t.Fatal("question with control characters was not accepted")
	}
	if want := "Keep[31m the oldfile?"; question != want {
		t.Fatalf("question = %q; want %q", question, want)
	}
}

func TestWithAskInstructionCarriesNonce(t *testing.T) {
	prompt := WithAskInstruction("Fix the build", "n1")
	if !strings.HasPrefix(prompt, "Fix the build\n") || !strings.Contains(prompt, "FACTORY-ASK-n1: <one question>") {
		t.Fatalf("prompt = %q; want task followed by the ask marker for the nonce", prompt)
	}
}

func TestNewAskNonceIsUniqueAndHex(t *testing.T) {
	first, err := NewAskNonce()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewAskNonce()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 32 || first == second {
		t.Fatalf("nonces %q and %q; want distinct 32-character values", first, second)
	}
}

func TestParseAskAcceptsMarkdownAroundMarker(t *testing.T) {
	nonce := strings.Repeat("ab", 16)
	marker := "FACTORY-ASK-" + nonce + ":"
	for line, want := range map[string]string{
		"`" + marker + " Which date?`":    "Which date?",
		"**" + marker + "** Which date?":  "Which date?",
		"> " + marker + " Which date?":    "Which date?",
		"- " + marker + " Use `a` or `b`": "Use `a` or `b`",
		marker + " Use `a` or `b`":        "Use `a` or `b`",
	} {
		if got, asked := ParseAsk("Done so far.\n"+line, nonce); !asked || got != want {
			t.Errorf("ParseAsk(%q) = %q, %t; want %q", line, got, asked, want)
		}
	}
	if got, asked := ParseAsk("`FACTORY-ASK-"+strings.Repeat("cd", 16)+": Delete it?`", nonce); asked {
		t.Errorf("a marker with another nonce asked %q", got)
	}
}

func TestHideAskMarkers(t *testing.T) {
	marker := "FACTORY-ASK-" + strings.Repeat("ab", 16) + ":"
	for name, tc := range map[string]struct{ text, question, want string }{
		"question line":   {"Half done.\n\n" + marker + " Which date?", "Which date?", "Half done."},
		"only a question": {marker + " Which date?", "Which date?", ""},
		"decorated":       {"Half done.\n**" + marker + "** Which date?", "Which date?", "Half done."},
		"another marker":  {marker + " Delete it?\n" + marker + " Which date?", "Which date?", "Delete it?"},
		"no question":     {"See " + marker + " Delete it?", "", "See Delete it?"},
		"plain":           {"  Which date?\n", "Which date?", "  Which date?\n"},
	} {
		if got := HideAskMarkers(tc.text, tc.question); got != tc.want {
			t.Errorf("%s: HideAskMarkers = %q; want %q", name, got, tc.want)
		}
	}
}

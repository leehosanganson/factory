package restjobs

import (
	"fmt"
	"slices"
	"testing"
)

func TestResolveMentions(t *testing.T) {
	choices := []Mention{{"person", "eve", "Eve Lee"}, {"agent", "bot", "Review Bot"}, {"person", "lee", "Lee"}, {"person", "other", "Lee"}}
	got := resolveMentions("a@eve.test @eve-no @bot.net @unknown @Lee (@REVIEW bot), @Eve Lee. @eve @BOT", choices)
	if !slices.Equal(got, []Mention{choices[1], choices[0]}) {
		t.Fatalf("matched %+v", got)
	}
	var body string
	choices = nil
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("user%d", i)
		choices = append(choices, Mention{"person", id, id})
		body += " @" + id + " @" + id
	}
	if got := resolveMentions(body, choices); !slices.Equal(got, choices[:10]) {
		t.Fatalf("first ten: %+v", got)
	}
}

func TestResolveMentionsSkipsTitlesOfLinkedAssets(t *testing.T) {
	eve := Mention{Kind: "person", ID: "eve", Name: "Eve"}
	bot := Mention{Kind: "agent", ID: "bot", Name: "Bot"}
	choices := []Mention{eve, bot}
	if got := resolveMentions(`See [Ask @bot about [\[]soil\]](#asset/A-7) and [@bot \[draft\]](#asset/A-8), @eve`, choices); !slices.Equal(got, []Mention{bot, eve}) {
		t.Fatalf("an unfinished link was not read as text: %v", got)
	}
	if got := resolveMentions(`See [Ask @bot \[soon\]](#asset/A-7), @eve`, choices); !slices.Equal(got, []Mention{eve}) {
		t.Fatalf("mentions = %v, want only the person named outside the link", got)
	}
	if got := resolveMentions(`[@bot](https://example.test)`, choices); !slices.Equal(got, []Mention{bot}) {
		t.Fatalf("mentions = %v, want the agent named in an ordinary link", got)
	}
}

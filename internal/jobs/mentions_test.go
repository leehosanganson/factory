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

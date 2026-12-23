package livepage

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// applyInputs applies suggestions given on text, from the last to the first.
func applyInputs(t *testing.T, text string, inputs []SuggestionInput) string {
	t.Helper()
	doc := utf16.Encode([]rune(text))
	for i := len(inputs) - 1; i >= 0; i-- {
		input := inputs[i]
		if i > 0 && inputs[i-1].To > input.From {
			t.Fatalf("suggestions overlap: %+v", inputs)
		}
		doc = slices.Concat(doc[:input.From], utf16.Encode([]rune(input.Insert)), doc[input.To:])
	}
	return string(utf16.Decode(doc))
}

func TestLineSuggestionsAreSmallAndRebuildTheResult(t *testing.T) {
	cases := []struct {
		name, before, after string
		want                []SuggestionInput
	}{
		{"one word", "# Plan\n\nWeekly sync is on Monday.\n", "# Plan\n\nWeekly sync is on Tuesday.\n", []SuggestionInput{{From: 26, To: 32, Insert: "Tuesday"}}},
		{"two places", "a\nb\nc\nd\ne\n", "a\nB\nc\nd\nE\n", []SuggestionInput{{From: 2, To: 3, Insert: "B"}, {From: 8, To: 9, Insert: "E"}}},
		{"added line", "a\nc\n", "a\nb\nc\n", []SuggestionInput{{From: 2, To: 2, Insert: "b\n"}}},
		{"removed line", "a\nb\nc\n", "a\nc\n", []SuggestionInput{{From: 2, To: 4, Insert: ""}}},
		{"emoji", "🚀 go\nmid\nCafé\n", "🚀 went\nmid\nCafé ☕\n", []SuggestionInput{{From: 3, To: 5, Insert: "went"}, {From: 14, To: 14, Insert: " ☕"}}},
		{"from empty", "", "new\n", []SuggestionInput{{From: 0, To: 0, Insert: "new\n"}}},
		{"same", "same\n", "same\n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := LineSuggestions(c.before, c.after)
			if !slices.Equal(got, c.want) {
				t.Fatalf("suggestions %+v, want %+v", got, c.want)
			}
			if rebuilt := applyInputs(t, c.before, got); rebuilt != c.after {
				t.Fatalf("rebuilt %q, want %q", rebuilt, c.after)
			}
		})
	}
	// A diff too large for the table still rebuilds the result, as one suggestion.
	before := strings.Repeat("x\n", 1100)
	after := strings.Repeat("y\n", 1100)
	got := LineSuggestions(before, after)
	if len(got) != 1 || applyInputs(t, before, got) != after {
		t.Fatalf("large diff gave %d suggestions", len(got))
	}
}

func TestMapSelectionFollowsLaterSteps(t *testing.T) {
	session, _ := newTestSession("Weekly sync is on Monday.")
	a := open(t, session, ana, true)
	mustStep(t, session, a.You.ClientID, 0, "s1", `[[0,"Note: "],25]`)
	from, to, text, ok := session.MapSelection(0, 18, 24)
	if !ok || from != 24 || to != 30 || text != "Monday" {
		t.Fatalf("mapped %d..%d %q %v", from, to, text, ok)
	}
	mustStep(t, session, a.You.ClientID, 1, "s2", `[[6],25]`)
	if _, _, text, ok := session.MapSelection(1, 24, 30); !ok || text != "Monday" {
		t.Fatalf("after a deletion %q %v", text, ok)
	}
	mustStep(t, session, a.You.ClientID, 2, "s3", `[18,[1,"m"],6]`)
	if _, _, text, ok := session.MapSelection(0, 18, 24); !ok || text != "monday" {
		t.Fatalf("an edited selection must show its new text: %q %v", text, ok)
	}
	for _, bad := range [][3]int{{4, 0, 1}, {0, 5, 2}, {0, 0, 99}} {
		if _, _, _, ok := session.MapSelection(bad[0], bad[1], bad[2]); ok {
			t.Fatalf("selection %v must not map", bad)
		}
	}
}

func TestAddSuggestionsOnTextMapsOverTheWholeChange(t *testing.T) {
	base := "one\ntwo\nmid\nthree\n"
	session, _ := newTestSession(base)
	a := open(t, session, ana, true)
	mustStep(t, session, a.You.ClientID, 0, "s1", `[[0,"zero "],18]`) // "zero one"
	mustStep(t, session, a.You.ClientID, 1, "s2", `[18,[1,"H"],4]`)   // "three" -> "tHree"
	added, err := session.AddSuggestionsOnText(agent, "d-1", base, LineSuggestions(base, "one\n2\nmid\ntHREE\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 2 || added[0].Deleted != "two" || added[0].Status != SuggestionOpen || added[0].From != 9 {
		t.Fatalf("first %+v", added)
	}
	if added[1].Status != SuggestionOutdated {
		t.Fatalf("a suggestion on a line someone changed must be outdated: %+v", added[1])
	}
}

func TestDelegationEventsAndSnapshot(t *testing.T) {
	session, _ := newTestSession("text")
	a := open(t, session, ana, true)
	sub, err := session.Subscribe(a.You.ClientID, a.Epoch, a.Seq)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	session.SeedDelegations([]Delegation{{ID: "d-0", Status: DelegationWorking}, {ID: "d-9", Status: DelegationDone}})
	delegation := Delegation{ID: "d-1", Status: DelegationQueued}
	if seq := session.UpdateDelegation(delegation); seq != a.Seq+1 {
		t.Fatalf("seq %d", seq)
	}
	snapshot := open(t, session, ben, true)
	if ids := delegationIDs(snapshot.Delegations); !slices.Equal(ids, []string{"d-0", "d-1"}) {
		t.Fatalf("snapshot delegations %v", ids)
	}
	delegation.Status = DelegationDone
	session.UpdateDelegation(delegation)
	var types []string
	for _, event := range drain(sub) {
		if event.Seq > 0 {
			types = append(types, event.Type)
		}
	}
	if !slices.Equal(types, []string{EventDelegationStatus, EventDelegationDone}) {
		t.Fatalf("events %v", types)
	}
	if ids := delegationIDs(open(t, session, cy, true).Delegations); !slices.Equal(ids, []string{"d-0"}) {
		t.Fatalf("a finished delegation must leave the snapshot: %v", ids)
	}
}

func delegationIDs(delegations []Delegation) []string {
	var ids []string
	for _, d := range delegations {
		ids = append(ids, d.ID)
	}
	return ids
}

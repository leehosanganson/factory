package restjobs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAnAgentWithoutTextsIsToldNothing(t *testing.T) {
	if got := (AgentBrief{Name: "Writer"}).Prompt(); got != "" {
		t.Fatalf("prompt = %q", got)
	}
	// The saved selection of such a run is what it was before briefs, too.
	if data, _ := json.Marshal(HarnessSelection{Agent: "claude"}); strings.Contains(string(data), "brief") {
		t.Fatalf("selection = %s", data)
	}
}

func TestAnAgentIsToldWhoItIs(t *testing.T) {
	for _, tc := range []struct {
		brief        AgentBrief
		has, hasNone []string
	}{
		{AgentBrief{"Writer", "Release notes", "Be brief.\nAsk first."}, []string{`"Writer"`, "Release notes", "Be brief.\nAsk first.", "does not replace"}, nil},
		{AgentBrief{Name: "Writer", Role: "Release notes"}, []string{`"Writer"`, "Release notes"}, []string{"how you should work"}},
		{AgentBrief{Instructions: "Be brief."}, []string{"Be brief."}, []string{"Your name", "responsibility"}},
	} {
		got := tc.brief.Prompt()
		for _, want := range tc.has {
			if !strings.Contains(got, want) {
				t.Errorf("%+v: %q lacks %q", tc.brief, got, want)
			}
		}
		for _, not := range tc.hasNone {
			if strings.Contains(got, not) {
				t.Errorf("%+v: %q has %q", tc.brief, got, not)
			}
		}
		if !strings.HasSuffix(got, "\n\n") {
			t.Errorf("%q runs into the work", got)
		}
	}
}

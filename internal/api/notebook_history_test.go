package restapi

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func TestHistoryResolvesNamesForEachReader(t *testing.T) {
	clock := time.Now()
	h, _ := noteTestHandler(t, &clock, nil)
	h.config.People = []Person{{ID: "p1", Name: "Old"}, {ID: "p2", Name: "Leo"}}
	writers := []projectsfolder.Contribution{h.contribution("p1", ""), h.contribution("p2", ""), {Person: "p1", Agent: "agent", Label: "Claude Code"}, {Person: "admin"}}
	h.config.People = []Person{{ID: "p1", Name: "Mira"}}
	for _, tc := range []struct {
		credits      []projectsfolder.Contribution
		reader, want string
		makers       []pageMaker
	}{
		{writers[:1], "p1", "you", []pageMaker{{Name: "you"}}},
		{writers[:1], "admin", "Mira", []pageMaker{{Name: "Mira"}}},
		{writers[:2], "admin", "Mira and Leo", []pageMaker{{Name: "Mira"}, {Name: "Leo"}}},
		{writers[2:3], "admin", "Claude Code, approved by Mira", []pageMaker{{Name: "Mira", Agent: "Claude Code"}}},
		{writers, "admin", "Mira, Leo and 2 others", []pageMaker{{Name: "Mira"}, {Name: "Leo"}, {Name: "Mira", Agent: "Claude Code"}, {Name: "you"}}},
		{[]projectsfolder.Contribution{{Person: "p9", Name: "Mira; Leo"}}, "admin", "Mira; Leo", []pageMaker{{Name: "Mira; Leo"}}},
		{nil, "admin", projectsfolder.BeforeNames, nil},
	} {
		v := h.pageVersion(projectsfolder.Version{Credits: projectsfolder.EncodeContributors(tc.credits)}, tc.reader, false)
		if v.Who != tc.want || v.Credits != "" || !slices.Equal(v.Makers, tc.makers) {
			t.Fatalf("version: %+v", v)
		}
	}
	h.config.People = []Person{{ID: "p1", Name: "private@example.com"}}
	if got := h.pageVersion(projectsfolder.Version{Credits: h.pageCredits("p1", "")}, "admin", true); got.Who != "Someone" || got.Description != "Saved version" {
		t.Fatalf("private name: %+v", got)
	}
}

func TestNotebookHistoryRefusesBadVersionsAndBasesBeforeAnyWrite(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler, notes := noteTestHandler(t, &clock, map[string]string{"plan/pages/welcome.md": "# Welcome\n"})
	page := "/v1/folder/notebooks/plan/pages/welcome.md/history/"
	good := noteVersionID(1)
	cases := []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, page + good, "", http.StatusOK},
		{http.MethodGet, page + strings.Repeat("A", 40), "", http.StatusNotFound},
		{http.MethodGet, page + "abc", "", http.StatusNotFound},
		{http.MethodGet, page + noteVersionID(0), "", http.StatusNotFound},
		{http.MethodGet, page + good + "/restore", "", http.StatusNotFound},
		{http.MethodPost, page + good + "/restore", `{"base_hash":""}`, http.StatusBadRequest},
		{http.MethodPost, page + good + "/restore", `{"base_hash":"xyz"}`, http.StatusBadRequest},
		{http.MethodPost, strings.TrimSuffix(page, "/"), `{}`, http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/plan/pages/../history", "", http.StatusBadRequest},
	}
	for _, tc := range cases {
		response := operatorRequest(handler, tc.method, tc.path, tc.body)
		if response.Code != tc.status {
			t.Fatalf("%s %s status=%d body=%s, want %d", tc.method, tc.path, response.Code, response.Body.String(), tc.status)
		}
	}
	if len(notes.saved) != 0 || notes.pages["plan/pages/welcome.md"] != "# Welcome\n" {
		t.Fatalf("a refused history request wrote the page: %v", notes.saved)
	}
}

func TestHistoryNamesTheAdminPublicly(t *testing.T) {
	credits := projectsfolder.EncodeContributors([]projectsfolder.Contribution{{Person: "local-operator"}})
	h := &Handler{config: Config{People: []Person{{ID: "local-operator", Role: "operator", Enabled: true}}}}
	if v := h.pageVersion(projectsfolder.Version{Credits: credits}, "alice", false); v.Who != "Admin" {
		t.Fatalf("no name set: %q", v.Who)
	}
	h.config.People[0].AccountName = "Jo Lee"
	if v := h.pageVersion(projectsfolder.Version{Credits: credits}, "alice", false); v.Who != "Jo Lee" {
		t.Fatalf("name set: %q", v.Who)
	}
}

package restapi

import (
	"net/http/httptest"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestAdminPublicName(t *testing.T) {
	h := &Handler{config: Config{People: []Person{{ID: "private-id", Role: "operator"}}}}
	if got := h.PersonName("private-id"); got != "Admin" {
		t.Fatal(got)
	}
	h.config.People[0].Name = "Configured"
	if got := h.PersonName("private-id"); got != "Configured" {
		t.Fatal(got)
	}
	h.config.People[0].AccountName = "Jo Lee"
	if got := h.threadOwner("private-id", "bob").OwnerName; got != "Jo Lee" {
		t.Fatal(got)
	}
}

func TestLivePeopleReplacesStartupPeople(t *testing.T) {
	live := []Person{{ID: "tm-dana", Name: "Dana", Role: "submitter", Enabled: true}}
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 1})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	h := &Handler{manager: manager, config: Config{
		People:     []Person{{ID: "admin", Name: "Admin", Role: "operator", Enabled: true}},
		LivePeople: func() []Person { return live },
	}}
	if got := h.PersonName("tm-dana"); got != "Dana" {
		t.Fatalf("name of a new teammate = %q", got)
	}
	if !h.assignableOwner(r, "tm-dana", "widget") {
		t.Fatal("new teammate is not assignable")
	}
	live[0].Enabled = false
	if h.assignableOwner(r, "tm-dana", "widget") {
		t.Fatal("removed teammate is still assignable")
	}
	if got := h.PersonName("tm-dana"); got != "Dana" {
		t.Fatalf("removed teammate's name = %q, want it kept", got)
	}
	if h.assignableOwner(r, "admin", "widget") {
		t.Fatal("startup person missing from live list is still assignable")
	}
}

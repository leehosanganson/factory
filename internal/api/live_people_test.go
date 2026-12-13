package restapi

import "testing"

func TestLivePeopleReplacesStartupPeople(t *testing.T) {
	live := []Person{{ID: "tm-dana", Name: "Dana", Role: "submitter", Enabled: true}}
	h := &Handler{config: Config{
		People:     []Person{{ID: "admin", Name: "Admin", Role: "operator", Enabled: true}},
		LivePeople: func() []Person { return live },
	}}
	if got := h.personName("tm-dana"); got != "Dana" {
		t.Fatalf("name of a new teammate = %q", got)
	}
	if !h.assignableOwner("tm-dana") {
		t.Fatal("new teammate is not assignable")
	}
	live[0].Enabled = false
	if h.assignableOwner("tm-dana") {
		t.Fatal("removed teammate is still assignable")
	}
	if got := h.personName("tm-dana"); got != "Dana" {
		t.Fatalf("removed teammate's name = %q, want it kept", got)
	}
	if h.assignableOwner("admin") {
		t.Fatal("startup person missing from live list is still assignable")
	}
}

package restserver

import (
	"path/filepath"
	"sync"
	"testing"
)

// nameStore has an admin, Dana Lee (dana), the removed Sam Ortiz (sam), a configured submitter and an agent.
func nameStore(t *testing.T) *AccountStore {
	t.Helper()
	store, _ := newAccountStore(t, []PrincipalConfig{{ID: "admin", Role: "operator", DisplayName: "Mira Chen", Enabled: true}, {ID: "alice", Role: "submitter", DisplayName: "Alice Wong", Enabled: true}, {ID: "bob", Role: "submitter", Enabled: true}})
	store.OnAgentNames(func() []string { return []string{"Claude Code"} })
	for username, name := range map[string]string{"dana": "Dana Lee", "sam": "Sam Ortiz", "riley": "Riley"} {
		if _, _, err := store.AddTeammate(name, username); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.RemoveTeammate("sam"); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestNobodyPicksANameThatIsAlreadyShown(t *testing.T) {
	store := nameStore(t)
	_, token := createInvite(t, store, "Dana Lee", 7)
	routes := map[string]func(name string) error{
		"password": func(name string) error {
			_, err := store.AcceptInvite(token, &name, "new-person", inviteePassword)
			return err
		},
		"provider check": func(name string) error { return store.CheckInviteChoices(token, &name, "new-person") },
		"provider": func(name string) error {
			_, err := store.AcceptInviteWithIdentity(token, &name, "new-person", Identity{Provider: "github", Subject: "77", Label: "new"})
			return err
		},
		"own change": func(name string) error { return store.SetTeammateName("riley", name) },
	}
	for route, pick := range routes {
		for _, name := range []string{"Dana Lee", "dana lee", "DANA   LEE", "Dana Lee", "Ｄana Lee", "dana", "owner", "Sam Ortiz", "Mira Chen", "Alice Wong", "Bob", "admin", "Factory", "claude code"} {
			if err := pick(name); accountCode(err) != "name_taken" {
				t.Errorf("%s with %q: %v", route, name, err)
			}
		}
	}
	// A refused name uses up nothing, and an invite's name does not count as taken.
	if err := routes["password"]("Dana Leeson"); err != nil {
		t.Fatalf("free name: %v", err)
	}
}

func TestLeavingTheNameOutKeepsTheInviteName(t *testing.T) {
	store := nameStore(t)
	_, token := createInvite(t, store, "Dana Lee", 7)
	if _, err := store.AcceptInvite(token, nil, "dana2", inviteePassword); err != nil {
		t.Fatal(err)
	}
	// Two people now share a name: each can save it again, and neither can pick another taken one.
	for _, username := range []string{"dana", "dana2"} {
		if err := store.SetTeammateName(username, "Dana Lee"); err != nil {
			t.Fatalf("%s keeps the shared name: %v", username, err)
		}
	}
	if err := store.SetTeammateName("dana2", "Riley"); accountCode(err) != "name_taken" {
		t.Fatalf("shared name to a taken one: %v", err)
	}
	if err := store.SetTeammateName("dana2", "dana2"); err != nil {
		t.Fatalf("own username as the name: %v", err)
	}
}

func TestTheAdminMayBeCalledAdmin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web-passwords.json")
	writeAccountFile(t, path, map[string]any{"version": 1, "accounts": []map[string]string{passwordRecord(t, "owner", "admin", operatorPassword), passwordRecord(t, "alice", "alice", operatorPassword)}})
	principals := []PrincipalConfig{{ID: "admin", Role: "operator", DisplayName: "Mira Chen", Enabled: true}, {ID: "alice", Role: "submitter", DisplayName: "Alice Wong", Enabled: true}}
	strict, err := LoadPasswordAccounts(path, principals, "admin")
	if err != nil {
		t.Fatal(err)
	}
	strict.OnAgentNames(func() []string { return []string{"Claude Code"} })
	for kind, set := range map[string]func(string) error{"setup": nameStore(t).SetAdminName, "strict": strict.SetAdminName} {
		for _, name := range []string{"Admin", "Admin", "Mira Chen", "Jo Lee"} {
			if err := set(name); err != nil {
				t.Errorf("%s admin takes %q: %v", kind, name, err)
			}
		}
		for _, name := range []string{"factory", "alice  wong", "Claude Code"} {
			if err := set(name); accountCode(err) != "name_taken" {
				t.Errorf("%s admin takes %q: %v", kind, name, err)
			}
		}
	}
	if err := strict.SetAdminName("alice"); accountCode(err) != "name_taken" {
		t.Errorf("strict admin takes a username: %v", err)
	}
}

func TestTwoPeopleCannotTakeOneNameAtOnce(t *testing.T) {
	store := nameStore(t)
	_, first := createInvite(t, store, "", 7)
	_, second := createInvite(t, store, "", 7)
	name, lower := "Noor Khan", "noor khan"
	attempts := []func() error{
		func() error { _, err := store.AcceptInvite(first, &name, "noor", inviteePassword); return err },
		func() error {
			_, err := store.AcceptInviteWithIdentity(second, &lower, "noor2", Identity{Provider: "github", Subject: "88", Label: "noor"})
			return err
		},
		func() error { return store.SetTeammateName("dana", name) },
		func() error { return store.SetTeammateName("riley", lower) },
		func() error { return store.SetAdminName(name) },
	}
	results := make(chan error, len(attempts))
	var wg sync.WaitGroup
	for _, attempt := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- attempt()
		}()
	}
	wg.Wait()
	close(results)
	saved := 0
	for err := range results {
		if err == nil {
			saved++
		} else if accountCode(err) != "name_taken" {
			t.Fatalf("unexpected refusal: %v", err)
		}
	}
	if saved != 1 {
		t.Fatalf("%d people took one name", saved)
	}
}

func TestInvisibleCharactersDoNotMakeANewName(t *testing.T) {
	store := nameStore(t)
	for _, name := range []string{"Dana\u200b Lee", "\u2060Dana Lee", "Dana Lee\ufe0f", "Ad\u00admin", "Factory\u3164"} {
		if err := store.SetTeammateName("riley", name); accountCode(err) != "name_taken" {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"\u200b", "\u3164", "\u200d \u2060", "\u2800"} {
		if err := store.SetTeammateName("riley", name); accountCode(err) != "invalid_name" {
			t.Errorf("%q: %v", name, err)
		}
	}
	// Persian writes some names with a character that only keeps two letters apart.
	if err := store.SetTeammateName("riley", "علی\u200cرضا"); err != nil {
		t.Fatal(err)
	}
}

func TestAUsernameShownAsTheNameMustBeFree(t *testing.T) {
	store := nameStore(t)
	_, unnamed := createInvite(t, store, "", 7)
	for _, username := range []string{"factory", "Admin"} {
		if err := store.CheckInviteChoices(unnamed, nil, username); accountCode(err) != "name_taken" {
			t.Errorf("provider start as %q: %v", username, err)
		}
		if _, err := store.AcceptInvite(unnamed, nil, username, inviteePassword); accountCode(err) != "name_taken" {
			t.Errorf("accept as %q: %v", username, err)
		}
	}
	// A taken username is said to be the problem, not the name.
	if _, err := store.AcceptInvite(unnamed, nil, "dana", inviteePassword); accountCode(err) != "username_taken" {
		t.Fatalf("taken username: %v", err)
	}
	chosen := "Fay Torrance"
	if _, err := store.AcceptInvite(unnamed, &chosen, "factory", inviteePassword); err != nil {
		t.Fatal(err)
	}
}

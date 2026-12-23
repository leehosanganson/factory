package restserver

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestTeamNameSurvivesEveryOtherChangeAndARestart(t *testing.T) {
	store, path := newAccountStore(t, nil)
	if got := store.TeamName(); got != "" {
		t.Fatalf("a new server has the team name %q", got)
	}
	if saved, err := store.SetTeamName("  Harbour Lab  "); err != nil || saved != "Harbour Lab" {
		t.Fatalf("save: %q %v", saved, err)
	}
	// Each of these rewrites the whole account file.
	if _, _, err := store.AddTeammate("Ada Quinn", "ada"); err != nil {
		t.Fatal(err)
	}
	_, token := createInvite(t, store, "", 7)
	if _, err := store.AcceptInvite(token, nil, "dana", inviteePassword); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAdminName("Jo Lee"); err != nil {
		t.Fatal(err)
	}
	if got := OpenAccountStore(path, "admin", nil).TeamName(); got != "Harbour Lab" {
		t.Fatalf("after other changes and a restart: %q", got)
	}
	if saved, err := store.SetTeamName(" "); err != nil || saved != "" {
		t.Fatalf("remove: %q %v", saved, err)
	}
	reopened := OpenAccountStore(path, "admin", nil)
	if err := reopened.Check(); err != nil || reopened.TeamName() != "" {
		t.Fatalf("after removing: %q %v", reopened.TeamName(), err)
	}
}

func TestTeamNameIsOneToSixtyCharactersWithoutControls(t *testing.T) {
	store, path := newAccountStore(t, nil)
	if _, err := store.SetTeamName(strings.Repeat("é", 60)); err != nil {
		t.Fatalf("60 characters: %v", err)
	}
	for _, name := range []string{strings.Repeat("a", 61), "Harbour\nLab", "Harbour\x00Lab", "Harbour\u0085Lab", "\xff"} {
		if _, err := store.SetTeamName(name); accountCode(err) != "invalid_team_name" {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if store.TeamName() != strings.Repeat("é", 60) {
		t.Fatal("a refused name replaced the saved one")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for label, bad := range map[string]string{
		"version 1":   strings.Replace(string(data), `"version":2`, `"version":1`, 1),
		"too long":    strings.Replace(string(data), "éé", "ééé", 1),
		"empty":       strings.Replace(string(data), strings.Repeat("é", 60), "", 1),
		"not text":    strings.Replace(string(data), `"`+strings.Repeat("é", 60)+`"`, "7", 1),
		"named twice": strings.Replace(string(data), `"team_name"`, `"team_name":"x","team_name"`, 1),
	} {
		if bad == string(data) {
			t.Fatalf("%s: the file was not changed", label)
		}
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if OpenAccountStore(path, "admin", nil).Ready() {
			t.Errorf("%s: the account file loaded", label)
		}
	}
}

func TestInviterIsAShownNameNeverAUsernameOrID(t *testing.T) {
	inviter := func(store *AccountStore) string {
		t.Helper()
		_, token := createInvite(t, store, "", 7)
		check, err := store.CheckInvite(token)
		if err != nil {
			t.Fatal(err)
		}
		return check.Inviter
	}
	store, path := newAccountStore(t, nil)
	if got := inviter(store); got != "" {
		t.Fatalf("without a shown name: %q", got)
	}
	configured := OpenAccountStore(path, "admin", []PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true, DisplayName: "Jo from the config"}})
	if got := inviter(configured); got != "Jo from the config" {
		t.Fatalf("with a configured name: %q", got)
	}
	store = OpenAccountStore(path, "admin", nil)
	if err := store.SetAdminName("Owner"); err != nil {
		t.Fatal(err)
	}
	if got := inviter(store); got != "" {
		t.Fatalf("a shown name that repeats the username was returned: %q", got)
	}
	if err := store.SetAdminName("Jo Lee"); err != nil {
		t.Fatal(err)
	}
	if got := inviter(store); got != "Jo Lee" {
		t.Fatalf("shown name: %q", got)
	}
}

func TestAnInviteThatDoesNotWorkRevealsNoNames(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	if err := store.SetAdminName("Jo Lee"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetTeamName("Harbour Lab"); err != nil {
		t.Fatal(err)
	}
	_, used := createInvite(t, store, "", 7)
	if _, err := store.AcceptInvite(used, nil, "dana", inviteePassword); err != nil {
		t.Fatal(err)
	}
	revoked, revokedToken := createInvite(t, store, "", 7)
	if err := store.RevokeInvite(revoked.ID, "owner", true); err != nil {
		t.Fatal(err)
	}
	_, expired := createInvite(t, store, "", 1)
	store.clock = func() time.Time { return time.Now().Add(25 * time.Hour) }
	for label, token := range map[string]string{"used": used, "revoked": revokedToken, "expired": expired, "unknown": strings.Repeat("a", 43), "empty": ""} {
		if check, err := store.CheckInvite(token); accountCode(err) != "invite_invalid" || check != (InviteCheck{}) {
			t.Errorf("%s: %+v %v", label, check, err)
		}
	}
}

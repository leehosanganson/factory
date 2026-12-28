package restserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var danaGoogle = Identity{Provider: "google", Subject: "google-subject-1", Label: "dana@example.com"}

// linkIdentity links identity to username after a password check, as the Account page does.
func linkIdentity(t *testing.T, store *AccountStore, username, password string, identity Identity) {
	t.Helper()
	credential, err := store.ConfirmPassword(username, password)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.LinkIdentity(username, credential, identity); err != nil {
		t.Fatal(err)
	}
}

func TestLinkedIdentitySignsInToItsAccount(t *testing.T) {
	store, path, _ := twoStepStore(t)
	if _, ok := store.SignInIdentity(danaGoogle); ok {
		t.Fatal("an unlinked identity signed in")
	}
	linkIdentity(t, store, "dana", danaPassword, danaGoogle)
	account, ok := OpenAccountStore(path, "admin", nil).SignInIdentity(danaGoogle)
	if !ok || account.Username != "dana" || account.Principal != (Principal{ID: "tm-dana", Role: "submitter"}) || account.NeedsSecondStep() {
		t.Fatalf("account = %+v, %v", account, ok)
	}
	if !store.CredentialCurrent("dana", account.Credential()) {
		t.Fatal("the identity sign-in does not carry the account's credential")
	}
	if _, ok := store.SignInIdentity(Identity{Provider: "github", Subject: danaGoogle.Subject}); ok {
		t.Fatal("a subject signed in through another provider")
	}
	linked := store.LinkedIdentities("dana")
	if len(linked) != 1 || linked[0].Provider != "google" || linked[0].Label != "dana@example.com" || linked[0].LinkedAt == "" {
		t.Fatalf("linked = %+v", linked)
	}
	if teammates := store.Teammates(); len(teammates[0].SignInProviders) != 1 || teammates[0].SignInProviders[0] != "google" {
		t.Fatalf("teammate view = %+v", teammates[0])
	}
}

func TestLinkingNeedsTheCurrentPasswordAndAnUnchangedAccount(t *testing.T) {
	store, _, _ := twoStepStore(t)
	if _, err := store.ConfirmPassword("dana", "not the password at all"); accountCode(err) != "wrong_password" {
		t.Fatalf("wrong password: %v", err)
	}
	credential, err := store.ConfirmPassword("dana", danaPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ChangePassword("dana", danaPassword, "a different long password"); err != nil {
		t.Fatal(err)
	}
	if err := store.LinkIdentity("dana", credential, danaGoogle); accountCode(err) != "changed_elsewhere" {
		t.Fatalf("link after a password change: %v", err)
	}
	if _, ok := store.SignInIdentity(danaGoogle); ok {
		t.Fatal("a refused link still signs in")
	}
}

func TestAnIdentityLinksToOneAccountAndOnePerProvider(t *testing.T) {
	store, _, _ := twoStepStore(t)
	linkIdentity(t, store, "dana", danaPassword, danaGoogle)
	owner, err := store.ConfirmPassword("owner", operatorPassword)
	if err != nil {
		t.Fatal(err)
	}
	taken := store.LinkIdentity("owner", owner, Identity{Provider: "google", Subject: danaGoogle.Subject, Label: "someone-else@example.com"})
	if accountCode(taken) != "identity_taken" {
		t.Fatalf("second link of one identity: %v", taken)
	}
	dana, _ := store.ConfirmPassword("dana", danaPassword)
	if err := store.LinkIdentity("dana", dana, Identity{Provider: "google", Subject: "another-google-subject", Label: "dana2@example.com"}); accountCode(err) != "provider_linked" {
		t.Fatalf("second Google account on one Factory account: %v", err)
	}
	// Linking the same identity to the same account again is the same refusal, so a link cannot probe who holds an identity.
	if err := store.LinkIdentity("dana", dana, danaGoogle); accountCode(err) != "provider_linked" {
		t.Fatalf("relink: %v", err)
	}
	if err := store.LinkIdentity("dana", dana, Identity{Provider: "github", Subject: "12345", Label: "dana-gh"}); err != nil {
		t.Fatalf("a GitHub account next to a Google one: %v", err)
	}
	if account, ok := store.SignInIdentity(danaGoogle); !ok || account.Username != "dana" {
		t.Fatal("a refused link moved the identity")
	}
}

func TestUnlinkNeedsThePassword(t *testing.T) {
	store, path, _ := twoStepStore(t)
	linkIdentity(t, store, "dana", danaPassword, danaGoogle)
	if err := store.UnlinkIdentity("dana", "not the password at all", "google"); accountCode(err) != "wrong_password" {
		t.Fatalf("unlink with a wrong password: %v", err)
	}
	if err := store.UnlinkIdentity("dana", danaPassword, "github"); accountCode(err) != "not_linked" {
		t.Fatalf("unlink of an unlinked provider: %v", err)
	}
	if err := store.UnlinkIdentity("dana", danaPassword, "google"); err != nil {
		t.Fatal(err)
	}
	if _, ok := OpenAccountStore(path, "admin", nil).SignInIdentity(danaGoogle); ok {
		t.Fatal("an unlinked identity still signs in")
	}
	data, _ := os.ReadFile(path)
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, account := range doc["accounts"].([]any) {
		if _, present := account.(map[string]any)["identities"]; present {
			t.Fatalf("an empty identities list was written: %s", data)
		}
	}
	// The identity is free again for another account.
	linkIdentity(t, store, "owner", operatorPassword, danaGoogle)
}

func TestIdentitySignInKeepsTwoStepAndRefusesRemovedTeammates(t *testing.T) {
	store, _, now := twoStepStore(t)
	linkIdentity(t, store, "dana", danaPassword, danaGoogle)
	enableTwoStep(t, store, "dana", danaPassword, *now)
	account, ok := store.SignInIdentity(danaGoogle)
	if !ok || !account.NeedsSecondStep() {
		t.Fatalf("two-step account signed in with the identity alone: %+v", account)
	}
	if _, _, err := store.RemoveTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.SignInIdentity(danaGoogle); ok {
		t.Fatal("a removed teammate signed in with a linked identity")
	}
	if _, _, err := store.CompleteSignIn(account, "000000"); accountCode(err) != "sign_in_expired" {
		t.Fatalf("second step after removal: %v", err)
	}
}

func TestInviteWithIdentityCreatesALinkedAccountWithoutAPassword(t *testing.T) {
	store, path := newAccountStore(t, nil)
	_, token := createInvite(t, store, "Dana Lee", 7)
	if err := store.CheckInviteChoices(token, nil, "bad name"); accountCode(err) != "invalid_username" {
		t.Fatalf("bad username: %v", err)
	}
	if err := store.CheckInviteChoices(token, nil, "owner"); accountCode(err) != "username_taken" {
		t.Fatalf("taken username: %v", err)
	}
	if err := store.CheckInviteChoices(token, nil, "dana"); err != nil {
		t.Fatal(err)
	}
	account, err := store.AcceptInviteWithIdentity(token, nil, "dana", danaGoogle)
	if err != nil {
		t.Fatal(err)
	}
	if account.Username != "dana" || account.Principal.ID != "tm-dana" || !store.CredentialCurrent("dana", account.Credential()) || store.MustChange("dana") {
		t.Fatalf("account = %+v", account)
	}
	if _, err := store.AcceptInviteWithIdentity(token, nil, "dana2", Identity{Provider: "github", Subject: "99", Label: "x"}); accountCode(err) != "invite_invalid" {
		t.Fatalf("second accept: %v", err)
	}
	reopened := OpenAccountStore(path, "admin", nil)
	if signedIn, ok := reopened.SignInIdentity(danaGoogle); !ok || signedIn.Username != "dana" {
		t.Fatal("the invite did not link the identity")
	}
	// No password works, not even an empty one, and password-confirmed changes say why.
	for _, password := range []string{"", "x", "0123456789abcdef0123"} {
		if _, ok := reopened.Authenticate("dana", password); ok {
			t.Fatalf("a password-less account signed in with %q", password)
		}
	}
	if _, err := reopened.ConfirmPassword("dana", "anything at all here"); accountCode(err) != "no_password" {
		t.Fatalf("password check on a password-less account: %v", err)
	}
	if linked := reopened.LinkedIdentities("dana"); len(linked) != 1 {
		t.Fatalf("linked = %+v", linked)
	}
	if reopened.HasPassword("dana") || !reopened.HasPassword("owner") {
		t.Fatal("HasPassword does not tell the accounts apart")
	}
	// An admin reset gives the teammate a starting password, as for any teammate.
	_, starting, err := reopened.ResetTeammate("dana")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.Authenticate("dana", starting); !ok || !reopened.HasPassword("dana") || !reopened.MustChange("dana") {
		t.Fatal("the starting password does not work after a reset")
	}
}

func TestInviteWithATakenIdentityKeepsTheInvite(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	linkIdentity(t, store, "owner", operatorPassword, danaGoogle)
	_, token := createInvite(t, store, "Dana Lee", 7)
	if _, err := store.AcceptInviteWithIdentity(token, nil, "dana", danaGoogle); accountCode(err) != "identity_taken" {
		t.Fatalf("invite with a taken identity: %v", err)
	}
	if len(store.PendingInvites("owner", true)) != 1 || len(store.Teammates()) != 0 {
		t.Fatal("a refused invite accept changed the accounts")
	}
}

func TestInviteWithAnInvalidTeamIdentityIsRefusedNeutrally(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	_, token := createInvite(t, store, "Dana Lee", 7)
	identity := Identity{Provider: "oidc", Issuer: "https://team.example", Subject: "1", Label: strings.Repeat("a", maxIdentityLabelBytes+1)}
	if _, err := store.AcceptInviteWithIdentity(token, nil, "dana", identity); accountCode(err) != "team_refused" {
		t.Fatalf("invite with an oversized email label: %v", err)
	}
	if len(store.PendingInvites("owner", true)) != 1 {
		t.Fatal("a refused invite accept used up the invite")
	}
}

func TestConcurrentInviteAcceptsWithOneIdentityLinkOnce(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	tokens := []string{}
	for range 4 {
		_, token := createInvite(t, store, "", 7)
		tokens = append(tokens, token)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for i, token := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.AcceptInviteWithIdentity(token, nil, "user"+string(rune('a'+i)), danaGoogle); err == nil {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if created != 1 {
		t.Fatalf("%d accounts hold one identity", created)
	}
}

func TestStrictAndVersionOneFilesRefuseIdentities(t *testing.T) {
	store, path, _ := twoStepStore(t)
	linkIdentity(t, store, "owner", operatorPassword, danaGoogle)
	var doc map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	owner := doc["accounts"].([]any)[0].(map[string]any)
	for field, value := range map[string]any{"identities": owner["identities"], "no_password": true} {
		strict := filepath.Join(t.TempDir(), "strict.json")
		writeAccountFile(t, strict, map[string]any{"version": 1, "accounts": []any{map[string]any{"username": "owner", "principal_id": "admin", "salt": owner["salt"], "password_hash": owner["password_hash"], field: value}}})
		if _, err := LoadPasswordAccounts(strict, []PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}}, "admin"); err == nil {
			t.Fatalf("the strict password file accepted %s", field)
		}
		if err := OpenAccountStore(strict, "admin", nil).Check(); err == nil {
			t.Fatalf("a version 1 setup file accepted %s", field)
		}
	}
	for name, change := range map[string]func(map[string]any){
		"unknown field":      func(identity map[string]any) { identity["extra"] = "x" },
		"unknown provider":   func(identity map[string]any) { identity["provider"] = "gitlab" },
		"empty subject":      func(identity map[string]any) { identity["subject"] = "" },
		"bad time":           func(identity map[string]any) { identity["linked_at"] = "yesterday" },
		"non-string subject": func(identity map[string]any) { identity["subject"] = 12 },
	} {
		var copied map[string]any
		_ = json.Unmarshal(data, &copied)
		change(copied["accounts"].([]any)[0].(map[string]any)["identities"].([]any)[0].(map[string]any))
		writeAccountFile(t, path, copied)
		if err := OpenAccountStore(path, "admin", nil).Check(); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	var duplicate map[string]any
	_ = json.Unmarshal(data, &duplicate)
	accounts := duplicate["accounts"].([]any)
	accounts[1].(map[string]any)["identities"] = accounts[0].(map[string]any)["identities"]
	writeAccountFile(t, path, duplicate)
	if err := OpenAccountStore(path, "admin", nil).Check(); err == nil {
		t.Fatal("one identity on two accounts was accepted")
	}
	var operatorWithoutPassword map[string]any
	_ = json.Unmarshal(data, &operatorWithoutPassword)
	operatorWithoutPassword["accounts"].([]any)[0].(map[string]any)["no_password"] = true
	writeAccountFile(t, path, operatorWithoutPassword)
	if err := OpenAccountStore(path, "admin", nil).Check(); err == nil {
		t.Fatal("an operator without a password was accepted")
	}
}

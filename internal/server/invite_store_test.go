package restserver

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const inviteePassword = "a-password-of-my-own"

// createInvite has the operator "owner" create an invite and returns it with its token.
func createInvite(t *testing.T, store *AccountStore, name string, days int) (Invite, string) {
	t.Helper()
	invite, token, err := store.CreateInvite(name, "owner", days)
	if err != nil {
		t.Fatal(err)
	}
	return invite, token
}

func TestInviteTokenIsRandomAndStoredOnlyAsHash(t *testing.T) {
	store, path := newAccountStore(t, nil)
	invite, token := createInvite(t, store, "Dana Lee", 7)
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 16 {
		t.Fatalf("token %q does not carry at least 128 random bits", token)
	}
	_, second := createInvite(t, store, "", 7)
	if second == token {
		t.Fatal("two invites share a token")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), token) {
		t.Fatal("invite token stored in readable form")
	}
	sum := sha256.Sum256([]byte(token))
	if !strings.Contains(string(data), hex.EncodeToString(sum[:])) {
		t.Fatal("account file does not hold the token's hash")
	}
	if invite.Name != "Dana Lee" || invite.CreatedBy != "owner" || invite.ID == "" || strings.Contains(invite.ID, token) {
		t.Fatalf("invite = %+v", invite)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("account file mode: %v %v", info, err)
	}
}

func TestInvitesSurviveReloadAndExpireOnTheirDay(t *testing.T) {
	store, path := newAccountStore(t, nil)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	store.clock = func() time.Time { return now }
	invite, token := createInvite(t, store, "Dana Lee", 3)
	if want := now.Add(3 * 24 * time.Hour); !invite.ExpiresAt.Equal(want) {
		t.Fatalf("expires at %v, want %v", invite.ExpiresAt, want)
	}
	reopened := OpenAccountStore(path, "admin", nil)
	reopened.clock = func() time.Time { return now.Add(time.Hour) }
	pending := reopened.PendingInvites("owner", true)
	if len(pending) != 1 || pending[0].ID != invite.ID || pending[0].Name != "Dana Lee" || !pending[0].ExpiresAt.Equal(invite.ExpiresAt) {
		t.Fatalf("pending after reload = %+v", pending)
	}
	reopened.clock = func() time.Time { return invite.ExpiresAt }
	if got := reopened.PendingInvites("owner", true); len(got) != 0 {
		t.Fatalf("expired invite still pending: %+v", got)
	}
	if _, err := reopened.AcceptInvite(token, nil, "dana", inviteePassword); accountCode(err) != "invite_invalid" {
		t.Fatalf("expired invite accepted: %v", err)
	}
}

func TestInviteExpiryAndNameAreChecked(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	for _, days := range []int{0, -1, 15} {
		if _, _, err := store.CreateInvite("", "owner", days); accountCode(err) != "invalid_expiry" {
			t.Fatalf("%d days: %v", days, err)
		}
	}
	for _, days := range []int{1, 14} {
		if _, _, err := store.CreateInvite("", "owner", days); err != nil {
			t.Fatalf("%d days: %v", days, err)
		}
	}
	for _, name := range []string{strings.Repeat("n", 81), "bad\nname"} {
		if _, _, err := store.CreateInvite(name, "owner", 7); accountCode(err) != "invalid_name" {
			t.Fatalf("name %q: %v", name, err)
		}
	}
}

func TestAcceptingAnInviteCreatesASignedInTeammateOnce(t *testing.T) {
	store, path := newAccountStore(t, nil)
	_, token := createInvite(t, store, "Dana Lee", 7)
	account, err := store.AcceptInvite(token, nil, "dana", inviteePassword)
	if err != nil {
		t.Fatal(err)
	}
	if account.Username != "dana" || account.Principal != (Principal{ID: "tm-dana", Role: "submitter"}) || !store.CredentialCurrent("dana", account.Credential()) {
		t.Fatalf("account = %+v", account)
	}
	if store.MustChange("dana") {
		t.Fatal("a teammate who chose their own password must not change it again")
	}
	if _, ok := store.Authenticate("dana", inviteePassword); !ok {
		t.Fatal("teammate cannot sign in with the chosen password")
	}
	teammates := store.Teammates()
	if len(teammates) != 1 || teammates[0].Name != "Dana Lee" {
		t.Fatalf("teammates = %+v", teammates)
	}
	if got := store.PendingInvites("owner", true); len(got) != 0 {
		t.Fatalf("used invite still pending: %+v", got)
	}
	if _, err := store.AcceptInvite(token, nil, "dana2", inviteePassword); accountCode(err) != "invite_invalid" {
		t.Fatalf("second accept: %v", err)
	}
	reopened := OpenAccountStore(path, "admin", nil)
	if _, err := reopened.AcceptInvite(token, nil, "dana3", inviteePassword); accountCode(err) != "invite_invalid" {
		t.Fatalf("accept after reload: %v", err)
	}
	if _, ok := reopened.Authenticate("dana", inviteePassword); !ok {
		t.Fatal("teammate not persisted")
	}
}

func TestInviteWithoutNameUsesTheUsername(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	_, token := createInvite(t, store, "", 7)
	if _, err := store.AcceptInvite(token, nil, "riley", inviteePassword); err != nil {
		t.Fatal(err)
	}
	if got := store.Teammates(); len(got) != 1 || got[0].Name != "riley" {
		t.Fatalf("teammates = %+v", got)
	}
}

// inviteJoins are the two ways to join: with a password, or through a sign-in provider.
var inviteJoins = map[string]func(store *AccountStore, token string, name *string) error{
	"password": func(store *AccountStore, token string, name *string) error {
		_, err := store.AcceptInvite(token, name, "dana", inviteePassword)
		return err
	},
	"provider": func(store *AccountStore, token string, name *string) error {
		_, err := store.AcceptInviteWithIdentity(token, name, "dana", danaGoogle)
		return err
	},
}

func TestTheInvitedPersonChoosesTheirName(t *testing.T) {
	chosen, longest := "  Dana Q. Lee ", strings.Repeat("é", 80)
	cases := map[string]struct {
		invite string
		name   *string
		want   string
	}{
		"chosen over the invite's name": {"Dana Lee", &chosen, "Dana Q. Lee"},
		"chosen without an invite name": {"", &chosen, "Dana Q. Lee"},
		"80 characters":                 {"", &longest, longest},
		"missing with an invite name":   {"Dana Lee", nil, "Dana Lee"},
		"missing without one":           {"", nil, "dana"},
	}
	for route, join := range inviteJoins {
		for name, c := range cases {
			t.Run(route+" "+name, func(t *testing.T) {
				store, path := newAccountStore(t, nil)
				_, token := createInvite(t, store, c.invite, 7)
				if err := join(store, token, c.name); err != nil {
					t.Fatal(err)
				}
				// A fresh read of the file shows the name was saved with the account.
				if got := OpenAccountStore(path, "admin", nil).Teammates(); len(got) != 1 || got[0].Name != c.want {
					t.Fatalf("teammates = %+v, want the name %q", got, c.want)
				}
			})
		}
	}
}

func TestAnInvalidChosenNameKeepsTheInvite(t *testing.T) {
	for route, join := range inviteJoins {
		t.Run(route, func(t *testing.T) {
			store, _ := newAccountStore(t, nil)
			_, token := createInvite(t, store, "Dana Lee", 7)
			for _, name := range []string{"", "   ", strings.Repeat("n", 81), "bad\nname"} {
				if err := join(store, token, &name); accountCode(err) != "invalid_name" {
					t.Fatalf("name %q: %v", name, err)
				}
				if err := store.CheckInviteChoices(token, &name, "dana"); accountCode(err) != "invalid_name" {
					t.Fatalf("check of name %q: %v", name, err)
				}
			}
			if len(store.PendingInvites("owner", true)) != 1 || len(store.Teammates()) != 0 {
				t.Fatal("a refused name changed the accounts")
			}
			if err := join(store, token, nil); err != nil {
				t.Fatalf("join after refusals: %v", err)
			}
		})
	}
}

func TestUnusableInvitesAllGetTheSameRefusal(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	store.clock = func() time.Time { return now }
	_, expired := createInvite(t, store, "", 1)
	_, used := createInvite(t, store, "", 7)
	if _, err := store.AcceptInvite(used, nil, "first", inviteePassword); err != nil {
		t.Fatal(err)
	}
	revokedInvite, revoked := createInvite(t, store, "", 7)
	if err := store.RevokeInvite(revokedInvite.ID, "owner", true); err != nil {
		t.Fatal(err)
	}
	store.clock = func() time.Time { return now.Add(25 * time.Hour) }
	unknown := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	var messages []string
	for name, token := range map[string]string{"expired": expired, "used": used, "revoked": revoked, "unknown": unknown, "empty": "", "oversized": strings.Repeat("a", 5000)} {
		_, err := store.AcceptInvite(token, nil, "second", inviteePassword)
		if accountCode(err) != "invite_invalid" {
			t.Fatalf("%s invite: %v", name, err)
		}
		messages = append(messages, err.Error())
		if _, err := store.CheckInvite(token); accountCode(err) != "invite_invalid" {
			t.Fatalf("%s invite check: %v", name, err)
		}
	}
	for _, message := range messages[1:] {
		if message != messages[0] {
			t.Fatalf("refusals differ: %q and %q", messages[0], message)
		}
	}
	if got := store.Teammates(); len(got) != 1 {
		t.Fatalf("teammates = %+v", got)
	}
}

func TestRefusedChoicesKeepTheInvite(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	if _, _, err := store.AddTeammate("Taken", "taken"); err != nil {
		t.Fatal(err)
	}
	_, token := createInvite(t, store, "", 7)
	cases := []struct{ username, password, code string }{
		{"bad name", inviteePassword, "invalid_username"},
		{"", inviteePassword, "invalid_username"},
		{"dana", "too-short", "invalid_password"},
		{"dana", strings.Repeat("p", 1025), "invalid_password"},
		{"owner", inviteePassword, "username_taken"},
		{"taken", inviteePassword, "username_taken"},
	}
	for _, c := range cases {
		if _, err := store.AcceptInvite(token, nil, c.username, c.password); accountCode(err) != c.code {
			t.Fatalf("accept %q: %v, want %s", c.username, err, c.code)
		}
	}
	if got := store.PendingInvites("owner", true); len(got) != 1 {
		t.Fatalf("refused choices used the invite: %+v", got)
	}
	if _, err := store.AcceptInvite(token, nil, "dana", strings.Repeat("p", 1024)); err != nil {
		t.Fatalf("accept after refusals: %v", err)
	}
}

func TestConfiguredPrincipalUsernameIsTaken(t *testing.T) {
	store, _ := newAccountStore(t, []PrincipalConfig{{ID: "tm-ci", Role: "submitter", Enabled: true}})
	_, token := createInvite(t, store, "", 7)
	if _, err := store.AcceptInvite(token, nil, "ci", inviteePassword); accountCode(err) != "username_taken" {
		t.Fatalf("configured principal reused: %v", err)
	}
}

func TestConcurrentAcceptsCreateOneAccount(t *testing.T) {
	store, path := newAccountStore(t, nil)
	_, token := createInvite(t, store, "", 7)
	const attempts = 6
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.AcceptInvite(token, nil, fmt.Sprintf("person%d", i), inviteePassword)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case accountCode(err) != "invite_invalid":
			t.Fatalf("unexpected refusal: %v", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("%d accepts succeeded", accepted)
	}
	if got := OpenAccountStore(path, "admin", nil).Teammates(); len(got) != 1 {
		t.Fatalf("teammates on disk: %+v", got)
	}
}

func TestRevokeRemovesAPendingInvite(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	invite, _ := createInvite(t, store, "", 7)
	kept, _ := createInvite(t, store, "Kept", 7)
	if err := store.RevokeInvite(invite.ID, "owner", true); err != nil {
		t.Fatal(err)
	}
	if got := store.PendingInvites("owner", true); len(got) != 1 || got[0].ID != kept.ID {
		t.Fatalf("pending after revoke = %+v", got)
	}
	if err := store.RevokeInvite("0000000000000000", "owner", true); accountCode(err) != "not_found" {
		t.Fatalf("revoke unknown: %v", err)
	}
}

func TestPendingInvitesAreCapped(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	for range maxPendingInvites {
		createInvite(t, store, "", 7)
	}
	_, _, err := store.CreateInvite("", "owner", 7)
	if accountCode(err) != "invite_limit" || !strings.Contains(err.Error(), "50 invites waiting") {
		t.Fatalf("invite over the pending limit: %v", err)
	}
}

// Used and revoked invites stay stored until their expiry, so creating and
// revoking many invites reaches the stored cap even with few pending. The
// refusal must say what helps: waiting for the old invites to expire.
func TestStoredInvitesAreCappedUntilOldOnesExpire(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	store.clock = func() time.Time { return now }
	for range maxStoredInvites {
		invite, _ := createInvite(t, store, "", 1)
		if err := store.RevokeInvite(invite.ID, "owner", true); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := store.CreateInvite("", "owner", 7)
	if accountCode(err) != "invite_limit" || strings.Contains(err.Error(), "waiting") || !strings.Contains(err.Error(), "expire") {
		t.Fatalf("invite over the stored limit: %v", err)
	}
	if len(store.PendingInvites("owner", true)) != 0 {
		t.Fatal("revoked invites still pending")
	}
	store.clock = func() time.Time { return now.Add(25 * time.Hour) }
	if _, _, err := store.CreateInvite("", "owner", 7); err != nil {
		t.Fatalf("invite after the old ones expired: %v", err)
	}
}

func TestFinishedInvitesAreDroppedAfterTheirExpiry(t *testing.T) {
	store, path := newAccountStore(t, nil)
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	store.clock = func() time.Time { return now }
	_, used := createInvite(t, store, "", 1)
	if _, err := store.AcceptInvite(used, nil, "dana", inviteePassword); err != nil {
		t.Fatal(err)
	}
	store.clock = func() time.Time { return now.Add(48 * time.Hour) }
	createInvite(t, store, "", 7)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), `"token_hash"`); got != 1 {
		t.Fatalf("file keeps %d invites, want only the live one", got)
	}
}

func TestStrictPasswordFileRefusesInvites(t *testing.T) {
	store, path := newAccountStore(t, []PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}})
	createInvite(t, store, "", 7)
	if _, err := LoadPasswordAccounts(path, []PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}}, "admin"); err == nil {
		t.Fatal("strict password file accepted invites")
	}
}

func TestMalformedInvitesMakeTheFileInvalid(t *testing.T) {
	operator := passwordRecord(t, "owner", "admin", operatorPassword)
	good := map[string]any{"id": "0123456789abcdef", "token_hash": strings.Repeat("ab", 32), "created_by": "owner", "created_at": "2026-12-14T09:00:00Z", "expires_at": "2026-12-21T09:00:00Z"}
	with := func(key string, value any) map[string]any {
		out := map[string]any{}
		for k, v := range good {
			out[k] = v
		}
		if value == nil {
			delete(out, key)
		} else {
			out[key] = value
		}
		return out
	}
	cases := map[string]map[string]any{
		"version 1":       {"version": 1, "accounts": []any{operator}, "invites": []any{good}},
		"short hash":      {"version": 2, "accounts": []any{operator}, "invites": []any{with("token_hash", "abcd")}},
		"bad expiry":      {"version": 2, "accounts": []any{operator}, "invites": []any{with("expires_at", "soon")}},
		"missing creator": {"version": 2, "accounts": []any{operator}, "invites": []any{with("created_by", nil)}},
		"unknown field":   {"version": 2, "accounts": []any{operator}, "invites": []any{with("token", "plain")}},
		"used by alone":   {"version": 2, "accounts": []any{operator}, "invites": []any{with("used_by", "dana")}},
		"duplicate id":    {"version": 2, "accounts": []any{operator}, "invites": []any{good, with("token_hash", strings.Repeat("cd", 32))}},
	}
	for name, doc := range cases {
		store, path := newAccountStore(t, nil)
		writeAccountFile(t, path, doc)
		if err := store.Check(); err == nil {
			t.Errorf("%s: file accepted", name)
		}
	}
	store, path := newAccountStore(t, nil)
	writeAccountFile(t, path, map[string]any{"version": 2, "accounts": []any{with2(operator)}, "invites": []any{good}})
	if err := store.Check(); err != nil {
		t.Fatalf("valid invite refused: %v", err)
	}
}

// with2 gives a version 1 account record the fields version 2 requires.
func with2(record map[string]string) map[string]any {
	out := map[string]any{"role": "operator", "enabled": true}
	for k, v := range record {
		out[k] = v
	}
	return out
}

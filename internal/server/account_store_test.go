package restserver

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const operatorPassword = "operator-password-long"

// passwordRecord is an account entry with a fixed test salt, as the file stores it.
func passwordRecord(t *testing.T, username, principalID, password string) map[string]string {
	t.Helper()
	salt := []byte("0123456789abcdef")
	hash, err := pbkdf2.Key(sha256.New, password, salt, PasswordIterations, 32)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"username": username, "principal_id": principalID, "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}
}

func writeAccountFile(t *testing.T, path string, doc any) {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

// newAccountStore writes a version 1 operator file, as first-run setup does, and opens a store on it.
func newAccountStore(t *testing.T, principals []PrincipalConfig) (*AccountStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "web-passwords.json")
	writeAccountFile(t, path, map[string]any{"version": 1, "accounts": []map[string]string{passwordRecord(t, "owner", "admin", operatorPassword)}})
	return OpenAccountStore(path, "admin", principals), path
}

func accountCode(err error) string {
	var accountErr *AccountError
	if errors.As(err, &accountErr) {
		return accountErr.Code
	}
	return ""
}

func TestVersionOneSetupFileLoadsAsOperator(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	if !store.Ready() {
		t.Fatal("version 1 setup file did not load")
	}
	account, ok := store.Authenticate("owner", operatorPassword)
	if !ok || account.Principal != (Principal{ID: "admin", Role: "operator"}) || account.Username != "owner" {
		t.Fatalf("operator sign-in: %+v %v", account, ok)
	}
	if store.MustChange("owner") {
		t.Fatal("operator must change password")
	}
}

func TestStrictPasswordFileStaysVersionOneAndConfiguredOnly(t *testing.T) {
	dir := t.TempDir()
	principals := []PrincipalConfig{{ID: "alice", Role: "submitter", Enabled: true}}
	cases := map[string]map[string]any{
		"unconfigured principal": {"version": 1, "accounts": []map[string]string{passwordRecord(t, "ghost", "ghost", operatorPassword)}},
		"version 2":              {"version": 2, "accounts": []map[string]string{passwordRecord(t, "alice", "alice", operatorPassword)}},
		"teammate fields":        {"version": 1, "accounts": []map[string]any{{"username": "alice", "principal_id": "alice", "salt": passwordRecord(t, "alice", "alice", operatorPassword)["salt"], "password_hash": passwordRecord(t, "alice", "alice", operatorPassword)["password_hash"], "role": "submitter"}}},
	}
	for name, doc := range cases {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		writeAccountFile(t, path, doc)
		if _, err := LoadPasswordAccounts(path, principals, "admin"); err == nil {
			t.Errorf("%s: strict loader accepted the file", name)
		}
	}
	path := filepath.Join(dir, "configured.json")
	writeAccountFile(t, path, map[string]any{"version": 1, "accounts": []map[string]string{passwordRecord(t, "alice", "alice", operatorPassword)}})
	if _, err := LoadPasswordAccounts(path, principals, "admin"); err != nil {
		t.Fatalf("strict loader rejected a configured submitter: %v", err)
	}
}

func TestSetupStoreRejectsVersionOneTeammateFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web-passwords.json")
	record := passwordRecord(t, "dana", "tm-dana", operatorPassword)
	record["role"] = "submitter"
	writeAccountFile(t, path, map[string]any{"version": 1, "accounts": []map[string]string{record}})
	if err := OpenAccountStore(path, "admin", nil).Check(); err == nil {
		t.Fatal("version 1 file with teammate fields loaded")
	}
}

func TestAddTeammateReturnsStartingPasswordOnceAndStoresHashOnly(t *testing.T) {
	store, path := newAccountStore(t, nil)
	teammate, password, err := store.AddTeammate("  Dana Lee ", "dana")
	if err != nil {
		t.Fatal(err)
	}
	if len(password) < 20 || strings.ContainsAny(password, "0O1lIio") {
		t.Fatalf("starting password %q is too short or ambiguous", password)
	}
	if teammate.PrincipalID != "tm-dana" || teammate.Name != "Dana Lee" || !teammate.Enabled || !teammate.MustChangePassword {
		t.Fatalf("teammate = %+v", teammate)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), password) {
		t.Fatal("starting password stored in the account file")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("account file mode %v", info.Mode().Perm())
	}
	account, ok := store.Authenticate("dana", password)
	if !ok || account.Principal != (Principal{ID: "tm-dana", Role: "submitter"}) {
		t.Fatalf("teammate sign-in: %+v %v", account, ok)
	}
	if !store.MustChange("dana") {
		t.Fatal("starting password does not require a change")
	}
	reopened := OpenAccountStore(path, "admin", nil)
	if _, ok := reopened.Authenticate("dana", password); !ok {
		t.Fatal("teammate not persisted")
	}
	if got := reopened.Teammates(); len(got) != 1 || got[0].Username != "dana" {
		t.Fatalf("teammates after reload = %+v", got)
	}
}

func TestChangePasswordClearsMustChangeAndChecksCurrentPassword(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	_, password, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	const next = "a-brand-new-password"
	for _, tc := range []struct {
		current, next, code string
	}{
		{"not-the-password", next, "wrong_password"},
		{password, password, "same_password"},
		{password, "short", "invalid_password"},
	} {
		if code := accountCode(changePassword(store, "dana", tc.current, tc.next)); code != tc.code {
			t.Fatalf("ChangePassword(%q) code %q, want %q", tc.next, code, tc.code)
		}
	}
	if !store.MustChange("dana") {
		t.Fatal("refused change cleared the flag")
	}
	if err := changePassword(store, "dana", password, next); err != nil {
		t.Fatal(err)
	}
	if store.MustChange("dana") {
		t.Fatal("flag not cleared after change")
	}
	if _, ok := store.Authenticate("dana", password); ok {
		t.Fatal("starting password still works after change")
	}
	if _, ok := store.Authenticate("dana", next); !ok {
		t.Fatal("new password does not work")
	}
}

func TestRemoveDisablesAndKeepsReservedRecord(t *testing.T) {
	store, path := newAccountStore(t, nil)
	_, password, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	removed, _, err := store.RemoveTeammate("dana")
	if err != nil || removed.Enabled {
		t.Fatalf("RemoveTeammate = %+v, %v", removed, err)
	}
	if _, ok := store.Authenticate("dana", password); ok {
		t.Fatal("removed teammate signed in")
	}
	if code := accountCode(func() error { _, _, err := store.AddTeammate("Dana again", "dana"); return err }()); code != "username_taken" {
		t.Fatalf("reusing a removed username: %q", code)
	}
	if code := accountCode(func() error { _, _, err := store.ResetTeammate("dana"); return err }()); code != "removed" {
		t.Fatalf("resetting a removed teammate: %q", code)
	}
	if _, _, err := store.RemoveTeammate("dana"); err != nil {
		t.Fatalf("second removal: %v", err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `"principal_id":"tm-dana"`) {
		t.Fatal("removed teammate record was deleted")
	}
}

func TestResetIssuesNewStartingPasswordAndRequiresChange(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	_, password, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	if err := changePassword(store, "dana", password, "a-brand-new-password"); err != nil {
		t.Fatal(err)
	}
	_, reset, err := store.ResetTeammate("dana")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Authenticate("dana", "a-brand-new-password"); ok {
		t.Fatal("password before reset still works")
	}
	if _, ok := store.Authenticate("dana", reset); !ok || !store.MustChange("dana") {
		t.Fatal("reset password does not require a change")
	}
}

func TestPrincipalIsOnlyAnAccountInUse(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	want := func(when string, found bool) {
		t.Helper()
		if got, ok := store.Principal("dana"); ok != found || found && (got.ID != "tm-dana" || got.Role != "submitter") {
			t.Errorf("%s: %v %v, want an account in use: %v", when, got, ok, found)
		}
	}
	want("unknown", false)
	_, password, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	want("with a starting password", false)
	if err := changePassword(store, "dana", password, "a-brand-new-password"); err != nil {
		t.Fatal(err)
	}
	want("in use", true)
	if _, _, err := store.ResetTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	want("after a reset", false)
	if _, _, err := store.RemoveTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	want("removed", false)
}

func TestSetTeammateNameChangesOnlyAnEnabledTeammate(t *testing.T) {
	store, path := newAccountStore(t, nil)
	if _, _, err := store.AddTeammate("Dana", "dana"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTeammateName("dana", "Dana Diaz"); err != nil {
		t.Fatal(err)
	}
	for username, code := range map[string]string{"owner": "not_teammate", "nobody": "not_found"} {
		if err := store.SetTeammateName(username, "Eve"); accountCode(err) != code {
			t.Fatalf("%s: %v", username, err)
		}
	}
	if _, _, err := store.RemoveTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTeammateName("dana", "Eve"); accountCode(err) != "removed" {
		t.Fatalf("removed teammate: %v", err)
	}
	if got := OpenAccountStore(path, "admin", nil).Teammates(); len(got) != 1 || got[0].Name != "Dana Diaz" {
		t.Fatalf("saved teammates: %+v", got)
	}
}

func TestDuplicateAndReservedUsernamesRefused(t *testing.T) {
	store, _ := newAccountStore(t, []PrincipalConfig{{ID: "tm-ops", Role: "submitter", Enabled: true}})
	if code := accountCode(func() error { _, _, err := store.AddTeammate("Owner", "owner"); return err }()); code != "username_taken" {
		t.Fatalf("operator username: %q", code)
	}
	if code := accountCode(func() error { _, _, err := store.AddTeammate("Ops", "ops"); return err }()); code != "username_taken" {
		t.Fatalf("username whose principal ID is configured: %q", code)
	}
	if _, _, err := store.AddTeammate("Dana", "dana"); err != nil {
		t.Fatal(err)
	}
	if code := accountCode(func() error { _, _, err := store.AddTeammate("Dana two", "dana"); return err }()); code != "username_taken" {
		t.Fatalf("duplicate teammate: %q", code)
	}
}

func TestTeammateInputIsValidated(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	for _, tc := range []struct{ name, username, code string }{
		{"   ", "x-user", "invalid_name"},
		{strings.Repeat("n", 81), "x-user", "invalid_name"},
		{"Dana", "bad name", "invalid_username"},
		{"Dana", strings.Repeat("u", 65), "invalid_username"},
	} {
		if _, _, err := store.AddTeammate(tc.name, tc.username); accountCode(err) != tc.code {
			t.Errorf("AddTeammate(%q, %q) code %q, want %q", tc.name, tc.username, accountCode(err), tc.code)
		}
	}
}

func TestAccountLimitCountsRemovedTeammates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web-passwords.json")
	accounts := []map[string]any{}
	for i := 0; i < MaxWebAccounts; i++ {
		record := passwordRecord(t, "owner", "admin", operatorPassword)
		if i > 0 {
			username := fmt.Sprintf("user-%03d", i)
			record = passwordRecord(t, username, "tm-"+username, operatorPassword)
		}
		entry := map[string]any{"username": record["username"], "principal_id": record["principal_id"], "salt": record["salt"], "password_hash": record["password_hash"], "role": "submitter", "enabled": false, "display_name": "Removed"}
		if i == 0 {
			entry["role"], entry["enabled"] = "operator", true
		}
		accounts = append(accounts, entry)
	}
	writeAccountFile(t, path, map[string]any{"version": 2, "accounts": accounts})
	store := OpenAccountStore(path, "admin", nil)
	if err := store.Check(); err != nil {
		t.Fatal(err)
	}
	if code := accountCode(func() error { _, _, err := store.AddTeammate("Dana", "dana"); return err }()); code != "account_limit" {
		t.Fatalf("account limit code %q", code)
	}
}

func TestConcurrentAddsAreSerialized(t *testing.T) {
	store, path := newAccountStore(t, nil)
	const adds = 6
	var wg sync.WaitGroup
	errs := make(chan error, adds)
	for i := 0; i < adds; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := store.AddTeammate(fmt.Sprintf("Person %d", i), fmt.Sprintf("person%d", i))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := store.Teammates(); len(got) != adds {
		t.Fatalf("teammates after concurrent adds: %d", len(got))
	}
	reopened := OpenAccountStore(path, "admin", nil)
	if err := reopened.Check(); err != nil {
		t.Fatalf("file after concurrent adds is invalid: %v", err)
	}
	if got := reopened.Teammates(); len(got) != adds {
		t.Fatalf("teammates on disk: %d", len(got))
	}
}

func TestSignInRacingAChangeIsRefused(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	_, password, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	account, ok := store.Authenticate("dana", password)
	if !ok || !store.Current(account) {
		t.Fatal("fresh sign-in not current")
	}
	if _, _, err := store.RemoveTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	if store.Current(account) {
		t.Fatal("sign-in checked before a removal is still current")
	}
}

func changePassword(store *AccountStore, username, current, next string) error {
	_, err := store.ChangePassword(username, current, next)
	return err
}

func TestReplaceStartingPasswordNeedsTheSameStartingPassword(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	_, starting, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	account, _ := store.Authenticate("dana", starting)
	const next = "a-brand-new-password"
	for _, tc := range []struct{ credential, next, code string }{
		{account.Credential(), "short", "invalid_password"},
		{account.Credential(), starting, "same_password"},
		{"another credential", next, "changed_elsewhere"},
	} {
		if _, err := store.ReplaceStartingPassword("dana", tc.credential, tc.next); accountCode(err) != tc.code {
			t.Fatalf("new password %q: %v, want %s", tc.next, err, tc.code)
		}
	}
	credential, err := store.ReplaceStartingPassword("dana", account.Credential(), next)
	if err != nil || !store.CredentialCurrent("dana", credential) || store.MustChange("dana") {
		t.Fatalf("replace: %v", err)
	}
	// Once chosen, a password is never replaced without knowing it.
	if _, err := store.ReplaceStartingPassword("dana", credential, "one more long password"); accountCode(err) != "changed_elsewhere" {
		t.Fatalf("replaced a chosen password: %v", err)
	}
	owner, _ := store.Authenticate("owner", operatorPassword)
	if _, err := store.ReplaceStartingPassword("owner", owner.Credential(), next); accountCode(err) != "changed_elsewhere" {
		t.Fatalf("replaced the admin's password: %v", err)
	}
}

func TestConfiguredSubmitterSurvivesTeammateChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web-passwords.json")
	const configuredPassword = "configured-password-long"
	writeAccountFile(t, path, map[string]any{"version": 1, "accounts": []map[string]string{
		passwordRecord(t, "owner", "admin", operatorPassword),
		passwordRecord(t, "x", "tm-x", configuredPassword),
	}})
	principals := []PrincipalConfig{{ID: "tm-x", Role: "submitter", Enabled: true}}
	store := OpenAccountStore(path, "admin", principals)
	if !store.Ready() {
		t.Fatal("version 1 file with a configured submitter did not load")
	}
	_, starting, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	reloaded := OpenAccountStore(path, "admin", principals)
	if err := reloaded.Check(); err != nil {
		t.Fatalf("reload after teammate change: %v", err)
	}
	if account, ok := reloaded.Authenticate("x", configuredPassword); !ok || account.Principal != (Principal{ID: "tm-x", Role: "submitter"}) {
		t.Fatalf("configured submitter after reload: %+v %v", account, ok)
	}
	if _, ok := reloaded.Authenticate("owner", operatorPassword); !ok {
		t.Fatal("operator cannot sign in after reload")
	}
	if _, ok := reloaded.Authenticate("dana", starting); !ok {
		t.Fatal("teammate cannot sign in after reload")
	}
	if teammates := reloaded.Teammates(); len(teammates) != 1 || teammates[0].Username != "dana" {
		t.Fatalf("teammates after reload: %+v", teammates)
	}
}

func TestSessionCredentialEndsWithResetOrRemoval(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	_, starting, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	first, ok := store.Authenticate("dana", starting)
	if !ok || !store.CredentialCurrent("dana", first.Credential()) {
		t.Fatal("fresh sign-in credential is not current")
	}
	_, reset, err := store.ResetTeammate("dana")
	if err != nil {
		t.Fatal(err)
	}
	if store.CredentialCurrent("dana", first.Credential()) {
		t.Fatal("reset left the earlier credential current")
	}
	second, ok := store.Authenticate("dana", reset)
	if !ok || !store.CredentialCurrent("dana", second.Credential()) {
		t.Fatal("sign-in after reset is not current")
	}
	if _, _, err := store.RemoveTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	if store.CredentialCurrent("dana", second.Credential()) {
		t.Fatal("removal left the credential current")
	}
}

func TestFailedWriteChangesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	store, path := newAccountStore(t, nil)
	_, starting, err := store.AddTeammate("Dana", "dana")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	teammatesBefore := fmt.Sprint(store.Teammates())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := store.SetEmail("dana", "a@b"); accountCode(err) != "unavailable" {
		t.Fatal("email write not refused")
	}
	if _, err := store.SetTeammateEnabled("dana", false); accountCode(err) != "unavailable" {
		t.Fatal("disable not refused")
	}
	if _, _, err := store.AddTeammate("Eve", "eve"); accountCode(err) != "unavailable" {
		t.Fatalf("add in read-only directory: %v", err)
	}
	if _, _, err := store.ResetTeammate("dana"); accountCode(err) != "unavailable" {
		t.Fatalf("reset in read-only directory: %v", err)
	}
	if err := store.SetTeammateName("dana", "Dana Diaz"); accountCode(err) != "unavailable" {
		t.Fatalf("name change in read-only directory: %v", err)
	}
	if _, _, err := store.RemoveTeammate("dana"); accountCode(err) != "unavailable" {
		t.Fatalf("remove in read-only directory: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("failed write changed the account file")
	}
	if fmt.Sprint(store.Teammates()) != teammatesBefore {
		t.Fatalf("failed write changed the loaded state: %v", store.Teammates())
	}
	if _, ok := store.Authenticate("dana", starting); !ok {
		t.Fatal("teammate can no longer sign in after failed writes")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "web-passwords.json" {
		t.Fatalf("leftover files after failed writes: %v", entries)
	}
}

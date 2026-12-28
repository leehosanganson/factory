package restserver

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var twoStepTestKey = [32]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}

const danaPassword = "dana chose this long password"

// twoStepStore is a store with the operator "owner" and the teammate "dana", a
// server key, and a clock the test moves.
func twoStepStore(t *testing.T) (*AccountStore, string, *time.Time) {
	t.Helper()
	store, path := newAccountStore(t, nil)
	_, starting, err := store.AddTeammate("Dana Lee", "dana")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ChangePassword("dana", starting, danaPassword); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	store.clock = func() time.Time { return now }
	if err := store.UseTwoStepKey(twoStepTestKey); err != nil {
		t.Fatal(err)
	}
	return store, path, &now
}

// codeAt is the authenticator app's code for secret at now.
func codeAt(secret []byte, now time.Time) string {
	return hotp(secret, totpStepAt(now), totpDigits)
}

// enableTwoStep turns on two-step sign-in for username and returns the secret and recovery codes.
func enableTwoStep(t *testing.T, store *AccountStore, username, password string, now time.Time) ([]byte, []string) {
	t.Helper()
	enrollment, err := store.StartTwoStep(username)
	if err != nil {
		t.Fatal(err)
	}
	_, codes, err := store.EnableTwoStep(username, password, enrollment.Secret, codeAt(enrollment.Secret, now))
	if err != nil {
		t.Fatal(err)
	}
	return enrollment.Secret, codes
}

func authenticate(t *testing.T, store *AccountStore, username, password string) Account {
	t.Helper()
	account, ok := store.Authenticate(username, password)
	if !ok {
		t.Fatalf("%s could not sign in with the password", username)
	}
	return account
}

func TestEnablingTwoStepNeedsACodeFromTheNewSecret(t *testing.T) {
	store, _, now := twoStepStore(t)
	enrollment, err := store.StartTwoStep("owner")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enrollment.URI, "otpauth://totp/Factory:owner?") || !strings.Contains(enrollment.URI, "secret="+enrollment.Text) {
		t.Fatalf("enrollment link %q", enrollment.URI)
	}
	if store.TwoStep("owner").Enabled {
		t.Fatal("starting enrollment turned two-step sign-in on")
	}
	other := make([]byte, totpSecretBytes)
	if _, _, err := store.EnableTwoStep("owner", "not the password at all", enrollment.Secret, codeAt(enrollment.Secret, *now)); accountCode(err) != "wrong_password" {
		t.Fatalf("a right code with a wrong password: %v", err)
	}
	if _, _, err := store.EnableTwoStep("owner", operatorPassword, enrollment.Secret, codeAt(other, *now)); accountCode(err) != "wrong_code" {
		t.Fatalf("a code from another secret: %v", err)
	}
	if authenticate(t, store, "owner", operatorPassword).NeedsSecondStep() {
		t.Fatal("a refused code turned two-step sign-in on")
	}
	_, codes, err := store.EnableTwoStep("owner", operatorPassword, enrollment.Secret, codeAt(enrollment.Secret, *now))
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("%d recovery codes", len(codes))
	}
	for _, code := range codes {
		if len(normalizeRecoveryCode(code)) < 10 {
			t.Fatalf("recovery code %q is too short", code)
		}
	}
	if state := store.TwoStep("owner"); !state.Enabled || state.RecoveryCodesLeft != RecoveryCodeCount {
		t.Fatalf("state after enabling: %+v", state)
	}
	if !authenticate(t, store, "owner", operatorPassword).NeedsSecondStep() {
		t.Fatal("the password alone still signs in")
	}
	if _, err := store.StartTwoStep("owner"); accountCode(err) != "two_step_on" {
		t.Fatalf("enrolling twice: %v", err)
	}
}

func TestSignInCodeWorksOnceAndRecoveryCodesAreSingleUse(t *testing.T) {
	store, _, now := twoStepStore(t)
	secret, recovery := enableTwoStep(t, store, "dana", danaPassword, *now)
	*now = now.Add(30 * time.Second)
	account := authenticate(t, store, "dana", danaPassword)
	code := codeAt(secret, *now)
	signedIn, usedRecovery, err := store.CompleteSignIn(account, code)
	if err != nil || usedRecovery || signedIn.Username != "dana" || signedIn.Principal.ID != "tm-dana" || !store.Current(signedIn) {
		t.Fatalf("sign-in with the current code: %+v %v %v", signedIn, usedRecovery, err)
	}
	again := authenticate(t, store, "dana", danaPassword)
	if _, _, err := store.CompleteSignIn(again, code); accountCode(err) != "wrong_code" {
		t.Fatalf("a code was accepted twice: %v", err)
	}
	if _, _, err := store.CompleteSignIn(again, "000000"); accountCode(err) != "wrong_code" {
		t.Fatalf("a wrong code: %v", err)
	}
	// A recovery code may be typed in capitals and without its dashes.
	typed := strings.ToUpper(strings.ReplaceAll(recovery[3], "-", ""))
	if _, usedRecovery, err := store.CompleteSignIn(again, typed); err != nil || !usedRecovery {
		t.Fatalf("recovery code: %v %v", usedRecovery, err)
	}
	if left := store.TwoStep("dana").RecoveryCodesLeft; left != RecoveryCodeCount-1 {
		t.Fatalf("%d recovery codes left", left)
	}
	third := authenticate(t, store, "dana", danaPassword)
	if _, _, err := store.CompleteSignIn(third, recovery[3]); accountCode(err) != "wrong_code" {
		t.Fatalf("a recovery code was accepted twice: %v", err)
	}
	if _, _, err := store.CompleteSignIn(third, recovery[4]); err != nil {
		t.Fatalf("another recovery code: %v", err)
	}
}

func TestTeamSecondStepRechecksCurrentGroup(t *testing.T) {
	store, _, now := twoStepStore(t)
	_, codes := enableTwoStep(t, store, "dana", danaPassword, *now)
	account := authenticate(t, store, "dana", danaPassword)
	id := Identity{Provider: "oidc", Issuer: "https://team.example", Subject: "1", Groups: []string{"staff", "members"}}
	if err := store.LinkIdentity("dana", account.Credential(), id); err != nil {
		t.Fatal(err)
	}
	pending, ok := store.SignInIdentity(id)
	if !ok || !pending.NeedsSecondStep() {
		t.Fatal("expected second step")
	}
	id.Groups[1] = "admins"
	if err := store.SetSignInPolicy("invited", "admins"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CompleteSignIn(pending, codes[0]); accountCode(err) != "sign_in_expired" {
		t.Fatal("new group requirement did not block sign-in")
	}
	if err := store.SetSignInPolicy("invited", "members"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CompleteSignIn(pending, codes[0]); err != nil {
		t.Fatal(err)
	}
}

func TestSignInIsRefusedWhenTheAccountChangedAfterThePassword(t *testing.T) {
	store, _, now := twoStepStore(t)
	secret, _ := enableTwoStep(t, store, "dana", danaPassword, *now)
	account := authenticate(t, store, "dana", danaPassword)
	if _, _, err := store.ResetTeammate("dana"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(30 * time.Second)
	if _, _, err := store.CompleteSignIn(account, codeAt(secret, *now)); accountCode(err) != "sign_in_expired" {
		t.Fatalf("sign-in after a password reset: %v", err)
	}
}

func TestTwoStepSurvivesAReloadWithoutAPlainSecretOnDisk(t *testing.T) {
	store, path, now := twoStepStore(t)
	secret, recovery := enableTwoStep(t, store, "owner", operatorPassword, *now)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range append([]string{totpSecretText(secret), hex.EncodeToString(secret), string(secret)}, recovery...) {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("the account file holds %q", forbidden)
		}
	}
	if !strings.Contains(string(data), `"totp":{`) {
		t.Fatalf("the account file lacks the two-step record: %s", data)
	}

	reloaded := OpenAccountStore(path, "admin", nil)
	reloaded.clock = store.clock
	if err := reloaded.UseTwoStepKey(twoStepTestKey); err != nil {
		t.Fatal(err)
	}
	if state := reloaded.TwoStep("owner"); !state.Enabled || state.RecoveryCodesLeft != RecoveryCodeCount {
		t.Fatalf("state after reload: %+v", state)
	}
	account := authenticate(t, reloaded, "owner", operatorPassword)
	// The step used to turn two-step sign-in on is remembered, so its code cannot be replayed.
	if _, _, err := reloaded.CompleteSignIn(account, codeAt(secret, *now)); accountCode(err) != "wrong_code" {
		t.Fatalf("the enrolment code was replayed after a reload: %v", err)
	}
	*now = now.Add(30 * time.Second)
	if _, _, err := reloaded.CompleteSignIn(account, codeAt(secret, *now)); err != nil {
		t.Fatalf("the next code after a reload: %v", err)
	}

	// Without the server key the secret cannot be read, but recovery codes still work.
	keyless := OpenAccountStore(path, "admin", nil)
	keyless.clock = store.clock
	*now = now.Add(30 * time.Second)
	account = authenticate(t, keyless, "owner", operatorPassword)
	if _, _, err := keyless.CompleteSignIn(account, codeAt(secret, *now)); accountCode(err) != "wrong_code" {
		t.Fatalf("a code was accepted without the server key: %v", err)
	}
	if _, _, err := keyless.CompleteSignIn(account, recovery[0]); err != nil {
		t.Fatalf("a recovery code without the server key: %v", err)
	}
	if _, err := keyless.StartTwoStep("dana"); accountCode(err) != "two_step_unavailable" {
		t.Fatalf("enrolling without a server key: %v", err)
	}
}

func TestASealedSecretOnlyWorksForItsOwnAccount(t *testing.T) {
	store, path, now := twoStepStore(t)
	secret, _ := enableTwoStep(t, store, "owner", operatorPassword, *now)
	var doc map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	accounts := doc["accounts"].([]any)
	accounts[1].(map[string]any)["totp"] = accounts[0].(map[string]any)["totp"]
	writeAccountFile(t, path, doc)
	moved := OpenAccountStore(path, "admin", nil)
	moved.clock = store.clock
	_ = moved.UseTwoStepKey(twoStepTestKey)
	*now = now.Add(30 * time.Second)
	account := authenticate(t, moved, "dana", danaPassword)
	if _, _, err := moved.CompleteSignIn(account, codeAt(secret, *now)); accountCode(err) != "wrong_code" {
		t.Fatalf("a secret copied to another account made a valid code: %v", err)
	}
}

func TestTurningTwoStepOffNeedsThePasswordAndACode(t *testing.T) {
	store, _, now := twoStepStore(t)
	secret, _ := enableTwoStep(t, store, "owner", operatorPassword, *now)
	*now = now.Add(30 * time.Second)
	if _, err := store.DisableTwoStep("owner", "not the password at all", codeAt(secret, *now)); accountCode(err) != "wrong_password" {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := store.DisableTwoStep("owner", operatorPassword, "123456"); accountCode(err) != "wrong_code" {
		t.Fatalf("wrong code: %v", err)
	}
	if !store.TwoStep("owner").Enabled {
		t.Fatal("a refused request turned two-step sign-in off")
	}
	before := authenticate(t, store, "owner", operatorPassword).Credential()
	credential, err := store.DisableTwoStep("owner", operatorPassword, codeAt(secret, *now))
	if err != nil {
		t.Fatal(err)
	}
	if credential == before || store.TwoStep("owner").Enabled || authenticate(t, store, "owner", operatorPassword).NeedsSecondStep() {
		t.Fatal("two-step sign-in is still on, or the credential did not change")
	}
	// A recovery code also works to turn it off.
	*now = now.Add(time.Minute)
	_, recovery := enableTwoStep(t, store, "owner", operatorPassword, *now)
	if _, err := store.DisableTwoStep("owner", operatorPassword, recovery[0]); err != nil {
		t.Fatalf("turning off with a recovery code: %v", err)
	}
}

func TestNewRecoveryCodesNeedACurrentCodeAndReplaceTheOldOnes(t *testing.T) {
	store, _, now := twoStepStore(t)
	secret, old := enableTwoStep(t, store, "dana", danaPassword, *now)
	if _, err := store.ReplaceRecoveryCodes("dana", old[0]); accountCode(err) != "wrong_code" {
		t.Fatalf("a recovery code made new recovery codes: %v", err)
	}
	*now = now.Add(30 * time.Second)
	fresh, err := store.ReplaceRecoveryCodes("dana", codeAt(secret, *now))
	if err != nil || len(fresh) != RecoveryCodeCount {
		t.Fatalf("new recovery codes: %d %v", len(fresh), err)
	}
	account := authenticate(t, store, "dana", danaPassword)
	if _, _, err := store.CompleteSignIn(account, old[1]); accountCode(err) != "wrong_code" {
		t.Fatalf("an old recovery code still works: %v", err)
	}
	if _, _, err := store.CompleteSignIn(account, fresh[1]); err != nil {
		t.Fatalf("a new recovery code: %v", err)
	}
}

func TestResettingATeammatesTwoStepLetsThePasswordSignIn(t *testing.T) {
	store, _, now := twoStepStore(t)
	enableTwoStep(t, store, "dana", danaPassword, *now)
	if !store.Teammates()[0].TwoStep {
		t.Fatal("the teammate list does not show two-step sign-in")
	}
	if _, err := store.ResetTeammateTwoStep("owner"); accountCode(err) != "not_teammate" {
		t.Fatalf("the operator's two-step was reset as a teammate: %v", err)
	}
	teammate, err := store.ResetTeammateTwoStep("dana")
	if err != nil || teammate.TwoStep {
		t.Fatalf("reset: %+v %v", teammate, err)
	}
	if authenticate(t, store, "dana", danaPassword).NeedsSecondStep() {
		t.Fatal("the teammate still needs a code")
	}
}

func TestStrictAndVersionOneFilesRefuseTwoStep(t *testing.T) {
	store, path, now := twoStepStore(t)
	enableTwoStep(t, store, "owner", operatorPassword, *now)
	var doc map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	owner := doc["accounts"].([]any)[0].(map[string]any)
	strict := filepath.Join(t.TempDir(), "strict.json")
	writeAccountFile(t, strict, map[string]any{"version": 1, "accounts": []any{map[string]any{"username": "owner", "principal_id": "admin", "salt": owner["salt"], "password_hash": owner["password_hash"], "totp": owner["totp"]}}})
	if _, err := LoadPasswordAccounts(strict, []PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}}, "admin"); err == nil {
		t.Fatal("the strict password file accepted two-step sign-in")
	}
	if err := OpenAccountStore(strict, "admin", nil).Check(); err == nil {
		t.Fatal("a version 1 setup file accepted two-step sign-in")
	}
	owner["totp"].(map[string]any)["extra"] = "x"
	writeAccountFile(t, path, doc)
	if err := OpenAccountStore(path, "admin", nil).Check(); err == nil {
		t.Fatal("an unknown two-step field was accepted")
	}
}

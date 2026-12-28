package restserver

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"
)

const (
	// RecoveryCodeCount is how many recovery codes each set holds.
	RecoveryCodeCount = 10
	// recoveryCodeLength is 12 characters from a 31-letter alphabet, about 59 random bits.
	recoveryCodeLength = 12
	// recoveryCodeAlphabet leaves out characters that are easy to misread (0, o, 1, l, i).
	recoveryCodeAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"
	// recoveryCodeIterations is far below the password count: a recovery code is
	// random, so this only has to make an offline search of a stolen file slower.
	recoveryCodeIterations = 10000
	// sealedSecretBytes is a GCM nonce, the sealed 20-byte secret and its tag.
	sealedSecretBytes = 12 + totpSecretBytes + 16
	twoStepIssuer     = "Factory"
)

var totpFieldNames = map[string]bool{"sealed_secret": true, "enabled_at": true, "last_step": true, "recovery_salt": true, "recovery_codes": true}

var (
	errTwoStepUnavailable = &AccountError{Code: "two_step_unavailable", Message: "Two-step sign-in needs a server key that this Factory does not have. Ask whoever set up Factory."}
	errWrongCode          = &AccountError{Code: "wrong_code", Message: "That code didn't work. Enter the current 6-digit code from your authenticator app."}
	errTwoStepOn          = &AccountError{Code: "two_step_on", Message: "Two-step sign-in is already on."}
	errTwoStepOff         = &AccountError{Code: "two_step_off", Message: "Two-step sign-in is off."}
	errWrongPassword      = &AccountError{Code: "wrong_password", Message: "The password is not right."}
	errSecondStepExpired  = &AccountError{Code: "sign_in_expired", Message: "Your sign-in has expired. Enter your password again."}
)

// twoStep is an account's authenticator-app (TOTP) state. The secret is sealed
// with the server's key, so the account file alone cannot make codes. Recovery
// codes are stored only as hashes and are removed as they are used.
type twoStep struct {
	Sealed        []byte
	EnabledAt     string
	LastStep      uint64
	RecoverySalt  []byte
	RecoveryCodes [][]byte
}

type totpJSON struct {
	SealedSecret  string   `json:"sealed_secret"`
	EnabledAt     string   `json:"enabled_at"`
	LastStep      uint64   `json:"last_step"`
	RecoverySalt  string   `json:"recovery_salt"`
	RecoveryCodes []string `json:"recovery_codes"`
}

// TwoStepState is what an account's own settings show about two-step sign-in.
type TwoStepState struct {
	// Available is false when the server has no key to seal secrets with.
	Available         bool
	Enabled           bool
	RecoveryCodesLeft int
}

// TwoStepEnrollment is a new secret that is not yet turned on. The caller keeps
// it until the account confirms a code made from it.
type TwoStepEnrollment struct {
	Secret []byte
	// Text is the secret in base32, for typing into an authenticator app.
	Text string
	// URI is the otpauth:// link that adds the account to an authenticator app.
	URI string
}

// UseTwoStepKey lets accounts turn on two-step sign-in, with secrets sealed
// by key (AES-256-GCM). Without a key, two-step sign-in cannot be turned on,
// and existing secrets cannot be read, so only recovery codes work.
func (s *AccountStore) UseTwoStepKey(key [32]byte) error {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sealer = aead
	return nil
}

// NeedsSecondStep reports whether the sign-in still needs a code from the
// account's authenticator app or a recovery code.
func (a Account) NeedsSecondStep() bool { return a.secondStep }

// TwoStep reports username's two-step sign-in state.
func (s *AccountStore) TwoStep(username string) TwoStepState {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := TwoStepState{Available: s.sealer != nil}
	if s.ensureLoadedLocked() != nil {
		return state
	}
	if index := s.indexLocked(username); index >= 0 && s.accounts[index].TwoStep != nil {
		state.Enabled, state.RecoveryCodesLeft = true, len(s.accounts[index].TwoStep.RecoveryCodes)
	}
	return state
}

// StartTwoStep makes a new secret for username. Nothing is stored until
// EnableTwoStep confirms a code made from it.
func (s *AccountStore) StartTwoStep(username string) (TwoStepEnrollment, error) {
	s.mu.Lock()
	_, err := s.enabledAccountLocked(username)
	if err == nil && s.sealer == nil {
		err = errTwoStepUnavailable
	}
	if err == nil && s.accounts[s.indexLocked(username)].TwoStep != nil {
		err = errTwoStepOn
	}
	s.mu.Unlock()
	if err != nil {
		return TwoStepEnrollment{}, err
	}
	secret := make([]byte, totpSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return TwoStepEnrollment{}, errAccountsUnavailable
	}
	return TwoStepEnrollment{Secret: secret, Text: totpSecretText(secret), URI: totpURI(twoStepIssuer, username, secret)}, nil
}

// EnableTwoStep turns on two-step sign-in for username when password is the
// account's password and code matches secret. Asking for the password stops a
// stolen session from adding its own authenticator and locking the owner out.
// It returns the account's new credential, which the caller's own session
// adopts, and the recovery codes, which are shown once and stored only as hashes.
func (s *AccountStore) EnableTwoStep(username, password string, secret []byte, code string) (string, []string, error) {
	if len(secret) != totpSecretBytes {
		return "", nil, errAccountsUnavailable
	}
	codes, salt, hashes, err := newRecoveryCodes()
	if err != nil {
		return "", nil, errAccountsUnavailable
	}
	index, unlock, err := s.lockAfterPassword(username, password, func(record storedAccount) error {
		if s.sealer == nil {
			return errTwoStepUnavailable
		}
		if record.TwoStep != nil {
			return errTwoStepOn
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	step, ok := matchTOTP(secret, strings.TrimSpace(code), s.clock(), 0)
	if !ok {
		return "", nil, errWrongCode
	}
	nonce := make([]byte, s.sealer.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", nil, errAccountsUnavailable
	}
	sealed := s.sealer.Seal(nonce, nonce, secret, twoStepAdditionalData(username))
	next := slices.Clone(s.accounts)
	next[index].TwoStep = &twoStep{Sealed: sealed, EnabledAt: s.clock().UTC().Format(time.RFC3339), LastStep: step, RecoverySalt: salt, RecoveryCodes: hashes}
	if err := s.commitLocked(next, s.invites); err != nil {
		return "", nil, err
	}
	return next[index].credential(), codes, nil
}

// DisableTwoStep turns off two-step sign-in when password is username's
// password and code is a current authenticator code or an unused recovery
// code. It returns the account's new credential.
func (s *AccountStore) DisableTwoStep(username, password, code string) (string, error) {
	index, unlock, err := s.lockAfterPassword(username, password, func(record storedAccount) error {
		if record.TwoStep == nil {
			return errTwoStepOff
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, _, ok := s.checkCodeLocked(s.accounts[index], code, true); !ok {
		return "", errWrongCode
	}
	next := slices.Clone(s.accounts)
	next[index].TwoStep = nil
	if err := s.commitLocked(next, s.invites); err != nil {
		return "", err
	}
	return next[index].credential(), nil
}

// ReplaceRecoveryCodes makes a new set of recovery codes for username when code
// is a current authenticator code. The old codes stop working.
func (s *AccountStore) ReplaceRecoveryCodes(username, code string) ([]string, error) {
	codes, salt, hashes, err := newRecoveryCodes()
	if err != nil {
		return nil, errAccountsUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.enabledAccountLocked(username)
	if err != nil {
		return nil, err
	}
	if s.accounts[index].TwoStep == nil {
		return nil, errTwoStepOff
	}
	updated, _, ok := s.checkCodeLocked(s.accounts[index], code, false)
	if !ok {
		return nil, errWrongCode
	}
	updated.TwoStep.RecoverySalt, updated.TwoStep.RecoveryCodes = salt, hashes
	next := slices.Clone(s.accounts)
	next[index] = updated
	if err := s.commitLocked(next, s.invites); err != nil {
		return nil, err
	}
	return codes, nil
}

// lockAfterPassword checks password against username's account, which must
// pass ready, and returns with mu held and the account unchanged since the
// check. The slow password hash runs without the lock, as in Authenticate.
func (s *AccountStore) lockAfterPassword(username, password string, ready func(storedAccount) error) (int, func(), error) {
	s.mu.Lock()
	index, err := s.enabledAccountLocked(username)
	var record storedAccount
	if err == nil {
		record = s.accounts[index]
		err = ready(record)
	}
	s.mu.Unlock()
	if err != nil {
		return -1, nil, err
	}
	if record.NoPassword {
		return -1, nil, errNoPassword
	}
	if len(password) > maxPasswordBytes {
		return -1, nil, errWrongPassword
	}
	got, err := pbkdf2.Key(sha256.New, password, record.Salt, PasswordIterations, 32)
	if err != nil || subtle.ConstantTimeCompare(got, record.Hash) != 1 {
		return -1, nil, errWrongPassword
	}
	s.mu.Lock()
	index, err = s.enabledAccountLocked(username)
	if err == nil && s.accounts[index].credential() != record.credential() {
		err = &AccountError{Code: "changed_elsewhere", Message: "Your account was changed elsewhere. Sign in again."}
	}
	if err == nil {
		err = ready(s.accounts[index])
	}
	if err != nil {
		s.mu.Unlock()
		return -1, nil, err
	}
	return index, s.mu.Unlock, nil
}

// ResetTeammateTwoStep turns off a teammate's two-step sign-in, so they can
// sign in with their password alone and turn it on again.
func (s *AccountStore) ResetTeammateTwoStep(username string) (Teammate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.teammateLocked(username)
	if err != nil {
		return Teammate{}, err
	}
	if !s.accounts[index].Enabled {
		return Teammate{}, errTeammateRemoved
	}
	if s.accounts[index].TwoStep == nil {
		return s.accounts[index].view(), nil
	}
	next := slices.Clone(s.accounts)
	next[index].TwoStep = nil
	if err := s.commitLocked(next, s.invites); err != nil {
		return Teammate{}, err
	}
	return next[index].view(), nil
}

// CompleteSignIn finishes a sign-in whose password was right when code is a
// current authenticator code or an unused recovery code. A code works once,
// and a recovery code is used up. It refuses the sign-in when the account
// changed since the password was checked. The returned account is the one to
// start the session with; recovery reports whether a recovery code was used.
func (s *AccountStore) CompleteSignIn(account Account, code string) (signedIn Account, recovery bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLoadedLocked(); err != nil {
		return Account{}, false, errAccountsUnavailable
	}
	index := s.indexLocked(account.Username)
	if index < 0 || !s.accounts[index].Enabled || s.accounts[index].TwoStep == nil || s.accounts[index].credential() != account.credential {
		return Account{}, false, errSecondStepExpired
	}
	if !s.groupAllowedLocked(Identity{Provider: account.Provider, Groups: account.pendingGroups}) {
		return Account{}, false, errSecondStepExpired
	}
	updated, recovery, ok := s.checkCodeLocked(s.accounts[index], code, true)
	if !ok {
		return Account{}, false, errWrongCode
	}
	next := slices.Clone(s.accounts)
	next[index] = updated
	if err := s.commitLocked(next, s.invites); err != nil {
		return Account{}, false, err
	}
	return Account{Provider: account.Provider, Link: account.Link, Username: updated.Username, Principal: Principal{ID: updated.PrincipalID, Role: updated.Role}, generation: s.generation, credential: updated.credential()}, recovery, nil
}

// checkCodeLocked checks code against record's authenticator secret and, when
// allowRecovery is set and code is not six digits, against its recovery codes.
// It returns record with the code used up: the authenticator step remembered,
// or the recovery code removed. The caller holds mu and commits the result.
func (s *AccountStore) checkCodeLocked(record storedAccount, code string, allowRecovery bool) (storedAccount, bool, bool) {
	code = strings.TrimSpace(code)
	if record.TwoStep == nil || code == "" || len(code) > 64 {
		return record, false, false
	}
	state := *record.TwoStep
	if isSixDigits(code) {
		secret, ok := s.openSecretLocked(record.Username, state.Sealed)
		if !ok {
			return record, false, false
		}
		step, ok := matchTOTP(secret, code, s.clock(), state.LastStep)
		if !ok {
			return record, false, false
		}
		state.LastStep = step
		record.TwoStep = &state
		return record, false, true
	}
	if !allowRecovery {
		return record, false, false
	}
	normalized := normalizeRecoveryCode(code)
	if len(normalized) != recoveryCodeLength {
		return record, false, false
	}
	got, err := pbkdf2.Key(sha256.New, normalized, state.RecoverySalt, recoveryCodeIterations, 32)
	if err != nil {
		return record, false, false
	}
	found := -1
	for i, hash := range state.RecoveryCodes {
		if subtle.ConstantTimeCompare(got, hash) == 1 {
			found = i
		}
	}
	if found < 0 {
		return record, false, false
	}
	state.RecoveryCodes = slices.Delete(slices.Clone(state.RecoveryCodes), found, found+1)
	record.TwoStep = &state
	return record, true, true
}

func (s *AccountStore) openSecretLocked(username string, sealed []byte) ([]byte, bool) {
	if s.sealer == nil || len(sealed) < s.sealer.NonceSize() {
		return nil, false
	}
	nonce := sealed[:s.sealer.NonceSize()]
	secret, err := s.sealer.Open(nil, nonce, sealed[s.sealer.NonceSize():], twoStepAdditionalData(username))
	return secret, err == nil && len(secret) == totpSecretBytes
}

// enabledAccountLocked returns the index of username's account, which must be
// enabled. Any account in the file qualifies: the operator, a configured
// submitter or a teammate. The caller holds mu.
func (s *AccountStore) enabledAccountLocked(username string) (int, error) {
	if err := s.ensureLoadedLocked(); err != nil {
		return -1, errAccountsUnavailable
	}
	index := s.indexLocked(username)
	if index < 0 || !s.accounts[index].Enabled {
		return -1, &AccountError{Code: "not_found", Message: "This account is no longer available. Sign in again."}
	}
	return index, nil
}

// twoStepAdditionalData binds a sealed secret to its account, so it cannot be
// copied to another account in the file.
func twoStepAdditionalData(username string) []byte {
	return []byte("factory two-step secret\x00" + username)
}

func isSixDigits(code string) bool {
	if len(code) != totpDigits {
		return false
	}
	for _, c := range []byte(code) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// normalizeRecoveryCode drops the dashes and spaces a person may type and ignores case.
func normalizeRecoveryCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(code))
}

// newRecoveryCodes makes a set of recovery codes, shown as xxxx-xxxx-xxxx, and
// their hashes under one new salt.
func newRecoveryCodes() (codes []string, salt []byte, hashes [][]byte, err error) {
	salt = make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return nil, nil, nil, err
	}
	limit := big.NewInt(int64(len(recoveryCodeAlphabet)))
	for range RecoveryCodeCount {
		raw := make([]byte, recoveryCodeLength)
		for i := range raw {
			n, err := rand.Int(rand.Reader, limit)
			if err != nil {
				return nil, nil, nil, err
			}
			raw[i] = recoveryCodeAlphabet[n.Int64()]
		}
		hash, err := pbkdf2.Key(sha256.New, string(raw), salt, recoveryCodeIterations, 32)
		if err != nil {
			return nil, nil, nil, err
		}
		codes = append(codes, string(raw[0:4])+"-"+string(raw[4:8])+"-"+string(raw[8:12]))
		hashes = append(hashes, hash)
	}
	return codes, salt, hashes, nil
}

func (t *twoStep) json() *totpJSON {
	if t == nil {
		return nil
	}
	out := &totpJSON{SealedSecret: hex.EncodeToString(t.Sealed), EnabledAt: t.EnabledAt, LastStep: t.LastStep, RecoverySalt: hex.EncodeToString(t.RecoverySalt), RecoveryCodes: []string{}}
	for _, hash := range t.RecoveryCodes {
		out.RecoveryCodes = append(out.RecoveryCodes, hex.EncodeToString(hash))
	}
	return out
}

func (t *totpJSON) stored() (*twoStep, error) {
	invalid := errors.New("invalid two-step sign-in")
	sealed, sealedErr := hex.DecodeString(t.SealedSecret)
	salt, saltErr := hex.DecodeString(t.RecoverySalt)
	_, timeErr := time.Parse(time.RFC3339, t.EnabledAt)
	if sealedErr != nil || len(sealed) != sealedSecretBytes || saltErr != nil || len(salt) != 16 || timeErr != nil || len(t.RecoveryCodes) > RecoveryCodeCount {
		return nil, invalid
	}
	state := &twoStep{Sealed: sealed, EnabledAt: t.EnabledAt, LastStep: t.LastStep, RecoverySalt: salt}
	for _, text := range t.RecoveryCodes {
		hash, err := hex.DecodeString(text)
		if err != nil || len(hash) != 32 || slices.ContainsFunc(state.RecoveryCodes, func(other []byte) bool { return bytes.Equal(other, hash) }) {
			return nil, invalid
		}
		state.RecoveryCodes = append(state.RecoveryCodes, hash)
	}
	return state, nil
}

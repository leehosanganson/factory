package restserver

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
)

const PasswordIterations = 600000

var webUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

type passwordAccount struct {
	DisplayName  string `json:"display_name,omitempty"`
	Username     string `json:"username"`
	PrincipalID  string `json:"principal_id"`
	Salt         string `json:"salt"`
	PasswordHash string `json:"password_hash"`
}

type passwordFile struct {
	Version  int               `json:"version"`
	Accounts []passwordAccount `json:"accounts"`
}

type PasswordAccounts struct {
	mu                          sync.Mutex
	path, operatorID, adminName string
	digest                      [32]byte
	accounts                    map[string]passwordAccount
	principals                  map[string]Principal
	configured                  []PrincipalConfig
	agentNames                  func() []string
}

const maxPasswordFileBytes = 1 << 20

// readPasswordFile reads the account file only when it passes the operator
// secret file rules (see OpenSecretFile) and fits the size limit.
func readPasswordFile(path string) ([]byte, error) {
	file, info, err := OpenSecretFile(path)
	if errors.Is(err, ErrUnsafeSecretFile) {
		return nil, errors.New("unsafe web password file")
	}
	if err != nil {
		return nil, errors.New("web password file unavailable")
	}
	defer file.Close()
	if info.Size() > maxPasswordFileBytes {
		return nil, errors.New("unsafe web password file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxPasswordFileBytes+1))
	if err != nil || len(data) > maxPasswordFileBytes {
		return nil, errors.New("web password file unavailable")
	}
	return data, nil
}

func LoadPasswordAccounts(path string, principals []PrincipalConfig, operatorID string) (*PasswordAccounts, error) {
	data, err := readPasswordFile(path)
	if err != nil {
		return nil, err
	}
	var doc passwordFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if validatePasswordJSON(data, false) != nil || dec.Decode(&doc) != nil || dec.Decode(new(any)) != io.EOF || doc.Version != 1 || len(doc.Accounts) == 0 || len(doc.Accounts) > 100 {
		return nil, errors.New("invalid web password file")
	}
	result := &PasswordAccounts{path: path, operatorID: operatorID, digest: sha256.Sum256(data), accounts: map[string]passwordAccount{}, principals: map[string]Principal{}, configured: principals}
	for _, p := range principals {
		if p.Enabled && (p.Role == "submitter" || p.Role == "operator" && p.ID == operatorID) {
			result.principals[p.ID] = Principal{ID: p.ID, Role: p.Role}
		}
	}
	for _, a := range doc.Accounts {
		salt, e1 := hex.DecodeString(a.Salt)
		hash, e2 := hex.DecodeString(a.PasswordHash)
		_, exists := result.accounts[a.Username]
		_, enabled := result.principals[a.PrincipalID]
		if !webUsernamePattern.MatchString(a.Username) || exists || !enabled || e1 != nil || e2 != nil || len(salt) != 16 || len(hash) != 32 {
			return nil, errors.New("invalid web password account")
		}
		if a.DisplayName != "" {
			if a.PrincipalID != operatorID || !ValidTeammateName(a.DisplayName) || result.adminName != "" && result.adminName != a.DisplayName {
				return nil, errors.New("invalid web password account")
			}
			result.adminName = a.DisplayName
		}
		result.accounts[a.Username] = a
	}
	return result, nil
}

func (a *PasswordAccounts) AdminName() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.adminName
}

// A password file is often a read-only mount, where the configured display_name is the way to set the name.
var errAdminNameNotSaved = &AccountError{Code: "unavailable", Message: "Factory can't change its password file. The file is read-only, or it changed after Factory started. Set display_name for the admin in the server configuration, or restart Factory and try again."}

// OnAgentNames installs the list of agent names people may not take. Set it before serving requests.
func (a *PasswordAccounts) OnAgentNames(names func() []string) {
	a.agentNames = names
}

// Keep the strict version 1 format. Never overwrite credentials rotated outside Factory.
func (a *PasswordAccounts) SetAdminName(name string) error {
	var agents []string
	if a.agentNames != nil {
		agents = a.agentNames()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	data, err := readPasswordFile(a.path)
	var doc passwordFile
	if err != nil || sha256.Sum256(data) != a.digest || json.Unmarshal(data, &doc) != nil {
		return errAdminNameNotSaved
	}
	used := configuredNames(a.configured)
	for _, record := range doc.Accounts {
		used = append(used, usedName{record.PrincipalID, record.Username})
	}
	if err := checkNameFree(name, a.adminName, a.operatorID, true, used, agents); err != nil {
		return err
	}
	found := false
	for i, record := range doc.Accounts {
		if record.PrincipalID == a.operatorID {
			doc.Accounts[i].DisplayName = name
			found = true
		}
	}
	data, err = json.Marshal(doc)
	if !found || err != nil || len(data) > maxPasswordFileBytes || writeFileAtomic(a.path, data) != nil {
		return errAdminNameNotSaved
	}
	a.digest = sha256.Sum256(data)
	a.adminName = name
	return nil
}

// Version 1 fixes PBKDF2-HMAC-SHA256 at PasswordIterations with a 16-byte salt.
// Version 2 adds the teammate fields, two-step sign-in, linked sign-in
// identities and invites in the
// setup-directory account file only; extended is false for the strict server-JSON password file, which
// stays version 1.
func validatePasswordJSON(data []byte, extended bool) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	const (
		fileObject = iota
		accountObject
		inviteObject
		totpObject
		identityObject
	)
	array := func(each func() error) error {
		value, err := dec.Token()
		if err != nil || value != json.Delim('[') {
			return errors.New("expected array")
		}
		for dec.More() {
			if err := each(); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	var object func(int) error
	object = func(kind int) error {
		token, err := dec.Token()
		if err != nil || token != json.Delim('{') {
			return errors.New("expected object")
		}
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("duplicate field")
			}
			seen[name] = true
			if kind == totpObject {
				if !totpFieldNames[name] {
					return errors.New("unknown two-step field")
				}
				var err error
				switch name {
				case "recovery_codes":
					err = array(func() error {
						if value, err := dec.Token(); err != nil {
							return err
						} else if _, ok := value.(string); !ok {
							return errors.New("expected string")
						}
						return nil
					})
				case "last_step":
					if value, tokenErr := dec.Token(); tokenErr != nil {
						err = tokenErr
					} else if _, ok := value.(float64); !ok {
						err = errors.New("expected number")
					}
				default:
					if value, tokenErr := dec.Token(); tokenErr != nil {
						err = tokenErr
					} else if _, ok := value.(string); !ok {
						err = errors.New("expected string")
					}
				}
				if err != nil {
					return err
				}
			} else if kind == inviteObject || kind == identityObject {
				if kind == inviteObject && !inviteFieldNames[name] || kind == identityObject && !identityFieldNames[name] {
					return errors.New("unknown field")
				}
				if value, err := dec.Token(); err != nil {
					return errors.New("expected value")
				} else if _, ok := value.(string); !ok {
					return errors.New("expected string")
				}
			} else if kind == accountObject && name == "totp" && extended {
				if err := object(totpObject); err != nil {
					return err
				}
			} else if kind == accountObject && name == "identities" && extended {
				if err := array(func() error { return object(identityObject) }); err != nil {
					return err
				}
			} else if kind == accountObject {
				if name != "username" && name != "principal_id" && name != "salt" && name != "password_hash" && name != "display_name" && !(extended && (teammateFieldNames[name] || name == "no_password")) {
					return errors.New("unknown account field")
				}
				value, err := dec.Token()
				if err != nil {
					return errors.New("expected value")
				}
				switch name {
				case "enabled", "must_change_password", "no_password":
					if _, ok := value.(bool); !ok {
						return errors.New("expected boolean")
					}
				default:
					if _, ok := value.(string); !ok {
						return errors.New("expected string")
					}
				}
			} else if name == "version" {
				value, err := dec.Token()
				if err != nil || value != float64(1) && (!extended || value != float64(2)) {
					return errors.New("invalid version")
				}
			} else if name == "accounts" {
				if err := array(func() error { return object(accountObject) }); err != nil {
					return err
				}
			} else if (name == "team_name" || name == "oidc_join" || name == "oidc_group" || name == "oidc_service") && extended {
				if value, err := dec.Token(); err != nil {
					return errors.New("expected value")
				} else if _, ok := value.(string); !ok {
					return errors.New("expected string")
				}
			} else if name == "members_can_invite" && extended {
				if value, err := dec.Token(); err != nil {
					return errors.New("expected value")
				} else if _, ok := value.(bool); !ok {
					return errors.New("expected boolean")
				}
			} else if name == "invites" && extended {
				if err := array(func() error { return object(inviteObject) }); err != nil {
					return err
				}
			} else {
				return errors.New("unknown field")
			}
		}
		_, err = dec.Token()
		return err
	}
	if err := object(fileObject); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}

// Credential fingerprints the account's password and principal. It is empty for an unknown account.
func (a *PasswordAccounts) Credential(username string) string {
	if a == nil {
		return ""
	}
	record, found := a.accounts[username]
	if !found {
		return ""
	}
	principal := a.principals[record.PrincipalID]
	sum := sha256.Sum256([]byte(strings.Join([]string{username, principal.ID, principal.Role, record.Salt, record.PasswordHash}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// CredentialCurrent reports whether username is still an account with this credential.
func (a *PasswordAccounts) CredentialCurrent(username, credential string) bool {
	return credential != "" && a.Credential(username) == credential
}

// Principal is who username is, or false for an unknown account.
func (a *PasswordAccounts) Principal(username string) (Principal, bool) {
	if a == nil {
		return Principal{}, false
	}
	principal, found := a.principals[a.accounts[username].PrincipalID]
	return principal, found && principal.ID != ""
}

func (a *PasswordAccounts) Authenticate(username, password string) (Principal, bool) {
	if a == nil || len(username) > 64 || len(password) > 1024 || password == "" {
		return Principal{}, false
	}
	record, found := a.accounts[username]
	salt := make([]byte, 16)
	want := make([]byte, 32)
	if found {
		salt, _ = hex.DecodeString(record.Salt)
		want, _ = hex.DecodeString(record.PasswordHash)
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, PasswordIterations, 32)
	if err != nil || subtle.ConstantTimeCompare(got, want) != 1 || !found {
		return Principal{}, false
	}
	return a.principals[record.PrincipalID], true
}

package restserver

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPasswordAccounts(t *testing.T) {
	salt := []byte("0123456789abcdef")
	hash, err := pbkdf2.Key(sha256.New, "correct horse battery staple", salt, 600000, 32)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"version": 1, "accounts": []map[string]string{{"username": "alice", "principal_id": "owner", "salt": hex.EncodeToString(salt), "password_hash": hex.EncodeToString(hash)}}})
	path := filepath.Join(t.TempDir(), "passwords.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	principals := []PrincipalConfig{{ID: "owner", Role: "submitter", Enabled: true}}
	auth, err := LoadPasswordAccounts(path, principals, "operator")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user, password string
		ok             bool
	}{{"alice", "correct horse battery staple", true}, {"alice", "wrong", false}, {"missing", "correct horse battery staple", false}, {"owner", "correct horse battery staple", false}} {
		got, ok := auth.Authenticate(tc.user, tc.password)
		if ok != tc.ok || ok && (got.ID != "owner" || got.Role != "submitter") {
			t.Errorf("Authenticate(%q)=(%v,%v)", tc.user, got, ok)
		}
	}
	for _, invalid := range []string{
		`{"version":1,"version":1,"accounts":[]}`,
		string(bytes.Replace(data, []byte(`"version":1`), []byte(`"Version":1`), 1)),
		string(bytes.Replace(data, []byte(`"username":"alice"`), []byte(`"username":"ignored","username":"alice"`), 1)),
	} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPasswordAccounts(path, principals, "operator"); err == nil {
			t.Fatal("ambiguous password verifier accepted")
		}
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	principals[0].Enabled = false
	if _, err := LoadPasswordAccounts(path, principals, "operator"); err == nil {
		t.Fatal("disabled principal accepted")
	}
	principals[0].Enabled = true
	if _, err := LoadPasswordAccounts(path, principals, "operator"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPasswordAccounts(path, principals, "operator"); err == nil {
		t.Fatal("public password verifier accepted")
	}
}

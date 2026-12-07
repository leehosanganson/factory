package restweb

import (
	"os"
	"path/filepath"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestEnvironmentSetupAccount(t *testing.T) {
	for _, tc := range []struct {
		name, username, password string
		wantError                bool
	}{
		{"disabled", "", "", false},
		{"missing password", "tester", "", true},
		{"missing username", "", "test", true},
		{"invalid username", "bad name", "test", true},
		{"simple login", "tester", "test", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ADMIN_USERNAME", tc.username)
			t.Setenv("ADMIN_PASSWORD", tc.password)
			dir := t.TempDir()
			err := SetupAccountFromEnvironment(dir, "operator")
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected setup error: %v", err)
			}
			path := filepath.Join(dir, "web-passwords.json")
			if tc.wantError || tc.username == "" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("unexpected account file")
				}
				return
			}
			principals := []restserver.PrincipalConfig{{ID: "operator", Role: "operator", Enabled: true}}
			accounts, err := restserver.LoadPasswordAccounts(path, principals, "operator")
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := accounts.Authenticate(tc.username, tc.password); !ok {
				t.Fatal("configured login rejected")
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("ADMIN_PASSWORD", "changed")
			if err := SetupAccountFromEnvironment(dir, "operator"); err == nil {
				t.Fatal("existing account must not be replaced")
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatal("account changed")
			}
		})
	}
}

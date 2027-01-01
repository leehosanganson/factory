package restserver

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheFingerprintIsOfTheFirstCertificateInTheFile(t *testing.T) {
	certificate := func(serial int64) []byte {
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{SerialNumber: big.NewInt(serial), NotAfter: time.Now().Add(time.Hour)}
		der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	block := func(kind string, der []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}) }
	first, second := certificate(1), certificate(2)
	sum := sha256.Sum256(first)
	want := "sha256:" + hex.EncodeToString(sum[:])
	path := filepath.Join(t.TempDir(), "private-name.crt")
	for name, test := range map[string]struct {
		file []byte
		ok   bool
	}{
		"one":            {block("CERTIFICATE", first), true},
		"a chain":        {slices.Concat(block("CERTIFICATE", first), block("CERTIFICATE", second)), true},
		"the key before": {slices.Concat(block("PRIVATE KEY", second), block("CERTIFICATE", first)), true},
		"no certificate": {block("PRIVATE KEY", second), false},
		"not valid":      {block("CERTIFICATE", []byte("no")), false},
		"empty":          {nil, false},
	} {
		if err := os.WriteFile(path, test.file, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := CertificateFingerprint(path)
		if test.ok && (err != nil || got != want) || !test.ok && err == nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		// The check before the start says it too, without the path.
		issues := strings.Join(CheckLocalPrerequisites(Config{RemoteWorkerAPI: &RemoteWorkerAPIConfig{Enabled: true, SecretFile: "/nowhere", CertificateFile: path}}), "\n")
		if strings.Contains(issues, "remote_worker_api.certificate_file") == test.ok || strings.Contains(issues, "private-name") {
			t.Errorf("%s: issues %q", name, issues)
		}
	}
	if _, err := CertificateFingerprint(path + ".gone"); err == nil || strings.Contains(err.Error(), "private-name") {
		t.Errorf("a file that is not there: %v", err)
	}
}

func TestAWorkerCanNameTheCertificateOfItsController(t *testing.T) {
	for name, test := range map[string]struct {
		address, file string
		ok            bool
	}{
		"its own":    {"https://controller.example", "/etc/server.crt", true},
		"no TLS":     {"http://127.0.0.1:8080", "/etc/server.crt", false},
		"relative":   {"https://controller.example", "server.crt", false},
		"no file":    {"https://controller.example", "", true},
		"a bad path": {"https://controller.example", "/etc/server\x00.crt", false},
	} {
		config := RemoteWorkerConfig{ControllerBaseURL: test.address, ServerCertificateFile: test.file, SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: map[string]string{"widget": "/srv/widget"}, HarnessProfiles: map[string]RemoteHarnessConfig{"pi": {Adapter: "a2a-pi", Executable: "/usr/bin/pi", Repositories: []string{"widget"}}}, Limits: RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}}
		if err := config.Validate(); (err == nil) != test.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

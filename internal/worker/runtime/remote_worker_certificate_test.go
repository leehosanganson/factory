package runtime

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// selfSignedClientFiles writes a certificate that signs itself, as `openssl req -x509` makes it.
func selfSignedClientFiles(t *testing.T) (certFile, keyFile string, certificate *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "worker"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if certificate, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "worker.crt"), filepath.Join(dir, "worker.key")
	for path, block := range map[string]*pem.Block{certFile: {Type: "CERTIFICATE", Bytes: der}, keyFile: {Type: "PRIVATE KEY", Bytes: keyDER}} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return certFile, keyFile, certificate
}

func TestRemoteWorkerShowsItsCertificate(t *testing.T) {
	certFile, keyFile, trusted := selfSignedClientFiles(t)
	otherCert, otherKey, _ := selfSignedClientFiles(t)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	clients := x509.NewCertPool()
	clients.AddCert(trusted)
	server.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())

	config := restserver.RemoteWorkerConfig{ControllerBaseURL: server.URL, SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: map[string]string{"widget": t.TempDir()}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"agent": {Adapter: "pi", Executable: "/bin/true", Repositories: []string{"widget"}}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 4096}}
	secret := []byte("0123456789abcdef0123456789abcdef")
	for _, test := range []struct {
		name, cert, key string
		allowed         bool
	}{
		{"the trusted certificate", certFile, keyFile, true},
		{"another certificate", otherCert, otherKey, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			config.ClientCertFile, config.ClientKeyFile = test.cert, test.key
			client, err := newRemoteWorkerClient(config, secret)
			if err != nil {
				t.Fatal(err)
			}
			transport := client.client.Transport.(*http.Transport)
			defer transport.CloseIdleConnections()
			transport.TLSClientConfig.RootCAs = roots
			request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, client.baseURL+"/v1/worker/claims", nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := client.client.Do(request)
			if err == nil {
				response.Body.Close()
			}
			if (err == nil) != test.allowed {
				t.Fatalf("allowed = %v, want %v: %v", err == nil, test.allowed, err)
			}
		})
	}

	config.ClientCertFile, config.ClientKeyFile = certFile, otherKey
	if _, err := newRemoteWorkerClient(config, secret); err == nil {
		t.Fatal("a key of another certificate was accepted")
	}
	if paths := hostProtectedPaths(config, "/results"); !slices.Contains(paths, config.ClientKeyFile) {
		t.Fatalf("agents can see the certificate's key: %v", paths)
	}
}

package runtime

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestPostgresWorkerMappingAuthenticationIsLiveAcrossHandlers(t *testing.T) {
	newStore := postgresWorkerStores(t)
	firstStore, secondStore := newStore(), newStore()
	clientDER := []byte("shared-worker-certificate-der")
	certificateTime := time.Now()
	clientCertificate := &x509.Certificate{
		Raw:       clientDER,
		NotBefore: certificateTime.Add(-time.Hour),
		NotAfter:  certificateTime.Add(time.Hour),
	}
	digest := sha256.Sum256(clientDER)
	fingerprint := hex.EncodeToString(digest[:])
	if _, err := firstStore.ReconcileWorkerMappings(context.Background(), map[string]string{fingerprint: "worker-before"}); err != nil {
		t.Fatal(err)
	}
	newHandler := func(store *restjobs.PostgresStore) *restserver.WorkerListenerHandler {
		t.Helper()
		handler, err := restserver.NewWorkerListenerHandler(restserver.WorkerListenerConfig{MaxClientCertLifetime: "72h", MappingFile: "mapping-file-mode"}, store, func() bool { return true })
		if err != nil {
			t.Fatal(err)
		}
		handler.SetMappingLookup(store)
		return handler
	}
	firstHandler, secondHandler := newHandler(firstStore), newHandler(secondStore)
	request := func(handler http.Handler, capability string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/worker/session", nil)
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{clientCertificate}}
		r.Header.Set("Authorization", "Bearer "+capability)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		return response.Code
	}
	registered, _, err := firstStore.RegisterWorkerSession(context.Background(), "worker-before", "boot-live-pg")
	if err != nil {
		t.Fatal(err)
	}
	if status := request(secondHandler, registered.Capability); status != http.StatusOK {
		t.Fatalf("second independent handler status=%d before change, want 200", status)
	}
	if _, err := firstStore.ReconcileWorkerMappings(context.Background(), map[string]string{fingerprint: "worker-after"}); err != nil {
		t.Fatal(err)
	}
	if status := request(secondHandler, registered.Capability); status != http.StatusUnauthorized {
		t.Fatalf("second handler accepted capability after principal remap: status=%d, want 401", status)
	}
	remapped, _, err := secondStore.RegisterWorkerSession(context.Background(), "worker-after", "boot-live-pg")
	if err != nil {
		t.Fatal(err)
	}
	if status := request(firstHandler, remapped.Capability); status != http.StatusOK {
		t.Fatalf("first independent handler missed committed principal remap: status=%d, want 200", status)
	}
	if _, err := firstStore.ReconcileWorkerMappings(context.Background(), map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if status := request(secondHandler, remapped.Capability); status != http.StatusUnauthorized {
		t.Fatalf("second handler accepted capability after committed removal: status=%d, want 401", status)
	}
	if err := secondStore.CloseStore(); err != nil {
		t.Fatal(err)
	}
	if status := request(secondHandler, remapped.Capability); status != http.StatusServiceUnavailable {
		t.Fatalf("mapping database outage status=%d, want sanitized 503", status)
	}
}

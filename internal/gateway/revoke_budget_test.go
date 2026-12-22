package gateway_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

// revoked revokes token through the admin API and returns what was left.
func revoked(t *testing.T, client *gateway.AdminClient, token string) gateway.Budget {
	t.Helper()
	left, err := client.Revoke(context.Background(), token)
	if err != nil || left == nil {
		t.Fatalf("Revoke = %+v, %v; want what was left", left, err)
	}
	return *left
}

func TestAdminRevokeAnswersWithWhatWasLeft(t *testing.T) {
	s := newKeylessSetup(t)
	server, client := newAdmin(t, s)
	issue := func(requests int, bytes int64) string {
		t.Helper()
		issued, err := client.Issue(context.Background(), gateway.GrantRequest{JobID: "job-9", Generation: 2, Providers: []gateway.Provider{gateway.Anthropic}, TTLSeconds: 60, MaxRequests: requests, MaxRequestBytes: bytes, Keys: map[gateway.Provider]string{gateway.Anthropic: "sk-ant-from-claim"}})
		if err != nil {
			t.Fatal(err)
		}
		return issued.Token
	}
	for name, tc := range map[string]struct {
		requests, calls int
		bytes           int64
		want            gateway.Budget
	}{
		"named budget":          {requests: 5, bytes: 100, calls: 2, want: gateway.Budget{Requests: 3, Bytes: 80}},
		"the gateway's default": {calls: 1, want: gateway.Budget{Requests: 6, Bytes: 1<<20 - 10}},
		"used up":               {requests: 2, bytes: 20, calls: 2, want: gateway.Budget{}},
	} {
		t.Run(name, func(t *testing.T) {
			token := issue(tc.requests, tc.bytes)
			for range tc.calls {
				wantStatus(t, s.post(t, "/anthropic/v1/messages", token, `{"a":"bc"}`), http.StatusOK)
			}
			if left := revoked(t, client, token); left != tc.want {
				t.Fatalf("left = %+v, want %+v", left, tc.want)
			}
		})
	}
	// The names and the status an older caller sees: any 2xx, whose body it ignores.
	resp := adminRequest(t, http.MethodPost, server.URL+"/v1/grants/revoke", adminSecret, `{"token":"`+issue(5, 100)+`"}`)
	var reply map[string]int64
	if err := json.Unmarshal([]byte(wantStatus(t, resp, http.StatusOK)), &reply); err != nil || len(reply) != 2 || reply["requests_left"] != 5 || reply["bytes_left"] != 100 {
		t.Fatalf("revoke reply = %v, %v", reply, err)
	}
}

// A request in flight at the revoke never gives back more than it left. When
// its container is gone, the bytes it reserved but did not send come back. When
// its client still holds the upload open, the whole reservation counts as used.
func TestRevokeSettlesAnUploadInFlight(t *testing.T) {
	const budget, sent, readBuffer = 1 << 20, 1000, 128 << 10
	for name, tc := range map[string]struct {
		clientGone      bool
		atLeast, atMost int64
	}{
		"client gone":    {clientGone: true, atLeast: budget - sent - readBuffer, atMost: budget - sent},
		"client stalled": {},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t, gateway.Config{}, nil)
			_, client := newAdmin(t, s)
			arrived := make(chan struct{})
			s.anthropic.Config.Handler = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadFull(r.Body, make([]byte, sent))
				close(arrived)
				// Reading on is what notices that the gateway ended the request.
				_, _ = io.Copy(io.Discard, r.Body)
			})
			g := grant(gateway.Anthropic)
			g.MaxRequestBytes = budget
			token := s.issue(t, g)
			body, upload := io.Pipe()
			defer upload.Close()
			ctx, leave := context.WithCancel(context.Background())
			defer leave()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.server.URL+"/anthropic/v1/messages", body)
			req.Header.Set("X-Api-Key", token)
			go func() {
				if resp, err := http.DefaultClient.Do(req); err == nil {
					resp.Body.Close()
				}
			}()
			go func() { _, _ = upload.Write(make([]byte, sent)) }()
			select {
			case <-arrived:
			case <-time.After(5 * time.Second):
				t.Fatal("the upload did not reach the provider")
			}
			if tc.clientGone {
				// While the revoke waits for the request to end.
				time.AfterFunc(100*time.Millisecond, leave)
			}
			left := revoked(t, client, token)
			if left.Requests != g.MaxRequests-1 {
				t.Errorf("requests left = %d, want the one in flight spent", left.Requests)
			}
			if left.Bytes < tc.atLeast || left.Bytes > tc.atMost {
				t.Errorf("bytes left = %d of %d after %d were sent, want %d to %d", left.Bytes, budget, sent, tc.atLeast, tc.atMost)
			}
		})
	}
}

func TestRevokeOfAnOpenTunnelAnswersWithWhatWasLeft(t *testing.T) {
	s := newTunnelSetup(t)
	_, client := newAdmin(t, &setup{gw: s.gw})
	g := tunnelGrant(gateway.Anthropic)
	g.MaxRequests, g.MaxRequestBytes = 3, 1000
	token := s.issue(t, g)
	_, conn, reader := s.connect(t, "echo.anthropic.test:443", basicAuth(token), nil)
	if _, err := conn.Write(bytes.Repeat([]byte("a"), 40)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(reader, make([]byte, 40)); err != nil {
		t.Fatal(err)
	}
	// 40 bytes went up and 40 came back.
	if left := revoked(t, client, token); left != (gateway.Budget{Requests: 2, Bytes: 920}) {
		t.Fatalf("left = %+v, want 2 connections and 920 bytes", left)
	}
}

// An older gateway answers a revoke with 204 and no body.
func TestAdminClientRevokeAcceptsAnOlderGateway(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	client, err := gateway.NewAdminClient(server.URL, adminSecret)
	if err != nil {
		t.Fatal(err)
	}
	if left, err := client.Revoke(context.Background(), "fxgw_any"); err != nil || left != nil {
		t.Fatalf("Revoke = %+v, %v; want no answer and no error", left, err)
	}
}

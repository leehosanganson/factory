package restapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
)

const testAPIKey = "handler-test-secret"

func newTestHandler(t *testing.T, manager restjobs.Manager, ready func() bool) *Handler {
	t.Helper()
	key, err := restserver.LoadAPIKey(writeAPIKey(t, testAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, key, Config{
		MaxRequestBodyBytes: 256,
		MaxTaskBytes:        128,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		Ready:               ready,
		ReadyError:          func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func newPrincipalTestHandler(t *testing.T, manager restjobs.Manager, principals ...restserver.PrincipalConfig) *Handler {
	t.Helper()
	return newPrincipalTestHandlerWithPeople(t, manager, nil, principals...)
}

func newPrincipalTestHandlerWithPeople(t *testing.T, manager restjobs.Manager, people []Person, principals ...restserver.PrincipalConfig) *Handler {
	t.Helper()
	config := restserver.Config{APIKeyFile: writeAPIKey(t, testAPIKey), Principals: principals}
	for _, item := range principals {
		token := item.ID + "-named-token"
		verifier := filepath.Join(t.TempDir(), "verifier.json")
		digest := sha256.Sum256([]byte(token))
		data, err := json.Marshal(struct {
			Version    int `json:"version"`
			Principals []struct {
				ID          string `json:"id"`
				TokenSHA256 string `json:"token_sha256"`
			} `json:"principals"`
		}{Version: 1, Principals: []struct {
			ID          string `json:"id"`
			TokenSHA256 string `json:"token_sha256"`
		}{{ID: item.ID, TokenSHA256: hex.EncodeToString(digest[:])}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(verifier, data, 0o600); err != nil {
			t.Fatal(err)
		}
		item.TokenFile = verifier
		for index := range config.Principals {
			if config.Principals[index].ID == item.ID {
				config.Principals[index].TokenFile = verifier
			}
		}
	}
	resolver, err := restserver.LoadPrincipalResolver(config)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := New(manager, resolver.APIKey(), Config{
		MaxRequestBodyBytes: 256,
		MaxTaskBytes:        128,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		Ready:               func() bool { return true },
		ReadyError:          func(context.Context) error { return nil },
		People:              people,
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func principalRequest(handler http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if method == http.MethodPost && (path == "/v1/jobs" || path == "/v1/threads" || path == "/v1/schedules") {
		r.Header.Set("Idempotency-Key", "handler-principal-test-key")
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, r)
	return response
}

func namedPrincipalToken(id string) string { return id + "-named-token" }

func newTestManager(t *testing.T, config restjobs.Config) *restjobs.LocalManager {
	t.Helper()
	manager, err := restjobs.NewManager(config)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func managerConfig(queue, records, events int) restjobs.Config {
	return restjobs.Config{QueueCapacity: queue, MaxConcurrentJobs: 1, MaxRecords: records, MaxEventsPerJob: events}
}

func writeAPIKey(t *testing.T, value string) string {
	t.Helper()
	path := t.TempDir() + "/api-key"
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func request(handler http.Handler, method, path, body string, authenticated bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if authenticated {
		r.Header.Set("Authorization", "Bearer "+testAPIKey)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, r)
	return recorder
}

func postJob(handler http.Handler, body, key string) *httptest.ResponseRecorder {
	return postJobWithHeaders(handler, body, key)
}

func postJobWithHeaders(handler http.Handler, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testAPIKey)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	r.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, r)
	return response
}

func assertError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var envelope struct {
		Error errorDTO `json:"error"`
	}
	if response.Code != status || json.Unmarshal(response.Body.Bytes(), &envelope) != nil || envelope.Error.Code != code || envelope.Error.Message == "" {
		t.Fatalf("error response = %d %s, want %d %s", response.Code, response.Body.String(), status, code)
	}
}

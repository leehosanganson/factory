package restapi

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const issueOneJSON = `{"id":101,"number":1,"title":"Fix the login page","body":"Users see a blank page.","state":"open","html_url":"https://github.com/octo/gadgets/issues/1","updated_at":"2026-01-02T03:04:05Z","labels":[{"name":"factory"}]}`

// intakeIssueFake answers the GitHub calls an intake poll makes for octo/gadgets, next to the
// connection and project calls. It records trigger-label removals and can answer 403 to issue reads.
type intakeIssueFake struct {
	server           *httptest.Server
	forbidden        atomic.Bool
	issueStatus      atomic.Int32
	issueRateLimited atomic.Bool
	labeled          atomic.Bool
	mu               sync.Mutex
	removed          []string
}

func newIntakeIssueFake(t *testing.T) *intakeIssueFake {
	t.Helper()
	fake := &intakeIssueFake{}
	fake.labeled.Store(true)
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+githubTestToken {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Bad credentials")
			return
		}
		switch {
		case r.URL.Path == "/user":
			writeJSON(w, http.StatusOK, map[string]any{"login": "octo-user", "id": 4242, "name": "Octo User"})
		case r.Method == http.MethodGet && strings.EqualFold(r.URL.Path, "/repos/octo/gadgets/issues") && r.URL.Query().Get("labels") == "":
			_, _ = w.Write([]byte("[" + issueOneJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/gadgets/issues":
			if status := int(fake.issueStatus.Load()); status != 0 {
				if fake.issueRateLimited.Load() {
					w.Header().Set("X-RateLimit-Remaining", "0")
				}
				writeError(w, status, "failed", "GitHub answered with an error")
				return
			}
			if fake.forbidden.Load() {
				writeError(w, http.StatusForbidden, "forbidden", "Resource not accessible by personal access token")
				return
			}
			if r.URL.Query().Get("labels") != "factory" || r.URL.Query().Get("state") != "open" {
				writeError(w, http.StatusBadRequest, "bad_query", "unexpected query")
				return
			}
			if !fake.labeled.Load() {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte("[" + issueOneJSON + "]"))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/gadgets/issues/1":
			_, _ = w.Write([]byte(strings.ReplaceAll(issueOneJSON, "octo/gadgets", "Octo/Gadgets")))
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/octo/gadgets/issues/1/labels/factory":
			fake.mu.Lock()
			fake.removed = append(fake.removed, r.URL.Path)
			fake.mu.Unlock()
			fake.labeled.Store(false)
			_, _ = w.Write([]byte(`[]`))
		case strings.HasPrefix(r.URL.Path, "/repos/"):
			writeJSON(w, http.StatusOK, map[string]any{"default_branch": "main", "permissions": map[string]bool{"push": true, "pull": true}})
		default:
			writeError(w, http.StatusNotFound, "not_found", "Not Found")
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *intakeIssueFake) removedLabels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

func intakeCall(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	h.ServeAsDashboardOperator(response, request)
	return response
}

func TestIssueIntakeNeedsDurableStore(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/intake", ""},
		{http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`},
	} {
		response := intakeCall(h, call.method, call.path, call.body)
		if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"durable_store_required"`) {
			t.Fatalf("%s %s: %d %s", call.method, call.path, response.Code, response.Body.String())
		}
	}
}

func TestIssueIntakeSubmitterGetsNotFound(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/v1/intake", nil)
	h.ServeAsDashboardSubmitter(response, request, restserver.Principal{ID: "alice", Role: "submitter"})
	if response.Code != http.StatusNotFound {
		t.Fatalf("submitter intake read: %d %s", response.Code, response.Body.String())
	}
}

func newPostgresIntakeFixture(t *testing.T) (*restjobs.PostgresStore, *Handler) {
	t.Helper()
	store, h, _ := newPostgresIntakeFixtureDB(t)
	return store, h
}

// newPostgresIntakeFixtureDB also returns the raw connection, so a test can inject a database fault.
func newPostgresIntakeFixtureDB(t *testing.T) (*restjobs.PostgresStore, *Handler, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL issue intake tests")
	}
	admin, err := openAPIPostgresDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	var schemaBytes [12]byte
	if _, err := rand.Read(schemaBytes[:]); err != nil {
		t.Fatal(err)
	}
	schema := "factory_intake_test_" + hex.EncodeToString(schemaBytes[:])
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(4)
	store, err := restjobs.NewPostgresStore(db, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 64, MaxEventsPerJob: 8, MaxTaskBytes: 4096})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })

	dir := t.TempDir()
	secretPath := filepath.Join(dir, "model-key-secret")
	if err := os.WriteFile(secretPath, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret, err := restserver.LoadModelKeySecret(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	key, err := restserver.LoadAPIKey(writeAPIKey(t, testAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(store, key, Config{
		MaxRequestBodyBytes: 8192,
		MaxTaskBytes:        4096,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		DashboardOperatorID: "admin",
		ModelKeySecret:      secret,
		GitHubTokenFile:     filepath.Join(dir, "github-token.json"),
		GitHubProjectsFile:  filepath.Join(dir, "projects.json"),
		Ready:               func() bool { return true },
		ReadyError:          func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, h, db
}

func TestPostgresGitHubWebhookPicker(t *testing.T) {
	store, h := newPostgresIntakeFixture(t)
	h.config.GitHubProjectsRemote = true
	fake := newIntakeIssueFake(t)
	h.github.apiBase = fake.server.URL
	connectGitHub(t, h, githubTestToken)
	owner, err := store.RegisterIntakeOwner(t.Context(), "octo/gadgets", "factory", restjobs.IntakeOwnerWebhook)
	if err != nil {
		t.Fatal(err)
	}
	h.config.GitHubWebhook = GitHubWebhookConfig{Secret: []byte(webhookTestSecret), TriggerLabel: "factory", Sources: map[string]string{"octo/gadgets": "widget"}, Owners: map[string]string{"octo/gadgets": "admin"}, Generations: map[string]int64{"octo/gadgets": owner.Generation}}
	body := `{"action":"labeled","label":{"name":"factory"},"repository":{"full_name":"Octo/Gadgets"},"issue":` + issueOneJSON + "}"
	first := githubWebhookRequest(h, body, "first", "issues", true)
	if first.Code != 202 || !strings.Contains(first.Body.String(), `"replayed":false`) {
		t.Fatalf("delivery: %d %s", first.Code, first.Body.String())
	}
	second := githubWebhookRequest(h, body, "second", "issues", true)
	if second.Code != 202 || !strings.Contains(second.Body.String(), "ignored") {
		t.Fatalf("repeat: %d %s", second.Code, second.Body.String())
	}
	h, err = New(store, h.key, h.config)
	if err != nil {
		t.Fatal(err)
	}
	h.github.apiBase = fake.server.URL
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != 201 {
		t.Fatal(response.Code)
	}
	path := "/v1/projects/gadgets/github-issues"
	existing := intakeCall(h, "POST", path, `{"repository":"octo/gadgets","number":1,"id":101}`)
	if existing.Code != 200 || !strings.Contains(existing.Body.String(), `"replayed":true`) {
		t.Fatalf("import: %d %s", existing.Code, existing.Body.String())
	}
	checkIssuePicker(t, h, store)
}

func checkIssuePicker(t *testing.T, h *Handler, store *restjobs.PostgresStore) {
	t.Helper()
	page, err := store.ListThreads(t.Context(), 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		t.Fatalf("tickets: %v %v", len(page.Threads), err)
	}
	listed := intakeCall(h, "GET", "/v1/projects/gadgets/github-issues", "")
	if listed.Code != 200 || !strings.Contains(listed.Body.String(), `"ticket":"`+page.Threads[0].ID+`"`) {
		t.Fatalf("picker: %d %s", listed.Code, listed.Body.String())
	}
}

func TestPostgresIssueIntakeReconnect(t *testing.T) {
	store, h := newPostgresIntakeFixture(t)
	ctx := t.Context()
	old, err := store.EnablePollerIntakeSource(ctx, "octo/gadgets", "factory", "admin")
	if err != nil {
		t.Fatal(err)
	}
	fake := newIntakeIssueFake(t)
	h.github.apiBase = fake.server.URL
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "Octo/Gadgets"); response.Code != http.StatusCreated {
		t.Fatal(response.Code)
	}
	if response := intakeCall(h, http.MethodGet, "/v1/intake", ""); !strings.Contains(response.Body.String(), `"enabled":true`) {
		t.Errorf("setting lost: %s", response.Body.String())
	}
	if err := h.pollIssueIntake(ctx); err != nil || threadCount(t, store) != 1 {
		t.Errorf("poll: %v", err)
	}
	checkIssuePicker(t, h, store)
	for _, enabled := range []bool{false, true} {
		response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", fmt.Sprintf(`{"enabled":%t,"label":"factory"}`, enabled))
		rows, err := store.ListIntakeSources(ctx)
		if response.Code != 200 || err != nil || len(rows) != 1 || rows[0].ID != old.ID || rows[0].Enabled != enabled {
			t.Fatalf("update %t: %v %+v", enabled, err, rows)
		}
	}
	if _, err := store.RegisterIntakeOwner(ctx, "Octo/Gadgets", "factory", restjobs.IntakeOwnerWebhook); err == nil {
		t.Error("second owner")
	}
	if _, err := store.EnablePollerIntakeSource(ctx, "Octo/Gadgets", "Factory", "admin"); err != nil {
		t.Fatal(err)
	}
	row, err := store.GetIntakeSource(ctx, "OCTO/GADGETS", "factory")
	if err != nil || row.Enabled {
		t.Errorf("old label not disabled: %+v %v", row, err)
	}
}

func TestPostgresIssueIntakeAdmitsLabelledIssueOnceAsOperator(t *testing.T) {
	store, h := newPostgresIntakeFixture(t)
	fake := newIntakeIssueFake(t)
	h.github.apiBase = fake.server.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", response.Code, response.Body.String())
	}
	ctx := context.Background()
	if err := h.pollIssueIntake(ctx); err != nil {
		t.Fatalf("first poll: %v", err)
	}
	if got := threadCount(t, store); got != 1 {
		t.Fatalf("threads after first poll = %d, want 1", got)
	}
	page, err := store.ListThreads(ctx, 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		t.Fatalf("list threads: %v %+v", err, page)
	}
	if page.Threads[0].Submitter != "admin" {
		t.Fatalf("thread submitter = %q, want the operator who enabled intake", page.Threads[0].Submitter)
	}
	if err := h.pollIssueIntake(ctx); err != nil {
		t.Fatalf("repeat poll: %v", err)
	}
	if got := threadCount(t, store); got != 1 {
		t.Fatalf("threads after repeat poll = %d, want 1 (no duplicate)", got)
	}
	if removed := fake.removedLabels(); len(removed) != 1 {
		t.Fatalf("trigger label removals = %v, want one", removed)
	}
}

func threadCount(t *testing.T, store *restjobs.PostgresStore) int {
	t.Helper()
	page, err := store.ListThreads(context.Background(), 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(page.Threads)
}

func TestPostgresIssueIntakeFailsClosedWhenOtherAdapterOwnsLabel(t *testing.T) {
	store, h := newPostgresIntakeFixture(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if _, err := store.RegisterIntakeOwner(context.Background(), "octo/gadgets", "factory", restjobs.IntakeOwnerWebhook); err != nil {
		t.Fatal(err)
	}
	response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "intake_owner_conflict") || !strings.Contains(response.Body.String(), "Ask your administrator.") {
		t.Fatalf("enable against webhook owner: %d %s", response.Code, response.Body.String())
	}
	if rows, err := store.ListIntakeSources(context.Background()); err != nil || len(rows) != 0 {
		t.Fatalf("a rejected enable must not save a setting: %v %+v", err, rows)
	}
	if got := threadCount(t, store); got != 0 {
		t.Fatalf("threads = %d, want 0", got)
	}
}

// A failure after the owner row is written must roll the owner back too, so no
// owner is left registered without its dashboard setting; a retry then converges.
func TestPostgresIssueIntakeRollsBackOwnerWhenSettingWriteFails(t *testing.T) {
	store, h, db := newPostgresIntakeFixtureDB(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if _, err := db.Exec(`CREATE FUNCTION fail_intake_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected write failure'; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_intake_write BEFORE INSERT ON factory_intake_sources FOR EACH ROW EXECUTE FUNCTION fail_intake_write()`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("enable with failing write: %d %s", response.Code, response.Body.String())
	}
	if _, err := store.GetIntakeOwner(ctx, "octo/gadgets", "factory"); !errors.Is(err, restjobs.ErrIntakeOwnerNotRegistered) {
		t.Fatalf("owner after failed enable = %v, want not registered", err)
	}
	if rows, err := store.ListIntakeSources(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("setting after failed enable: %v %+v", err, rows)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_intake_write ON factory_intake_sources`); err != nil {
		t.Fatal(err)
	}
	if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
		t.Fatalf("retry after the fault clears: %d %s", response.Code, response.Body.String())
	}
	owner, err := store.GetIntakeOwner(ctx, "octo/gadgets", "factory")
	if err != nil || owner.Kind != restjobs.IntakeOwnerPoller || owner.Generation != 1 {
		t.Fatalf("owner after retry = %+v, %v; want one poller registration", owner, err)
	}
}

func TestPostgresIssueIntakeReportsIssuesPermissionAsLastError(t *testing.T) {
	_, h := newPostgresIntakeFixture(t)
	fake := newIntakeIssueFake(t)
	h.github.apiBase = fake.server.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", response.Code, response.Body.String())
	}
	fake.forbidden.Store(true)
	if err := h.pollIssueIntake(context.Background()); err == nil {
		t.Fatal("forbidden poll succeeded")
	}
	response := intakeCall(h, http.MethodGet, "/v1/intake", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"last_error":"issues_forbidden"`) {
		t.Fatalf("list after 403: %d %s", response.Code, response.Body.String())
	}
}

func TestPostgresIssueIntakeReportsTokenAndRateLimitAsOwnLastErrors(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		rateLimited bool
		code        string
	}{
		{"unauthorized", http.StatusUnauthorized, false, "token_rejected"},
		{"too many requests", http.StatusTooManyRequests, false, "rate_limited"},
		{"forbidden with rate limit headers", http.StatusForbidden, true, "rate_limited"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, h := newPostgresIntakeFixture(t)
			fake := newIntakeIssueFake(t)
			h.github.apiBase = fake.server.URL
			h.github.client = &http.Client{Timeout: time.Second}
			connectGitHub(t, h, githubTestToken)
			if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
				t.Fatalf("add: %d %s", response.Code, response.Body.String())
			}
			if response := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); response.Code != http.StatusOK {
				t.Fatalf("enable: %d %s", response.Code, response.Body.String())
			}
			fake.issueStatus.Store(int32(tc.status))
			fake.issueRateLimited.Store(tc.rateLimited)
			if err := h.pollIssueIntake(context.Background()); err == nil {
				t.Fatal("failed poll succeeded")
			}
			response := intakeCall(h, http.MethodGet, "/v1/intake", "")
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"last_error":"`+tc.code+`"`) {
				t.Fatalf("list after %d: %d %s", tc.status, response.Code, response.Body.String())
			}
		})
	}
}

func TestPostgresIssueIntakeRejectsNonOperatorAndBadLabel(t *testing.T) {
	_, h := newPostgresIntakeFixture(t)
	fake := newFakeGitHub(t)
	h.github.apiBase = fake.URL
	h.github.client = &http.Client{Timeout: time.Second}
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	response := httptest.NewRecorder()
	h.ServeAsDashboardSubmitter(response, httptest.NewRequest(http.MethodPut, "/v1/intake/gadgets", strings.NewReader(`{"enabled":true,"label":"factory"}`)), restserver.Principal{ID: "alice", Role: "submitter"})
	if response.Code != http.StatusNotFound {
		t.Fatalf("submitter enable: %d %s", response.Code, response.Body.String())
	}
	if bad := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":" factory"}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("padded label: %d %s", bad.Code, bad.Body.String())
	}
	for _, label := range []string{"needs,review", "bad\\u0001label", ""} {
		body := `{"enabled":true,"label":"` + label + `"}`
		if bad := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", body); bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "exactly as it appears on GitHub") {
			t.Fatalf("label %q: %d %s", label, bad.Code, bad.Body.String())
		}
	}
	if missing := intakeCall(h, http.MethodPut, "/v1/intake/nope", `{"enabled":true,"label":"factory"}`); missing.Code != http.StatusNotFound {
		t.Fatalf("unknown alias: %d %s", missing.Code, missing.Body.String())
	}
}

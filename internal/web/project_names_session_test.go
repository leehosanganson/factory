package restweb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// accessStore can fail to read the project access, and counts the reads.
type accessStore struct {
	*restjobs.SQLiteStore
	fail  bool
	reads int
}

func (s *accessStore) ProjectAccess(ctx context.Context) (restjobs.ProjectAccessState, error) {
	s.reads++
	if s.fail {
		return restjobs.ProjectAccessState{AllOpen: true}, errors.New("the database is away")
	}
	return s.SQLiteStore.ProjectAccess(ctx)
}

// The sign-in answer and the session name only the projects the person may open.
func TestSessionNamesTheProjectsThePersonMayOpen(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	sqlite, err := restjobs.OpenSQLiteStore(filepath.Join(directory, "names.db"), restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 4, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlite.CloseStore() })
	store := &accessStore{SQLiteStore: sqlite}
	handler := testWebHandlerWithProvider(t, store, "", func(config *restapi.Config) {
		config.RepositoryAliases["secret"] = struct{}{}
	})
	answers := func(token string) (signIn, session *httptest.ResponseRecorder) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/login", strings.NewReader(url.Values{"token": {token}}.Encode()))
		request.Header.Set("Origin", "https://factory.example")
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		signIn = httptest.NewRecorder()
		handler.ServeHTTP(signIn, request)
		read := httptest.NewRequest(http.MethodGet, "https://factory.example/ui/session", nil)
		for _, cookie := range signIn.Result().Cookies() {
			read.AddCookie(cookie)
		}
		session = httptest.NewRecorder()
		handler.ServeHTTP(session, read)
		return signIn, session
	}
	want := func(when, token, limited string, projects ...string) {
		t.Helper()
		store.reads = 0
		signIn, session := answers(token)
		for name, response := range map[string]*httptest.ResponseRecorder{"sign-in": signIn, "session": session} {
			var reply struct {
				Repositories   []string `json:"repositories"`
				FolderProjects []string `json:"folder_projects"`
				Limited        []string `json:"limited_projects"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil || response.Code != http.StatusOK || !slices.Equal(reply.Repositories, projects) || reply.FolderProjects == nil || reply.Limited == nil || strings.Join(reply.Limited, " ") != limited {
				t.Errorf("%s: %s = %d %s, want %v and the limited %q", when, name, response.Code, response.Body, projects, limited)
			}
		}
		if store.reads != 2 {
			t.Errorf("%s: two answers read the access %d times, want once each", when, store.reads)
		}
	}
	limit := func(revision int64, members ...string) {
		t.Helper()
		if _, err := sqlite.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{
			Alias: "secret", Limited: true, Members: members, Revision: revision, KnownAliases: []string{"widget", "secret"}, ChangedBy: "admin",
		}); err != nil {
			t.Fatal(err)
		}
	}
	const alice, admin = "submitter-test-token", "web-test-token"
	want("no limit", alice, "", "secret", "widget")
	limit(0)
	want("not a member", alice, "", "widget")
	want("admin", admin, "secret", "secret", "widget")
	limit(1, "alice")
	want("member", alice, "secret", "secret", "widget")

	// A failed read is an error, never fewer names and never "signed out". The admin still signs in.
	store.fail = true
	want("admin without the access", admin, "", "secret", "widget")
	signIn, session := answers(alice)
	for name, response := range map[string]*httptest.ResponseRecorder{"sign-in": signIn, "session": session} {
		if body := response.Body.String(); response.Code != http.StatusServiceUnavailable || strings.Contains(body, "secret") || strings.Contains(body, "widget") || strings.Contains(body, "authenticated") {
			t.Errorf("%s without the access = %d %s, want 503", name, response.Code, body)
		}
	}
}

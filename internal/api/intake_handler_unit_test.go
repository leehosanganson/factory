package restapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/issue/poller"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// intakeUnitStore is an in-memory intakeStore for handler tests that do not need
// PostgreSQL. Methods it does not override panic through the nil embedded interfaces.
type intakeUnitStore struct {
	restjobs.Manager
	restjobs.IntakeSourceStore
	poller.Store

	mu        sync.Mutex
	sources   []restjobs.IntakeSource
	owner     restjobs.IntakeOwner
	ownerErr  error
	enableErr error
	saveErr   error
	listErr   error
	guardErr  error
	checks    []string
}

func (s *intakeUnitStore) ListIntakeSources(context.Context) ([]restjobs.IntakeSource, error) {
	return s.sources, s.listErr
}

func (s *intakeUnitStore) GetIntakeSource(_ context.Context, source, label string) (restjobs.IntakeSource, error) {
	for _, row := range s.sources {
		if row.SourceRepository == source && row.TriggerLabel == label {
			return row, nil
		}
	}
	return restjobs.IntakeSource{}, restjobs.ErrNotFound
}

func (s *intakeUnitStore) SaveIntakeSource(_ context.Context, source, label, owner string, enabled bool) (restjobs.IntakeSource, error) {
	if s.saveErr != nil {
		return restjobs.IntakeSource{}, s.saveErr
	}
	return restjobs.IntakeSource{SourceRepository: source, TriggerLabel: label, Owner: owner, Enabled: enabled}, nil
}

func (s *intakeUnitStore) EnablePollerIntakeSource(_ context.Context, source, label, owner string) (restjobs.IntakeSource, error) {
	if s.enableErr != nil {
		return restjobs.IntakeSource{}, s.enableErr
	}
	return restjobs.IntakeSource{SourceRepository: source, TriggerLabel: label, Owner: owner, Enabled: true}, nil
}

func (s *intakeUnitStore) GetIntakeOwner(context.Context, string, string) (restjobs.IntakeOwner, error) {
	return s.owner, s.ownerErr
}

func (s *intakeUnitStore) AcquireIssuePollerGuard(context.Context) (*restjobs.IssuePollerGuard, error) {
	if s.guardErr != nil {
		return nil, s.guardErr
	}
	return &restjobs.IssuePollerGuard{}, nil
}

func (s *intakeUnitStore) RecordIntakeSourceCheck(_ context.Context, _, _ string, _ time.Time, lastError string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checks = append(s.checks, lastError)
	return nil
}

// ClearIntakeTokenErrors mirrors the PostgreSQL store: it forgets token-class errors and keeps the others.
func (s *intakeUnitStore) ClearIntakeTokenErrors(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sources {
		if s.sources[i].LastError == intakeTokenCode || s.sources[i].LastError == intakeForbidCode {
			s.sources[i].LastError = ""
		}
	}
	return nil
}

func (s *intakeUnitStore) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.checks...)
}

// newIntakeUnitHandler connects GitHub, adds octo/gadgets as project "gadgets", and then swaps in the fake store.
func newIntakeUnitHandler(t *testing.T, store *intakeUnitStore) *Handler {
	t.Helper()
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	h.manager = store
	return h
}

func TestIntakeSettingsReadAndWriteWithFakeStore(t *testing.T) {
	store := &intakeUnitStore{sources: []restjobs.IntakeSource{
		{SourceRepository: "octo/gadgets", TriggerLabel: "old", Enabled: false, CreatedAt: time.Now().Add(-time.Hour)},
		{SourceRepository: "octo/gadgets", TriggerLabel: "factory", Enabled: true, LastError: "issues_forbidden"},
		{SourceRepository: "octo/other", TriggerLabel: "factory", Enabled: true},
	}}
	h := newIntakeUnitHandler(t, store)

	list := intakeCall(h, http.MethodGet, "/v1/intake", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"label":"factory"`) || !strings.Contains(list.Body.String(), `"last_error":"issues_forbidden"`) {
		t.Fatalf("list enabled row: %d %s", list.Code, list.Body.String())
	}

	enable := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`)
	if enable.Code != http.StatusOK || !strings.Contains(enable.Body.String(), `"enabled":true`) {
		t.Fatalf("enable: %d %s", enable.Code, enable.Body.String())
	}

	store.enableErr = restjobs.ErrIntakeOwnerConflict
	if conflict := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "intake_owner_conflict") {
		t.Fatalf("owner conflict: %d %s", conflict.Code, conflict.Body.String())
	}
	store.enableErr = errors.New("database unavailable")
	if failed := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":true,"label":"factory"}`); failed.Code != http.StatusInternalServerError || strings.Contains(failed.Body.String(), "database unavailable") {
		t.Fatalf("enable failure: %d %s", failed.Code, failed.Body.String())
	}
	store.enableErr = nil

	off := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":false,"label":"nothing-saved"}`)
	if off.Code != http.StatusOK || !strings.Contains(off.Body.String(), `"enabled":false`) {
		t.Fatalf("disable unsaved label: %d %s", off.Code, off.Body.String())
	}
	off = intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":false,"label":"factory"}`)
	if off.Code != http.StatusOK || !strings.Contains(off.Body.String(), `"enabled":false`) {
		t.Fatalf("disable saved label: %d %s", off.Code, off.Body.String())
	}
	store.saveErr = errors.New("database unavailable")
	if failed := intakeCall(h, http.MethodPut, "/v1/intake/gadgets", `{"enabled":false,"label":"factory"}`); failed.Code != http.StatusInternalServerError {
		t.Fatalf("disable save failure: %d %s", failed.Code, failed.Body.String())
	}
	store.saveErr = nil

	store.listErr = errors.New("database unavailable")
	if failed := intakeCall(h, http.MethodGet, "/v1/intake", ""); failed.Code != http.StatusInternalServerError {
		t.Fatalf("list failure: %d %s", failed.Code, failed.Body.String())
	}
}

func TestIntakePollRecordsOwnerProjectAndBusyStates(t *testing.T) {
	cases := []struct {
		name   string
		source restjobs.IntakeSource
		setup  func(*intakeUnitStore)
		want   string
	}{
		{
			name:   "owner moved to the webhook",
			source: restjobs.IntakeSource{SourceRepository: "octo/gadgets", TriggerLabel: "factory", Enabled: true},
			setup:  func(s *intakeUnitStore) { s.owner = restjobs.IntakeOwner{Kind: restjobs.IntakeOwnerWebhook} },
			want:   intakeOwnerCode,
		},
		{
			name:   "project no longer connected",
			source: restjobs.IntakeSource{SourceRepository: "octo/removed", TriggerLabel: "factory", Enabled: true},
			setup:  func(s *intakeUnitStore) { s.owner = restjobs.IntakeOwner{Kind: restjobs.IntakeOwnerPoller} },
			want:   intakeNoProjectCode,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &intakeUnitStore{sources: []restjobs.IntakeSource{tc.source}}
			tc.setup(store)
			store.guardErr = nil
			h := newIntakeUnitHandler(t, store)
			if err := h.pollIssueIntake(context.Background()); err == nil {
				t.Fatal("poll with a failed source succeeded")
			}
			if got := store.recorded(); len(got) != 1 || got[0] != tc.want {
				t.Fatalf("recorded checks = %v, want [%s]", got, tc.want)
			}
		})
	}
}

func TestIntakePollReportsBusyWhenAnotherPollerOwnsTheDatabase(t *testing.T) {
	store := &intakeUnitStore{
		sources:  []restjobs.IntakeSource{{SourceRepository: "octo/gadgets", TriggerLabel: "factory", Enabled: true}},
		guardErr: errors.New("advisory lock busy"),
	}
	h := newIntakeUnitHandler(t, store)
	if err := h.pollIssueIntake(context.Background()); err == nil || !strings.Contains(err.Error(), "another issue poller") {
		t.Fatalf("poll error = %v", err)
	}
	if got := store.recorded(); len(got) != 1 || got[0] != intakeBusyCode {
		t.Fatalf("recorded checks = %v, want [%s]", got, intakeBusyCode)
	}
}

func TestIntakePollDoesNothingWithoutEnabledSourcesOrToken(t *testing.T) {
	store := &intakeUnitStore{sources: []restjobs.IntakeSource{{SourceRepository: "octo/gadgets", TriggerLabel: "factory", Enabled: false}}}
	h := newIntakeUnitHandler(t, store)
	if err := h.pollIssueIntake(context.Background()); err != nil {
		t.Fatalf("poll with only disabled sources: %v", err)
	}
	if got := store.recorded(); len(got) != 0 {
		t.Fatalf("recorded checks = %v, want none", got)
	}
}

func TestIntakeTaskBytesUsesConfiguredLimitWithinBounds(t *testing.T) {
	cases := []struct{ configured, want int }{
		{configured: 0, want: intakeDefaultTask},
		{configured: 1 << 20, want: intakeDefaultTask},
		{configured: 4096, want: 4096},
	}
	for _, tc := range cases {
		h := &Handler{config: Config{MaxTaskBytes: tc.configured}}
		if got := h.intakeTaskBytes(); got != tc.want {
			t.Fatalf("MaxTaskBytes %d: intakeTaskBytes = %d, want %d", tc.configured, got, tc.want)
		}
	}
}

func TestRunIssueIntakeReturnsWhenContextEnds(t *testing.T) {
	store := &intakeUnitStore{}
	h := newIntakeUnitHandler(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go h.RunIssueIntake(ctx, done, nil)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunIssueIntake did not return after cancel")
	}
}

func TestConnectingGitHubAgainClearsOnlyTokenErrorsOnIntakeSettings(t *testing.T) {
	store := &intakeUnitStore{sources: []restjobs.IntakeSource{
		{SourceRepository: "octo/gadgets", TriggerLabel: "factory", Enabled: true, LastError: intakeTokenCode},
		{SourceRepository: "octo/gadgets", TriggerLabel: "bugs", Enabled: true, LastError: intakeRateCode},
	}}
	h := newIntakeUnitHandler(t, store)
	connectGitHub(t, h, githubTestToken)

	list := intakeCall(h, http.MethodGet, "/v1/intake", "")
	body := list.Body.String()
	if list.Code != http.StatusOK || strings.Contains(body, intakeTokenCode) {
		t.Fatalf("token error survived a new connection: %d %s", list.Code, body)
	}
	if !strings.Contains(body, `"last_error":"`+intakeRateCode+`"`) {
		t.Fatalf("a rate limit error was cleared by a new connection: %s", body)
	}
}

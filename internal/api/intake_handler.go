package restapi

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/issue/poller"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	intakePollInterval  = time.Minute
	intakeFirstPoll     = 5 * time.Second
	intakePollJitter    = 5 * time.Second
	intakeMaxBackoff    = 15 * time.Minute
	intakeMaxBackoffExp = 4
	intakeDefaultTask   = 256 << 10
	intakeDefaultLabel  = "factory"
	intakeRegistryBytes = 256 << 20
	intakeBatchSize     = 25
	intakeBusyCode      = "poller_busy"
	intakeCheckCode     = "check_failed"
	intakeForbidCode    = "issues_forbidden"
	intakeNoProjectCode = "project_disconnected"
	intakeOwnerCode     = "owner_changed"
	intakeConflictText  = "Another Factory process already watches this label. Ask your administrator."
)

// intakeStore is the PostgreSQL surface behind issue intake. SQLite and memory
// stores do not implement it, so the handler answers durable_store_required.
type intakeStore interface {
	restjobs.IntakeSourceStore
	poller.Store
	GetIntakeOwner(ctx context.Context, source, label string) (restjobs.IntakeOwner, error)
	RegisterIntakeOwner(ctx context.Context, source, label string, kind restjobs.IntakeOwnerKind) (restjobs.IntakeOwner, error)
	AcquireIssuePollerGuard(ctx context.Context) (*restjobs.IssuePollerGuard, error)
}

// intakeSourceView is what the Settings page shows for one connected project.
type intakeSourceView struct {
	Alias         string     `json:"alias"`
	Repository    string     `json:"repository"`
	Label         string     `json:"label"`
	Enabled       bool       `json:"enabled"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	LastError     string     `json:"last_error"`
}

func isIntakePath(path string) bool {
	return path == "/v1/intake" || strings.HasPrefix(path, "/v1/intake/")
}

// intakeDashboardRoute lists the issue intake calls the operator dashboard may make.
func intakeDashboardRoute(path, method string) bool {
	return path == "/v1/intake" && method == http.MethodGet || strings.HasPrefix(path, "/v1/intake/") && method == http.MethodPut
}

func (h *Handler) intakeStore(w http.ResponseWriter) (intakeStore, bool) {
	store, ok := h.manager.(intakeStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "durable_store_required", "Issue intake requires PostgreSQL persistence.")
		return nil, false
	}
	return store, true
}

func (h *Handler) serveIntake(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	path := r.URL.Path
	if path == "/v1/intake" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		store, ok := h.intakeStore(w)
		if !ok {
			return
		}
		h.listIntake(w, r, store)
		return
	}
	alias := strings.TrimPrefix(path, "/v1/intake/")
	if alias == "" || strings.Contains(alias, "/") {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if r.Method != http.MethodPut {
		methodNotAllowed(w, http.MethodPut)
		return
	}
	store, ok := h.intakeStore(w)
	if !ok {
		return
	}
	h.putIntake(w, r, store, alias)
}

func (h *Handler) listIntake(w http.ResponseWriter, r *http.Request, store intakeStore) {
	sources, err := store.ListIntakeSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "intake_failed", "Factory could not read issue intake settings.")
		return
	}
	views := []intakeSourceView{}
	if h.github != nil {
		_, _, _, projects := h.github.snapshot()
		for _, project := range projects {
			views = append(views, intakeViewFor(project, sources))
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Sources []intakeSourceView `json:"sources"`
	}{views})
}

// intakeViewFor shows every connected project. An enabled setting wins over a
// disabled one; otherwise the most recent setting is shown, or an off default.
func intakeViewFor(project GitHubProject, sources []restjobs.IntakeSource) intakeSourceView {
	var chosen *restjobs.IntakeSource
	for _, source := range sources {
		if source.SourceRepository != project.Repository {
			continue
		}
		if chosen == nil || source.Enabled || !chosen.Enabled {
			picked := source
			chosen = &picked
		}
	}
	if chosen == nil {
		return intakeSourceView{Alias: project.Alias, Repository: project.Repository, Label: intakeDefaultLabel}
	}
	return intakeView(project.Alias, *chosen)
}

func intakeView(alias string, source restjobs.IntakeSource) intakeSourceView {
	return intakeSourceView{Alias: alias, Repository: source.SourceRepository, Label: source.TriggerLabel, Enabled: source.Enabled, LastCheckedAt: source.LastCheckedAt, LastError: source.LastError}
}

func (h *Handler) putIntake(w http.ResponseWriter, r *http.Request, store intakeStore, alias string) {
	var input struct {
		Enabled bool   `json:"enabled"`
		Label   string `json:"label"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, 4096) {
		return
	}
	if !validIntakeLabel(input.Label) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Enter the label exactly as it appears on GitHub, such as factory.")
		return
	}
	project, _, ok := h.githubProject(alias)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	ctx := r.Context()
	if !input.Enabled {
		h.setIntake(w, ctx, store, project, input.Label, false)
		return
	}
	if _, connected := h.github.currentToken(); !connected {
		writeError(w, http.StatusConflict, "github_not_connected", "Connect GitHub before turning on issue intake.")
		return
	}
	if err := h.claimIntakeOwner(ctx, store, project.Repository, input.Label); err != nil {
		if errors.Is(err, restjobs.ErrIntakeOwnerConflict) || errors.Is(err, errIntakeOwnedElsewhere) {
			writeError(w, http.StatusConflict, "intake_owner_conflict", intakeConflictText)
			return
		}
		writeError(w, http.StatusInternalServerError, "intake_failed", "Factory could not turn on issue intake.")
		return
	}
	h.setIntake(w, ctx, store, project, input.Label, true)
}

var errIntakeOwnedElsewhere = errors.New("intake-owner pair is owned by another adapter or process")

// claimIntakeOwner registers the poller owner only for a pair nobody owns yet,
// or for a pair this dashboard already manages. Anything else fails closed.
func (h *Handler) claimIntakeOwner(ctx context.Context, store intakeStore, source, label string) error {
	_, rowErr := store.GetIntakeSource(ctx, source, label)
	managed := rowErr == nil
	if rowErr != nil && !errors.Is(rowErr, restjobs.ErrNotFound) {
		return rowErr
	}
	owner, err := store.GetIntakeOwner(ctx, source, label)
	if errors.Is(err, restjobs.ErrIntakeOwnerNotRegistered) {
		_, err := store.RegisterIntakeOwner(ctx, source, label, restjobs.IntakeOwnerPoller)
		return err
	}
	if err != nil {
		return err
	}
	if owner.Kind != restjobs.IntakeOwnerPoller || !managed {
		return errIntakeOwnedElsewhere
	}
	return nil
}

func (h *Handler) setIntake(w http.ResponseWriter, ctx context.Context, store intakeStore, project GitHubProject, label string, enabled bool) {
	if !enabled {
		_, err := store.GetIntakeSource(ctx, project.Repository, label)
		if errors.Is(err, restjobs.ErrNotFound) {
			writeJSON(w, http.StatusOK, intakeSourceView{Alias: project.Alias, Repository: project.Repository, Label: label})
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "intake_failed", "Factory could not turn off issue intake.")
			return
		}
		saved, err := store.SaveIntakeSource(ctx, project.Repository, label, h.config.DashboardOperatorID, false)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "intake_failed", "Factory could not turn off issue intake.")
			return
		}
		writeJSON(w, http.StatusOK, intakeView(project.Alias, saved))
		return
	}
	// Only one label per repository is active; the previous one is turned off first.
	sources, err := store.ListIntakeSources(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "intake_failed", "Factory could not turn on issue intake.")
		return
	}
	for _, other := range sources {
		if other.SourceRepository == project.Repository && other.TriggerLabel != label && other.Enabled {
			if _, err := store.SaveIntakeSource(ctx, other.SourceRepository, other.TriggerLabel, other.Owner, false); err != nil {
				writeError(w, http.StatusInternalServerError, "intake_failed", "Factory could not turn on issue intake.")
				return
			}
		}
	}
	row, err := store.SaveIntakeSource(ctx, project.Repository, label, h.config.DashboardOperatorID, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "intake_failed", "Factory could not turn on issue intake.")
		return
	}
	writeJSON(w, http.StatusOK, intakeView(project.Alias, row))
}

func validIntakeLabel(label string) bool {
	if label == "" || len(label) > 100 || strings.TrimSpace(label) != label {
		return false
	}
	for _, r := range label {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// RunIssueIntake polls enabled issue intake settings in this process until ctx
// ends. Each cycle holds the PostgreSQL poller guard, so a separate CLI poller
// cannot run at the same time. Failed cycles back off, with jitter.
func (h *Handler) RunIssueIntake(ctx context.Context, done chan<- struct{}, logger *log.Logger) {
	defer close(done)
	failures := 0
	delay := intakeFirstPoll
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		err := h.pollIssueIntake(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			if logger != nil {
				logger.Printf("issue intake check failed; it will be retried")
			}
		} else {
			failures = 0
		}
		delay = intakeNextDelay(failures)
	}
}

func intakeNextDelay(failures int) time.Duration {
	base := intakePollInterval
	if failures > 0 {
		base = min(intakePollInterval<<min(failures-1, intakeMaxBackoffExp), intakeMaxBackoff)
	}
	return base + rand.N(intakePollJitter)
}

// pollIssueIntake runs one cycle over every enabled setting for a connected project.
func (h *Handler) pollIssueIntake(ctx context.Context) error {
	store, ok := h.manager.(intakeStore)
	if !ok || h.github == nil {
		return nil
	}
	token, connected := h.github.currentToken()
	if !connected {
		return nil
	}
	sources, err := store.ListIntakeSources(ctx)
	if err != nil {
		return errors.New("read issue intake settings")
	}
	enabled := make([]restjobs.IntakeSource, 0, len(sources))
	for _, source := range sources {
		if source.Enabled {
			enabled = append(enabled, source)
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	guard, err := store.AcquireIssuePollerGuard(ctx)
	if err != nil {
		for _, source := range enabled {
			_ = store.RecordIntakeSourceCheck(ctx, source.SourceRepository, source.TriggerLabel, h.now().UTC(), intakeBusyCode)
		}
		return errors.New("another issue poller owns the database")
	}
	defer guard.Close()
	provider, err := poller.NewGitHub(token)
	if err != nil {
		return errors.New("GitHub issue intake token is invalid")
	}
	_, _, _, projects := h.github.snapshot()
	var failed bool
	for _, source := range enabled {
		code := h.pollIntakeSource(ctx, store, provider, projects, source)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if code != "" {
			failed = true
		}
	}
	if failed {
		return errors.New("issue intake check failed")
	}
	return nil
}

func (h *Handler) pollIntakeSource(ctx context.Context, store intakeStore, provider poller.Provider, projects []GitHubProject, source restjobs.IntakeSource) string {
	code := intakeCheckCode
	alias := ""
	for _, project := range projects {
		if project.Repository == source.SourceRepository {
			alias = project.Alias
		}
	}
	owner, ownerErr := store.GetIntakeOwner(ctx, source.SourceRepository, source.TriggerLabel)
	switch {
	case alias == "":
		code = intakeNoProjectCode
	case ownerErr != nil || owner.Kind != restjobs.IntakeOwnerPoller:
		code = intakeOwnerCode
	default:
		cfg := poller.Config{
			Sources:       map[string]string{source.SourceRepository: alias},
			Trigger:       source.TriggerLabel,
			BatchSize:     intakeBatchSize,
			TaskBytes:     h.intakeTaskBytes(),
			RegistryBytes: intakeRegistryBytes,
		}
		p := poller.Poller{Config: cfg, Generation: map[string]int64{source.SourceRepository: owner.Generation}, Provider: provider, Store: store, Principal: source.Owner}
		err := p.PollOnce(ctx)
		switch {
		case err == nil:
			code = ""
		case errors.Is(err, poller.ErrIssuesForbidden):
			code = intakeForbidCode
		case ctx.Err() != nil:
			return intakeCheckCode
		}
	}
	if err := store.RecordIntakeSourceCheck(ctx, source.SourceRepository, source.TriggerLabel, h.now().UTC(), code); err != nil && ctx.Err() == nil {
		return intakeCheckCode
	}
	return code
}

func (h *Handler) intakeTaskBytes() int {
	if h.config.MaxTaskBytes > 0 && h.config.MaxTaskBytes <= 256<<10 {
		return h.config.MaxTaskBytes
	}
	return intakeDefaultTask
}

package restapi

import (
	"context"
	"errors"
	"log"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

func (h *Handler) pollGitHubChecks(ctx context.Context) {
	store, ok := h.manager.(*restjobs.PostgresStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for i := 0; i < 8 && ctx.Err() == nil; i++ {
		w, err := store.ClaimGitHubWait(ctx)
		if err != nil || w == nil {
			return
		}
		snapshot, err := store.GetThread(w.Thread)
		if err != nil {
			return
		}
		result := h.readGitHubChecks(ctx, *w, snapshot)
		if err = store.FinishGitHubWait(ctx, *w, result); err != nil {
			return
		}
	}
}

func (h *Handler) readGitHubChecks(ctx context.Context, w restjobs.GitHubWait, snapshot restjobs.ThreadSnapshot) *restjobs.GitHubChecks {
	job, sha := w.Delivery(snapshot)
	if job == nil || job.Provider == nil {
		return &restjobs.GitHubChecks{State: "stale"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p := job.Provider
	result, err := h.githubPublisherFor(*job).GitHubChecks(ctx, p.Repository, p.Number, p.Branch, sha)
	var permission restprovider.MissingCheckPermission
	if errors.As(err, &permission) {
		if _, seen := h.checkWarnings.LoadOrStore(permission, true); !seen {
			log.Printf("GitHub check wait skipped: missing %s permission", permission)
		}
		return nil
	}
	if err != nil {
		return &restjobs.GitHubChecks{State: "offline"}
	}
	return result
}

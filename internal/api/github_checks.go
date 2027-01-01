package restapi

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/leehosanganson/factory/internal/checkoutput"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/secretscan"
)

func (h *Handler) pollGitHubChecks(ctx context.Context) {
	store, ok := h.manager.(*restjobs.PostgresStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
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
	p, publisher := job.Provider, h.githubPublisherFor(*job)
	read := func() *restjobs.GitHubChecks {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		result, err := publisher.GitHubChecks(ctx, p.Repository, p.Number, p.Branch, sha)
		if h.missingCheckPermission(err, "GitHub check wait skipped") {
			return nil
		}
		if err != nil {
			return &restjobs.GitHubChecks{State: "offline"}
		}
		return result
	}
	first := read()
	if first == nil || first.State != "failed" {
		return first
	}
	h.readCheckOutput(ctx, publisher, p.Repository, first)
	// Reading the logs takes a moment. A rerun can be green by now, and a new commit makes this old news.
	again := read()
	if again == nil || again.State != "failed" {
		return again
	}
	if !copyOutput(again.Failed, first.Failed) {
		// More checks finished meanwhile. Look again soon, so that one correction gets all of them.
		return &restjobs.GitHubChecks{State: "waiting"}
	}
	return again
}

// missingCheckPermission reports a permission that the GitHub credential lacks, and logs it once.
func (h *Handler) missingCheckPermission(err error, effect string) bool {
	var permission restprovider.MissingCheckPermission
	if !errors.As(err, &permission) {
		return false
	}
	if _, seen := h.checkWarnings.LoadOrStore(permission, true); !seen {
		log.Printf("%s: missing %s permission", effect, permission)
	}
	return true
}

// maxCheckLogs bounds the logs of one correction. Any other failed check keeps its name and link.
const maxCheckLogs = 5

func (h *Handler) readCheckOutput(ctx context.Context, publisher *restprovider.GitHubPublisher, repository string, checks *restjobs.GitHubChecks) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	logs := 0
	for i := range checks.Failed {
		f := &checks.Failed[i]
		if !f.Blocking() {
			continue
		}
		f.NoOutput = "unavailable"
		if logs++; f.LogID == 0 || logs > maxCheckLogs {
			continue
		}
		text, err := publisher.CheckLog(ctx, repository, *f)
		if h.missingCheckPermission(err, "GitHub check output skipped") {
			f.NoOutput = "permission"
		} else if err == nil {
			f.Output, f.OutputTruncated, f.NoOutput = checkEvidence(ctx, text)
		}
	}
}

// checkEvidence makes the end of a log safe to keep: plain text, bounded, and all or nothing when the
// scan finds a secret or cannot finish. It scans before it cuts, so half a secret is never kept.
func checkEvidence(ctx context.Context, text string) (string, bool, string) {
	missing := "unavailable"
	output, truncated := checkoutput.Clean(text, restjobs.VerificationFailed, func(plain string) string {
		if plain == "" || secretscan.Scan(ctx, []secretscan.Piece{{Path: "log", First: 1, Text: plain}}).Clean() {
			return plain
		}
		missing = "secret"
		return ""
	})
	if output == "" {
		return "", false, missing
	}
	return output, truncated, ""
}

// copyOutput reports whether the same checks still fail, and gives them the output that was read.
func copyOutput(to, from []restjobs.GitHubFailure) bool {
	from = slices.DeleteFunc(from, func(f restjobs.GitHubFailure) bool { return !f.Blocking() })
	for i := range to {
		if !to[i].Blocking() {
			continue
		}
		f := to[i]
		if len(from) == 0 || from[0].Name != f.Name || from[0].URL != f.URL || from[0].LogID != f.LogID {
			return false
		}
		to[i], from = from[0], from[1:]
	}
	return len(from) == 0
}

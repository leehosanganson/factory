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

// checkTimes shares one poll out, so that slow answers never use up the time to save a result.
type checkTimes struct {
	poll, read, save time.Duration
}

var defaultCheckTimes = checkTimes{poll: 25 * time.Second, read: 7 * time.Second, save: 3 * time.Second}

func (h *Handler) pollGitHubChecks(ctx context.Context) {
	store, ok := h.manager.(*restjobs.PostgresStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, h.checkTimes.poll)
	defer cancel()
	end, _ := ctx.Deadline()
	// A ticket that cannot get both of its reads and the save waits for the next poll.
	for i := 0; i < 8 && time.Until(end) > 2*h.checkTimes.read+h.checkTimes.save; i++ {
		w, err := store.ClaimGitHubWait(ctx)
		if err != nil || w == nil {
			return
		}
		snapshot, err := store.GetThread(w.Thread)
		if err != nil {
			return
		}
		result := h.readGitHubChecks(ctx, *w, snapshot, end.Add(-h.checkTimes.save))
		if err = store.FinishGitHubWait(ctx, *w, result); err != nil {
			return
		}
	}
}

func (h *Handler) readGitHubChecks(ctx context.Context, w restjobs.GitHubWait, snapshot restjobs.ThreadSnapshot, end time.Time) *restjobs.GitHubChecks {
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	job, sha := w.Delivery(snapshot)
	if job == nil || job.Provider == nil {
		return &restjobs.GitHubChecks{State: "stale"}
	}
	p, publisher := job.Provider, h.githubPublisherFor(*job)
	read := func() *restjobs.GitHubChecks {
		ctx, cancel := context.WithTimeout(ctx, h.checkTimes.read)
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
	if first == nil || first.State != "failed" || first.Reason == "closed" {
		return first
	}
	// The logs get what the final read leaves over.
	logs, stop := context.WithDeadline(ctx, end.Add(-h.checkTimes.read))
	asked := h.readCheckOutput(logs, publisher, p.Repository, first)
	stop()
	if !asked || !w.CanCorrect(snapshot, first) {
		return first
	}
	// Reading the logs takes a moment. A rerun can be green by now, and a new commit makes this old news.
	again := read()
	if again == nil || again.State != "failed" || again.Reason == "closed" {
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

// readCheckOutput reports whether it asked GitHub for a log.
func (h *Handler) readCheckOutput(ctx context.Context, publisher *restprovider.GitHubPublisher, repository string, checks *restjobs.GitHubChecks) bool {
	logs := 0
	for i := range checks.Failed {
		f := &checks.Failed[i]
		if !f.Blocking() {
			continue
		}
		f.NoOutput = "unavailable"
		if f.LogID == 0 || logs == maxCheckLogs {
			continue
		}
		logs++
		text, err := publisher.CheckLog(ctx, repository, *f)
		if h.missingCheckPermission(err, "GitHub check output skipped") {
			f.NoOutput = "permission"
		} else if err == nil {
			f.Output, f.OutputTruncated, f.NoOutput = checkEvidence(ctx, text)
		}
	}
	return logs > 0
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

package runtime

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

const ticketCleanupInterval = time.Hour

var commitIDPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// ticketLocks has one lock for each ticket. Runs, replies and deliveries share it; only the removal of the ticket's
// copy needs it alone. One process is enough: a Worker with a native agent already holds the lock of its state folder.
var ticketLocks sync.Map

func ticketLock(id string) *sync.RWMutex {
	lock, _ := ticketLocks.LoadOrStore(id, new(sync.RWMutex))
	return lock.(*sync.RWMutex)
}

// cleanTickets removes the copies of finished tickets, at start and then every hour. Asking about each copy that is
// still here also covers tickets that finished while the Worker was off, or before Factory cleaned up at all.
func (c *remoteWorkerClient) cleanTickets(ctx context.Context, config restserver.RemoteWorkerConfig) {
	tick := time.NewTicker(ticketCleanupInterval)
	defer tick.Stop()
	for ctx.Err() == nil {
		c.sweepTickets(ctx, config)
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// finishedTicket is the Controller's word that a ticket is finished. Sent lists the commits that surely arrived.
type finishedTicket struct {
	Thread      string    `json:"thread_id"`
	Repository  string    `json:"repository"`
	Sent        []string  `json:"sent_commits"`
	CompletedAt time.Time `json:"completed_at"`
}

func (t finishedTicket) equal(other finishedTicket) bool {
	return t.Thread == other.Thread && t.Repository == other.Repository && slices.Equal(t.Sent, other.Sent) && t.CompletedAt.Equal(other.CompletedAt)
}

// finishedTicket asks about one copy. False means the copy stays. An error means that the Controller gave no usable
// answer; an older one does not know the question.
func (c *remoteWorkerClient) finishedTicket(ctx context.Context, id string) (finishedTicket, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteWorkerHTTPTimeout)
	defer cancel()
	var reply finishedTicket
	code, err := c.do(ctx, http.MethodPost, "/v1/worker/cleanup", map[string]string{"id": id}, &reply)
	if err != nil {
		return finishedTicket{}, false, err
	}
	if code == http.StatusNoContent {
		return finishedTicket{}, false, nil
	}
	if code != http.StatusOK || !remoteWorkerJobIDPattern.MatchString(reply.Thread) || reply.Repository == "" || reply.Sent == nil || reply.CompletedAt.IsZero() {
		return finishedTicket{}, false, errors.New("malformed cleanup answer")
	}
	return reply, true, nil
}

func (c *remoteWorkerClient) sweepTickets(ctx context.Context, config restserver.RemoteWorkerConfig) {
	retention, err := time.ParseDuration(cmp.Or(config.WorkspaceRetention, restserver.DefaultWorkspaceRetention))
	if err != nil || retention < 0 {
		return
	}
	base, err := serverResultsBase()
	if err != nil {
		return
	}
	projects, err := os.ReadDir(base)
	if err != nil {
		return
	}
	var kept []string
	defer func() {
		if len(kept) > 0 {
			log.Printf("ticket cleanup: kept the files of finished tickets %v: not sent, or unclear", kept)
		}
	}()
	for _, project := range projects {
		if !project.IsDir() || !remoteWorkerTokenPattern.MatchString(project.Name()) {
			continue
		}
		threads := filepath.Join(base, project.Name(), "threads")
		if info, err := os.Lstat(threads); err != nil || !info.IsDir() {
			continue
		}
		if err := restworkspace.FinishRemovals(threads); err != nil {
			log.Print("ticket cleanup: could not finish an earlier removal")
		}
		copies, err := os.ReadDir(threads)
		if err != nil {
			continue
		}
		for _, entry := range copies {
			id := entry.Name()
			if !entry.IsDir() || !remoteWorkerJobIDPattern.MatchString(id) {
				continue
			}
			ticket, finished, err := c.finishedTicket(ctx, id)
			if err != nil || ctx.Err() != nil {
				return // Without the Controller nothing is known. Ask again in an hour.
			}
			if !finished || aliasDirectory(ticket.Repository) != project.Name() || time.Since(ticket.CompletedAt) < retention {
				continue
			}
			if err := c.removeTicket(ctx, config, threads, id, ticket); err != nil {
				kept = append(kept, id)
			}
		}
	}
}

// removeTicket removes one copy. A run, a reply or a delivery that has the lock wins; one that comes later waits, and
// then finds no copy.
func (c *remoteWorkerClient) removeTicket(ctx context.Context, config restserver.RemoteWorkerConfig, threads, id string, ticket finishedTicket) error {
	lock := ticketLock(ticket.Thread)
	if !lock.TryLock() {
		return nil
	}
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return restworkspace.RemoveTicket(threads, id, func(ws restworkspace.Workspace) bool {
		if !ticketWorkSent(ctx, config, ws, ticket) {
			return false
		}
		// The ticket can have been opened again since the first answer.
		now, finished, err := c.finishedTicket(ctx, id)
		return err == nil && finished && now.equal(ticket) && ctx.Err() == nil
	})
}

// ticketWorkSent reports whether everything in the copy exists elsewhere: every commit of every branch was sent, or is
// in the person's own project, and no file differs from the last commit. Files that Git ignores are not work, as when
// sending. The copy's own published mark is no proof: it moves before a push is confirmed.
func ticketWorkSent(ctx context.Context, config restserver.RemoteWorkerConfig, ws restworkspace.Workspace, ticket finishedTicket) bool {
	git := func(env []string, args ...string) (string, error) {
		return remoteChangesOutput(remoteChangesGit(ctx, ws.WorktreePath, env, args...))
	}
	head, env, cleanup, err := remoteDownloadIndex(ctx, ws.WorktreePath)
	if err != nil {
		return false
	}
	defer cleanup()
	for _, index := range [][]string{nil, env} {
		if _, err := git(index, "diff-index", "--quiet", "--cached", "--no-ext-diff", head, "--"); err != nil {
			return false
		}
	}
	known := []string{ws.SourceRevision.Commit}
	for _, commit := range ticket.Sent {
		if copyHasCommit(ctx, ws.WorktreePath, commit) {
			known = append(known, commit)
		}
	}
	if config.ProjectsFolder != "" {
		if folder, err := openProjectsFolder(config.ProjectsFolder); err == nil && folder.HoldsCommit(ctx, ticket.Repository, head) {
			known = append(known, head)
		}
	}
	unsent, err := git(nil, append([]string{"rev-list", "--max-count=1", "HEAD", "--all", "--not"}, known...)...)
	return err == nil && unsent == ""
}

func copyHasCommit(ctx context.Context, worktree, commit string) bool {
	return commitIDPattern.MatchString(commit) && remoteChangesGit(ctx, worktree, nil, "cat-file", "-e", commit+"^{commit}").Run() == nil
}

// sentBase is where the check for secrets starts. A copy made after a removal does not have the commit that was sent
// earlier, so everything since the copy's own start is checked.
func sentBase(ctx context.Context, ws restworkspace.Workspace, published string) string {
	if copyHasCommit(ctx, ws.WorktreePath, published) {
		return published
	}
	return ws.SourceRevision.Commit
}

package runtime

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

const ticketCleanupInterval = time.Hour

var commitIDPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// Runs, replies and deliveries share a ticket lock unless the copy can be removed or replaced.
// A Worker with a native agent already holds the lock of its state folder.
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

// finishedTicket is the Controller's word that a ticket is finished. ID is the copy that was asked about. Sent lists the
// commits that surely arrived.
type finishedTicket struct {
	ID          string    `json:"id"`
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
	// The ticket's ID chooses the lock and the commits are the proof, so one wrong field makes the whole answer worthless.
	if code != http.StatusOK || reply.ID != id || !remoteWorkerJobIDPattern.MatchString(reply.Thread) || reply.Repository == "" || reply.Sent == nil || reply.CompletedAt.IsZero() ||
		slices.ContainsFunc(reply.Sent, func(commit string) bool { return !commitIDPattern.MatchString(commit) }) {
		return finishedTicket{}, false, errors.New("malformed cleanup answer")
	}
	return reply, true, nil
}

func (c *remoteWorkerClient) sweepTickets(ctx context.Context, config restserver.RemoteWorkerConfig) {
	retention, err := time.ParseDuration(cmp.Or(config.WorkspaceRetention, restserver.DefaultWorkspaceRetention))
	if err != nil || retention < 0 {
		return
	}
	base, err := ServerResultsBase()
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
			log.Printf("ticket cleanup: kept the files of finished tickets: %q", kept) // Quoted: an agent can have named a folder.
		}
	}()
	// Preparations need no Controller answer. Finish this pass even when the
	// first ticket lookup below fails or stalls.
	var directories []string
	for _, project := range projects {
		if !project.IsDir() || !remoteWorkerTokenPattern.MatchString(project.Name()) {
			continue
		}
		threads := filepath.Join(base, project.Name(), "threads")
		if info, err := os.Lstat(threads); err != nil || !info.IsDir() {
			continue
		}
		if err := restworkspace.CleanPreparations(threads, ""); err != nil {
			log.Printf("ticket cleanup: could not remove an interrupted preparation: %q", err)
		}
		directories = append(directories, threads)
	}
	for _, threads := range directories {
		project := filepath.Base(filepath.Dir(threads))
		if err := restworkspace.FinishRemovals(threads); err != nil {
			log.Printf("ticket cleanup: could not finish an earlier removal: %q", err)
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
			if !finished || AliasDirectory(ticket.Repository) != project || time.Since(ticket.CompletedAt) < retention {
				continue
			}
			if err := c.removeTicket(ctx, config, threads, id, ticket); err != nil {
				kept = append(kept, id+": "+err.Error())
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
		return ticketWorkSent(ctx, config, ws, ticket)
	}, func() bool {
		// The ticket can have been opened again since the first answer.
		now, finished, err := c.finishedTicket(ctx, id)
		return err == nil && finished && now.equal(ticket) && ctx.Err() == nil
	})
}

// ticketWorkSent reports whether everything in the copy exists elsewhere: every commit that a branch, a stash or the
// reflog still reaches was sent, or is in the person's own project, and no file differs from the last commit. Files that
// Git ignores are not work, as when sending. The copy's own published mark is no proof: it moves before a push is
// confirmed. A submodule can hold work of its own, so a copy with one stays.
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
	for _, list := range [][]string{{"ls-tree", "-r", "-z", head}, {"ls-files", "--stage", "-z"}} {
		entries, err := git(nil, list...)
		if err != nil || strings.HasPrefix(entries, "160000 ") || strings.Contains(entries, "\x00160000 ") {
			return false
		}
	}
	// A sent commit that is missing here, such as one of another Worker, proves nothing. Only what this copy still has
	// counts, and without a sent commit that is nothing beyond its start.
	known := []string{ws.SourceRevision.Commit}
	for _, commit := range ticket.Sent {
		if copyHasCommit(ctx, ws.WorktreePath, commit) {
			known = append(known, commit)
		}
	}
	if config.ProjectsFolder != "" {
		folder, err := openProjectsFolder(config.ProjectsFolder)
		if err != nil || folder.BorrowsObjects(ticket.Repository) {
			return false
		}
		if folder.HoldsCommit(ctx, ticket.Repository, head) {
			known = append(known, head)
		}
	}
	allSent := func(from ...string) bool {
		cmd := remoteChangesGit(ctx, ws.WorktreePath, nil, slices.Concat([]string{"rev-list", "--max-count=1"}, from, []string{"--not"}, known)...)
		var doubts bytes.Buffer // Git only warns about a reflog entry that it cannot read.
		cmd.Stderr = &doubts
		unsent, err := cmd.Output()
		return err == nil && len(unsent)+doubts.Len() == 0
	}
	// Factory sent one commit in place of these, because a secret was in their history but not in their result. An agent
	// can write such a record too, so it counts only when both commits hold the same files.
	sameFiles := func(sent, replaced string) bool {
		want, err := git(nil, "rev-parse", "--verify", sent+"^{tree}")
		if err != nil {
			return false
		}
		tree, err := git(nil, "rev-parse", "--verify", replaced+"^{tree}")
		return err == nil && tree == want
	}
	joins, err := git(nil, "for-each-ref", "--format=%(refname:lstrip=3) %(objectname)", restworker.JoinedRefs)
	if err != nil {
		return false
	}
	pending := strings.Fields(joins)
	for i := 0; i+1 < len(pending); i += 2 {
		if commitIDPattern.MatchString(pending[i]) && allSent(pending[i]) && sameFiles(pending[i], pending[i+1]) {
			known = append(known, pending[i+1])
			pending = slices.Delete(pending, i, i+2)
			i = -2 // Its history can have an earlier one.
		}
	}
	return allSent("HEAD", "--all", "--reflog")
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

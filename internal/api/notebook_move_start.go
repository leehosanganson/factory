package restapi

import (
	"context"
	"log"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	moveTimeout  = 5 * time.Minute
	moveMinPause = time.Minute
	moveMaxPause = time.Hour
	// moveDuplicatePause is longer than a restart of one of two Workers with the same notebook, so that a copy does not
	// move only because the other compute was away for a moment.
	moveDuplicatePause = 10 * time.Minute
	moveDatabaseAway   = "Factory could not ask the database."
	moveTaken          = "Another project already uses this name. Rename this folder."
)

// moveTry is what the server remembers of a folder that it may still have to move. The mutex of notebookRegistry guards it.
type moveTry struct {
	last, next time.Time
	pause      time.Duration
	// seen is the compute, its start and the state of the folder at the last look. A change there is worth an early try.
	seen   string
	reason string
	logged map[string]bool
}

// early lets the next try come soon, but not within a minute of the last one.
func (t *moveTry) early() {
	t.pause = 0
	if soon := t.last.Add(moveMinPause); soon.Before(t.next) {
		t.next = soon
	}
}

// moveFolders moves one notebook that still lives in a Worker's folder into the database, when one may be tried now. Each
// report of a Worker calls it, so it needs no clock of its own.
func (h *Handler) moveFolders() {
	n := h.notebooks
	if h.notes == nil || !n.move.TryLock() {
		return
	}
	project, ok := h.nextMove()
	if !ok {
		n.move.Unlock()
		return
	}
	go func() {
		defer n.move.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), moveTimeout)
		defer cancel()
		h.moveFolder(ctx, project)
	}()
}

// nextMove picks the folder that waits longest.
func (h *Handler) nextMove() (project FolderProject, ok bool) {
	f, n := h.folders, h.notebooks
	f.mu.Lock()
	now := f.now()
	// A second compute with the same notebook gets time to report after this server started.
	if !f.settling.IsZero() && now.Before(f.settling.Add(folderReportTTL)) {
		f.mu.Unlock()
		return project, false
	}
	projects, _ := f.knownLocked(nil)
	seen, twice := map[string]string{}, map[string]bool{}
	for _, p := range projects {
		worker, _ := f.holderLocked(p.Name)
		seen[p.Name] = strings.Join([]string{worker, f.workers[worker].bootID, p.State}, " ")
		_, reason := f.moveHolderLocked(p.Name)
		twice[p.Name] = reason == moveDuplicate
	}
	f.mu.Unlock()

	n.mu.Lock()
	defer n.mu.Unlock()
	if n.tries == nil {
		n.tries = map[string]*moveTry{}
	}
	var first *moveTry
	for _, p := range projects {
		// A scan does not say what a folder is that Factory cannot use.
		if p.State == string(projectsfolder.StateReady) && p.Kind != projectsfolder.NotebookKind {
			continue
		}
		try := n.tries[p.Name]
		if try == nil {
			try = &moveTry{logged: map[string]bool{}}
			n.tries[p.Name] = try
		}
		if try.seen != seen[p.Name] {
			try.seen = seen[p.Name]
			if try.reason != moveDuplicate {
				try.early()
			}
		}
		if twice[p.Name] && try.reason == moveDuplicate {
			try.next = now.Add(moveDuplicatePause) // The pause starts when one of them is gone.
		}
		if !try.next.After(now) && (first == nil || try.next.Before(first.next)) {
			first, project = try, p
		}
	}
	if first == nil {
		return project, false
	}
	first.last, first.next = now, now.Add(moveMinPause)
	return project, true
}

// retryMove is for what a person did that may be what the notebook waited for.
func (n *notebookRegistry) retryMove(name string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if try := n.tries[name]; try != nil {
		try.last = n.now()
		try.early()
	}
}

// moveSettled puts off a folder that is no notebook, or whose notebook is in the database.
func (n *notebookRegistry) moveSettled(name string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.tries[name].reason, n.tries[name].next = "", n.now().Add(moveMaxPause)
}

// moveWaits keeps why a notebook stays in its folder, and logs each reason once. cheap is a reason that the server sees
// without asking the Worker, so it looks again in a minute. Otherwise the pause grows.
func (n *notebookRegistry) moveWaits(name string, status transferStatus, cheap bool) {
	n.setTransfer(name, status)
	n.mu.Lock()
	defer n.mu.Unlock()
	try := n.tries[name]
	try.reason = status.Message
	pause := moveMinPause
	if !cheap {
		try.pause = min(max(2*try.pause, moveMinPause), moveMaxPause)
		pause = try.pause
	}
	if status.Message == moveDuplicate {
		pause = moveDuplicatePause
	}
	try.next = n.now().Add(pause)
	if !try.logged[status.Message] {
		try.logged[status.Message] = true
		log.Printf("notebook: %q stays in its folder for now: %q", name, status.Message)
	}
}

func (h *Handler) moveFolder(ctx context.Context, project FolderProject) {
	n, name := h.notebooks, project.Name
	waits := func(reason string, cheap bool) {
		n.moveWaits(name, transferStatus{State: "folder", Message: reason}, cheap)
	}
	// Nobody knows yet whether a folder that Factory cannot use is a notebook, so the log does not name it.
	usable := project.State == string(projectsfolder.StateReady)
	databaseAway := func() {
		if usable {
			waits(moveDatabaseAway, false)
		}
	}
	release, free, err := h.notes.LockNotebookMoves(ctx)
	if err != nil {
		databaseAway()
		return
	}
	if !free {
		return // Another server moves a notebook. The next try is in a minute.
	}
	defer release()
	homes, err := readHomes(ctx, h.notes, name)
	if err != nil {
		databaseAway()
		return
	}
	if len(homes) > 0 {
		if homes[0].Copying {
			h.abortTransfer(name) // Whoever copied it held the lock, and is gone.
			return
		}
		n.mu.Lock()
		unsure := n.transfers[name].State == "unknown"
		n.mu.Unlock()
		if unsure {
			log.Printf("notebook: %q is in the database", name)
			n.setTransfer(name, transferStatus{State: "database"})
		}
		// A page open since before the move has its note now, also when another server moved it.
		h.retirePages(name)
		n.moveSettled(name)
		return
	}
	if !usable {
		if h.blockedNotebook(ctx, name) {
			waits(clipMessage(project.Reason), false)
		} else {
			n.moveSettled(name)
		}
		return
	}
	if reason := h.moveHindrance(ctx, name); reason != "" {
		waits(reason, true)
		return
	}
	title := name
	if projectsfolder.ValidNotebookTitle(project.Title) {
		title = project.Title
	}
	n.setTransfer(name, transferStatus{State: "checking"})
	status := h.transfer(ctx, name, title)
	if status.State == "database" {
		n.setTransfer(name, status)
		n.moveSettled(name)
		return
	}
	n.moveWaits(name, status, false)
}

// blockedNotebook asks the Worker whether a folder that Factory cannot use is a notebook. A folder the Worker cannot
// check either counts as none, so that an ordinary folder never appears in the log.
func (h *Handler) blockedNotebook(ctx context.Context, name string) bool {
	owner, reason := h.folders.moveHolder(name)
	if reason != "" {
		return false
	}
	_, reason = owner.list(ctx, h, name, projectsfolder.MoveRequest{})
	return reason == ""
}

// moveHindrance is why a notebook cannot move now, as far as the server knows without reading the folder.
func (h *Handler) moveHindrance(ctx context.Context, name string) string {
	if _, reason := h.folders.moveHolder(name); reason != "" {
		return reason
	}
	if h.folderTaken()(name) {
		return moveTaken // In the database nobody could rename it any more.
	}
	if h.config.FileStore == nil {
		return moveStorage
	}
	if h.live.typing(name) {
		return moveTyping
	}
	if reason := h.pendingUpload(name); reason != "" {
		return reason
	}
	reasons, err := h.moveRuns(ctx, name)
	if err != nil {
		return moveDatabaseAway
	}
	if len(reasons) > 0 {
		return reasons[0]
	}
	return ""
}

// moveRuns is the work of agents that a move waits for.
func (h *Handler) moveRuns(ctx context.Context, name string) (reasons []string, err error) {
	jobs, err := h.manager.UnfinishedJobs(ctx)
	for _, job := range jobs {
		if job.Request.Repository != name {
			continue
		}
		if job.Request.Combine != nil {
			reasons = append(reasons, projectsfolder.MoveUnfinished)
		}
		if job.Status == restjobs.StatusRunning {
			reasons = append(reasons, moveRunning)
		}
	}
	return reasons, err
}

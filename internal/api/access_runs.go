package restapi

import (
	"context"
	"errors"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Access gate for runs, deliveries, files, proof and usage.

func (h *Handler) filesStore() *restjobs.PostgresStore {
	store, _ := h.manager.(*restjobs.PostgresStore)
	return store
}

// filesOwner is only for a queued run the caller has already opened.
func (h *Handler) filesOwner(job, project string) (string, error) {
	store, ok := h.manager.(interface {
		FilesWorker(id string, notebook bool) (string, error)
	})
	if !ok {
		return "", nil
	}
	inDB, err := h.isDatabaseNotebook(context.Background(), project)
	if err != nil {
		return "", err
	}
	return store.FilesWorker(job, inDB)
}

func (v viewer) Usage(ctx context.Context, from, to time.Time) (restjobs.UsageTotals, error) {
	open, err := v.openProjects()
	if err != nil {
		return restjobs.UsageTotals{}, err
	}
	if !v.operator() {
		open = restjobs.OpenProjects{Aliases: v.Projects()}
	}
	return v.h.manager.Usage(ctx, open, from, to)
}

func (v viewer) returnedFiles(ctx context.Context, project, thread, name, job string) ([]restjobs.ReturnedFile, error) {
	store, ok := v.h.manager.(restjobs.ReturnedFileReader)
	if !ok || !v.CanOpen(project) {
		return nil, nil
	}
	return store.ReturnedFiles(ctx, project, thread, name, job)
}

// freshCopyStore limits the choice to holders who can read the queued run in full.
func (h *Handler) freshCopyStore(ticket restjobs.ThreadSnapshot, job restjobs.Snapshot, person string) *restjobs.PostgresStore {
	thread := ticket.Thread
	if thread.CompletedAt != nil || !restjobs.HoldsThread(person, thread.Submitter, thread.Owner) || !seesWholeJob(thread, job, person) {
		return nil
	}
	return h.filesStore()
}

// visibleCopies takes only terminal runs the caller sees in full.
func (h *Handler) visibleCopies(ctx context.Context, ids []string) map[string]restjobs.WorkCopy {
	var copies map[string]restjobs.WorkCopy
	if s, ok := h.manager.(interface {
		WorkCopies(context.Context, []string) (map[string]restjobs.WorkCopy, error)
	}); ok && len(ids) > 0 {
		copies, _ = s.WorkCopies(ctx, ids)
	}
	return copies
}

// Only request delivery for the latest run of an open ticket the caller holds.
type deliveryStore interface {
	Deliveries(context.Context, []string) (map[string]restjobs.Delivery, error)
	QueueDelivery(context.Context, string, bool) error
}

func (h *Handler) delivery(ctx context.Context, id string, admin bool) *deliveryView {
	return h.deliveries(ctx, []string{id}, admin)[id]
}
func (h *Handler) deliveries(ctx context.Context, ids []string, admin bool) map[string]*deliveryView {
	store, ok := h.manager.(deliveryStore)
	if !ok || h.config.RemoteWorkerAPI == nil || len(ids) == 0 {
		return nil
	}
	data, err := store.Deliveries(ctx, ids)
	if err != nil {
		return nil
	}
	views := make(map[string]*deliveryView, len(data))
	for id, d := range data {
		views[id] = h.deliveryView(id, d, admin)
	}
	return views
}

// The caller has already passed TicketOf and the ticket holder check.
func (h *Handler) queueDelivery(ctx context.Context, id string, check bool, commit, actor string) error {
	if commit != "" {
		store, ok := h.config.RemoteWorkerAPI.Store.(*restjobs.PostgresStore)
		if !ok {
			return restjobs.ErrInvalidTransition
		}
		return store.AllowDelivery(ctx, id, commit, actor)
	}
	return h.manager.(deliveryStore).QueueDelivery(ctx, id, check)
}

// Job reads a run the person may open: any for an operator, and for a submitter one they own or one that answers
// their comment while they still read its project.
func (v viewer) Job(id string) (restjobs.Snapshot, error) {
	if v.operator() {
		return v.h.manager.Get(id)
	}
	if _, err := v.openProjects(); err != nil {
		return restjobs.Snapshot{}, err
	}
	job, err := v.h.manager.GetForPrincipal(id, v.caller.ID)
	if errors.Is(err, restjobs.ErrNotFound) {
		job, err = v.replyJob(id)
	}
	return v.openedJob(job, err)
}

// openedJob hides a run whose project the person may not open, or whose ticket opensThread refuses, and the notes in
// notebooks they may not open.
func (v viewer) openedJob(job restjobs.Snapshot, err error) (restjobs.Snapshot, error) {
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	open, err := v.openProjects()
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	if !v.CanOpen(job.Request.Repository) {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	store, ok := v.h.manager.(restjobs.ThreadStore)
	job = v.withOpenNotes(job)
	if open.All || !ok {
		return job, nil
	}
	threadID, err := store.JobThreadID(context.Background(), job.ID)
	if err != nil {
		return restjobs.Snapshot{}, errThreadsUnavailable
	}
	if threadID != "" {
		if _, err := v.openedThread(store.GetThread(threadID)); err != nil {
			return restjobs.Snapshot{}, err
		}
	}
	return job, nil
}

// Only the API knows which projects a submitter can read. A requester who
// still has discussion access through the project keeps their own reply Job.
func (v viewer) replyJob(id string) (restjobs.Snapshot, error) {
	store, err := v.threads()
	if err != nil {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	job, err := store.Get(id)
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	if job.Submitter != v.caller.ID || job.Request.Reply == nil || !v.ReadsProject(job.Request.Repository) {
		return restjobs.Snapshot{}, restjobs.ErrNotFound
	}
	if _, err := store.GetThreadForRepositories(job.Request.Reply.ThreadID, []string{job.Request.Repository}); err != nil {
		return restjobs.Snapshot{}, err
	}
	return job, nil
}

// InterruptedIDs is the admin's recovery list, not a submitter's own jobs.
func (v viewer) InterruptedIDs(ctx context.Context) ([]string, error) {
	if !v.operator() {
		return nil, restjobs.ErrNotFound
	}
	reader, ok := v.h.manager.(interface {
		InterruptedIDs(context.Context) ([]string, error)
	})
	if !ok {
		return nil, nil
	} // Memory has no interrupted runs.
	return reader.InterruptedIDs(ctx)
}

// JobDetail is Job with the Worker and progress its history knows.
func (v viewer) JobDetail(id string) (restjobs.Snapshot, error) {
	job, err := v.Job(id)
	if err != nil {
		return restjobs.Snapshot{}, err
	}
	if history, err := v.h.manager.History(id); err == nil {
		if job.Worker == nil {
			job.Worker = history.Worker
		}
		if job.Progress == nil {
			job.Progress = history.Progress
		}
	}
	return job, nil
}

// JobHistory reads the events of a run that Job reads.
func (v viewer) JobHistory(id string) (restjobs.History, error) {
	if _, err := v.Job(id); err != nil {
		return restjobs.History{}, err
	}
	return v.h.manager.History(id)
}

// JobStream reads the state and events of a run that Job reads. It asks again at every call, so an open
// stream stops when the person may no longer read the run. It asks after the read: access that ends in between
// must not let the newest events out.
func (v viewer) JobStream(ctx context.Context, id string) (restjobs.Snapshot, restjobs.History, error) {
	job, history, err := v.h.manager.EventStreamState(ctx, id)
	if !v.operator() {
		if _, refused := v.fresh().Job(id); refused != nil {
			return restjobs.Snapshot{}, restjobs.History{}, refused
		}
	}
	return job, history, err
}

// OwnJobs lists the runs a submitter owns. The store leaves out what openedJob hides, before it cuts a page.
func (v viewer) OwnJobs(ctx context.Context, after, snapshot uint64, limit int) (restjobs.JobPage, error) {
	open, err := v.openProjects()
	if err != nil {
		return restjobs.JobPage{}, err
	}
	return v.h.manager.ListForPrincipal(ctx, v.caller.ID, open, after, snapshot, limit)
}

// DownloadJob reads a run whose files the person may take away. An operator can still download a run they
// started by assigning an agent, even when they do not hold the ticket. Other operators get no such access.
func (v viewer) DownloadJob(id string) (restjobs.Snapshot, error) {
	if !v.operator() {
		return v.Job(id)
	}
	job, err := v.h.manager.GetForPrincipal(id, v.caller.ID)
	if errors.Is(err, restjobs.ErrNotFound) {
		store, storeErr := v.threads()
		if storeErr != nil || !store.IsInitialThreadJob(id) {
			return restjobs.Snapshot{}, err
		}
		if job, err = store.Get(id); err != nil || job.Submitter != v.caller.ID {
			return restjobs.Snapshot{}, restjobs.ErrNotFound
		}
	}
	return v.openedJob(job, err)
}

// ticketProof only takes jobs from a ticket already opened by the viewer.
func (h *Handler) ticketProof(ctx context.Context, snapshot restjobs.ThreadSnapshot, callerID string) map[string][]restjobs.Proof {
	store, ok := h.manager.(restjobs.ProofStore)
	if !ok {
		return nil
	}
	var ids []string
	for _, job := range snapshot.Jobs {
		if canReadReply(snapshot.Thread, job, callerID) && !job.AwaitingAnswer() {
			ids = append(ids, job.ID)
		}
	}
	files, _ := store.Proofs(ctx, ids...)
	return files
}

func (v viewer) ticketProofData(ctx context.Context, id, key string) (restjobs.Proof, []byte, error) {
	snapshot, _, err := v.Thread(id)
	if err != nil {
		return restjobs.Proof{}, nil, err
	}
	for job, files := range v.h.ticketProof(ctx, snapshot, v.caller.ID) {
		for _, f := range files {
			if f.Key != key || f.Reason != "" {
				continue
			}
			data, err := v.h.manager.(restjobs.ProofStore).ProofData(ctx, job, key)
			if err != nil || f.MediaType == "" || restjobs.ProofType(data) != f.MediaType {
				return restjobs.Proof{}, nil, restjobs.ErrNotFound
			}
			return f, data, nil
		}
	}
	return restjobs.Proof{}, nil, restjobs.ErrNotFound
}

// jobWriter admits and stops runs without reading them. Who may stop one is decided by Job first.
type jobWriter interface {
	AdmitAs(idempotencyKey, principalID string, request restjobs.Request) (restjobs.Snapshot, bool, error)
	Cancel(id string) (restjobs.Snapshot, error)
}

func (h *Handler) jobWriter() jobWriter { return h.manager }

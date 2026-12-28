package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// threadAssetLine is an asset on a ticket: what a link shows of it, and who put it there.
type threadAssetLine struct {
	assetRow
	// By is left out when it is not known who added it.
	By        *assetAdder `json:"by,omitempty"`
	At        time.Time   `json:"at"`
	Removable bool        `json:"removable"`
}

// assetAdder is a person or an agent. ID is left out for a connected agent, which has no page of its own.
type assetAdder struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// pullRequestLine and downloadLine come from the runs of the ticket. They are not stored, so nobody can take them off.
type pullRequestLine struct {
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Number    int       `json:"number"`
	URL       string    `json:"url"`
	State     string    `json:"state,omitempty"`
	At        time.Time `json:"at"`
	Removable bool      `json:"removable"`
}

type downloadLine struct {
	Kind      string    `json:"kind"`
	JobID     string    `json:"job_id"`
	Files     int       `json:"files"`
	At        time.Time `json:"at"`
	Removable bool      `json:"removable"`
}

func anySlice[T any](items []T) []any {
	all := make([]any, len(items))
	for i, item := range items {
		all[i] = item
	}
	return all
}

// maxThreadAssets bounds the lines of one ticket.
const maxThreadAssets = 100

// threadAssets are the lines of a ticket the person has open, newest first. jobs are its runs as this answer shows them.
func (h *Handler) threadAssets(ctx context.Context, person viewer, snapshot restjobs.ThreadSnapshot, jobs []any) ([]any, error) {
	stored, err := person.threadAssets(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	self := h.ticketAssetID(snapshot.Thread.ID)
	stored = slices.DeleteFunc(stored, func(asset restjobs.ThreadAsset) bool { return assetID(asset.Number) == self })
	var lines []any
	var times []time.Time
	// The limit counts only what the person may open, so that it says nothing about the others.
	for batch := range slices.Chunk(stored, maxThreadAssets) {
		found, err := h.threadAssetLines(ctx, person, batch)
		if err != nil {
			return nil, err
		}
		for _, line := range found {
			lines, times = append(lines, line), append(times, line.At)
		}
		if len(lines) >= maxThreadAssets {
			break
		}
	}
	if line, at := h.resultLine(ctx, snapshot, person.caller.ID, jobs); line != nil {
		place := slices.IndexFunc(times, func(other time.Time) bool { return !other.After(at) })
		if place < 0 {
			place = len(lines)
		}
		lines = slices.Insert(lines, place, line)
	}
	return lines[:min(len(lines), maxThreadAssets)], nil
}

func (h *Handler) threadAssetLines(ctx context.Context, person viewer, stored []restjobs.ThreadAsset) ([]threadAssetLine, error) {
	numbers := make([]int64, len(stored))
	byID := make(map[string]restjobs.ThreadAsset, len(stored))
	for i, asset := range stored {
		numbers[i], byID[assetID(asset.Number)] = asset.Number, asset
	}
	list, err := h.namedAssets(ctx, person, numbers)
	if err != nil {
		return nil, err
	}
	lines := make([]threadAssetLine, len(list.Assets))
	for i, row := range list.Assets {
		asset := byID[row.AssetID]
		lines[i] = threadAssetLine{assetRow: row, By: h.assetAdder(asset), At: asset.AddedAt, Removable: true}
	}
	return lines, nil
}

func (h *Handler) assetAdder(asset restjobs.ThreadAsset) *assetAdder {
	by := assetAdder{ID: asset.AddedBy, Name: asset.AddedByName, Kind: asset.AddedByKind}
	switch {
	case by.Kind == "person":
		by.Name = h.PersonName(by.ID)
	case asset.Origin != restjobs.ThreadAssetRun:
		by.ID = ""
	}
	if by.Name == "" {
		by.Name = by.ID
	}
	if by.Name == "" {
		return nil
	}
	return &by
}

// resultLine is the ticket's current pull request or, without one, the download of its newest result. It shows only
// what the run in jobs, or its download, already gives this person.
func (h *Handler) resultLine(ctx context.Context, snapshot restjobs.ThreadSnapshot, callerID string, jobs []any) (any, time.Time) {
	summary := restjobs.SummarizeThread(snapshot)
	if summary.PullRequest != nil {
		job := h.pullRequestJob(snapshot)
		if job == nil {
			return nil, time.Time{}
		}
		at := slices.IndexFunc(snapshot.Jobs, func(one restjobs.Snapshot) bool { return one.ID == job.ID })
		pr := shownPullRequest(jobs[at])
		if pr == nil {
			return nil, time.Time{}
		}
		return pullRequestLine{Kind: "pull_request", Number: pr.Number, URL: pr.URL, State: pullRequestState(pr), At: job.UpdatedAt}, job.UpdatedAt
	}
	job := summary.Result
	if job == nil || !seesWholeJob(snapshot.Thread, *job, callerID) || !h.downloads.available(ctx, []string{job.ID})[job.ID] {
		return nil, time.Time{}
	}
	return downloadLine{Kind: "download", JobID: job.ID, Files: len(job.Verification.Changes), At: job.UpdatedAt}, job.UpdatedAt
}

func shownPullRequest(job any) *ownerPullRequest {
	switch job := job.(type) {
	case submitterThreadJobResponse:
		return job.PullRequest
	case teammateThreadJobResponse:
		return job.PullRequest
	case dashboardThreadJobResponse:
		return job.PullRequest
	case restjobs.Snapshot:
		if job.Provider != nil && job.Provider.URL != "" {
			return &ownerPullRequest{URL: job.Provider.URL, Number: job.Provider.Number}
		}
	}
	return nil
}

// pullRequestState is empty when GitHub was not asked about the pull request, or did not answer.
func pullRequestState(pr *ownerPullRequest) string {
	switch {
	case pr.Review == nil:
		return ""
	case pr.Review.State == "merged" || pr.Review.State == "closed":
		return pr.Review.State
	default:
		return "open"
	}
}

// threadAssetRequest reads the asset ID and the ticket of a change, or writes the refusal. The rights are those of the
// owner label. A ticket is never its own asset.
func (h *Handler) threadAssetRequest(w http.ResponseWriter, r *http.Request, person viewer, threadID, id string) (int64, bool) {
	number, ok := assetNumber(id)
	if !ok || !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return 0, false
	}
	if _, err := person.OwnThread(threadID); err != nil {
		h.writeManagerError(w, err)
		return 0, false
	}
	if h.ticketAssetID(threadID) == assetID(number) {
		writeError(w, http.StatusBadRequest, "invalid_request", "A ticket cannot be its own asset.")
		return 0, false
	}
	return number, true
}

// addThreadAsset puts an asset on a ticket. One that is there already stays as it is.
func (h *Handler) addThreadAsset(w http.ResponseWriter, r *http.Request, threadID, id string, caller restserver.Principal) {
	person := h.viewer(r, caller)
	number, ok := h.threadAssetRequest(w, r, person, threadID, id)
	if !ok {
		return
	}
	store, ok := h.threadWriter(w, person)
	if !ok {
		return
	}
	asked := restjobs.ThreadAsset{Number: number, AddedByKind: "person"}
	if agent, ok := actingAgent(r); ok {
		asked.AddedByKind, asked.AddedByName = "agent", agent.Name
	}
	lines, err := h.threadAssetLines(r.Context(), person, []restjobs.ThreadAsset{asked})
	if err == nil && len(lines) == 0 {
		err = restjobs.ErrNotFound
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	asset, err := store.AddThreadAssetAs(threadID, caller.ID, caller.Role == "operator", asked)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	line := lines[0]
	line.By, line.At = h.assetAdder(asset), asset.AddedAt
	writeJSON(w, http.StatusOK, line)
}

// removeThreadAsset takes an asset off a ticket and keeps the asset itself. A page that is gone can still be taken off.
func (h *Handler) removeThreadAsset(w http.ResponseWriter, r *http.Request, threadID, id string, caller restserver.Principal) {
	person := h.viewer(r, caller)
	number, ok := h.threadAssetRequest(w, r, person, threadID, id)
	if !ok {
		return
	}
	store, ok := h.threadWriter(w, person)
	if !ok {
		return
	}
	_, err := person.Asset(r.Context(), number)
	if err == nil {
		err = store.RemoveThreadAssetAs(threadID, caller.ID, caller.Role == "operator", number)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// linkMade puts what an agent's run made on the ticket of that run. It asks for no right to that ticket: a ticket records
// what its runs made, whoever started them. Each reader still sees only the assets they may open. by names the agent and
// the run, and refs differ. A ticket that is gone needs nothing.
func (h *Handler) linkMade(ctx context.Context, threadID string, by restjobs.ThreadAsset, refs ...restjobs.AssetRef) error {
	threads, ok := h.manager.(restjobs.ThreadStore)
	ids, numbered := h.manager.(restjobs.AssetIDStore)
	if !ok || !numbered || threadID == "" || len(refs) == 0 {
		return nil
	}
	numbers, err := ids.AssetNumbers(ctx, refs)
	if err != nil {
		return err
	}
	by.Origin, by.AddedByKind = restjobs.ThreadAssetRun, "agent"
	for _, ref := range refs {
		by.Number = numbers[ref]
		if err := threads.LinkThreadAsset(ctx, threadID, by); err != nil {
			if errors.Is(err, restjobs.ErrNotFound) {
				return nil
			}
			return err
		}
	}
	return nil
}

// linkKept puts the pages that a kept result added on the ticket of its run, with no right to the ticket asked, as in
// linkMade. A page counts when the changes recorded for the run list it and data, the Worker's answer, names it as added:
// the changes do not tell a new page from an edited one, and the answer may name any page. A Worker built before this
// names none. The pages are kept already, so a failure is only logged; pressing Keep again tries again.
func (h *Handler) linkKept(ctx context.Context, result restjobs.Snapshot, data json.RawMessage) {
	var answer struct {
		Added []string `json:"added"`
	}
	store, ok := h.manager.(restjobs.ThreadStore)
	if !ok || result.Verification == nil || json.Unmarshal(data, &answer) != nil {
		return
	}
	var refs []restjobs.AssetRef
	for _, change := range result.Verification.Changes {
		file := strings.TrimPrefix(change.Path, "pages/")
		ref := restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: result.Request.Repository + "/" + file}
		if projectsfolder.ValidPagePath(change.Path) && slices.Contains(answer.Added, file) && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishKeptTimeout)
	defer cancel()
	threadID, err := store.JobThreadID(ctx, ticketRun(result))
	if err == nil {
		name := agentCreditName(agentLabel(result.ClaimedAgent, h.agentStatuses()))
		err = h.linkMade(ctx, threadID, restjobs.ThreadAsset{AddedBy: result.ClaimedAgent, AddedByName: name, JobID: result.ID}, refs...)
	}
	if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
		log.Printf("notebook: the new pages of a kept result are not on its ticket: %v", err)
	}
}

// AgentTicket finds the ticket with this asset ID for a connected agent that wants to put a new asset on it. The rights
// are those of addThreadAsset. Anything that is not such a ticket is restjobs.ErrNotFound, so the answer tells nothing
// about it. link puts an asset on the ticket.
func (h *Handler) AgentTicket(ctx context.Context, principal restserver.Principal, agent ActingAgent, id string) (link func(ctx context.Context, assetID string) error, err error) {
	number, ok := assetNumber(id)
	if !ok {
		return nil, restjobs.ErrNotFound
	}
	person := h.viewerOf(principal)
	ticket, err := person.Asset(ctx, number)
	if err != nil {
		return nil, err
	}
	if ticket.Kind != restjobs.AssetTicket {
		return nil, restjobs.ErrNotFound
	}
	if _, err := person.OwnThread(ticket.ID); err != nil {
		return nil, err
	}
	return func(ctx context.Context, assetID string) error {
		made, ok := assetNumber(assetID)
		if !ok {
			return restjobs.ErrInvalidInput
		}
		// The rights may have changed while the asset was made.
		return h.viewerOf(principal).linkOwnThread(ctx, ticket.ID, restjobs.ThreadAsset{
			Number: made, Origin: restjobs.ThreadAssetTool, AddedBy: agent.ID, AddedByKind: "agent", AddedByName: agent.Name,
		})
	}, nil
}

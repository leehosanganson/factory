package restapi

import (
	"cmp"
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
	Group string `json:"group"`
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
	Group     string    `json:"group"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Number    int       `json:"number"`
	URL       string    `json:"url"`
	State     string    `json:"state,omitempty"`
	At        time.Time `json:"at"`
	Removable bool      `json:"removable"`
}

type returnedLine struct {
	Group     string    `json:"group"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Project   string    `json:"project"`
	AssetID   string    `json:"asset_id,omitempty"`
	At        time.Time `json:"at"`
	JobID     string    `json:"job_id"`
	Media     string    `json:"media,omitempty"`
	Size      int       `json:"size"`
	Refusal   string    `json:"refusal,omitempty"`
	Removable bool      `json:"removable"`
}

type downloadLine struct {
	Group     string    `json:"group"`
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

// maxThreadAssets bounds related assets, not the files attached to each comment.
const maxThreadAssets = 100

// threadAssets are the lines of a ticket the person has open, newest first. jobs are its runs as this answer shows them.
func (h *Handler) threadAssets(ctx context.Context, person viewer, snapshot restjobs.ThreadSnapshot, jobs []any) ([]any, error) {
	stored, err := person.threadAssets(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	entries, err := assetEntries(ctx, person, snapshot)
	if err != nil {
		return nil, err
	}
	self, _ := assetNumber(h.ticketAssetID(snapshot.Thread.ID))
	mentioned := ticketMentions(entries, self)
	stored = ticketLinks(stored, mentioned, self)

	var lines []any
	var times []time.Time
	var downloads []returnedLine
	project := restjobs.ThreadRepository(snapshot)
	if files, ok := h.manager.(restjobs.ReturnedFileReader); ok && person.CanOpen(project) {
		returned, err := files.ReturnedFiles(ctx, project, snapshot.Thread.ID, "", "")
		if err != nil {
			return nil, err
		}
		var refs []restjobs.AssetRef
		for _, file := range returned {
			if file.Media != "" {
				refs = append(refs, file.Ref())
			}
		}
		ids := h.assetIDs(refs...)
		for _, file := range returned {
			line := returnedLine{Group: "changed", Kind: "file", Title: file.Name, Project: project, At: file.Changed, JobID: file.Job, Media: file.Media, Size: file.Size, Refusal: file.Refusal}
			if file.Media != "" {
				line.AssetID = ids[file.Ref()]
			} else {
				line.Kind = "refusal"
			}
			downloads = append(downloads, line)
		}
	}
	// The limit counts only what the person may open, so that it says nothing about the others.
	for batch := range slices.Chunk(stored, maxThreadAssets) {
		found, err := h.threadAssetLines(ctx, person, batch)
		if err != nil {
			return nil, err
		}
		for _, line := range found {
			if _, linked := mentioned[line.AssetID]; linked {
				line.Removable = false
			}
			lines = append(lines, line)
			if line.Group == "changed" {
				times = append(times, line.At)
			}
		}
		if len(lines) >= maxThreadAssets {
			break
		}
	}
	if result, at := h.resultLines(ctx, snapshot, person.caller.ID, jobs); len(result) > 0 {
		place := slices.IndexFunc(times, func(other time.Time) bool { return !other.After(at) })
		if place < 0 {
			place = len(times)
		}
		lines = slices.Insert(lines, place, result...)
		for range result {
			times = slices.Insert(times, place, at)
		}
	}
	lines = lines[:min(len(lines), maxThreadAssets)]
	if len(downloads) == 0 {
		return lines, nil
	}
	// Both lists are newest first. Keep every comment's files outside the related-asset cap.
	merged := make([]any, 0, len(lines)+len(downloads))
	for i, line := range lines {
		for len(downloads) > 0 && (i >= len(times) || downloads[0].At.After(times[i])) {
			merged = append(merged, downloads[0])
			downloads = downloads[1:]
		}
		merged = append(merged, line)
	}
	for _, file := range downloads {
		merged = append(merged, file)
	}
	return merged, nil
}

func assetGroup(origin string) string {
	if origin == restjobs.ThreadAssetPerson || origin == "" {
		return "mentioned"
	}
	return "changed"
}

// Start with the same visible timeline as the discussion. A ticket without
// an initial run has its description on the ticket itself.
func assetEntries(ctx context.Context, person viewer, snapshot restjobs.ThreadSnapshot) ([]restjobs.ThreadEntry, error) {
	comments, replies, err := person.Entries(ctx, snapshot)
	if err != nil && !errors.Is(err, errThreadsUnavailable) {
		return nil, err
	}
	entries := timeline(snapshot, comments, replies, person.caller.ID)
	t := snapshot.Thread
	if t.Task != "" && restjobs.HoldsThread(person.caller.ID, t.Submitter, t.Owner) {
		entries = append([]restjobs.ThreadEntry{{Body: t.Task, CreatedAt: t.CreatedAt, Author: t.Submitter, AuthorKind: "person"}}, entries...)
	}
	return entries, nil
}

// The newest visible text supplies the credit, even for a link also added by hand.
func ticketMentions(entries []restjobs.ThreadEntry, self int64) map[string]restjobs.ThreadAsset {
	const maxMentions = 200
	mentions := make(map[string]restjobs.ThreadAsset)
	for _, entry := range slices.Backward(entries) {
		if len(mentions) >= maxMentions {
			break
		}
		restjobs.VisitAssetLinks(entry.Body, func(number int64) bool {
			id := assetID(number)
			if _, seen := mentions[id]; number != self && !seen {
				mentions[id] = restjobs.ThreadAsset{Number: number, AddedAt: entry.CreatedAt, AddedBy: entry.Author, AddedByKind: entry.AuthorKind, AddedByName: entry.AuthorName}
			}
			return len(mentions) < maxMentions
		})
	}
	return mentions
}

func ticketLinks(stored []restjobs.ThreadAsset, mentions map[string]restjobs.ThreadAsset, self int64) []restjobs.ThreadAsset {
	byNumber := make(map[int64]restjobs.ThreadAsset)
	for _, mention := range mentions {
		byNumber[mention.Number] = mention
	}
	for _, asset := range stored {
		if _, mentioned := byNumber[asset.Number]; asset.Number != self && (!mentioned || asset.Origin != restjobs.ThreadAssetPerson) {
			byNumber[asset.Number] = asset
		}
	}
	assets := make([]restjobs.ThreadAsset, 0, len(byNumber))
	for _, asset := range byNumber {
		assets = append(assets, asset)
	}
	slices.SortFunc(assets, func(a, b restjobs.ThreadAsset) int {
		if group := strings.Compare(assetGroup(a.Origin), assetGroup(b.Origin)); group != 0 {
			return group
		}
		if at := b.AddedAt.Compare(a.AddedAt); at != 0 {
			return at
		}
		return cmp.Compare(b.Number, a.Number)
	})
	return assets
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
		lines[i] = threadAssetLine{Group: assetGroup(asset.Origin), assetRow: row, By: h.assetAdder(asset), At: asset.AddedAt, Removable: true}
	}
	return lines, nil
}

func (h *Handler) assetAdder(asset restjobs.ThreadAsset) *assetAdder {
	by := assetAdder{ID: asset.AddedBy, Name: asset.AddedByName, Kind: asset.AddedByKind}
	switch {
	case by.Kind == "person":
		by.Name = h.PersonName(by.ID)
	case asset.Origin == "" && by.ID != "":
		if by.Name == "" {
			by.Name = agentLabel(by.ID, h.agentStatuses())
		}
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

// resultLines shows the ticket's current pull requests or, without one, the download of its newest result. It shows only
// what the run in jobs, or its download, already gives this person.
func (h *Handler) resultLines(ctx context.Context, snapshot restjobs.ThreadSnapshot, callerID string, jobs []any) ([]any, time.Time) {
	summary := restjobs.SummarizeThread(snapshot)
	if summary.PullRequest != nil {
		job := h.ticketReview(snapshot, restserver.Principal{ID: callerID}).published
		if job == nil {
			return nil, time.Time{}
		}
		at := slices.IndexFunc(snapshot.Jobs, func(one restjobs.Snapshot) bool { return one.ID == job.ID })
		pr := shownPullRequest(jobs[at])
		if pr == nil {
			return nil, time.Time{}
		}
		var lines []any
		for _, request := range append([]ownerPullRequest{*pr}, pr.additional...) {
			lines = append(lines, pullRequestLine{Group: "changed", Kind: "pull_request", Number: request.Number, URL: request.URL, State: pullRequestState(&request), At: job.UpdatedAt})
		}
		return lines, job.UpdatedAt
	}
	job := summary.Result
	if job == nil || !seesWholeJob(snapshot.Thread, *job, callerID) || !h.downloads.available(ctx, []string{job.ID})[job.ID] {
		return nil, time.Time{}
	}
	return []any{downloadLine{Group: "changed", Kind: "download", JobID: job.ID, Files: len(job.Verification.Changes), At: job.UpdatedAt}}, job.UpdatedAt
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

// pullRequestState is empty until the host confirms a state visible to this viewer.
func pullRequestState(pr *ownerPullRequest) string {
	switch {
	case pr.Review == nil && pr.lastOpen:
		return "open"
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
func (h *Handler) threadAssetRequest(w http.ResponseWriter, r *http.Request, person viewer, threadID, id string) (int64, restjobs.ThreadSnapshot, bool) {
	number, ok := assetNumber(id)
	if !ok || !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return 0, restjobs.ThreadSnapshot{}, false
	}
	snapshot, err := person.OwnThread(threadID)
	if err != nil {
		h.writeManagerError(w, err)
		return 0, restjobs.ThreadSnapshot{}, false
	}
	if h.ticketAssetID(threadID) == assetID(number) {
		writeError(w, http.StatusBadRequest, "invalid_request", "A ticket cannot be its own asset.")
		return 0, restjobs.ThreadSnapshot{}, false
	}
	return number, snapshot, true
}

// addThreadAsset puts an asset on a ticket. One that is there already stays as it is.
func (h *Handler) addThreadAsset(w http.ResponseWriter, r *http.Request, threadID, id string, caller restserver.Principal) {
	person := h.viewer(r, caller)
	number, snapshot, ok := h.threadAssetRequest(w, r, person, threadID, id)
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
	entries, err := assetEntries(r.Context(), person, snapshot)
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
	self, _ := assetNumber(h.ticketAssetID(threadID))
	if mention, linked := ticketMentions(entries, self)[line.AssetID]; linked {
		line.Removable = false
		if asset.Origin == restjobs.ThreadAssetPerson {
			asset = mention
		}
	}
	line.Group = assetGroup(asset.Origin)
	line.By, line.At = h.assetAdder(asset), asset.AddedAt
	writeJSON(w, http.StatusOK, line)
}

// removeThreadAsset takes an asset off a ticket and keeps the asset itself. A page that is gone can still be taken off.
func (h *Handler) removeThreadAsset(w http.ResponseWriter, r *http.Request, threadID, id string, caller restserver.Principal) {
	person := h.viewer(r, caller)
	number, _, ok := h.threadAssetRequest(w, r, person, threadID, id)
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

// Current Workers name the pages that actually changed in the keep commit. Older ones only
// named additions, so intersect recorded changes with the current notebook in either case.
func (h *Handler) linkKept(ctx context.Context, result restjobs.Snapshot, data json.RawMessage) {
	var answer struct {
		Changed []string `json:"changed"`
	}
	store, ok := h.manager.(restjobs.ThreadStore)
	if !ok || result.Verification == nil || result.Status != restjobs.StatusSucceeded {
		return
	}
	_ = json.Unmarshal(data, &answer)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishKeptTimeout)
	defer cancel()
	pages, err := h.backend.callNotebook(ctx, "list_pages", result.Request.Repository, nil)
	var files notebookFiles
	if err == nil {
		err = json.Unmarshal(pages, &files)
	}
	if err != nil {
		log.Printf("notebook: the changed pages of a kept result are not on its ticket: %v", err)
		return
	}
	// A large notebook does not list all its pages. A current Worker's word is enough for the others.
	unlisted := (files.Truncated || len(files.Skipped) > 0) && answer.Changed != nil
	var refs []restjobs.AssetRef
	for _, change := range result.Verification.Changes {
		file := strings.TrimPrefix(change.Path, "pages/")
		ref := restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: result.Request.Repository + "/" + file}
		if !projectsfolder.ValidPagePath(change.Path) || answer.Changed != nil && !slices.Contains(answer.Changed, file) {
			continue
		}
		if (unlisted || files.hasPage(file)) && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return
	}
	threadID, err := store.JobThreadID(ctx, ticketRun(result))
	if err == nil {
		name := agentCreditName(agentLabel(result.ClaimedAgent, h.agentStatuses()))
		err = h.linkMade(ctx, threadID, restjobs.ThreadAsset{AddedBy: result.ClaimedAgent, AddedByName: name, JobID: result.ID}, refs...)
	}
	if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
		log.Printf("notebook: the changed pages of a kept result are not on its ticket: %v", err)
	}
}

// AgentTicket finds the ticket with this asset ID for a connected agent that wants to put a new asset on it. The rights
// are those of addThreadAsset. Anything that is not such a ticket is restjobs.ErrNotFound, so the answer tells nothing
// about it. link puts an asset on the ticket.
func (h *Handler) AgentTicket(ctx context.Context, principal restserver.Principal, agent ActingAgent, id string) (link func(ctx context.Context, assetID string) error, err error) {
	number, ok := assetNumber(id)
	if !ok || agent.ReadOnly {
		return nil, restjobs.ErrNotFound
	}
	person := h.agentViewer(principal, agent)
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
		return h.agentViewer(principal, agent).linkOwnThread(ctx, ticket.ID, restjobs.ThreadAsset{
			Number: made, Origin: restjobs.ThreadAssetTool, AddedBy: agent.ID, AddedByKind: "agent", AddedByName: agent.Name,
		})
	}, nil
}

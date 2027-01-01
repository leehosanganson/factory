package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// assetResponse says what an asset ID stands for and what opens it: ID for a ticket or a schedule, File for a page or a
// picture. Code is only its project.
type assetResponse struct {
	AssetID string `json:"asset_id"`
	Kind    string `json:"kind"`
	// Title is left out for a page and a picture, whose notebook knows it.
	Title   string `json:"title,omitempty"`
	Project string `json:"project,omitempty"`
	ID      string `json:"id,omitempty"`
	File    string `json:"file,omitempty"`
}

// codeFolder is the code of one project.
type codeFolder struct {
	UpdatedBy string    `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	Folder    string    `json:"folder"`
	AssetID   string    `json:"asset_id,omitempty"`
}

// assetID writes a number as people see it.
func assetID(number int64) string { return "A-" + strconv.FormatInt(number, 10) }

var assetIDPattern = regexp.MustCompile(`^[Aa]-([1-9][0-9]{0,17})$`)

// assetNumber reads an ID as people write it.
func assetNumber(id string) (int64, bool) {
	written := assetIDPattern.FindStringSubmatch(id)
	if written == nil {
		return 0, false
	}
	number, err := strconv.ParseInt(written[1], 10, 64)
	return number, err == nil
}

// getAsset gives the same answer for an ID that is malformed, not given yet, or of an asset the person may not open.
func (h *Handler) getAsset(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	number, ok := assetNumber(id)
	if !ok {
		writeNotFound(w)
		return
	}
	asset, err := h.viewer(r, caller).Asset(r.Context(), number)
	if errors.Is(err, restjobs.ErrNotFound) {
		writeNotFound(w)
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, asset)
}

func (h *Handler) ticketAssetID(id string) string {
	ref := restjobs.AssetRef{Kind: restjobs.AssetTicket, Ref: id}
	return h.assetIDs(ref)[ref]
}

func (h *Handler) pageAssetID(notebook, file string) string {
	ref := restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: notebook + "/" + file}
	return h.assetIDs(ref)[ref]
}

func (h *Handler) ticketAssetIDs(threads []restjobs.ThreadSummary) map[string]string {
	ids := make([]string, len(threads))
	for i, thread := range threads {
		ids[i] = thread.ID
	}
	return h.idsOfKind(restjobs.AssetTicket, ids)
}

func (h *Handler) scheduleAssetIDs(schedules ...restjobs.Schedule) map[string]string {
	ids := make([]string, len(schedules))
	for i, schedule := range schedules {
		ids[i] = schedule.ID
	}
	return h.idsOfKind(restjobs.AssetSchedule, ids)
}

func (h *Handler) idsOfKind(kind string, names []string) map[string]string {
	refs := make([]restjobs.AssetRef, len(names))
	for i, name := range names {
		refs[i] = restjobs.AssetRef{Kind: kind, Ref: name}
	}
	ids := make(map[string]string, len(names))
	for ref, id := range h.assetIDs(refs...) {
		ids[ref.Ref] = id
	}
	return ids
}

// withPageIDs adds asset_id to each page and picture of a Worker's answer: a page read or saved, the lists of a notebook,
// or the results of a search, which name their own notebook. An answer it cannot read stays as it is.
func (h *Handler) withPageIDs(notebook string, data json.RawMessage) json.RawMessage {
	var answer map[string]json.RawMessage
	if json.Unmarshal(data, &answer) != nil {
		return data
	}
	type row = map[string]json.RawMessage
	type numbered struct {
		row row
		ref restjobs.AssetRef
	}
	var found []numbered
	add := func(kind string, one row) {
		file, of := "", notebook
		if json.Unmarshal(one["file"], &file) != nil || file == "" {
			return
		}
		if of == "" && (json.Unmarshal(one["notebook"], &of) != nil || of == "") {
			return
		}
		found = append(found, numbered{one, restjobs.AssetRef{Kind: kind, Ref: of + "/" + file}})
	}
	var page row
	if json.Unmarshal(answer["page"], &page) == nil && page != nil {
		add(restjobs.AssetPage, page)
	}
	lists := map[string][]row{}
	for key, kind := range map[string]string{"pages": restjobs.AssetPage, "pictures": restjobs.AssetPicture, "results": restjobs.AssetPage} {
		var rows []row
		if json.Unmarshal(answer[key], &rows) != nil || rows == nil {
			continue
		}
		lists[key] = rows
		for _, one := range rows {
			add(kind, one)
		}
	}
	refs := make([]restjobs.AssetRef, len(found))
	for i, one := range found {
		refs[i] = one.ref
	}
	ids := h.assetIDs(refs...)
	if len(ids) == 0 {
		return data
	}
	for _, one := range found {
		if id := ids[one.ref]; id != "" {
			one.row["asset_id"] = json.RawMessage(strconv.Quote(id))
		}
	}
	replace := func(key string, value any) bool {
		encoded, err := json.Marshal(value)
		answer[key] = encoded
		return err == nil
	}
	if page != nil && !replace("page", page) {
		return data
	}
	for key, rows := range lists {
		if !replace(key, rows) {
			return data
		}
	}
	out, err := json.Marshal(answer)
	if err != nil {
		return data
	}
	return out
}

// moveAssetIDs keeps the IDs with the pages and pictures that got another file name when the result was kept or put back.
// A page that is gone leaves its name without its ID, so another page with that name is another one, also for the tabs
// that still show the first; it has its ID again when it comes back. The files have changed already, so a failure is only
// logged. An older Worker does not name these files.
func (h *Handler) moveAssetIDs(notebook, result string, data json.RawMessage) {
	var answer struct {
		Renamed        []projectsfolder.Rename `json:"renamed"`
		Added, Removed []string
	}
	store, ok := h.manager.(restjobs.AssetIDStore)
	if !ok || json.Unmarshal(data, &answer) != nil || len(answer.Renamed)+len(answer.Added)+len(answer.Removed) == 0 {
		return
	}
	page := func(ref string) restjobs.AssetRef { return restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: ref} }
	gone := "/removed/" + result + "/"
	var moves []restjobs.AssetMove
	for _, file := range answer.Removed {
		moves = append(moves, restjobs.AssetMove{From: page(notebook + "/" + file), To: page(gone + file)})
	}
	for _, file := range answer.Renamed {
		kind := restjobs.AssetPage
		if projectsfolder.ValidPicturePath("pages/" + file.From) {
			kind = restjobs.AssetPicture
		}
		moves = append(moves, restjobs.AssetMove{From: restjobs.AssetRef{Kind: kind, Ref: notebook + "/" + file.From}, To: restjobs.AssetRef{Kind: kind, Ref: notebook + "/" + file.To}})
	}
	for _, file := range answer.Added {
		moves = append(moves, restjobs.AssetMove{From: page(gone + file), To: page(notebook + "/" + file)})
	}
	ctx, cancel := context.WithTimeout(context.Background(), finishKeptTimeout)
	defer cancel()
	if err := store.MoveAssets(ctx, moves); err != nil {
		log.Printf("notebook: the asset IDs did not move with the renamed files: %v", err)
	}
	for _, file := range answer.Removed {
		if live := h.live.lookup(notebook, "pages/"+file); live != nil {
			h.live.forget(live)
		}
	}
}

// writePage is writePageAnswer for a page that was read or saved, with its asset ID.
func (h *Handler) writePage(w http.ResponseWriter, notebook string, data json.RawMessage, err error) {
	if err == nil {
		data = h.withPageIDs(notebook, data)
	}
	writePageAnswer(w, data, err)
}

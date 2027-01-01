package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	maxListedAssets = 1000
	maxAskedAssets  = 100
	// maxListedTickets leaves room for the project's other assets, however many tickets it has.
	maxListedTickets = 500
	// assetPagesTimeout ends the wait for a notebook. The list and the names of links are useful without it.
	assetPagesTimeout = 4 * time.Second
)

// assetRow is an asset as a link and the list under @ show it. Unlike an assetResponse it always has a title.
type assetRow struct {
	assetResponse
	// Type is what a page is, such as a decision. It is empty while the notebook does not answer.
	Type string `json:"type,omitempty"`
	// Done is only on a ticket.
	Done *bool `json:"done,omitempty"`

	Links   []string `json:"links,omitempty"`
	changed time.Time
}

type assetList struct {
	Assets []assetRow `json:"assets"`
	// Incomplete says that some assets, titles or types could not be read, or that there are more.
	Incomplete bool `json:"incomplete"`
}

// serveAssets lists a project, its visible links, or assets by ID.
func (h *Handler) serveAssets(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	invalid := func() { writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.") }
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 1 {
		invalid()
		return
	}
	project, ids := query["project"], query["ids"]
	graph := query.Has("links")
	if graph {
		project = query["links"]
	}
	person := h.viewer(r, caller)
	var list assetList
	switch {
	case len(project) == 1 && project[0] != "":
		if !person.CanOpen(project[0]) || !h.knowsFolder(project[0]) {
			writeNotFound(w)
			return
		}
		list, err = h.projectAssets(r.Context(), person, project[0], graph, assetResponse{})
	case len(query["linked_from"]) == 1:
		number, ok := assetNumber(query.Get("linked_from"))
		if !ok {
			writeNotFound(w)
			return
		}
		target, readErr := person.Asset(r.Context(), number)
		if errors.Is(readErr, restjobs.ErrNotFound) {
			writeNotFound(w)
			return
		}
		if readErr != nil {
			h.writeManagerError(w, readErr)
			return
		}
		list, err = h.projectAssets(r.Context(), person, target.Project, false, target)
	case len(ids) == 1 && ids[0] != "":
		asked := strings.Split(ids[0], ",")
		numbers := make([]int64, 0, len(asked))
		for _, id := range asked {
			number, ok := assetNumber(id)
			if !ok || len(asked) > maxAskedAssets {
				invalid()
				return
			}
			if !slices.Contains(numbers, number) {
				numbers = append(numbers, number)
			}
		}
		list, err = h.namedAssets(r.Context(), person, numbers)
	default:
		invalid()
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// namedAssets are the assets with these numbers that the person may open. It says nothing about the others.
func (h *Handler) namedAssets(ctx context.Context, person viewer, numbers []int64) (assetList, error) {
	list := assetList{Assets: []assetRow{}}
	var notebooks []string
	rows, err := person.assetRows(ctx, numbers)
	if err != nil {
		return assetList{}, err
	}
	for _, row := range rows {
		if row.File != "" && !slices.Contains(notebooks, row.Project) {
			notebooks = append(notebooks, row.Project)
		}
		list.Assets = append(list.Assets, row)
	}
	pages := h.askPages(ctx, person, notebooks, false, assetResponse{})
	list.Assets = slices.DeleteFunc(list.Assets, func(row assetRow) bool {
		if row.File == "" {
			return false
		}
		notebook, answered := pages[row.Project]
		if !answered {
			list.Incomplete = true
			return false
		}
		// A file that is gone keeps its number, but a link to it leads nowhere.
		return !notebook.truncated && !notebook.has(row)
	})
	for i, row := range list.Assets {
		switch row.Kind {
		case restjobs.AssetPicture:
			list.Assets[i].Title = row.File
		case restjobs.AssetPage:
			page := pages[row.Project].page(row.File)
			list.Assets[i].Title, list.Assets[i].Type = cmp.Or(page.Title, row.File), page.Type
		}
	}
	h.nameCode(list.Assets)
	return list, nil
}

// projectAssets lists what the person may open in the project that holds the folder, newest first. What has no time comes
// last.
func (h *Handler) projectAssets(ctx context.Context, person viewer, folder string, graph bool, target assetResponse) (assetList, error) {
	folders, err := person.foldersBeside(ctx, folder)
	if err != nil {
		return assetList{}, err
	}
	list := assetList{Assets: []assetRow{}}
	var refs []restjobs.AssetRef
	add := func(ref restjobs.AssetRef, row assetRow) {
		row.Kind = ref.Kind
		refs, list.Assets = append(refs, ref), append(list.Assets, row)
	}
	number, incoming := assetNumber(target.AssetID)
	var threads []restjobs.ThreadSummary
	var links map[string][]int64
	var more bool
	if graph || incoming {
		threads, links, more, err = person.linkedTickets(ctx, folders, number)
	} else {
		threads, more, err = person.folderThreads(ctx, folders)
	}
	if err != nil {
		return assetList{}, err
	}
	list.Incomplete = more
	if !incoming {
		for _, project := range folders {
			returned, err := person.returnedFiles(ctx, project, "", "", "")
			if err != nil {
				return assetList{}, err
			}
			for _, file := range returned {
				add(file.Ref(), assetRow{assetResponse: assetResponse{Title: file.Name, Project: project}, changed: file.Changed})
			}
		}
	}
	for _, thread := range threads {
		done := thread.Status == restjobs.ThreadStatusDone
		add(restjobs.AssetRef{Kind: restjobs.AssetTicket, Ref: thread.ID},
			assetRow{assetResponse: assetResponse{Title: thread.Title, Project: thread.Repository, ID: thread.ID}, Done: &done, changed: thread.UpdatedAt})
	}
	if !incoming && !person.teammate { // The dashboard shows schedules only to an administrator.
		schedules, err := person.Schedules()
		if err != nil && !errors.Is(err, errSchedulesUnavailable) {
			return assetList{}, err
		}
		for _, schedule := range schedules {
			if slices.Contains(folders, schedule.Repository) {
				add(restjobs.AssetRef{Kind: restjobs.AssetSchedule, Ref: schedule.ID},
					assetRow{assetResponse: assetResponse{Title: restjobs.TaskTitle(schedule.Task), Project: schedule.Repository, ID: schedule.ID}, changed: schedule.UpdatedAt})
			}
		}
	}
	known, _ := h.knownProjects()
	var notebooks []string
	for _, one := range folders {
		at := slices.IndexFunc(known, func(project knownProject) bool { return project.alias == one })
		switch {
		case at < 0 || incoming && !known[at].notebook:
		case known[at].notebook:
			notebooks = append(notebooks, one)
		default:
			add(restjobs.AssetRef{Kind: restjobs.AssetCode, Ref: one}, assetRow{assetResponse: assetResponse{Project: one}})
		}
	}
	pages := h.askPages(ctx, person, notebooks, graph, target)
	for _, notebook := range notebooks {
		answer, answered := pages[notebook]
		list.Incomplete = list.Incomplete || !answered || answer.truncated || (graph || incoming) && answer.AssetLinks == nil
		for _, page := range answer.Pages {
			if incoming && !slices.Contains(answer.AssetLinks[page.File], number) {
				continue
			}
			add(restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: notebook + "/" + page.File},
				assetRow{assetResponse: assetResponse{Title: cmp.Or(page.Title, page.File), Project: notebook, File: page.File}, Type: page.Type, changed: page.UpdatedAt})
		}
		if incoming {
			continue
		}
		for _, picture := range answer.Pictures {
			add(restjobs.AssetRef{Kind: restjobs.AssetPicture, Ref: notebook + "/" + picture.File},
				assetRow{assetResponse: assetResponse{Title: picture.File, Project: notebook, File: picture.File}})
		}
	}
	ids := h.assetIDs(refs...)
	rows := list.Assets[:0]
	for i, row := range list.Assets {
		// Nothing can link to an asset whose ID cannot be read now.
		if row.AssetID = ids[refs[i]]; row.AssetID != "" {
			rows = append(rows, row)
		}
	}
	list.Incomplete = list.Incomplete || len(rows) < len(refs)
	if incoming {
		rows = slices.DeleteFunc(rows, func(row assetRow) bool { return row.AssetID == target.AssetID })
	}
	h.nameCode(rows)
	slices.SortStableFunc(rows, func(a, b assetRow) int { return b.changed.Compare(a.changed) })
	if len(rows) > maxListedAssets {
		rows, list.Incomplete = rows[:maxListedAssets], true
	}
	list.Assets = rows
	if graph {
		return visibleLinks(list, pages, links), nil
	}
	return list, nil
}

// nameCode gives code the title of its folder.
func (h *Handler) nameCode(rows []assetRow) {
	if !slices.ContainsFunc(rows, func(row assetRow) bool { return row.Kind == restjobs.AssetCode }) {
		return
	}
	known, _ := h.knownProjects()
	for i, row := range rows {
		if row.Kind != restjobs.AssetCode {
			continue
		}
		rows[i].Title = row.Project
		if at := slices.IndexFunc(known, func(project knownProject) bool { return project.alias == row.Project }); at >= 0 {
			rows[i].Title = cmp.Or(known[at].title, row.Project)
		}
	}
}

// notebookFiles is a Worker's list of the pages and pictures of one notebook.
type notebookFiles struct {
	AssetLinks map[string][]int64 `json:"asset_links"`
	Pages      []struct {
		File      string    `json:"file"`
		Links     []string  `json:"links"`
		Title     string    `json:"title"`
		Type      string    `json:"type"`
		UpdatedAt time.Time `json:"updated_at"`
	} `json:"pages"`
	Pictures []struct {
		File string `json:"file"`
	} `json:"pictures"`
	// Truncated and Skipped say that there are files the list does not have.
	Truncated bool                         `json:"truncated"`
	Skipped   []projectsfolder.SkippedPage `json:"skipped"`

	truncated bool
}

type namedPage struct{ Title, Type string }

func (n notebookFiles) page(file string) namedPage {
	for _, page := range n.Pages {
		if page.File == file {
			return namedPage{page.Title, page.Type}
		}
	}
	return namedPage{}
}

func (n notebookFiles) has(row assetRow) bool {
	if row.Kind == restjobs.AssetPicture {
		for _, picture := range n.Pictures {
			if picture.File == row.File {
				return true
			}
		}
		return false
	}
	return n.hasPage(row.File)
}

func (n notebookFiles) hasPage(file string) bool {
	for _, page := range n.Pages {
		if page.File == file {
			return true
		}
	}
	return false
}

// askPages asks the notebooks together for their files. One that is not ready, or does not answer in time, is missing.
func (h *Handler) askPages(ctx context.Context, person viewer, names []string, graph bool, target assetResponse) map[string]notebookFiles {
	ready := person.NotebookNames()
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !slices.Contains(ready, name) })
	ctx, cancel := context.WithTimeout(ctx, assetPagesTimeout)
	defer cancel()
	answers := make([]*notebookFiles, len(names))
	var asking sync.WaitGroup
	for i, name := range names {
		asking.Go(func() {
			args := map[string]string{}
			if graph {
				args["links"] = "assets"
			} else if target.AssetID != "" {
				args["links"] = target.AssetID
				if target.Project == name && target.File != "" {
					args["file"] = target.File
				}
			}
			data, ok := person.askNotebook(ctx, "list_pages", name, args)
			var files notebookFiles
			if ok && json.Unmarshal(data, &files) == nil {
				files.truncated = files.Truncated || len(files.Skipped) > 0
				// Older Workers return a plain list for an unrecognized link query.
				if files.AssetLinks == nil && target.Kind == restjobs.AssetPage && args["file"] != "" {
					files.truncated = true
					data, ok := person.askNotebook(ctx, "page_links", name, map[string]string{"path": "pages/" + target.File})
					var old struct{ Links []struct{ File string } }
					if ok && json.Unmarshal(data, &old) == nil {
						files.AssetLinks = make(map[string][]int64)
						number, _ := assetNumber(target.AssetID)
						for _, link := range old.Links {
							files.AssetLinks[link.File] = []int64{number}
						}
					}
				}
				answers[i] = &files
			}
		})
	}
	asking.Wait()
	found := make(map[string]notebookFiles, len(names))
	for i, name := range names {
		if answers[i] != nil {
			found[name] = *answers[i]
		}
	}
	return found
}

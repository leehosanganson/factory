package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// Access gate for notebooks, pages and note search.

// withOpenNotes leaves out the notes a run was given from notebooks the person may not open now, also from their number.
// Notes are only left out of a full list. A list that lost some here must not say that there were more, because the
// person could then count what they may not see.
func (v viewer) withOpenNotes(job restjobs.Snapshot) restjobs.Snapshot {
	hidden := func(note restjobs.RunNote) bool { return !v.CanOpen(note.Folder) }
	if job.Verification == nil || len(job.Verification.Notes) == 0 {
		return job
	}
	evidence := *job.Verification
	evidence.Notes = slices.DeleteFunc(slices.Clone(evidence.Notes), hidden)
	if len(evidence.Notes) < len(job.Verification.Notes) {
		evidence.NotesLeftOut = nil
	} else {
		evidence.NotesLeftOut = maps.Clone(evidence.NotesLeftOut)
		maps.DeleteFunc(evidence.NotesLeftOut, func(folder string, _ int) bool { return !v.CanOpen(folder) })
	}
	job.Verification = &evidence
	return job
}

// Notebooks lists the ready notebooks the person may open. It returns nil when readyNotebooks does. It also does when the
// folder report is stale and they may open none of the database's, so the answer does not tell that there are some. A
// server that never had a Worker misses no folder, so there an empty list is the answer.
func (v viewer) Notebooks() []FolderProject {
	open := slices.DeleteFunc(v.h.readyNotebooks(v.notebookContext()), func(notebook FolderProject) bool { return !v.CanOpen(notebook.Name) })
	if len(open) == 0 && !v.h.folders.fresh() {
		if ctx := v.notebookContext(); v.h.checkLocations(ctx) == nil && v.h.noWorkerYet(ctx) {
			return []FolderProject{}
		}
		return nil
	}
	return open
}

// NotebookNames names what Notebooks lists, or returns nil as it does.
func (v viewer) NotebookNames() []string { return notebookNames(v.Notebooks()) }

// AskNotebook asks a notebook the person may open, wherever it is kept. The bool is false when it did not answer.
func (v viewer) AskNotebook(ctx context.Context, kind, name string) (json.RawMessage, bool) {
	return v.askNotebook(ctx, kind, name, map[string]string{})
}

func (v viewer) askNotebook(ctx context.Context, kind, name string, args map[string]string) (json.RawMessage, bool) {
	data, err := v.openNotebook(ctx, kind, name, args)
	return data, err == nil
}

// openNotebook is askNotebook for a caller that needs the reason of a failure.
func (v viewer) openNotebook(ctx context.Context, kind, name string, args map[string]string) (json.RawMessage, error) {
	if !v.CanOpen(name) {
		return nil, errProjectsUnavailable
	}
	return v.h.backend.callNotebook(ctx, kind, name, args)
}

// noteNotebook is the notebook a new note of the project that holds the folder goes in, as noteNotebook in the web app
// chooses it: the main folder, else the only notebook, else the one with the newest page. A handInRefused says that
// there is none, and any other error that it is not known now.
func (v viewer) noteNotebook(ctx context.Context, folder string) (string, error) {
	folders, main := []string{folder}, ""
	groups, _, err := v.ProjectGroups(ctx)
	if err != nil && !errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		return "", err
	}
	if group := projectGroupOf(groups, folder); group != nil {
		folders = group.Folders
		if group.Main != nil {
			main = *group.Main
		}
	}
	notebooks := v.NotebookNames()
	if notebooks == nil {
		return "", errProjectsUnavailable
	}
	notebooks = slices.DeleteFunc(notebooks, func(name string) bool { return !slices.Contains(folders, name) })
	if slices.Contains(notebooks, main) {
		return main, nil
	}
	if !v.h.folders.fresh() && !v.h.noWorkerYet(ctx) {
		// A folder on a Worker that is away may be a better notebook, unless it is known to be something else.
		known, _ := v.h.knownProjects()
		if slices.ContainsFunc(folders, func(name string) bool {
			return v.CanOpen(name) && !slices.Contains(notebooks, name) && !slices.ContainsFunc(known, func(p knownProject) bool { return p.alias == name && !p.notebook })
		}) {
			return "", errProjectsUnavailable
		}
	}
	if len(notebooks) == 0 {
		return "", handInRefused("this project has no place for notes yet")
	}
	newest, at := notebooks[0], time.Time{}
	if len(notebooks) == 1 {
		return newest, nil
	}
	for _, name := range notebooks {
		data, ok := v.AskNotebook(ctx, "list_pages", name)
		var answer struct {
			Pages []struct {
				UpdatedAt time.Time `json:"updated_at"`
			} `json:"pages"`
		}
		if !ok || json.Unmarshal(data, &answer) != nil {
			return "", errProjectsUnavailable
		}
		for _, page := range answer.Pages {
			if page.UpdatedAt.After(at) {
				newest, at = name, page.UpdatedAt
			}
		}
	}
	return newest, nil
}

// AskNotebookForDigest is AskNotebook for the weekly digest, whose readers share the answer of a call that is on its way.
func (v viewer) AskNotebookForDigest(ctx context.Context, kind, name string) (json.RawMessage, bool) {
	if !v.CanOpen(name) {
		return nil, false
	}
	return v.h.digestCalls.ask(ctx, digestCallKey{kind, name}, func(ctx context.Context) (json.RawMessage, bool) {
		data, err := v.h.backend.callNotebook(ctx, kind, name, map[string]string{})
		return data, err == nil
	})
}

// searchMemory restricts both storage homes before ranking. Old Workers may ignore the list.
func (v viewer) searchMemory(ctx context.Context, names []string, query string) projectsfolder.PageSearch {
	names = v.openNames(slices.Clone(names))
	if len(names) == 0 {
		return projectsfolder.PageSearch{}
	}
	data, err := v.h.backend.callNotebook(ctx, "search_pages", "", pageSearchArgs{Query: query, Notebooks: &names, ready: names})
	var found projectsfolder.PageSearch
	if err != nil || json.Unmarshal(data, &found) != nil {
		return projectsfolder.PageSearch{Truncated: true}
	}
	found.Results = slices.DeleteFunc(found.Results, func(page projectsfolder.SearchResult) bool { return !slices.Contains(names, page.Notebook) })
	found.Truncated = found.Truncated || !found.Limited
	return found
}

// pageSearch is what the Worker is asked to search. For a person who may not open everything it names the notebooks they
// may open, so what the Worker leaves out for its limits says nothing about the others.
func (v viewer) pageSearch(q string) pageSearchArgs {
	args := pageSearchArgs{Query: q}
	if v.h.notes != nil {
		args.ready = v.NotebookNames()
		args.stale = !v.h.folders.fresh() && !v.h.noWorkerYet(v.notebookContext())
	}
	if open, err := v.openProjects(); err != nil || !open.All {
		// Never null, which asks for every notebook. The empty alias stands for work without a project.
		names := slices.DeleteFunc(append([]string{}, open.Aliases...), func(alias string) bool { return alias == "" })
		slices.Sort(names)
		args.Notebooks = &names
	}
	return args
}

// OpenPages keeps the pages of a search that the person may open. For a person who may open everything the answer stays
// as the Worker sent it. An older Worker ignores the names of pageSearch and searches every notebook. Whether it left
// out more pages then says something about the others, so its answer always reads as truncated. An answer that cannot
// be read shows no page.
func (v viewer) OpenPages(answer json.RawMessage) json.RawMessage {
	nothing := json.RawMessage(`{"results":[],"truncated":true}`)
	var found projectsfolder.PageSearch
	if json.Unmarshal(answer, &found) != nil {
		return nothing
	}
	if open, err := v.openProjects(); err == nil && open.All {
		return answer
	}
	found.Truncated = found.Truncated || !found.Limited
	found.Limited = false
	found.Results = append([]projectsfolder.SearchResult{}, slices.DeleteFunc(found.Results, func(page projectsfolder.SearchResult) bool {
		return !v.CanOpen(page.Notebook)
	})...)
	kept, err := json.Marshal(found)
	if err != nil {
		return nothing
	}
	return kept
}

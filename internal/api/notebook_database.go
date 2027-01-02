package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// Notes live only in PostgreSQL. Servers without PostgreSQL answer 503 on notebook routes.

// keepNotebooksIn sets where the server keeps notebooks: in PostgreSQL, or none when notes is nil.
func (h *Handler) keepNotebooksIn(notes restjobs.NoteStore) {
	h.notes = notes
	if notes == nil {
		h.backend = noNoteStore{}
	} else {
		h.backend = databasePages{notes: notes, changed: func(notebook string) { h.threadEvents.notesChanged(notebook) }}
	}
	h.pages = h.backend
}

// newNotebookTries is how many random names a new notebook tries. One is enough unless chance repeats a name.
const newNotebookTries = 5

// createDatabaseNotebook makes a notebook in PostgreSQL. Its name always has a random end.
func (h *Handler) createDatabaseNotebook(w http.ResponseWriter, r *http.Request, maker viewer, title, template string, project *string) {
	ctx := r.Context()
	pages, err := projectsfolder.NotebookTemplatePages(template)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	name, err := h.addDatabaseNotebook(ctx, maker, title, pages)
	if errors.Is(err, errProjectsUnavailable) {
		h.writeManagerError(w, err)
		return
	}
	if err != nil {
		writePageAnswer(w, nil, noteFailure(ctx, err))
		return
	}
	h.keepFirstLimit(ctx, name, maker)
	h.threadEvents.notesChanged(name)
	notebook := notebookSummary{Name: name, Title: title}
	if project != nil {
		h.answerPlaced(w, r, notebook, *project, maker)
		return
	}
	writeJSON(w, http.StatusCreated, notebook)
}

// addDatabaseNotebook picks a free name while no other project can be added or limited, and stores the notebook.
func (h *Handler) addDatabaseNotebook(ctx context.Context, maker viewer, title string, pages []projectsfolder.NotebookTemplatePage) (string, error) {
	h.projectAddMu.Lock()
	defer h.projectAddMu.Unlock()
	access, err := maker.fresh().access()
	if err != nil {
		return "", errProjectsUnavailable
	}
	known, _ := h.knownProjects()
	taken := h.takenProjectAliases()
	for _, project := range known {
		taken[project.alias] = struct{}{}
	}
	err = restjobs.ErrNotebookExists
	for range newNotebookTries {
		name := projectsfolder.RandomNotebookName(title)
		if _, used := taken[name]; used {
			continue
		}
		timed, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
		if access.AllOpen {
			err = h.notes.CreateNotebook(timed, name, title, pages...)
		} else {
			err = h.notes.CreateLimitedNotebook(timed, title, makersAccess(name, maker), pages...)
		}
		cancel()
		if !errors.Is(err, restjobs.ErrNotebookExists) {
			return name, err
		}
	}
	return "", err
}

// pageSearchArgs carries the query and accessible notebook names for a database page search.
type pageSearchArgs struct {
	Notebooks *[]string `json:"notebooks,omitempty"`
	Query     string    `json:"q"`
	ready     []string
}

func (p databasePages) search(ctx context.Context, asked pageSearchArgs) (json.RawMessage, error) {
	homes, err := notebookHomes(ctx, p.notes)
	if err != nil {
		return nil, err
	}
	titles := map[string]string{}
	for _, home := range homes {
		if !home.Copying {
			titles[home.Notebook] = home.Title
		}
	}
	var database []string
	for _, name := range asked.ready {
		if _, ok := titles[name]; ok {
			database = append(database, name)
		}
	}
	if len(database) == 0 {
		return json.Marshal(projectsfolder.PageSearch{Results: []projectsfolder.SearchResult{}, Limited: asked.Notebooks != nil})
	}
	limited, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
	notes, more, err := p.notes.ScanNotes(limited, database, projectsfolder.MaxSearchBytes)
	cancel()
	if err != nil {
		return nil, noteFailure(ctx, err)
	}
	search := projectsfolder.NewPageSearch(asked.Query)
	for _, note := range notes {
		if note.Text != nil {
			search.Add(note.Notebook, titles[note.Notebook], note.Page, *note.Text)
		}
	}
	answer := search.Finish(projectsfolder.PageSearch{})
	answer.Truncated = answer.Truncated || more
	answer.Limited = asked.Notebooks != nil
	return json.Marshal(answer)
}

// databasePages is the notebookBackend of the notebooks in PostgreSQL.
type databasePages struct {
	notes   restjobs.NoteStore
	changed func(notebook string)
}

func (p databasePages) Read(ctx context.Context, notebook, pagePath string) (json.RawMessage, error) {
	return p.callNotebook(ctx, "read_page", notebook, map[string]string{"path": pagePath})
}

func (p databasePages) Save(ctx context.Context, notebook, pagePath, content, baseHash, credits string) (json.RawMessage, error) {
	return p.callNotebook(ctx, "save_page", notebook, map[string]string{"path": pagePath, "content": content, "base_hash": baseHash, "credits": credits})
}

func (p databasePages) Restore(ctx context.Context, notebook, pagePath, version, baseHash, credits string) (json.RawMessage, error) {
	return p.callNotebook(ctx, "restore_page", notebook, map[string]string{"path": pagePath, "version": version, "base_hash": baseHash, "credits": credits})
}

// notePage is a page as the API describes it.
type notePage struct {
	File      string    `json:"file"`
	Title     string    `json:"title"`
	Type      string    `json:"type"`
	Hash      string    `json:"hash"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updated_at"`
	Links     []string  `json:"links,omitempty"`
}

func notePageOf(note restjobs.Note) notePage {
	return notePage{File: strings.TrimPrefix(note.Path, "pages/"), Title: note.Title, Type: note.Type, Hash: note.Hash, Size: note.Size, UpdatedAt: note.UpdatedAt}
}

type notebookArgs struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	BaseHash string `json:"base_hash"`
	Version  string `json:"version"`
	Credits  string `json:"credits"`
	// IncludeCredits is "yes" when the caller hides who wrote a version by itself.
	IncludeCredits string `json:"include_credits"`
	Links          string `json:"links"`
	File           string `json:"file"`
}

func (p databasePages) callNotebook(ctx context.Context, kind, notebook string, args any) (json.RawMessage, error) {
	if notebook == "" {
		search, ok := args.(pageSearchArgs)
		if kind != "search_pages" || !ok {
			return nil, noteFailure(ctx, projectsfolder.ErrBadInput)
		}
		return p.search(ctx, search)
	}
	homes, err := notebookHomes(ctx, p.notes, notebook)
	if err != nil {
		return nil, err
	}
	if len(homes) == 0 || homes[0].Copying {
		return nil, missingNoteFile
	}
	var asked notebookArgs
	if raw, err := json.Marshal(args); err != nil || json.Unmarshal(raw, &asked) != nil {
		asked = notebookArgs{} // No call served here sends such arguments, so its empty path is refused.
	}
	limited, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
	defer cancel()
	answer, err := p.answer(limited, kind, notebook, asked)
	if err != nil {
		return nil, noteFailure(ctx, err)
	}
	if p.changed != nil && slices.Contains(notebookChangingKinds, kind) {
		p.changed(notebook)
	}
	return json.Marshal(answer)
}

func (p databasePages) answer(ctx context.Context, kind, notebook string, args notebookArgs) (any, error) {
	change := restjobs.NoteChange{Actor: projectsfolder.ActorYou, Credits: args.Credits}
	switch {
	case kind == "page_links" || kind == "reminders" || kind == "list_pages" && args.Links == "true":
		return p.scan(ctx, kind, notebook, args.Path)
	case kind == "list_pages" && args.Links != "":
		return p.assetLinks(ctx, notebook, args.Links, args.File)
	case kind == "working":
		ids, err := p.notes.WaitingNotes(ctx, notebook)
		return map[string]any{"short_ids": ids}, err
	case kind == "export_pages":
		notes, more, err := p.notes.ScanNotes(ctx, []string{notebook}, projectsfolder.MaxExportBytes)
		if err != nil {
			return nil, err
		}
		if more {
			return nil, projectsfolder.ErrNotebookTooLarge
		}
		pages := make([]projectsfolder.PageText, len(notes))
		for i, note := range notes {
			pages[i] = projectsfolder.PageText{File: strings.TrimPrefix(note.Path, "pages/"), Content: *note.Text}
		}
		return map[string]any{"pages": pages}, nil
	case kind == "list_sources":
		return p.listSources(ctx, notebook)
	case kind == "list_pages":
		notes, err := p.notes.ListNotes(ctx, notebook)
		pages := make([]notePage, len(notes))
		for i, note := range notes {
			pages[i] = notePageOf(note)
		}
		if err != nil {
			return nil, err
		}
		return p.withPictures(ctx, notebook, pages, false)
	case kind == "read_page":
		note, text, err := p.note(ctx, notebook, args.Path)
		return map[string]any{"page": notePageOf(note), "content": text}, err
	case kind == "save_page" && args.BaseHash == "":
		note, err := p.notes.CreateNote(ctx, notebook, args.Path, args.Content, change)
		return map[string]any{"page": notePageOf(note)}, err
	case kind == "save_page":
		// The save names the note by its ID, so it reaches the same note when someone renames it in between.
		note, _, err := p.note(ctx, notebook, args.Path)
		if err == nil {
			note, err = p.notes.SaveNote(ctx, note.NoteRef, args.Content, args.BaseHash, change)
		}
		return map[string]any{"page": notePageOf(note)}, err
	case kind == "restore_page":
		if args.BaseHash == "" {
			return nil, projectsfolder.ErrBadInput
		}
		version, err := noteVersionNumber(args.Version)
		if err != nil {
			return nil, err
		}
		note, _, err := p.note(ctx, notebook, args.Path)
		if err == nil {
			note, err = p.notes.RestoreNote(ctx, note.NoteRef, version, args.BaseHash, change)
		}
		return map[string]any{"page": notePageOf(note)}, err
	case kind == "history":
		note, _, err := p.note(ctx, notebook, args.Path)
		if errors.Is(err, projectsfolder.ErrPageNotFound) {
			return map[string]any{"versions": []projectsfolder.Version{}, "truncated": false}, nil
		}
		if err != nil {
			return nil, err
		}
		history, more, err := p.notes.NoteHistory(ctx, note.NoteRef)
		versions := make([]projectsfolder.Version, len(history))
		for i, version := range history {
			versions[i] = pageVersionOf(version, args)
		}
		return map[string]any{"versions": versions, "truncated": more}, err
	case kind == "read_version":
		number, err := noteVersionNumber(args.Version)
		if err != nil {
			return nil, err
		}
		note, _, err := p.note(ctx, notebook, args.Path)
		if errors.Is(err, projectsfolder.ErrPageNotFound) {
			return nil, projectsfolder.ErrVersionNotFound
		}
		if err != nil {
			return nil, err
		}
		version, text, err := p.notes.ReadNoteVersion(ctx, note.NoteRef, number)
		return map[string]any{"version": pageVersionOf(version, args), "content": text}, err
	}
	return nil, projectsfolder.ErrBadInput
}

func (p databasePages) scan(ctx context.Context, kind, notebook, target string) (any, error) {
	if kind == "page_links" && !projectsfolder.ValidPagePath(target) {
		return nil, projectsfolder.ErrBadPageName
	}
	limit := int64(projectsfolder.MaxSearchBytes)
	if kind == "reminders" {
		limit = math.MaxInt64 // A reminder that is left out is never sent, so every page is read, as in a folder.
	}
	notes, _, err := p.notes.ScanNotes(ctx, []string{notebook}, limit)
	if err != nil {
		return nil, err
	}
	// Every page is listed, also when the text of some is not read for links.
	list := projectsfolder.PageList{}
	contents := map[string]string{}
	var title string
	for _, note := range notes {
		list.Pages = append(list.Pages, note.Page)
		if note.Text != nil {
			contents[note.Path] = *note.Text
		}
		if note.Path == target {
			title = note.Title
		}
	}
	switch kind {
	case "page_links":
		if title == "" {
			return nil, projectsfolder.ErrPageNotFound
		}
		links, err := list.PageLinks(ctx, contents, target, title)
		return map[string]any{"links": links}, err
	case "reminders":
		return list.PageReminders(contents), nil
	}
	links, err := list.FileLinks(ctx, contents)
	pages := make([]notePage, len(notes))
	for i, note := range notes {
		pages[i] = notePageOf(note.Note)
		pages[i].Links = links[note.Path]
	}
	if err != nil {
		return nil, err
	}
	return p.withPictures(ctx, notebook, pages, list.Truncated)
}

// assetLinks lists the pages with the assets their text links to: all of them, or only the pages that link to one asset,
// which is also a file of this notebook when file is set. Only the server may ask, because it hides the IDs a person may
// not know.
func (p databasePages) assetLinks(ctx context.Context, notebook, asked, file string) (any, error) {
	target, one := assetNumber(asked)
	if !one && asked != "assets" {
		return nil, projectsfolder.ErrBadInput
	}
	notes, more, err := p.notes.ScanNotes(ctx, []string{notebook}, projectsfolder.MaxSearchBytes)
	if err != nil {
		return nil, err
	}
	list := projectsfolder.PageList{Truncated: more}
	contents, byPath := map[string]string{}, map[string]notePage{}
	title, found := "", false
	for _, note := range notes {
		list.Pages = append(list.Pages, note.Page)
		if note.Text != nil {
			contents[note.Path] = *note.Text
		}
		page := notePageOf(note.Note)
		byPath[note.Path] = page
		if page.File == file {
			title, found = note.Title, true
		}
	}
	if one {
		if strings.HasSuffix(file, ".md") && !found {
			return nil, projectsfolder.ErrPageNotFound
		}
		if err := list.KeepIncoming(ctx, contents, file, title, restjobs.LinksToAsset(target)); err != nil {
			return nil, err
		}
		assets := make(map[string][]int64)
		pages := make([]notePage, len(list.Pages))
		for i, page := range list.Pages {
			pages[i] = byPath[page.Path]
			assets[pages[i].File] = []int64{target}
		}
		return map[string]any{"pages": pages, "truncated": list.Truncated, "asset_links": assets}, nil
	}
	files, err := p.notes.ReadyNoteFiles(ctx, notebook)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if file.Kind == restjobs.NotePicture {
			list.Pictures = append(list.Pictures, projectsfolder.Picture{File: file.Name, Size: file.Size, UpdatedAt: file.ChangedAt})
		}
	}
	links, err := list.FileLinks(ctx, contents)
	if err != nil {
		return nil, err
	}
	assets, err := restjobs.PageAssetLinks(ctx, &list, contents)
	pages := make([]notePage, len(list.Pages))
	for i, page := range list.Pages {
		pages[i] = byPath[page.Path]
		pages[i].Links = links[page.Path]
	}
	return map[string]any{"pages": pages, "pictures": list.Pictures, "truncated": list.Truncated, "asset_links": assets}, err
}

func (p databasePages) note(ctx context.Context, notebook, path string) (restjobs.Note, string, error) {
	if id, ok := strings.CutPrefix(path, liveNotePrefix); ok {
		return p.notes.ReadNoteByID(ctx, restjobs.NoteRef{Notebook: notebook, ID: id})
	}
	if !projectsfolder.ValidPagePath(path) {
		return restjobs.Note{}, "", projectsfolder.ErrBadPageName
	}
	return p.notes.ReadNote(ctx, notebook, path)
}

// noteVersionID names a version as Git names a commit, because that is how a version stands in the API.
func noteVersionID(version int64) string { return fmt.Sprintf("%040x", version) }

func noteVersionNumber(id string) (int64, error) {
	version, err := strconv.ParseInt(id, 16, 64)
	if err != nil || version < 1 || noteVersionID(version) != id {
		return 0, projectsfolder.ErrVersionNotFound
	}
	return version, nil
}

// pageVersionOf leaves out how many lines a version changed: the store does not count them.
func pageVersionOf(version restjobs.NoteVersion, args notebookArgs) projectsfolder.Version {
	seen := projectsfolder.Version{ID: noteVersionID(version.Version), Time: version.CreatedAt.Truncate(time.Second), Who: projectsfolder.BeforeNames, Description: version.Summary}
	if version.Actor == projectsfolder.ActorFactory {
		seen.Who = "Factory"
	}
	if args.IncludeCredits == "yes" {
		seen.Credits = version.Credits
	}
	return seen
}

func notebookFailure(code, message string) error {
	return &notebookCallError{code: code, respond: func(w http.ResponseWriter) { writeNotebookFailure(w, code, message) }}
}

// Do not expose raw database errors, which may include note text or connection details.
func noteFailure(ctx context.Context, err error) error {
	var refusal *notebookCallError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &refusal):
		return refusal
	case errors.Is(err, context.DeadlineExceeded):
		return notebookFailure("timeout", "Factory couldn't reach this notebook in time. Try again.")
	case errors.Is(err, restjobs.ErrNotebookNotInDatabase):
		return missingNoteFile
	case errors.Is(err, projectsfolder.ErrBadInput):
		return notebookFailure("invalid", "That request is not valid.")
	}
	for _, known := range []struct {
		err  error
		code string
	}{
		{projectsfolder.ErrBadPageName, "invalid"},
		{projectsfolder.ErrPageNotFound, "not_found"},
		{projectsfolder.ErrVersionNotFound, "not_found"},
		{projectsfolder.ErrPageChanged, "page_changed"},
		{projectsfolder.ErrPageExists, "page_exists"},
		{projectsfolder.ErrPageTooLarge, "page_too_large"},
		{projectsfolder.ErrPageUnsupported, "unsupported"},
		{projectsfolder.ErrNotebookFull, "notebook_full"},
		{projectsfolder.ErrNotebookTooLarge, "notebook_too_large"},
		{projectsfolder.ErrPicturesFull, "notebook_full"},
	} {
		if errors.Is(err, known.err) {
			return notebookFailure(known.code, known.err.Error())
		}
	}
	log.Printf("notebook: the database could not answer (%T)", err)
	return notebookFailure("", "")
}

type notebookLocationsKey struct{}
type notebookLocations func() ([]restjobs.NotebookHome, error)

// Each request, hand-in or background save chooses a destination once. Nested calls share the answer,
// including a lookup error. The store still checks that destination when admitting a write.
func (h *Handler) notebookOperation(ctx context.Context) context.Context {
	if ctx.Value(notebookLocationsKey{}) != nil || h.notes == nil {
		return ctx
	}
	read := sync.OnceValues(func() ([]restjobs.NotebookHome, error) { return readHomes(ctx, h.notes) })
	return context.WithValue(ctx, notebookLocationsKey{}, notebookLocations(read))
}

// Keep an unknown location distinct from an unsupported operation, even after the usual hand-in timeout.
var errLocationUnknown = errors.New("notebook location unknown")

func locationFailure(ctx context.Context, err error) error {
	return errors.Join(errLocationUnknown, noteFailure(ctx, err))
}

func notebookHomes(ctx context.Context, notes restjobs.NoteStore, only ...string) ([]restjobs.NotebookHome, error) {
	if notes == nil {
		return nil, nil
	}
	if read, ok := ctx.Value(notebookLocationsKey{}).(notebookLocations); ok {
		homes, err := read()
		if len(only) == 0 || err != nil {
			return homes, err
		}
		for i, home := range homes {
			if home.Notebook == only[0] {
				return homes[i : i+1], nil
			}
		}
		return nil, nil
	}
	return readHomes(ctx, notes, only...)
}

func readHomes(ctx context.Context, notes restjobs.NoteStore, only ...string) ([]restjobs.NotebookHome, error) {
	limited, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
	defer cancel()
	homes, err := notes.NotebookHomes(limited, only...)
	if err != nil {
		return nil, locationFailure(ctx, err)
	}
	return homes, nil
}

func (h *Handler) isDatabaseNotebook(ctx context.Context, name string) (bool, error) {
	if h.notes == nil {
		return false, nil
	}
	homes, err := notebookHomes(ctx, h.notes, name)
	return err == nil && len(homes) > 0 && !homes[0].Copying, err
}

// databaseNotebooks lists the notebooks of the database.
func (h *Handler) databaseNotebooks(ctx context.Context) ([]FolderProject, error) {
	if h.notes == nil {
		return nil, nil
	}
	homes, err := notebookHomes(ctx, h.notes)
	var notebooks []FolderProject
	for _, home := range homes {
		if !home.Copying {
			notebooks = append(notebooks, FolderProject{Name: home.Notebook, Versioned: true, State: string(projectsfolder.StateReady), Kind: projectsfolder.NotebookKind, Title: home.Title})
		}
	}
	return notebooks, err
}

// Agents must not write to a code folder that shares a name with a database notebook, or when its location is unknown.
func (h *Handler) blockedFolders(ctx context.Context) (func(string) bool, error) {
	homes, err := notebookHomes(ctx, h.notes)
	if err != nil {
		return nil, err
	}
	return func(name string) bool {
		return slices.ContainsFunc(homes, func(home restjobs.NotebookHome) bool { return home.Notebook == name })
	}, nil
}

// Live sessions and journals follow the note, not a name that can be reused after a rename or deletion.
const liveNotePrefix = "notes/"

func (h *Handler) livePageKey(ctx context.Context, notebook, path string) (string, error) {
	if h.notes == nil {
		return "", errNotesNeedPostgres
	}
	homes, err := notebookHomes(ctx, h.notes, notebook)
	if err != nil {
		return "", err
	}
	if len(homes) == 0 || homes[0].Copying {
		return "", missingNoteFile
	}
	limited, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
	defer cancel()
	id, err := h.notes.NoteID(limited, notebook, path)
	if err != nil {
		return "", noteFailure(ctx, err)
	}
	return liveNotePrefix + id, nil
}

// livePagesFor checks that the notebook is still in the database before a live save or restore.
func (h *Handler) livePagesFor(ctx context.Context, notebook, _ string) (notebookPages, error) {
	if h.notes == nil {
		return nil, errNotesNeedPostgres
	}
	homes, err := notebookHomes(ctx, h.notes, notebook)
	if err != nil {
		return nil, err
	}
	if len(homes) == 0 || homes[0].Copying {
		return nil, missingNoteFile
	}
	return h.pages, nil
}

// endMovedPage reports whether the page's address no longer leads to this session: a page that was renamed or removed
// has none at this address any more. A location that cannot be read now changes nothing.
func (h *Handler) endMovedPage(live *liveSession, page string) bool {
	if h.live.lookup(live.notebook, live.page) != live {
		return true
	}
	if h.notes == nil {
		return false
	}
	key, err := h.livePageKey(context.Background(), live.notebook, page)
	if err != nil && !refusedAs(err, "not_found") || key == live.page {
		return false
	}
	return true
}

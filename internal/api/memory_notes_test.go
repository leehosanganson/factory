package restapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// memoryNotes lets a rule about notes run without PostgreSQL. A call it does not have panics: a test that needs more, such
// as what an agent proposed, a move or concurrent writers, uses newNoteServer.
type memoryNotes struct {
	restjobs.NoteStore
	*fakePages
	titles map[string]string
	// saved are the versions written here, by note ID. A page that was there from the start has one version.
	saved map[string][]memoryVersion
	// changed is when a page got its text, by the key of pages. One that is not here is memoryNotesChanged old.
	changed map[string]time.Time
	// files are the pictures and documents, ready once published, and results the work that waits for its review, by
	// job ID.
	files   []restjobs.NoteFile
	ready   map[string]bool
	results map[string]memoryResult
	// before runs at the start of a scan and of the list of waiting work. An error is the answer instead.
	before func(ctx context.Context, call, notebook string) error
	// limit stores who may open a notebook, as the database does together with the notebook.
	limit func(context.Context, restjobs.ProjectAccessChange) (restjobs.ProjectAccess, error)
}

type memoryResult struct {
	restjobs.NoteReceipt
	notebook string
}

type memoryVersion struct {
	restjobs.NoteVersion
	text string
}

var memoryNotesChanged = time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)

// newMemoryNotes keeps pages by "notebook/pages/file.md". The notebook "plan" is always there.
func newMemoryNotes(pages map[string]string) *memoryNotes {
	if pages == nil {
		pages = map[string]string{}
	}
	return &memoryNotes{fakePages: &fakePages{pages: pages}, titles: map[string]string{"plan": "Plan"}, saved: map[string][]memoryVersion{}, changed: map[string]time.Time{}, ready: map[string]bool{}, results: map[string]memoryResult{}}
}

// memoryNoteID stays the same after a restart, as the ID of a stored note does.
func memoryNoteID(notebook, path string) string {
	digest := sha256.Sum256([]byte(notebook + "/" + path))
	return hex.EncodeToString(digest[:16])
}

func (m *memoryNotes) NotebookHomes(_ context.Context, only ...string) ([]restjobs.NotebookHome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var homes []restjobs.NotebookHome
	for _, name := range slices.Sorted(maps.Keys(m.titles)) {
		if len(only) == 0 || slices.Contains(only, name) {
			homes = append(homes, restjobs.NotebookHome{Notebook: name, Title: m.titles[name]})
		}
	}
	return homes, nil
}

func (m *memoryNotes) NotebookTitle(_ context.Context, notebook string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	title, ok := m.titles[notebook]
	return title, ok, nil
}

func (m *memoryNotes) GuardWorkerWrite(_ context.Context, notebook string, enqueue func()) error {
	m.mu.Lock()
	_, ok := m.titles[notebook]
	m.mu.Unlock()
	if ok {
		return restjobs.ErrNotebookNotOnWorker
	}
	enqueue()
	return nil
}

func (m *memoryNotes) NoteID(ctx context.Context, notebook, path string) (string, error) {
	note, _, err := m.ReadNote(ctx, notebook, path)
	return note.ID, err
}

func (m *memoryNotes) ReadNote(_ context.Context, notebook, path string) (restjobs.Note, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	text, ok := m.pages[notebook+"/"+path]
	if !ok {
		return restjobs.Note{}, "", projectsfolder.ErrPageNotFound
	}
	changed, ok := m.changed[notebook+"/"+path]
	if !ok {
		changed = memoryNotesChanged
	}
	note := restjobs.Note{NoteRef: restjobs.NoteRef{Notebook: notebook, ID: memoryNoteID(notebook, path)}, Version: 1, Page: projectsfolder.DescribePage(path, text, changed)}
	note.Version = max(1, int64(len(m.saved[note.ID])))
	return note, text, nil
}

func (m *memoryNotes) ReadNoteByID(ctx context.Context, ref restjobs.NoteRef) (restjobs.Note, string, error) {
	m.mu.Lock()
	key := m.find(ref.Notebook, liveNotePrefix+ref.ID)
	m.mu.Unlock()
	return m.ReadNote(ctx, ref.Notebook, strings.TrimPrefix(key, ref.Notebook+"/"))
}

func (m *memoryNotes) CreateLimitedNotebook(ctx context.Context, title string, access restjobs.ProjectAccessChange, pages ...projectsfolder.NotebookTemplatePage) error {
	if _, err := m.limit(ctx, access); err != nil {
		return err
	}
	return m.CreateNotebook(ctx, access.Alias, title, pages...)
}

func (m *memoryNotes) CreateNotebook(ctx context.Context, notebook, title string, pages ...projectsfolder.NotebookTemplatePage) error {
	m.mu.Lock()
	_, taken := m.titles[notebook]
	if !taken {
		m.titles[notebook] = title
	}
	m.mu.Unlock()
	if taken {
		return restjobs.ErrNotebookExists
	}
	for _, page := range pages {
		if _, err := m.CreateNote(ctx, notebook, page.Path, page.Content, restjobs.NoteChange{Actor: projectsfolder.ActorFactory}); err != nil {
			return err
		}
	}
	return nil
}

func (m *memoryNotes) CreateNote(ctx context.Context, notebook, path, text string, change restjobs.NoteChange) (restjobs.Note, error) {
	// A create that is sent again finds its own note.
	if note, present, err := m.ReadNote(ctx, notebook, path); err == nil && present == text {
		return note, nil
	}
	if !projectsfolder.ValidNewPagePath(path) {
		return restjobs.Note{}, projectsfolder.ErrBadPageName
	}
	others, err := m.ListNotes(ctx, notebook)
	switch {
	case err != nil:
		return restjobs.Note{}, err
	case slices.ContainsFunc(others, func(note restjobs.Note) bool { return projectsfolder.SamePageFile(note.Path, path) }):
		return restjobs.Note{}, projectsfolder.ErrPageExists
	case len(others) >= projectsfolder.MaxNotebookPages:
		return restjobs.Note{}, projectsfolder.ErrNotebookFull
	}
	return m.write(ctx, notebook, path, text, "create", change)
}

func (m *memoryNotes) SaveNote(ctx context.Context, ref restjobs.NoteRef, text, baseHash string, change restjobs.NoteChange) (restjobs.Note, error) {
	return m.save(ctx, ref, text, baseHash, "save", change)
}

func (m *memoryNotes) RestoreNote(ctx context.Context, ref restjobs.NoteRef, version int64, baseHash string, change restjobs.NoteChange) (restjobs.Note, error) {
	_, text, err := m.ReadNoteVersion(ctx, ref, version)
	if err != nil {
		return restjobs.Note{}, err
	}
	return m.save(ctx, ref, text, baseHash, "restore", change)
}

// save is a change as the database makes it: the text it has already is no change, and another base is refused.
func (m *memoryNotes) save(ctx context.Context, ref restjobs.NoteRef, text, baseHash, kind string, change restjobs.NoteChange) (restjobs.Note, error) {
	if len(text) > projectsfolder.MaxPageBytes {
		return restjobs.Note{}, projectsfolder.ErrPageTooLarge
	}
	note, current, err := m.ReadNoteByID(ctx, ref)
	switch {
	case err != nil || text == current:
		return note, err
	case note.Hash != baseHash:
		return restjobs.Note{}, projectsfolder.ErrPageChanged
	}
	return m.write(ctx, ref.Notebook, note.Path, text, kind, change)
}

func (m *memoryNotes) write(ctx context.Context, notebook, path, text, kind string, change restjobs.NoteChange) (restjobs.Note, error) {
	if len(text) > projectsfolder.MaxPageBytes {
		return restjobs.Note{}, projectsfolder.ErrPageTooLarge
	}
	id := memoryNoteID(notebook, path)
	m.mu.Lock()
	m.saved[id] = m.versionsLocked(notebook, path)
	m.pages[notebook+"/"+path] = text
	m.saved[id] = append(m.saved[id], memoryVersion{restjobs.NoteVersion{Version: int64(len(m.saved[id])) + 1, Path: path, Kind: kind, NoteChange: change, CreatedAt: memoryNotesChanged}, text})
	m.mu.Unlock()
	note, _, err := m.ReadNote(ctx, notebook, path)
	return note, err
}

func (m *memoryNotes) versionsLocked(notebook, path string) []memoryVersion {
	versions := m.saved[memoryNoteID(notebook, path)]
	if text, ok := m.pages[notebook+"/"+path]; ok && len(versions) == 0 {
		versions = []memoryVersion{{restjobs.NoteVersion{Version: 1, Path: path, Kind: "create", NoteChange: restjobs.NoteChange{Actor: projectsfolder.ActorYou}, CreatedAt: memoryNotesChanged}, text}}
	}
	return versions
}

func (m *memoryNotes) versions(ctx context.Context, ref restjobs.NoteRef) ([]memoryVersion, error) {
	note, _, err := m.ReadNoteByID(ctx, ref)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versionsLocked(ref.Notebook, note.Path), nil
}

func (m *memoryNotes) NoteHistory(ctx context.Context, ref restjobs.NoteRef) ([]restjobs.NoteVersion, bool, error) {
	versions, err := m.versions(ctx, ref)
	var newest []restjobs.NoteVersion
	for _, version := range slices.Backward(versions) {
		newest = append(newest, version.NoteVersion)
	}
	return newest, false, err
}

func (m *memoryNotes) ReadNoteVersion(ctx context.Context, ref restjobs.NoteRef, number int64) (restjobs.NoteVersion, string, error) {
	versions, err := m.versions(ctx, ref)
	if err == nil && (number < 1 || number > int64(len(versions))) {
		err = projectsfolder.ErrVersionNotFound
	}
	if err != nil {
		return restjobs.NoteVersion{}, "", err
	}
	version := versions[number-1]
	return version.NoteVersion, version.text, nil
}

func (m *memoryNotes) ScanNotes(ctx context.Context, notebooks []string, maxBytes int64) ([]restjobs.ScannedNote, bool, error) {
	if m.before != nil {
		if err := m.before(ctx, "scan", strings.Join(notebooks, " ")); err != nil {
			return nil, false, err
		}
	}
	m.mu.Lock()
	keys := slices.Sorted(maps.Keys(m.pages))
	m.mu.Unlock()
	var notes []restjobs.ScannedNote
	more := false
	for _, key := range keys {
		notebook, path, _ := strings.Cut(key, "/")
		if slices.Contains(notebooks, notebook) {
			note, text, err := m.ReadNote(ctx, notebook, path)
			if err != nil {
				return nil, false, err
			}
			scanned := restjobs.ScannedNote{Note: note}
			if maxBytes -= int64(len(text)); maxBytes >= 0 {
				scanned.Text = &text
			}
			more = more || scanned.Text == nil
			notes = append(notes, scanned)
		}
	}
	return notes, more, nil
}

func (m *memoryNotes) ListNotes(ctx context.Context, notebook string) ([]restjobs.Note, error) {
	scanned, _, err := m.ScanNotes(ctx, []string{notebook}, math.MaxInt64)
	var notes []restjobs.Note
	for _, note := range scanned {
		notes = append(notes, note.Note)
	}
	return notes, err
}

func (m *memoryNotes) BeginNoteFile(_ context.Context, file restjobs.NoteFile) error {
	file.CreatedAt, file.ChangedAt = memoryNotesChanged, memoryNotesChanged
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files = append(m.files, file)
	return nil
}

// PublishNoteFile shows a file that was begun, as the database does.
func (m *memoryNotes) PublishNoteFile(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ready[key] || !slices.ContainsFunc(m.files, func(file restjobs.NoteFile) bool { return file.Key == key }) {
		return errors.New("no file waits under this key")
	}
	m.ready[key] = true
	return nil
}

func (m *memoryNotes) ReadyNoteFiles(_ context.Context, notebook string) ([]restjobs.NoteFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(m.files), func(file restjobs.NoteFile) bool { return file.Notebook != notebook || !m.ready[file.Key] }), nil
}

func (m *memoryNotes) WaitingNotes(ctx context.Context, notebook string) ([]string, error) {
	if m.before != nil {
		if err := m.before(ctx, "waiting", notebook); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	waiting := []string{}
	for _, job := range slices.Sorted(maps.Keys(m.results)) {
		if result := m.results[job]; result.notebook == notebook && !result.Done {
			waiting = append(waiting, job[:8])
		}
	}
	return waiting, nil
}

func (m *memoryNotes) ReviewProposal(_ context.Context, job, notebook, _ string) ([]restjobs.ReviewNote, []restjobs.NoteFile, *restjobs.NoteReceipt, error) {
	m.mu.Lock()
	result, ok := m.results[job]
	m.mu.Unlock()
	switch {
	case !ok || result.notebook != notebook:
		return nil, nil, nil, sql.ErrNoRows
	case result.Done:
		return nil, nil, &result.NoteReceipt, nil
	}
	return nil, nil, nil, nil
}

// ReviewPicture finds a picture of the notebook as the run saw it. Like ReviewProposal, it leaves who asks to the handler.
func (m *memoryNotes) ReviewPicture(ctx context.Context, job, notebook, _, name string, _ bool) (restjobs.NoteFile, error) {
	m.mu.Lock()
	result, ok := m.results[job]
	m.mu.Unlock()
	if !ok || result.notebook != notebook {
		return restjobs.NoteFile{}, sql.ErrNoRows
	}
	files, err := m.ReadyNoteFiles(ctx, notebook)
	if i := slices.IndexFunc(files, func(file restjobs.NoteFile) bool { return file.Name == name }); err == nil && i >= 0 {
		return files[i], nil
	}
	return restjobs.NoteFile{}, sql.ErrNoRows
}

func (m *memoryNotes) DecideProposal(ctx context.Context, notebook, person string, change restjobs.NoteChange, _ []restjobs.NoteDecision) (restjobs.NoteReceipt, []string, error) {
	_, _, _, err := m.ReviewProposal(ctx, change.RunID, notebook, person)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		m.results[change.RunID] = memoryResult{restjobs.NoteReceipt{Done: true}, notebook}
	}
	return m.results[change.RunID].NoteReceipt, nil, err
}

func (*memoryNotes) UnsavedNotes(context.Context, string) ([]string, error) { return nil, nil }
func (*memoryNotes) CarryLivePage(context.Context, restjobs.NoteRef) (string, bool, error) {
	return "", false, nil
}

// neverAnswer is a database that is too slow for any reader.
func neverAnswer(ctx context.Context, _, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

// noteTestHandler is folderOperatorHandler with the notebook "plan" in the database, and pages as in newMemoryNotes.
func noteTestHandler(t *testing.T, clock *time.Time, pages map[string]string) (*Handler, *memoryNotes) {
	t.Helper()
	handler, notes := folderOperatorHandler(t, clock), newMemoryNotes(pages)
	handler.keepNotebooksIn(notes)
	return handler, notes
}

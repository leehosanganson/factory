package restjobs

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// MemoryNotes is a NoteStore for tests. It is not part of LocalManager, because a server without PostgreSQL would lose
// its notes at a restart.
type MemoryNotes struct {
	mu     sync.Mutex
	titles map[string]string
	notes  map[string]*memoryNote
	files  map[string]NoteFile
}

type memoryNote struct {
	Note
	removed  bool
	versions []memoryNoteVersion
}

type memoryNoteVersion struct {
	NoteVersion
	text  string
	files []string
}

func NewMemoryNotes() *MemoryNotes {
	return &MemoryNotes{titles: map[string]string{}, notes: map[string]*memoryNote{}, files: map[string]NoteFile{}}
}

func (m *MemoryNotes) CreateNotebook(_ context.Context, notebook, title string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if notebook == "" || !projectsfolder.ValidNotebookTitle(title) {
		return projectsfolder.ErrBadInput
	}
	if _, ok := m.titles[notebook]; ok {
		return ErrNotebookExists
	}
	m.titles[notebook] = title
	return nil
}

func (m *MemoryNotes) NotebookTitle(_ context.Context, notebook string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	title, ok := m.titles[notebook]
	return title, ok, nil
}

func (m *MemoryNotes) ListNotes(_ context.Context, notebook string) ([]Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	notes := []Note{}
	for _, note := range m.notes {
		if note.Notebook == notebook && !note.removed {
			notes = append(notes, note.Note)
		}
	}
	slices.SortFunc(notes, func(a, b Note) int { return strings.Compare(a.Path, b.Path) })
	return notes, nil
}

func (m *MemoryNotes) ReadNote(_ context.Context, notebook, path string) (Note, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if note := m.at(notebook, path); note != nil {
		return note.Note, note.text(), nil
	}
	return Note{}, "", projectsfolder.ErrPageNotFound
}

func (m *MemoryNotes) CreateNote(_ context.Context, notebook, path, text string, change NoteChange) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.titles[notebook]; !ok {
		return Note{}, ErrNotebookNotInDatabase
	}
	if err := checkNoteText(text); err != nil {
		return Note{}, err
	}
	if note := m.at(notebook, path); note != nil && note.text() == text {
		return note.Note, nil
	}
	if err := checkNoteName(path, m.paths(notebook, "")); err != nil {
		return Note{}, err
	}
	note := &memoryNote{Note: Note{NoteRef: NoteRef{notebook, newNoteID()}}}
	if err := m.put(note, path, text, "create", 0, change); err != nil {
		return Note{}, err
	}
	m.notes[note.ID] = note
	return note.Note, nil
}

func (m *MemoryNotes) SaveNote(_ context.Context, ref NoteRef, text, baseHash string, change NoteChange) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save(ref, text, baseHash, "save", 0, change)
}

func (m *MemoryNotes) RestoreNote(_ context.Context, ref NoteRef, version int64, baseHash string, change NoteChange) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.version(ref, version)
	if err != nil {
		return Note{}, err
	}
	return m.save(ref, old.text, baseHash, "restore", version, change)
}

func (m *MemoryNotes) save(ref NoteRef, text, baseHash, kind string, restoredFrom int64, change NoteChange) (Note, error) {
	if err := checkNoteText(text); err != nil {
		return Note{}, err
	}
	note, err := m.present(ref)
	if err != nil {
		return Note{}, err
	}
	if note.text() == text {
		return note.Note, nil
	}
	if note.Hash != baseHash {
		return Note{}, projectsfolder.ErrPageChanged
	}
	err = m.put(note, note.Path, text, kind, restoredFrom, change)
	return note.Note, err
}

func (m *MemoryNotes) RenameNote(_ context.Context, ref NoteRef, path string, change NoteChange) (Note, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	note, err := m.present(ref)
	if err != nil || note.Path == path {
		return note.Note, err
	}
	if err := checkNoteName(path, m.paths(ref.Notebook, ref.ID)); err != nil {
		return Note{}, err
	}
	err = m.put(note, path, note.text(), "rename", 0, change)
	return note.Note, err
}

func (m *MemoryNotes) RemoveNote(_ context.Context, ref NoteRef, baseHash string, change NoteChange) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	note, err := m.present(ref)
	if err != nil {
		return err
	}
	if note.Hash != baseHash {
		return projectsfolder.ErrPageChanged
	}
	if err := m.put(note, note.Path, note.text(), "remove", 0, change); err != nil {
		return err
	}
	note.removed = true
	return nil
}

func (m *MemoryNotes) NoteHistory(_ context.Context, ref NoteRef) ([]NoteVersion, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	note := m.notes[ref.ID]
	if note == nil || note.Notebook != ref.Notebook {
		return nil, false, projectsfolder.ErrPageNotFound
	}
	var versions []NoteVersion
	for _, version := range slices.Backward(note.versions) {
		if len(versions) == projectsfolder.MaxHistoryVersions {
			return versions, true, nil
		}
		versions = append(versions, version.NoteVersion)
	}
	return versions, false, nil
}

func (m *MemoryNotes) ReadNoteVersion(_ context.Context, ref NoteRef, version int64) (NoteVersion, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	found, err := m.version(ref, version)
	return found.NoteVersion, found.text, err
}

func (n *memoryNote) text() string { return n.versions[len(n.versions)-1].text }

func (m *MemoryNotes) at(notebook, path string) *memoryNote {
	for _, note := range m.notes {
		if note.Notebook == notebook && note.Path == path && !note.removed {
			return note
		}
	}
	return nil
}

// present returns an empty note beside an error, so that callers can hand it on.
func (m *MemoryNotes) present(ref NoteRef) (*memoryNote, error) {
	note := m.notes[ref.ID]
	if note == nil || note.Notebook != ref.Notebook || note.removed {
		return &memoryNote{}, projectsfolder.ErrPageNotFound
	}
	return note, nil
}

func (m *MemoryNotes) version(ref NoteRef, version int64) (memoryNoteVersion, error) {
	note := m.notes[ref.ID]
	if note == nil || note.Notebook != ref.Notebook || version < 1 || version > int64(len(note.versions)) {
		return memoryNoteVersion{}, projectsfolder.ErrVersionNotFound
	}
	return note.versions[version-1], nil
}

func (m *MemoryNotes) paths(notebook, except string) []string {
	var paths []string
	for _, note := range m.notes {
		if note.Notebook == notebook && note.ID != except && !note.removed {
			paths = append(paths, note.Path)
		}
	}
	return paths
}

func (m *MemoryNotes) put(note *memoryNote, path, text, kind string, restoredFrom int64, change NoteChange) error {
	if err := change.check(); err != nil {
		return err
	}
	next, version := note.next(path, text, kind, restoredFrom, change)
	var files []string
	shown := projectsfolder.PagePictures(text)
	for key, file := range m.files {
		if file.Notebook == note.Notebook && file.Kind == NotePicture && file.state == "ready" && slices.Contains(shown, file.Name) {
			files = append(files, key)
		}
	}
	note.Note = next
	note.versions = append(note.versions, memoryNoteVersion{version, text, files})
	return nil
}

func (m *MemoryNotes) readyNames(file NoteFile) []string {
	var names []string
	for _, other := range m.files {
		if other.Notebook == file.Notebook && other.Kind == file.Kind && other.state == "ready" {
			names = append(names, other.Name)
		}
	}
	return names
}

func (m *MemoryNotes) BeginNoteFile(_ context.Context, file NoteFile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := file.check(); err != nil {
		return err
	}
	if _, ok := m.titles[file.Notebook]; !ok {
		return ErrNotebookNotInDatabase
	}
	if _, ok := m.files[file.Key]; ok {
		return errFileState
	}
	if err := file.checkRoom(m.readyNames(file)); err != nil {
		return err
	}
	file.CreatedAt = time.Now().UTC()
	file.ChangedAt, file.state = file.CreatedAt, "pending"
	m.files[file.Key] = file
	return nil
}

func (m *MemoryNotes) PublishNoteFile(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	file := m.files[key]
	if file.state != "pending" {
		return errFileState
	}
	if err := file.checkRoom(m.readyNames(file)); err != nil {
		return err
	}
	file.state, file.ChangedAt = "ready", time.Now().UTC()
	m.files[key] = file
	for _, note := range m.notes {
		if file.Kind == NotePicture && note.Notebook == file.Notebook && !note.removed && slices.Contains(projectsfolder.PagePictures(note.text()), file.Name) {
			head := &note.versions[len(note.versions)-1]
			head.files = append(head.files, key)
		}
	}
	return nil
}

func (m *MemoryNotes) ReadyNoteFiles(_ context.Context, notebook string) ([]NoteFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	files := []NoteFile{}
	for _, file := range m.files {
		if file.Notebook == notebook && file.state == "ready" {
			files = append(files, file)
		}
	}
	slices.SortFunc(files, func(a, b NoteFile) int { return strings.Compare(a.Kind+"/"+a.Name, b.Kind+"/"+b.Name) })
	return files, nil
}

func (m *MemoryNotes) DeleteNoteFile(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if file, ok := m.files[key]; ok && file.state != "deleted" {
		file.state, file.ChangedAt = "deleted", time.Now().UTC()
		m.files[key] = file
	}
	return nil
}

func (m *MemoryNotes) shown(key string) bool {
	for _, note := range m.notes {
		for _, version := range note.versions {
			if slices.Contains(version.files, key) {
				return true
			}
		}
	}
	return false
}

func (m *MemoryNotes) ExpiredNoteFiles(_ context.Context, now time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for key, file := range m.files {
		if file.state != "ready" && !file.ChangedAt.After(now.Add(-NoteFileKeep)) && !m.shown(key) {
			file.state = "deleted"
			m.files[key] = file
			keys = append(keys, key)
		}
	}
	return keys, nil
}

func (m *MemoryNotes) ForgetNoteFile(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files[key].state == "deleted" && !m.shown(key) {
		delete(m.files, key)
	}
	return nil
}

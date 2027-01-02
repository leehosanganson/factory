package restjobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// NoteFileKeep is how long the bytes of a note file outlive its deletion, or an upload that never finished. A copy of
// the files made within this time of a copy of the database holds every file the database names.
const NoteFileKeep = 7 * 24 * time.Hour

const (
	NotePicture = "picture"
	NoteSource  = "source"
)

var (
	ErrNotesUnsupported      = errors.New("notes in the database are not supported by this store: they need PostgreSQL")
	ErrNotebookExists        = errors.New("a notebook with this name is already in the database")
	ErrNotebookNotOnWorker   = errors.New("this notebook is no longer writable on the Worker")
	ErrNotebookNotInDatabase = errors.New("this notebook is not kept in the database")
	ErrNoteFileExists        = errors.New("this notebook already has a file with this name")
)

// NoteStore keeps the notes of notebooks whose home is the database. Refusals a person can meet are the errors of
// projectsfolder, so they read the same as for a notebook on a Worker. Each call changes
// a notebook in one transaction; ExpiredNoteFiles has one for each notebook. Each note or file operation except ExpiredNoteFiles
// answers ErrNotebookNotInDatabase for a notebook whose home is not the database, also while it is copied here.
type NoteStore interface {
	// LockNotebookMoves returns false while another server moves a notebook or cleans up. Otherwise call the function it
	// returns when that work is done.
	LockNotebookMoves(context.Context) (func(), bool, error)
	BeginNotebookImport(context.Context, string, string, projectsfolder.MoveList) error
	ReserveImportFile(context.Context, string, string, projectsfolder.MoveItem) error
	ImportNotebookBatch(context.Context, string, projectsfolder.MoveList, int, map[int]string) error
	FreezeNotebookImport(context.Context, string) error
	SwitchNotebookImport(context.Context, string, projectsfolder.MoveList, map[int]string) error
	UnfinishedNotebookImports(context.Context) ([]string, error)
	AbortNotebookImport(context.Context, string) ([]string, error)
	FinishImportCleanup(context.Context, string) error
	ImportOrigin(context.Context, string) (string, error)
	WaitingNotes(ctx context.Context, notebook string) ([]string, error)
	// CreateNotebook makes a notebook with its first pages, or nothing at all. It refuses a name the database has with
	// ErrNotebookExists; it does not know the folders of a Worker.
	CreateNotebook(ctx context.Context, notebook, title string, pages ...projectsfolder.NotebookTemplatePage) error
	// CreateLimitedNotebook makes the notebook that access names together with who may open it, so neither is ever there
	// alone. It refuses with ErrNotebookExists also when somebody's access to that name is stored already.
	CreateLimitedNotebook(ctx context.Context, title string, access ProjectAccessChange, pages ...projectsfolder.NotebookTemplatePage) error
	// NotebookHomes tells which of the named notebooks, or of all when none is named, are in the database or on their
	// way there, by name. A notebook it leaves out is a Worker's.
	NotebookHomes(ctx context.Context, only ...string) ([]NotebookHome, error)
	// GuardWorkerWrite admits a write to the Worker queue only while the notebook is still writable there.
	// enqueue must not wait for a Worker or call back into the store.
	GuardWorkerWrite(ctx context.Context, notebook string, enqueue func()) error
	// NotebookTitle returns false for a notebook that a Worker still keeps, also while it is copied here.
	NotebookTitle(ctx context.Context, notebook string) (string, bool, error)

	ListNotes(ctx context.Context, notebook string) ([]Note, error)
	// ScanNotes returns current pages in notebook and path order. Text is nil from the first page beyond maxBytes.
	ScanNotes(ctx context.Context, notebooks []string, maxBytes int64) ([]ScannedNote, bool, error)
	NoteID(ctx context.Context, notebook, path string) (string, error)
	// UnsavedNotes lists the notes of a notebook with typed words that are kept, but not in the note itself yet.
	UnsavedNotes(ctx context.Context, notebook string) ([]string, error)
	// MovedNote is the ID of the note that a folder's page became when its notebook came to the database, whatever the
	// note is called now. It is empty when there was none, or when that note is removed. The time of the move is the
	// changed_us of the notebook's home, so the switch must set it and nothing may change it later.
	MovedNote(ctx context.Context, notebook, page string) (string, error)
	// CarryLivePage gives the note what live editing kept of its page while the notebook was in a folder: unsaved steps,
	// suggestions and comments. It returns the name of that page, empty for a note made later, and false when there is
	// nothing to carry or when the note has live state of its own.
	CarryLivePage(ctx context.Context, ref NoteRef) (string, bool, error)
	ReadNoteByID(ctx context.Context, ref NoteRef) (Note, string, error)
	ReadNote(ctx context.Context, notebook, path string) (Note, string, error)
	// CreateNote refuses a name that some computers treat as the same file as another note's.
	CreateNote(ctx context.Context, notebook, path, text string, change NoteChange) (Note, error)
	// SaveNote refuses with ErrPageChanged when baseHash is not the hash of the present text. The text the note already
	// has succeeds without a version, whatever the base, so a retry after a lost answer is not refused.
	SaveNote(ctx context.Context, ref NoteRef, text, baseHash string, change NoteChange) (Note, error)
	// RestoreNote saves the text of an earlier version as a new one, under the rules of SaveNote. A deleted
	// picture that version shows comes back, unless the notebook now has another picture with its name.
	RestoreNote(ctx context.Context, ref NoteRef, version int64, baseHash string, change NoteChange) (Note, error)
	RenameNote(ctx context.Context, ref NoteRef, path string, change NoteChange) (Note, error)
	// RemoveNote frees the note's name. Its versions stay readable by its ID.
	RemoveNote(ctx context.Context, ref NoteRef, baseHash string, change NoteChange) error
	// NoteHistory lists the newest projectsfolder.MaxHistoryVersions versions, newest first, and says whether there are more.
	NoteHistory(ctx context.Context, ref NoteRef) ([]NoteVersion, bool, error)
	ReadNoteVersion(ctx context.Context, ref NoteRef, version int64) (NoteVersion, string, error)

	// BeginNoteFile records an upload before its bytes are written, and PublishNoteFile makes it visible after.
	BeginNoteFile(context.Context, NoteFile) error
	PublishNoteFile(ctx context.Context, key string) error
	ReadyNoteFiles(ctx context.Context, notebook string) ([]NoteFile, error)
	DeleteNoteFile(ctx context.Context, notebook, key string) error
	// ExpiredNoteFiles gives the files whose bytes may go: deleted or unfinished for NoteFileKeep, and shown by no version.
	// It marks an unfinished upload as deleted first, so that it cannot be published any more.
	// It passes over notebooks whose home is not the database. PostgreSQL also returns detached
	// proposal keys after the same delay, never files of a complete proposal or a live attempt.
	ExpiredNoteFiles(ctx context.Context, now time.Time) ([]string, error)
	// ForgetNoteFile removes the row of a file whose bytes are gone.
	ForgetNoteFile(ctx context.Context, key string) error
}

var _ NoteStore = (*PostgresStore)(nil)

// Notes is the note store of a job store, or ErrNotesUnsupported.
func Notes(store any) (NoteStore, error) {
	if notes, ok := store.(NoteStore); ok {
		return notes, nil
	}
	return nil, ErrNotesUnsupported
}

// NotebookHome is a notebook in the database, or one that is being copied there while a Worker still keeps it.
type NotebookHome struct {
	Notebook, Title string
	Copying         bool
	// Moved tells that it came from a folder, and Worker on which computer that folder is, when that is known.
	Moved  bool
	Worker string
}

// NoteRef names a note by its ID, which a rename keeps. The notebook is part of it so that a caller who may open one
// notebook cannot reach the notes of another.
type NoteRef struct{ Notebook, ID string }

type ScannedNote struct {
	Note
	Text *string
}

type Note struct {
	NoteRef
	Version int64
	projectsfolder.Page
}

// NoteChange says who made a change. Credits is what projectsfolder.EncodeContributors gives.
type NoteChange struct {
	Actor                   projectsfolder.Actor
	Credits, RunID, Summary string
}

type NoteVersion struct {
	Version          int64
	Path, Hash, Kind string
	NoteChange
	RestoredFrom int64
	CreatedAt    time.Time
}

type NoteFile struct {
	Key, Notebook, Kind, Name, MediaType, SHA256 string
	Size                                         int64
	CreatedAt, ChangedAt                         time.Time
}

func newNoteID() string {
	var value [16]byte
	rand.Read(value[:])
	return hex.EncodeToString(value[:])
}

func checkNoteText(text string) error {
	if len(text) > projectsfolder.MaxPageBytes {
		return projectsfolder.ErrPageTooLarge
	}
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return projectsfolder.ErrPageUnsupported
	}
	return nil
}

func (c NoteChange) check() error {
	if c.Actor != projectsfolder.ActorYou && c.Actor != projectsfolder.ActorFactory || c.Credits != "" && projectsfolder.DecodeContributors(c.Credits) == nil {
		return projectsfolder.ErrBadInput
	}
	return nil
}

// checkNoteName checks a new name against the paths of the notebook's other notes.
func checkNoteName(path string, others []string) error {
	if !projectsfolder.ValidNewPagePath(path) {
		return projectsfolder.ErrBadPageName
	}
	for _, other := range others {
		if projectsfolder.SamePageFile(other, path) {
			return projectsfolder.ErrPageExists
		}
	}
	if len(others) >= projectsfolder.MaxNotebookPages {
		return projectsfolder.ErrNotebookFull
	}
	return nil
}

// next is the note after a change, and the version that records it.
func (n Note) next(path, text, kind string, restoredFrom int64, change NoteChange) (Note, NoteVersion) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	n.Page = projectsfolder.DescribePage(path, text, now)
	n.Version++
	if change.Summary == "" {
		switch kind {
		case "restore":
			change.Summary = "Restored an earlier version of " + n.Title
		case "rename":
			change.Summary = "Renamed " + n.Title
		case "remove":
			change.Summary = "Removed " + n.Title
		}
	}
	change.Summary = projectsfolder.PageSubject(change.Actor, change.Summary, n.Title)
	return n, NoteVersion{Version: n.Version, Path: path, Hash: n.Hash, Kind: kind, NoteChange: change, RestoredFrom: restoredFrom, CreatedAt: now}
}

func (f NoteFile) check() error {
	switch f.Kind {
	case NotePicture:
		if !projectsfolder.ValidPictureName(f.Name) {
			return projectsfolder.ErrBadPictureName
		}
		if f.Size > projectsfolder.MaxPictureBytes {
			return projectsfolder.ErrPictureTooLarge
		}
	case NoteSource:
		if !projectsfolder.ValidSourceName(f.Name) {
			return projectsfolder.ErrBadSourceName
		}
		if f.Size > projectsfolder.MaxSourceBytes {
			return projectsfolder.ErrSourceUploadTooLarge
		}
	default:
		return projectsfolder.ErrBadInput
	}
	if f.Key == "" || f.Size < 0 {
		return projectsfolder.ErrBadInput
	}
	return nil
}

// checkRoom checks a file against the names of the notebook's ready files of its kind. An unfinished upload does not
// hold its name, so that a person can add the file again at once.
func (f NoteFile) checkRoom(ready []string) error {
	for _, name := range ready {
		if projectsfolder.SamePageFile(name, f.Name) {
			return ErrNoteFileExists
		}
	}
	if f.Kind == NotePicture && len(ready) >= projectsfolder.MaxNotebookPictures {
		return projectsfolder.ErrPicturesFull
	}
	return nil
}

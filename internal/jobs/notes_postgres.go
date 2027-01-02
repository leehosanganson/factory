package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (s *PostgresStore) CreateNotebook(ctx context.Context, notebook, title string, pages ...projectsfolder.NotebookTemplatePage) error {
	if err := s.checkNewNotebook(notebook, title); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := createNotebookTx(ctx, tx, notebook, title, pages); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) CreateLimitedNotebook(ctx context.Context, title string, access ProjectAccessChange, pages ...projectsfolder.NotebookTemplatePage) error {
	access, err := normalizeProjectAccessChange(access)
	if err != nil {
		return err
	}
	if err := s.checkNewNotebook(access.Alias, title); err != nil {
		return err
	}
	return changeProjectAccess(ctx, s.db, lockProjectAccess, func(ctx context.Context, tx *sql.Tx) error {
		_, err := setProjectAccessTx(ctx, tx, access, `request_json::jsonb->>'repository'`)
		if errors.Is(err, ErrProjectAccessConflict) {
			return ErrNotebookExists
		}
		if err != nil {
			return err
		}
		return createNotebookTx(ctx, tx, access.Alias, title, pages)
	})
}

func (s *PostgresStore) checkNewNotebook(notebook, title string) error {
	if !projectsfolder.ValidName(notebook) {
		return projectsfolder.ErrBadName
	}
	if !projectsfolder.ValidNotebookTitle(title) {
		return projectsfolder.ErrBadInput
	}
	return s.checkLiveOpen()
}

func createNotebookTx(ctx context.Context, tx *sql.Tx, notebook, title string, pages []projectsfolder.NotebookTemplatePage) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO factory_notebook_homes(notebook,title,home,state,changed_us) VALUES($1,$2,'database','ready',$3) ON CONFLICT DO NOTHING`, notebook, title, time.Now().UnixMicro())
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotebookExists, err)
	}
	var names []string
	for _, page := range pages {
		if err := errors.Join(checkNoteText(page.Content), checkNoteName(page.Path, names)); err != nil {
			return err
		}
		names = append(names, page.Path)
		if _, err := putNote(ctx, tx, Note{NoteRef: NoteRef{notebook, newNoteID()}}, page.Path, page.Content, "create", 0, NoteChange{Actor: projectsfolder.ActorFactory, Summary: "Notebook created"}); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) NotebookTitle(ctx context.Context, notebook string) (string, bool, error) {
	if err := s.checkLiveOpen(); err != nil {
		return "", false, err
	}
	var title string
	err := s.db.QueryRowContext(ctx, `SELECT title FROM factory_notebook_homes WHERE notebook=$1 AND home='database'`, notebook).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return title, err == nil, err
}

func (s *PostgresStore) NotebookHomes(ctx context.Context, only ...string) ([]NotebookHome, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT notebook,title,home='worker' FROM factory_notebook_homes WHERE (home='database' OR state<>'ready') AND ($1::text[] IS NULL OR notebook=ANY($1)) ORDER BY notebook COLLATE "C"`, only)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var homes []NotebookHome
	for rows.Next() {
		var home NotebookHome
		if err := rows.Scan(&home.Notebook, &home.Title, &home.Copying); err != nil {
			return nil, err
		}
		homes = append(homes, home)
	}
	return homes, rows.Err()
}

// GuardWorkerWrite holds the location stable only until enqueue returns. A Worker notebook usually has no row,
// so a row lock alone would not exclude a concurrent insert. SHARE allows other admissions and note reads and
// writes, but blocks changes to the location table. A future migration must still drain already admitted writes.
func (s *PostgresStore) GuardWorkerWrite(ctx context.Context, notebook string, enqueue func()) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_notebook_homes IN SHARE MODE`); err != nil {
		return err
	}
	var blocked bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_notebook_homes WHERE notebook=$1 AND (home<>'worker' OR state<>'ready'))`, notebook).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return ErrNotebookNotOnWorker
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	enqueue()
	return nil
}

// changeNotebook runs one change of a notebook's notes or files in a transaction. The lock on the notebook's row puts
// these changes one after another, as the folder's lock does on a Worker, and keeps them apart from a switch of its home.
// Each statement after the lock must see what the change before it wrote, which read committed gives. A transaction
// takes one notebook only, so that two of them cannot wait for each other.
func (s *PostgresStore) changeNotebook(ctx context.Context, notebook string, change func(*sql.Tx) error) error {
	return s.inNotebook(ctx, notebook, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, ` AND state='ready' FOR UPDATE`, change)
}

// readNotebook runs the reads of a notebook on one state of the database.
func (s *PostgresStore) readNotebook(ctx context.Context, notebook string, read func(*sql.Tx) error) error {
	return s.inNotebook(ctx, notebook, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, ``, read)
}

// inNotebook is the one place that keeps a notebook on a Worker, or half copied from it, out of reach.
func (s *PostgresStore) inNotebook(ctx context.Context, notebook string, options *sql.TxOptions, more string, do func(*sql.Tx) error) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, options)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A first edit updates import_undoable. Take the same locks as undo in
	// the same order, so a claim waiting for SHARE cannot split them.
	if !options.ReadOnly {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_notebook_homes IN ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
	}
	var found int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM factory_notebook_homes WHERE notebook=$1 AND home='database'`+more, notebook).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotebookNotInDatabase
	}
	if err != nil {
		return err
	}
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const (
	noteColumns     = `SELECT n.id,n.notebook,n.path,n.title,n.type,n.version,v.sha256,octet_length(b.body),v.created_us`
	versionText     = ` JOIN factory_note_versions b ON b.note_id=v.note_id AND b.version=v.body_version`
	currentVersions = ` FROM factory_notes n JOIN factory_note_versions v ON v.note_id=n.id AND v.version=n.version` + versionText
	presentNotes    = currentVersions + ` WHERE n.deleted_us IS NULL AND n.notebook=$1`
)

func scanNote(row interface{ Scan(...any) error }, more ...any) (Note, error) {
	var note Note
	var updated int64
	err := row.Scan(append([]any{&note.ID, &note.Notebook, &note.Path, &note.Title, &note.Type, &note.Version, &note.Hash, &note.Size, &updated}, more...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, projectsfolder.ErrPageNotFound
	}
	if err != nil {
		return Note{}, err
	}
	note.UpdatedAt = time.UnixMicro(updated).UTC()
	return note, nil
}

// ReadingFolder derives the project folder from a live remote claim, without extending its lease.
func (s *PostgresStore) ReadingFolder(ctx context.Context, a AttemptHandle) (string, error) {
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var folder string
	err = tx.QueryRowContext(ctx, `SELECT j.request_json::jsonb->>'repository' FROM factory_jobs j
 JOIN factory_rest_remote_claims c ON c.job_id=j.id
 WHERE j.id=$1 AND NOT j.cancellation_requested AND c.generation=$2 AND c.owner_token=$3 AND c.worker_id=$4 AND c.boot_id=$5`,
		a.JobID, a.Generation, a.OwnerToken, a.WorkerID, a.BootID).Scan(&folder)
	return folder, err
}

// Keep metadata beyond the byte limit so links can still resolve their destinations.
func (s *PostgresStore) ScanNotes(ctx context.Context, notebooks []string, maxBytes int64) ([]ScannedNote, bool, error) {
	return s.ScanNotesAfter(ctx, notebooks, maxBytes, "")
}

// ScanNotesAfter reads whole versions. A path cursor still works if a previous page disappears.
func (s *PostgresStore) ScanNotesAfter(ctx context.Context, notebooks []string, maxBytes int64, after string) ([]ScannedNote, bool, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, false, err
	}
	const order = ` ORDER BY n.notebook COLLATE "C",n.path COLLATE "C"`
	rows, err := s.db.QueryContext(ctx, noteColumns+`,
 CASE WHEN sum(octet_length(b.body)) OVER (`+order+`) <= $2 THEN b.body END`+currentVersions+`
 JOIN factory_notebook_homes h ON h.notebook=n.notebook AND h.home='database'
 WHERE n.deleted_us IS NULL AND n.notebook=ANY($1::text[]) AND n.path COLLATE "C">$3`+order, notebooks, maxBytes, after)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var notes []ScannedNote
	truncated := false
	for rows.Next() {
		var text *string
		note, err := scanNote(rows, &text)
		if err != nil {
			return nil, false, err
		}
		truncated = truncated || text == nil
		notes = append(notes, ScannedNote{Note: note, Text: text})
	}
	return notes, truncated, rows.Err()
}

func (s *PostgresStore) ListNotes(ctx context.Context, notebook string) ([]Note, error) {
	notes := []Note{}
	err := s.readNotebook(ctx, notebook, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, noteColumns+presentNotes+` ORDER BY n.path COLLATE "C"`, notebook)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			note, err := scanNote(rows)
			if err != nil {
				return err
			}
			notes = append(notes, note)
		}
		return rows.Err()
	})
	return notes, err
}

// NoteID checks the name without fetching the whole page on every keystroke.
func (s *PostgresStore) NoteID(ctx context.Context, notebook, path string) (id string, err error) {
	err = s.readNotebook(ctx, notebook, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id FROM factory_notes WHERE notebook=$1 AND path=$2 AND deleted_us IS NULL`, notebook, path).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return projectsfolder.ErrPageNotFound
		}
		return err
	})
	return id, err
}

func (s *PostgresStore) ReadNoteByID(ctx context.Context, ref NoteRef) (note Note, text string, err error) {
	err = s.readNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		note, text, err = presentNote(ctx, tx, ref)
		return err
	})
	return note, text, err
}

func (s *PostgresStore) ReadNote(ctx context.Context, notebook, path string) (note Note, text string, err error) {
	err = s.readNotebook(ctx, notebook, func(tx *sql.Tx) error {
		note, err = scanNote(tx.QueryRowContext(ctx, noteColumns+`,b.body`+presentNotes+` AND n.path=$2`, notebook, path), &text)
		return err
	})
	return note, text, err
}

func presentNote(ctx context.Context, tx *sql.Tx, ref NoteRef) (Note, string, error) {
	var text string
	note, err := scanNote(tx.QueryRowContext(ctx, noteColumns+`,b.body`+presentNotes+` AND n.id=$2`, ref.Notebook, ref.ID), &text)
	return note, text, err
}

func queryNames(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func (s *PostgresStore) CreateNote(ctx context.Context, notebook, path, text string, change NoteChange) (note Note, err error) {
	if err := checkNoteText(text); err != nil {
		return Note{}, err
	}
	err = s.changeNotebook(ctx, notebook, func(tx *sql.Tx) error {
		var present string
		found, err := scanNote(tx.QueryRowContext(ctx, noteColumns+`,b.body`+presentNotes+` AND n.path=$2`, notebook, path), &present)
		if err == nil && present == text {
			note = found
			return nil
		}
		if err != nil && !errors.Is(err, projectsfolder.ErrPageNotFound) {
			return err
		}
		others, err := queryNames(ctx, tx, `SELECT path FROM factory_notes WHERE notebook=$1 AND deleted_us IS NULL`, notebook)
		if err != nil {
			return err
		}
		if err := checkNoteName(path, others); err != nil {
			return err
		}
		note, err = putNote(ctx, tx, Note{NoteRef: NoteRef{notebook, newNoteID()}}, path, text, "create", 0, change)
		return err
	})
	return note, err
}

func (s *PostgresStore) SaveNote(ctx context.Context, ref NoteRef, text, baseHash string, change NoteChange) (note Note, err error) {
	err = s.changeNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		note, err = saveNote(ctx, tx, ref, text, baseHash, "save", 0, change)
		return err
	})
	return note, err
}

func (s *PostgresStore) RestoreNote(ctx context.Context, ref NoteRef, version int64, baseHash string, change NoteChange) (note Note, err error) {
	err = s.changeNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		_, text, err := readNoteVersion(ctx, tx, ref, version)
		if err != nil {
			return err
		}
		if err := bringBackPictures(ctx, tx, ref, version); err != nil {
			return err
		}
		note, err = saveNote(ctx, tx, ref, text, baseHash, "restore", version, change)
		return err
	})
	return note, err
}

// bringBackPictures makes the deleted pictures of a version ready again. The present picture of a name wins, and of two
// deleted ones the last. The limit on pictures does not apply, because nothing new is stored.
func bringBackPictures(ctx context.Context, tx *sql.Tx, ref NoteRef, version int64) error {
	deleted, err := queryNoteFiles(ctx, tx, `state='deleted' AND object_key IN (SELECT object_key FROM factory_note_version_files WHERE note_id=$1 AND version=$2) ORDER BY changed_us DESC`, ref.ID, version)
	if err != nil || len(deleted) == 0 {
		return err
	}
	ready, err := readyFileNames(ctx, tx, ref.Notebook, NotePicture)
	if err != nil {
		return err
	}
	for _, file := range deleted {
		if slices.ContainsFunc(ready, func(name string) bool { return projectsfolder.SamePageFile(name, file.Name) }) {
			continue
		}
		if err := makeFileReady(ctx, tx, file, "deleted"); err != nil {
			return err
		}
		ready = append(ready, file.Name)
	}
	return nil
}

func saveNote(ctx context.Context, tx *sql.Tx, ref NoteRef, text, baseHash, kind string, restoredFrom int64, change NoteChange) (Note, error) {
	if err := checkNoteText(text); err != nil {
		return Note{}, err
	}
	note, present, err := presentNote(ctx, tx, ref)
	if err != nil || present == text {
		return note, err
	}
	if note.Hash != baseHash {
		return Note{}, projectsfolder.ErrPageChanged
	}
	return putNote(ctx, tx, note, note.Path, text, kind, restoredFrom, change)
}

// Move outgoing names aside together, before assigning any destinations. A removed note's
// number stays at its private ref until that same note is brought back, even if its name is reused.
func parkNoteAssets(ctx context.Context, tx *sql.Tx, notebook string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := (sqlAssetIDs{postgres: true}).lock(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE factory_asset_ids a SET ref='/notes/'||n.id FROM factory_notes n
 WHERE n.notebook=$1 AND n.id=ANY($2) AND n.deleted_us IS NULL AND a.kind='page' AND a.ref=n.notebook||'/'||substr(n.path,7)`, notebook, ids)
	return err
}

func restoreNoteAssets(ctx context.Context, tx *sql.Tx, notebook string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	// A server predating this move can have left a number at a now vacant name.
	if _, err := tx.ExecContext(ctx, `UPDATE factory_asset_ids a SET ref='/retired/'||a.number FROM factory_notes n
 WHERE n.notebook=$1 AND n.id=ANY($2) AND n.deleted_us IS NULL AND a.kind='page' AND a.ref=n.notebook||'/'||substr(n.path,7)`, notebook, ids); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE factory_asset_ids a SET ref=n.notebook||'/'||substr(n.path,7) FROM factory_notes n
 WHERE n.notebook=$1 AND n.id=ANY($2) AND n.deleted_us IS NULL AND a.kind='page' AND a.ref='/notes/'||n.id`, notebook, ids)
	return err
}

func (s *PostgresStore) RenameNote(ctx context.Context, ref NoteRef, path string, change NoteChange) (note Note, err error) {
	err = s.changeNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		var text string
		if note, text, err = presentNote(ctx, tx, ref); err != nil || note.Path == path {
			return err
		}
		others, err := queryNames(ctx, tx, `SELECT path FROM factory_notes WHERE notebook=$1 AND deleted_us IS NULL AND id<>$2`, ref.Notebook, ref.ID)
		if err != nil {
			return err
		}
		if err := checkNoteName(path, others); err != nil {
			return err
		}
		ids := []string{ref.ID}
		if err := parkNoteAssets(ctx, tx, ref.Notebook, ids); err != nil {
			return err
		}
		note, err = putNote(ctx, tx, note, path, text, "rename", 0, change)
		if err != nil {
			return err
		}
		return restoreNoteAssets(ctx, tx, ref.Notebook, ids)
	})
	return note, err
}

func (s *PostgresStore) RemoveNote(ctx context.Context, ref NoteRef, baseHash string, change NoteChange) error {
	return s.changeNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		note, text, err := presentNote(ctx, tx, ref)
		if err != nil {
			return err
		}
		if note.Hash != baseHash {
			return projectsfolder.ErrPageChanged
		}
		if err := parkNoteAssets(ctx, tx, ref.Notebook, []string{ref.ID}); err != nil {
			return err
		}
		return removeNote(ctx, tx, note, text, change)
	})
}

func removeNote(ctx context.Context, tx *sql.Tx, note Note, text string, change NoteChange) error {
	note, err := putNote(ctx, tx, note, note.Path, text, "remove", 0, change)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE factory_notes SET deleted_us=$1 WHERE id=$2`, note.UpdatedAt.UnixMicro(), note.ID)
	return err
}

// putNote writes the next version of a note, with the pictures it shows, and makes it the present one.
func putNote(ctx context.Context, tx *sql.Tx, note Note, path, text, kind string, restoredFrom int64, change NoteChange) (Note, error) {
	if err := change.check(); err != nil {
		return Note{}, err
	}
	if err := preventImportUndo(ctx, tx, note.Notebook); err != nil {
		return Note{}, err
	}
	note, version := note.next(path, text, kind, restoredFrom, change)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_notes(id,notebook,path,title,type,version) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(id) DO UPDATE SET path=excluded.path,title=excluded.title,type=excluded.type,version=excluded.version`,
		note.ID, note.Notebook, note.Path, note.Title, note.Type, note.Version); err != nil {
		return Note{}, err
	}
	body := sql.NullString{String: text, Valid: kind != "rename" && kind != "remove"}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_note_versions(note_id,version,path,body,body_version,sha256,kind,actor,credits,run_id,summary,restored_from,created_us) VALUES($1,$2::bigint,$3,$4,CASE WHEN $4::text IS NULL THEN (SELECT body_version FROM factory_note_versions WHERE note_id=$1 AND version=$2::bigint-1) ELSE $2::bigint END,$5,$6,$7,$8,$9,$10,$11,$12)`,
		note.ID, version.Version, version.Path, body, version.Hash, version.Kind, version.Actor, version.Credits, version.RunID, version.Summary, version.RestoredFrom, version.CreatedAt.UnixMicro()); err != nil {
		return Note{}, err
	}
	if shown := projectsfolder.PagePictures(text); len(shown) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_note_version_files(note_id,version,object_key) SELECT $1,$2,object_key FROM factory_note_files WHERE notebook=$3 AND kind='picture' AND state='ready' AND name=ANY($4)`,
			note.ID, note.Version, note.Notebook, shown); err != nil {
			return Note{}, err
		}
	}
	return note, nil
}

const versionColumns = `SELECT v.version,v.path,v.sha256,v.kind,v.actor,v.credits,v.run_id,v.summary,v.restored_from,v.created_us`

func scanNoteVersion(row interface{ Scan(...any) error }, more ...any) (NoteVersion, error) {
	var version NoteVersion
	var created int64
	err := row.Scan(append([]any{&version.Version, &version.Path, &version.Hash, &version.Kind, &version.Actor, &version.Credits, &version.RunID, &version.Summary, &version.RestoredFrom, &created}, more...)...)
	version.CreatedAt = time.UnixMicro(created).UTC()
	return version, err
}

func (s *PostgresStore) NoteHistory(ctx context.Context, ref NoteRef) ([]NoteVersion, bool, error) {
	var versions []NoteVersion
	err := s.readNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, versionColumns+` FROM factory_note_versions v JOIN factory_notes n ON n.id=v.note_id WHERE n.notebook=$1 AND n.id=$2 ORDER BY v.version DESC LIMIT $3`, ref.Notebook, ref.ID, projectsfolder.MaxHistoryVersions+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			version, err := scanNoteVersion(rows)
			if err != nil {
				return err
			}
			versions = append(versions, version)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, false, err
	}
	if len(versions) == 0 {
		return nil, false, projectsfolder.ErrPageNotFound
	}
	if len(versions) > projectsfolder.MaxHistoryVersions {
		return versions[:projectsfolder.MaxHistoryVersions], true, nil
	}
	return versions, false, nil
}

func (s *PostgresStore) ReadNoteVersion(ctx context.Context, ref NoteRef, number int64) (version NoteVersion, text string, err error) {
	err = s.readNotebook(ctx, ref.Notebook, func(tx *sql.Tx) error {
		version, text, err = readNoteVersion(ctx, tx, ref, number)
		return err
	})
	return version, text, err
}

func readNoteVersion(ctx context.Context, tx *sql.Tx, ref NoteRef, number int64) (NoteVersion, string, error) {
	var text string
	version, err := scanNoteVersion(tx.QueryRowContext(ctx, versionColumns+`,b.body FROM factory_note_versions v JOIN factory_notes n ON n.id=v.note_id`+versionText+` WHERE n.notebook=$1 AND n.id=$2 AND v.version=$3`, ref.Notebook, ref.ID, number), &text)
	if errors.Is(err, sql.ErrNoRows) {
		return NoteVersion{}, "", projectsfolder.ErrVersionNotFound
	}
	return version, text, err
}

func readyFileNames(ctx context.Context, tx *sql.Tx, notebook, kind string) ([]string, error) {
	return queryNames(ctx, tx, `SELECT name FROM factory_note_files WHERE notebook=$1 AND kind=$2 AND state='ready'`, notebook, kind)
}

func checkNoteFileRoom(ctx context.Context, tx *sql.Tx, file NoteFile) error {
	ready, err := readyFileNames(ctx, tx, file.Notebook, file.Kind)
	if err != nil {
		return err
	}
	return file.checkRoom(ready)
}

func (s *PostgresStore) BeginNoteFile(ctx context.Context, file NoteFile) error {
	if err := file.check(); err != nil {
		return err
	}
	return s.changeNotebook(ctx, file.Notebook, func(tx *sql.Tx) error {
		if err := checkNoteFileRoom(ctx, tx, file); err != nil {
			return err
		}
		if err := preventImportUndo(ctx, tx, file.Notebook); err != nil {
			return err
		}
		return beginNoteFile(ctx, tx, file)
	})
}

func beginNoteFile(ctx context.Context, tx *sql.Tx, file NoteFile) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO factory_note_files(object_key,notebook,kind,name,media_type,size_bytes,sha256,state,created_us,changed_us) VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8,$8) ON CONFLICT DO NOTHING`,
		file.Key, file.Notebook, file.Kind, file.Name, file.MediaType, file.Size, file.SHA256, time.Now().UnixMicro())
	return changedOneFile(result, err)
}

func changedOneFile(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errFileState
	}
	return nil
}

func (s *PostgresStore) PublishNoteFile(ctx context.Context, key string) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	file := NoteFile{Key: key}
	err := s.db.QueryRowContext(ctx, `SELECT notebook,kind,name FROM factory_note_files WHERE object_key=$1 AND state='pending'`, key).Scan(&file.Notebook, &file.Kind, &file.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return errFileState
	}
	if err != nil {
		return err
	}
	return s.changeNotebook(ctx, file.Notebook, func(tx *sql.Tx) error { return publishNoteFile(ctx, tx, file) })
}

func publishNoteFile(ctx context.Context, tx *sql.Tx, file NoteFile) error {
	if err := checkNoteFileRoom(ctx, tx, file); err != nil {
		return err
	}
	return makeFileReady(ctx, tx, file, "pending")
}

func makeFileReady(ctx context.Context, tx *sql.Tx, file NoteFile, from string) error {
	return makeFilesReady(ctx, tx, []NoteFile{file}, from)
}

// All files belong to one notebook. Even notes outside a proposal can already name one of its pictures.
func makeFilesReady(ctx context.Context, tx *sql.Tx, files []NoteFile, from string) error {
	pictures := map[string]string{}
	for _, file := range files {
		result, err := tx.ExecContext(ctx, `UPDATE factory_note_files SET state='ready',changed_us=$1 WHERE object_key=$2 AND state=$3`, time.Now().UnixMicro(), file.Key, from)
		if err := changedOneFile(result, err); err != nil {
			return err
		}
		if file.Kind == NotePicture {
			pictures[file.Name] = file.Key
		}
	}
	if len(pictures) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT n.id,b.body`+presentNotes, files[0].Notebook)
	if err != nil {
		return err
	}
	defer rows.Close()
	showing := map[string][]string{}
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return err
		}
		for _, name := range projectsfolder.PagePictures(text) {
			if key, ok := pictures[name]; ok {
				showing[key] = append(showing[key], id)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for key, ids := range showing {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_note_version_files(note_id,version,object_key) SELECT id,version,$1 FROM factory_notes WHERE id=ANY($2) ON CONFLICT DO NOTHING`, key, ids); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) ReadyNoteFiles(ctx context.Context, notebook string) (files []NoteFile, err error) {
	err = s.readNotebook(ctx, notebook, func(tx *sql.Tx) error {
		files, err = queryNoteFiles(ctx, tx, `notebook=$1 AND state='ready' ORDER BY kind,name COLLATE "C"`, notebook)
		return err
	})
	return files, err
}

func queryNoteFiles(ctx context.Context, tx *sql.Tx, where string, args ...any) ([]NoteFile, error) {
	rows, err := tx.QueryContext(ctx, `SELECT object_key,notebook,kind,name,media_type,size_bytes,sha256,created_us,changed_us FROM factory_note_files WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []NoteFile{}
	for rows.Next() {
		var file NoteFile
		var created, changed int64
		if err := rows.Scan(&file.Key, &file.Notebook, &file.Kind, &file.Name, &file.MediaType, &file.Size, &file.SHA256, &created, &changed); err != nil {
			return nil, err
		}
		file.CreatedAt, file.ChangedAt = time.UnixMicro(created).UTC(), time.UnixMicro(changed).UTC()
		files = append(files, file)
	}
	return files, rows.Err()
}

func (s *PostgresStore) DeleteNoteFile(ctx context.Context, notebook, key string) error {
	return s.changeNotebook(ctx, notebook, func(tx *sql.Tx) error {
		if err := preventImportUndo(ctx, tx, notebook); err != nil {
			return err
		}
		// A file that is deleted already keeps the time it was.
		return changedOneFile(tx.ExecContext(ctx, `UPDATE factory_note_files SET state='deleted',changed_us=CASE WHEN state='deleted' THEN changed_us ELSE $1 END WHERE object_key=$2 AND notebook=$3`, time.Now().UnixMicro(), key, notebook))
	})
}

const unshownFile = ` AND NOT EXISTS (SELECT 1 FROM factory_note_version_files v WHERE v.object_key=f.object_key)`

func (s *PostgresStore) ExpiredNoteFiles(ctx context.Context, now time.Time) ([]string, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	const expired = ` WHERE state<>'ready' AND changed_us<=$1` + unshownFile + ` AND NOT EXISTS (
 SELECT FROM factory_note_snapshot_pictures p JOIN factory_rest_worker_ownership o USING(job_id,generation)
 WHERE p.object_key=f.object_key AND o.lease_until>clock_timestamp())`
	before := now.Add(-NoteFileKeep).UnixMicro()
	notebooks, err := queryNames(ctx, s.db, `SELECT DISTINCT notebook FROM factory_note_files f`+expired+` ORDER BY notebook`, before)
	if err != nil {
		return nil, err
	}
	keys, err := s.expiredProposalPictures(ctx, before)
	if err != nil {
		return nil, err
	}
	for _, notebook := range notebooks {
		err := s.changeNotebook(ctx, notebook, func(tx *sql.Tx) error {
			// Retire abandoned uploads before deleting bytes so a late publish cannot make them visible.
			found, err := queryNames(ctx, tx, `UPDATE factory_note_files f SET state='deleted'`+expired+` AND notebook=$2 RETURNING object_key`, before, notebook)
			keys = append(keys, found...)
			return err
		})
		if err != nil && !errors.Is(err, ErrNotebookNotInDatabase) {
			return nil, err
		}
	}
	return keys, nil
}

func (s *PostgresStore) ForgetNoteFile(ctx context.Context, key string) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	var notebook string
	err := s.db.QueryRowContext(ctx, `SELECT notebook FROM factory_note_files WHERE object_key=$1`, key).Scan(&notebook)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.db.ExecContext(ctx, `DELETE FROM factory_note_proposal_pictures WHERE object_key=$1 AND job_id IS NULL`, key)
		return err
	}
	if err != nil {
		return err
	}
	return s.changeNotebook(ctx, notebook, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM factory_note_files f WHERE object_key=$1 AND state='deleted'`+unshownFile, key)
		return err
	})
}

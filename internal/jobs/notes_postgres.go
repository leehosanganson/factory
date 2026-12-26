package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func (s *PostgresStore) CreateNotebook(ctx context.Context, notebook, title string) error {
	if notebook == "" || !projectsfolder.ValidNotebookTitle(title) {
		return projectsfolder.ErrBadInput
	}
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO factory_notebook_homes(notebook,title,home,state,changed_us) VALUES($1,$2,'database','ready',$3) ON CONFLICT DO NOTHING`, notebook, title, time.Now().UnixMicro())
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return ErrNotebookExists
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

// changeNotebook runs one change of a notebook's notes or files in a transaction. The lock on the notebook's row puts
// these changes one after another, as the folder's lock does on a Worker, and keeps them apart from a switch of its home.
func (s *PostgresStore) changeNotebook(ctx context.Context, notebook string, change func(*sql.Tx) error) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var home string
	err = tx.QueryRowContext(ctx, `SELECT home FROM factory_notebook_homes WHERE notebook=$1 FOR UPDATE`, notebook).Scan(&home)
	if errors.Is(err, sql.ErrNoRows) || err == nil && home != "database" {
		return ErrNotebookNotInDatabase
	}
	if err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const (
	noteColumns  = `SELECT n.id,n.notebook,n.path,n.title,n.type,n.version,v.sha256,octet_length(v.body),v.created_us`
	presentNotes = ` FROM factory_notes n JOIN factory_note_versions v ON v.note_id=n.id AND v.version=n.version WHERE n.deleted_us IS NULL AND n.notebook=$1`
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

func (s *PostgresStore) ListNotes(ctx context.Context, notebook string) ([]Note, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, noteColumns+presentNotes+` ORDER BY n.path COLLATE "C"`, notebook)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	notes := []Note{}
	for rows.Next() {
		note, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		notes = append(notes, note)
	}
	return notes, rows.Err()
}

func (s *PostgresStore) ReadNote(ctx context.Context, notebook, path string) (Note, string, error) {
	if err := s.checkLiveOpen(); err != nil {
		return Note{}, "", err
	}
	var text string
	note, err := scanNote(s.db.QueryRowContext(ctx, noteColumns+`,v.body`+presentNotes+` AND n.path=$2`, notebook, path), &text)
	return note, text, err
}

func presentNote(ctx context.Context, tx *sql.Tx, ref NoteRef) (Note, string, error) {
	var text string
	note, err := scanNote(tx.QueryRowContext(ctx, noteColumns+`,v.body`+presentNotes+` AND n.id=$2`, ref.Notebook, ref.ID), &text)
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
		found, err := scanNote(tx.QueryRowContext(ctx, noteColumns+`,v.body`+presentNotes+` AND n.path=$2`, notebook, path), &present)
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
		note, err = saveNote(ctx, tx, ref, text, baseHash, "restore", version, change)
		return err
	})
	return note, err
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
		note, err = putNote(ctx, tx, note, path, text, "rename", 0, change)
		return err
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
		if note, err = putNote(ctx, tx, note, note.Path, text, "remove", 0, change); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE factory_notes SET deleted_us=$1 WHERE id=$2`, note.UpdatedAt.UnixMicro(), note.ID)
		return err
	})
}

// putNote writes the next version of a note, with the pictures it shows, and makes it the present one.
func putNote(ctx context.Context, tx *sql.Tx, note Note, path, text, kind string, restoredFrom int64, change NoteChange) (Note, error) {
	if err := change.check(); err != nil {
		return Note{}, err
	}
	note, version := note.next(path, text, kind, restoredFrom, change)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_notes(id,notebook,path,title,type,version) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(id) DO UPDATE SET path=excluded.path,title=excluded.title,type=excluded.type,version=excluded.version`,
		note.ID, note.Notebook, note.Path, note.Title, note.Type, note.Version); err != nil {
		return Note{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_note_versions(note_id,version,path,body,sha256,kind,actor,credits,run_id,summary,restored_from,created_us) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		note.ID, version.Version, version.Path, text, version.Hash, version.Kind, version.Actor, version.Credits, version.RunID, version.Summary, version.RestoredFrom, version.CreatedAt.UnixMicro()); err != nil {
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
	if err := s.checkLiveOpen(); err != nil {
		return nil, false, err
	}
	rows, err := s.db.QueryContext(ctx, versionColumns+` FROM factory_note_versions v JOIN factory_notes n ON n.id=v.note_id WHERE n.notebook=$1 AND n.id=$2 ORDER BY v.version DESC LIMIT $3`, ref.Notebook, ref.ID, projectsfolder.MaxHistoryVersions+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var versions []NoteVersion
	for rows.Next() {
		version, err := scanNoteVersion(rows)
		if err != nil {
			return nil, false, err
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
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

func (s *PostgresStore) ReadNoteVersion(ctx context.Context, ref NoteRef, version int64) (NoteVersion, string, error) {
	if err := s.checkLiveOpen(); err != nil {
		return NoteVersion{}, "", err
	}
	return readNoteVersion(ctx, s.db, ref, version)
}

func readNoteVersion(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, ref NoteRef, number int64) (NoteVersion, string, error) {
	var text string
	version, err := scanNoteVersion(db.QueryRowContext(ctx, versionColumns+`,v.body FROM factory_note_versions v JOIN factory_notes n ON n.id=v.note_id WHERE n.notebook=$1 AND n.id=$2 AND v.version=$3`, ref.Notebook, ref.ID, number), &text)
	if errors.Is(err, sql.ErrNoRows) {
		return NoteVersion{}, "", projectsfolder.ErrVersionNotFound
	}
	return version, text, err
}

func checkNoteFileRoom(ctx context.Context, tx *sql.Tx, file NoteFile) error {
	ready, err := queryNames(ctx, tx, `SELECT name FROM factory_note_files WHERE notebook=$1 AND kind=$2 AND state='ready'`, file.Notebook, file.Kind)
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
		result, err := tx.ExecContext(ctx, `INSERT INTO factory_note_files(object_key,notebook,kind,name,media_type,size_bytes,sha256,state,created_us,changed_us) VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8,$8) ON CONFLICT DO NOTHING`,
			file.Key, file.Notebook, file.Kind, file.Name, file.MediaType, file.Size, file.SHA256, time.Now().UnixMicro())
		return changedOneFile(result, err)
	})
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
	var file NoteFile
	err := s.db.QueryRowContext(ctx, `SELECT notebook,kind,name FROM factory_note_files WHERE object_key=$1 AND state='pending'`, key).Scan(&file.Notebook, &file.Kind, &file.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return errFileState
	}
	if err != nil {
		return err
	}
	return s.changeNotebook(ctx, file.Notebook, func(tx *sql.Tx) error {
		if err := checkNoteFileRoom(ctx, tx, file); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE factory_note_files SET state='ready',changed_us=$1 WHERE object_key=$2 AND state='pending'`, time.Now().UnixMicro(), key)
		if err := changedOneFile(result, err); err != nil {
			return err
		}
		if file.Kind != NotePicture {
			return nil
		}
		// A note may have named the picture before it was added, and now shows it.
		ids, err := notesShowing(ctx, tx, file)
		if err != nil || len(ids) == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO factory_note_version_files(note_id,version,object_key) SELECT id,version,$1 FROM factory_notes WHERE id=ANY($2)`, key, ids)
		return err
	})
}

func notesShowing(ctx context.Context, tx *sql.Tx, file NoteFile) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT n.id,v.body`+presentNotes, file.Notebook)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, err
		}
		if slices.Contains(projectsfolder.PagePictures(text), file.Name) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func (s *PostgresStore) ReadyNoteFiles(ctx context.Context, notebook string) ([]NoteFile, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT object_key,notebook,kind,name,media_type,size_bytes,sha256,created_us,changed_us FROM factory_note_files WHERE notebook=$1 AND state='ready' ORDER BY kind,name COLLATE "C"`, notebook)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []NoteFile{}
	for rows.Next() {
		file := NoteFile{state: "ready"}
		var created, changed int64
		if err := rows.Scan(&file.Key, &file.Notebook, &file.Kind, &file.Name, &file.MediaType, &file.Size, &file.SHA256, &created, &changed); err != nil {
			return nil, err
		}
		file.CreatedAt, file.ChangedAt = time.UnixMicro(created).UTC(), time.UnixMicro(changed).UTC()
		files = append(files, file)
	}
	return files, rows.Err()
}

func (s *PostgresStore) DeleteNoteFile(ctx context.Context, key string) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE factory_note_files SET state='deleted',changed_us=$1 WHERE object_key=$2 AND state<>'deleted'`, time.Now().UnixMicro(), key)
	return err
}

func (s *PostgresStore) ExpiredNoteFiles(ctx context.Context, now time.Time) ([]string, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	// Retire abandoned uploads before deleting bytes so a late publish cannot make them visible.
	return queryNames(ctx, s.db, `UPDATE factory_note_files f SET state='deleted' WHERE state<>'ready' AND changed_us<=$1 AND NOT EXISTS (SELECT 1 FROM factory_note_version_files v WHERE v.object_key=f.object_key) RETURNING object_key`, now.Add(-NoteFileKeep).UnixMicro())
}

func (s *PostgresStore) ForgetNoteFile(ctx context.Context, key string) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM factory_note_files f WHERE object_key=$1 AND state='deleted' AND NOT EXISTS (SELECT 1 FROM factory_note_version_files v WHERE v.object_key=f.object_key)`, key)
	return err
}

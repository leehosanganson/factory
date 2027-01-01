package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	AssetFile        = "file"
	FilePieceBytes   = 1 << 20
	MaxReturnedBytes = 50 << 20
	MaxReturnedTotal = 200 << 20
	MaxReturnedFiles = 40
)

type FilePiece struct {
	Name    string `json:"name"`
	Size    int    `json:"size"`
	Sum     string `json:"sha256,omitempty"`
	Index   int    `json:"index"`
	Data    []byte `json:"data,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

type ReturnedFile struct {
	Project, Thread, Job, Name, Sum, Media, Refusal string
	Size                                            int
	Parts                                           []string
	Changed                                         time.Time
}

func (f ReturnedFile) Ref() AssetRef { return AssetRef{Kind: AssetFile, Ref: f.Project + "/" + f.Name} }

type ReturnedFileReader interface {
	ReturnedFiles(ctx context.Context, project, thread, name, job string) ([]ReturnedFile, error)
}

const returnedColumns = `project,thread_id,job_id,name,size_bytes,sha256,parts,media,refusal,changed_us`

func scanReturned(row interface{ Scan(...any) error }) (ReturnedFile, error) {
	var f ReturnedFile
	var parts string
	var stamp int64
	err := row.Scan(&f.Project, &f.Thread, &f.Job, &f.Name, &f.Size, &f.Sum, &parts, &f.Media, &f.Refusal, &stamp)
	if parts != "" {
		f.Parts = strings.Split(parts, ",")
	}
	f.Changed = time.UnixMicro(stamp).UTC()
	return f, err
}

// Project lists show the latest version; discussion entries keep their own version.
func (s sqlFiles) ReturnedFiles(ctx context.Context, project, thread, name, job string) ([]ReturnedFile, error) {
	query := `SELECT ` + returnedColumns + ` FROM (SELECT ` + returnedColumns + `,ROW_NUMBER() OVER (PARTITION BY name ORDER BY changed_us DESC,job_id DESC) AS position FROM factory_returned_files WHERE project=$1 AND ($2='' OR name=$2) AND ($3='' OR job_id=$3) AND deleted=0 AND media<>'') versions WHERE position=1 ORDER BY changed_us DESC LIMIT 1001`
	args := []any{project, name, job}
	if thread != "" {
		// Comments need every version but not the storage keys or checksums.
		query = `SELECT project,thread_id,job_id,name,size_bytes,'','',media,refusal,changed_us FROM factory_returned_files WHERE project=$1 AND ($2='' OR name=$2) AND ($3='' OR job_id=$3) AND thread_id=$4 AND deleted=0 AND (media<>'' OR refusal<>'') ORDER BY changed_us DESC`
		args = append(args, thread)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ReturnedFile
	for rows.Next() {
		f, err := scanReturned(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, f)
	}
	return result, rows.Err()
}

// A piece gets its immutable key before the object write. A lost response reuses
// the key. Only a complete, verified set of objects can become visible.
func (s *PostgresStore) ReturnPiece(ctx context.Context, a AttemptHandle, f ReturnedFile, index int, key string) (ReturnedFile, error) {
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return ReturnedFile{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, lockProjectAccess); err != nil {
		return ReturnedFile{}, err
	}
	saved, err := recordPiece(ctx, tx, f, index, key)
	if err != nil {
		return ReturnedFile{}, err
	}
	return saved, tx.Commit()
}

func recordPiece(ctx context.Context, tx *sql.Tx, f ReturnedFile, index int, key string) (ReturnedFile, error) {
	old, err := scanReturned(tx.QueryRowContext(ctx, `SELECT `+returnedColumns+` FROM factory_returned_files WHERE job_id=$1 AND name=$2 AND deleted=0`, f.Job, f.Name))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var count, total, all int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(size_bytes),0),COUNT(CASE WHEN refusal='' THEN 1 END) FROM factory_returned_files WHERE job_id=$1`, f.Job).Scan(&all, &total, &count); err != nil {
			return f, err
		}
		if all >= 2*MaxReturnedFiles+1 || index != 0 {
			return f, ErrInvalidInput
		}
		if count >= MaxReturnedFiles || total+f.Size > MaxReturnedTotal {
			f.Refusal = "Limit: 40 files, 50 MB each, 200 MB per run."
		}
		if f.Refusal != "" {
			f.Size = 0
			key = ""
		}
		if key != "" {
			f.Parts = []string{key}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO factory_returned_files (`+returnedColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7,'',$8,$9)`, f.Project, f.Thread, f.Job, f.Name, f.Size, f.Sum, key, f.Refusal, time.Now().UnixMicro())
		return f, err
	case err != nil:
		return f, err
	case old.Project != f.Project || old.Thread != f.Thread:
		return f, ErrInvalidInput
	case old.Media != "" || old.Refusal != "":
		return old, nil
	case f.Refusal != "":
		old.Refusal = f.Refusal
	case f.Sum != old.Sum || f.Size != old.Size || index > len(old.Parts):
		return f, ErrInvalidInput
	case f.Media != "":
		old.Media = f.Media
	case index < len(old.Parts):
		return old, nil
	default:
		old.Parts = append(old.Parts, key)
	}
	_, err = tx.ExecContext(ctx, `UPDATE factory_returned_files SET parts=$1,media=$2,refusal=$3,changed_us=$4 WHERE job_id=$5 AND name=$6`, strings.Join(old.Parts, ","), old.Media, old.Refusal, time.Now().UnixMicro(), old.Job, old.Name)
	return old, err
}

func (s sqlFiles) retireReturns(ctx context.Context, cutoff time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `UPDATE factory_returned_files SET refusal=CASE WHEN refusal='' THEN 'Upload interrupted.' ELSE refusal END WHERE deleted=1 OR (media='' AND parts<>'' AND changed_us<=$1) RETURNING parts`, cutoff.UnixMicro())
	if err != nil {
		return err
	}
	var keys []string
	for rows.Next() {
		var parts string
		if err := rows.Scan(&parts); err != nil {
			rows.Close()
			return err
		}
		if parts != "" {
			keys = append(keys, strings.Split(parts, ",")...)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, part := range keys {
		k, _, _ := strings.Cut(part, ":")
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_retired_parts VALUES($1) ON CONFLICT DO NOTHING`, k); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_returned_files SET parts='' WHERE refusal<>'' AND parts<>'' AND changed_us<=$1`, cutoff.UnixMicro()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_returned_files WHERE deleted=1 AND refusal<>''`); err != nil {
		return err
	}
	return tx.Commit()
}

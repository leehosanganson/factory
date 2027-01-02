package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// Reserve the key before Put, outside the file store call. A retry can write
// only the same bytes. A reservation blocks completion until Put succeeds.
func (s *PostgresStore) ReserveProposalPicture(ctx context.Context, a AttemptHandle, upload string, file NoteFile) (key string, stored bool, err error) {
	err = s.lockWorkingNotes(ctx, a, `UPDATE`, func(tx *sql.Tx, notebook string) error {
		if err := rejectReplyWrite(ctx, tx, a.JobID); err != nil {
			return err
		}
		var complete bool
		if err := tx.QueryRowContext(ctx, `SELECT complete FROM factory_note_snapshots WHERE job_id=$1 AND generation=$2 AND notebook=$3`, a.JobID, a.Generation, notebook).Scan(&complete); err != nil {
			return err
		}
		if complete || !projectsfolder.ValidPictureName(file.Name) || file.Size <= 0 || file.Size > projectsfolder.MaxPictureBytes || !projectsfolder.ValidSourceUploadID(upload) {
			return ErrNoteResult
		}
		err := tx.QueryRowContext(ctx, `UPDATE factory_note_proposal_pictures SET changed_us=$1
 WHERE job_id=$2 AND generation=$3 AND upload=$4 AND name=$5 AND size_bytes=$6 AND sha256=$7 RETURNING object_key,stored`, time.Now().UnixMicro(), a.JobID, a.Generation, upload, file.Name, file.Size, file.SHA256).Scan(&key, &stored)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		names, err := queryNames(ctx, tx, `SELECT name FROM factory_note_files WHERE `+snapshotPictures+`
 UNION ALL SELECT name FROM factory_note_proposal_pictures WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation)
		if err != nil {
			return err
		}
		file.Kind = NotePicture
		if file.checkRoom(names) != nil {
			return ErrNoteResult
		}
		if err := preventImportUndo(ctx, tx, notebook); err != nil {
			return err
		}
		key = newNoteID()
		result, err := tx.ExecContext(ctx, `INSERT INTO factory_note_proposal_pictures(object_key,job_id,generation,upload,name,size_bytes,sha256,changed_us)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, key, a.JobID, a.Generation, upload, file.Name, file.Size, file.SHA256, time.Now().UnixMicro())
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrNoteResult
		}
		return nil
	})
	return
}

func (s *PostgresStore) StoreProposalPicture(ctx context.Context, a AttemptHandle, key string) error {
	return s.workingNotes(ctx, a, func(tx *sql.Tx, _ string) error {
		return changedOneFile(tx.ExecContext(ctx, `UPDATE factory_note_proposal_pictures SET stored=true,changed_us=$1 WHERE job_id=$2 AND generation=$3 AND object_key=$4`, time.Now().UnixMicro(), a.JobID, a.Generation, key))
	})
}

// Completion and expiry compete for the snapshot row. PostgreSQL rechecks
// NOT complete after waiting for a concurrent final update.
func (s *PostgresStore) expiredProposalPictures(ctx context.Context, before int64) ([]string, error) {
	_, err := s.db.ExecContext(ctx, `DELETE FROM factory_note_snapshots s WHERE NOT complete
 AND EXISTS (SELECT FROM factory_note_proposal_pictures p WHERE (p.job_id,p.generation)=(s.job_id,s.generation) AND p.changed_us<=$1)
 AND NOT EXISTS (SELECT FROM factory_rest_worker_ownership o WHERE (o.job_id,o.generation)=(s.job_id,s.generation) AND o.lease_until>clock_timestamp() FOR SHARE)`, before)
	if err != nil {
		return nil, err
	}
	return queryNames(ctx, s.db, `SELECT object_key FROM factory_note_proposal_pictures WHERE job_id IS NULL AND changed_us<=$1`, before)
}

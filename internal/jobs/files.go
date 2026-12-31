package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type JobFile struct {
	Key, JobID, Name, MediaType, SHA256 string
	Size                                int64
	CreatedAt, ChangedAt                time.Time
	state                               string
}

type FileRegistry interface {
	BeginFile(context.Context, JobFile) error
	PublishFile(context.Context, string) error
	ReadyFiles(context.Context, []string) (map[string]JobFile, error)
	DeleteFile(context.Context, string) error
	ExpiredFiles(context.Context, time.Time) ([]string, error)
	ForgetFile(context.Context, string) error
}

var errFileState = errors.New("invalid job file transition")

func (m *LocalManager) BeginFile(ctx context.Context, f JobFile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = make(map[string]JobFile)
	}
	if _, ok := m.files[f.Key]; ok {
		return errFileState
	}
	f.CreatedAt = time.Now().UTC()
	f.ChangedAt = f.CreatedAt
	f.state = "pending"
	m.files[f.Key] = f
	return nil
}
func (m *LocalManager) retireJobFilesLocked(id string) {
	delete(m.proofs, id)
	for key, f := range m.files {
		if f.JobID == id && f.state != "deleted" {
			f.state, f.ChangedAt = "deleted", time.Now().UTC()
			m.files[key] = f
		}
	}
}

func (m *LocalManager) PublishFile(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.files[key]
	if f.state != "pending" {
		return errFileState
	}
	now := time.Now().UTC()
	for k, old := range m.files {
		if old.JobID == f.JobID && old.state == "ready" {
			old.state, old.ChangedAt = "deleted", now
			m.files[k] = old
		}
	}
	f.state, f.ChangedAt = "ready", now
	m.files[key] = f
	return nil
}
func (m *LocalManager) ReadyFiles(ctx context.Context, ids []string) (map[string]JobFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	result := make(map[string]JobFile)
	for _, f := range m.files {
		if f.state == "ready" && wanted[f.JobID] {
			result[f.JobID] = f
		}
	}
	return result, nil
}
func (m *LocalManager) DeleteFile(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.files[key]; ok && f.state != "deleted" {
		f.state, f.ChangedAt = "deleted", time.Now().UTC()
		m.files[key] = f
	}
	return nil
}
func (m *LocalManager) ExpiredFiles(ctx context.Context, cutoff time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for k, f := range m.files {
		if f.state != "ready" && !f.ChangedAt.After(cutoff) {
			f.state = "deleted"
			m.files[k] = f
			keys = append(keys, k)
		}
	}
	return keys, nil
}
func (m *LocalManager) ForgetFile(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files[key].state == "deleted" {
		delete(m.files, key)
	}
	return nil
}

type sqlFiles struct {
	db       *sql.DB
	postgres bool
}

func (s sqlFiles) BeginFile(ctx context.Context, f JobFile) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO factory_files(object_key,kind,job_id,name,media_type,size_bytes,sha256,state,created_us,changed_us) VALUES ($1,'job_download',$2,$3,$4,$5,$6,'pending',$7,$7)`, f.Key, f.JobID, f.Name, f.MediaType, f.Size, f.SHA256, time.Now().UnixMicro())
	return err
}
func (s sqlFiles) PublishFile(ctx context.Context, key string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize competing publications for one job. SQLite serializes writers.
	if s.postgres {
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM factory_jobs WHERE id=(SELECT job_id FROM factory_files WHERE object_key=$1) FOR UPDATE`, key).Scan(&id); err != nil {
			return err
		}
	}
	now := time.Now().UnixMicro()
	if _, err = tx.ExecContext(ctx, `UPDATE factory_files SET state='deleted',changed_us=$1 WHERE state='ready' AND kind='job_download' AND job_id=(SELECT job_id FROM factory_files WHERE object_key=$2)`, now, key); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_files SET state='ready',changed_us=$1 WHERE object_key=$2 AND state='pending'`, now, key)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errFileState
	}
	return tx.Commit()
}
func jobIDParams(ids []string) (string, []any) {
	params := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		params[i] = fmt.Sprintf("$%d", i+1)
		args[i] = id
	}
	return strings.Join(params, ","), args
}

func (s sqlFiles) ReadyFiles(ctx context.Context, ids []string) (map[string]JobFile, error) {
	files := make(map[string]JobFile)
	if len(ids) == 0 {
		return files, nil
	}
	params, args := jobIDParams(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT object_key,job_id,name,media_type,size_bytes,sha256,created_us,changed_us FROM factory_files WHERE state='ready' AND kind='job_download' AND job_id IN (`+params+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f JobFile
		var created, changed int64
		if err := rows.Scan(&f.Key, &f.JobID, &f.Name, &f.MediaType, &f.Size, &f.SHA256, &created, &changed); err != nil {
			return nil, err
		}
		f.CreatedAt = time.UnixMicro(created).UTC()
		f.ChangedAt = time.UnixMicro(changed).UTC()
		f.state = "ready"
		files[f.JobID] = f
	}
	return files, rows.Err()
}
func (s sqlFiles) DeleteFile(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE factory_files SET state='deleted',changed_us=$1 WHERE object_key=$2 AND state<>'deleted'`, time.Now().UnixMicro(), key)
	return err
}
func (s sqlFiles) ExpiredFiles(ctx context.Context, cutoff time.Time) ([]string, error) {
	if err := s.retireReturns(ctx, cutoff); err != nil {
		return nil, err
	}
	// Retire abandoned uploads before deleting bytes so a late publish cannot make them visible.
	rows, err := s.db.QueryContext(ctx, `UPDATE factory_files SET state='deleted' WHERE state<>'ready' AND changed_us<=$1 RETURNING object_key`, cutoff.UnixMicro())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	retired, err := s.db.QueryContext(ctx, "SELECT object_key FROM factory_retired_parts")
	if err != nil {
		return nil, err
	}
	defer retired.Close()
	for retired.Next() {
		var key string
		if err := retired.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, retired.Err()
}
func (s sqlFiles) ForgetFile(ctx context.Context, key string) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM factory_retired_parts WHERE object_key=$1", key); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM factory_files WHERE object_key=$1 AND state='deleted'`, key)
	return err
}

package restjobs

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
)

// Proof belongs to one run, never to the ticket's latest change download.
type Proof struct {
	Key         string `json:"key,omitempty"`
	Name        string `json:"name"`
	Caption     string `json:"caption,omitempty"`
	Requirement string `json:"requirement,omitempty"`
	MediaType   string `json:"media_type,omitempty"`
	Reason      string `json:"reason,omitempty"`
}
type ProofFile struct {
	Proof
	Data []byte `json:"data,omitempty"`
}
type ProofStore interface {
	SaveProof(context.Context, AttemptHandle, []ProofFile) error
	Proofs(context.Context, ...string) (map[string][]Proof, error)
	ProofData(context.Context, string, string) ([]byte, error)
}

func (m *LocalManager) SaveProof(ctx context.Context, a AttemptHandle, files []ProofFile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := a.JobID
	entry := m.jobs[id]
	if entry == nil {
		return ErrNotFound
	}
	if !validAttemptHandle(a) || entry.generation != a.Generation || entry.ownerToken != a.OwnerToken || entry.snapshot.Status == StatusQueued {
		return ErrStaleAttempt
	}
	if a.WorkerID != "" && (entry.snapshot.Worker == nil || entry.snapshot.Worker.WorkerID != a.WorkerID || entry.snapshot.Worker.BootID != a.BootID) {
		return ErrStaleAttempt
	}
	if m.proofs == nil {
		m.proofs = make(map[string][]ProofFile)
	}
	if len(m.proofs[id]) == 0 {
		for _, file := range files {
			file.Key = rand.Text()
			file.Data = bytes.Clone(file.Data)
			m.proofs[id] = append(m.proofs[id], file)
		}
	}
	return nil
}
func (m *LocalManager) Proofs(ctx context.Context, ids ...string) (map[string][]Proof, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]Proof)
	for _, id := range ids {
		for _, file := range m.proofs[id] {
			out[id] = append(out[id], file.Proof)
		}
	}
	return out, nil
}
func (m *LocalManager) ProofData(ctx context.Context, id, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, file := range m.proofs[id] {
		if file.Key == key {
			return bytes.Clone(file.Data), nil
		}
	}
	return nil, ErrNotFound
}

func (s sqlFiles) SaveProof(ctx context.Context, a AttemptHandle, files []ProofFile) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Finish expires the lease. Lock the same ownership row as a new claim,
	// which clears the previous batch in the transaction that advances generation.
	id := a.JobID
	if !validAttemptHandle(a) {
		return ErrInvalidInput
	}
	query := `SELECT o.worker_id,o.boot_id FROM factory_jobs j JOIN factory_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND j.status<>'queued' AND o.generation=$2 AND o.owner_token=$3`
	if s.postgres {
		query = `SELECT o.worker_id,o.boot_id FROM factory_jobs j JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE j.id=$1 AND j.status<>'queued' AND o.generation=$2 AND o.owner_token=$3 AND (j.status<>'running' OR o.lease_until>clock_timestamp()) FOR UPDATE OF j,o`
	}
	var worker, boot string
	err = tx.QueryRowContext(ctx, query, id, a.Generation, a.OwnerToken).Scan(&worker, &boot)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrStaleAttempt
	}
	if err != nil {
		return err
	}
	if a.WorkerID != "" && (a.WorkerID != worker || a.BootID != boot) {
		return ErrStaleAttempt
	}
	// The first row claims the entire batch. A lost acknowledgement must not duplicate it.
	for i, file := range files {
		file.Key = rand.Text()
		meta, err := json.Marshal(file.Proof)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO factory_job_proof(job_id,position,file_key,metadata,content) VALUES($1,$2,$3,$4,$5) ON CONFLICT(job_id,position) DO NOTHING`, id, i, file.Key, string(meta), file.Data)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
	}
	return tx.Commit()
}
func (s sqlFiles) Proofs(ctx context.Context, ids ...string) (map[string][]Proof, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	params, args := jobIDParams(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT job_id,metadata FROM factory_job_proof WHERE job_id IN (`+params+") ORDER BY position", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]Proof)
	for rows.Next() {
		var id string
		var meta []byte
		var p Proof
		if err := rows.Scan(&id, &meta); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}
func (s sqlFiles) ProofData(ctx context.Context, id, key string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT content FROM factory_job_proof WHERE job_id=$1 AND file_key=$2`, id, key).Scan(&data)
	return data, err
}

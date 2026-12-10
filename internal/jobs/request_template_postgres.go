package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var _ RequestTemplateStore = (*PostgresStore)(nil)

const postgresRequestTemplateColumns = `id,project,name,task,agent,created_by,created_at,updated_at`

const postgresRequestTemplateTimeout = 10 * time.Second

type postgresRequestTemplateRow interface {
	Scan(dest ...any) error
}

func scanPostgresRequestTemplate(row postgresRequestTemplateRow) (RequestTemplate, error) {
	var template RequestTemplate
	if err := row.Scan(&template.ID, &template.Repository, &template.Name, &template.Task, &template.Agent, &template.CreatedBy, &template.CreatedAt, &template.UpdatedAt); err != nil {
		return RequestTemplate{}, err
	}
	return template, nil
}

// lockRequestTemplateRow reads one template inside tx and holds its row lock
// until the transaction ends, so the permission check and the write are atomic.
func lockRequestTemplateRow(ctx context.Context, tx *sql.Tx, id string) (RequestTemplate, error) {
	template, err := scanPostgresRequestTemplate(tx.QueryRowContext(ctx, `SELECT `+postgresRequestTemplateColumns+` FROM factory_request_templates WHERE id=$1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return RequestTemplate{}, ErrNotFound
	}
	if err != nil {
		return RequestTemplate{}, errors.New("read PostgreSQL request template")
	}
	return template, nil
}

func (s *PostgresStore) CreateRequestTemplate(actor string, input RequestTemplateInput) (RequestTemplate, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID {
		return RequestTemplate{}, ErrInvalidInput
	}
	input, err = normalizeRequestTemplateInput(input, s.config.MaxTaskBytes)
	if err != nil {
		return RequestTemplate{}, err
	}
	id, err := newRequestTemplateID()
	if err != nil {
		return RequestTemplate{}, err
	}
	if err := s.checkAccepting(); err != nil {
		return RequestTemplate{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresRequestTemplateTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RequestTemplate{}, errors.New("begin PostgreSQL request template change")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('factory_request_templates', 0))`); err != nil {
		return RequestTemplate{}, errors.New("lock PostgreSQL request templates")
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_request_templates`).Scan(&count); err != nil {
		return RequestTemplate{}, errors.New("count PostgreSQL request templates")
	}
	if count >= MaxRequestTemplates {
		return RequestTemplate{}, ErrRequestTemplateLimit
	}
	template, err := scanPostgresRequestTemplate(tx.QueryRowContext(ctx, `INSERT INTO factory_request_templates(id,project,name,task,agent,created_by) VALUES($1,$2,$3,$4,$5,$6) RETURNING `+postgresRequestTemplateColumns,
		id, input.Repository, input.Name, input.Task, input.Agent, actor))
	if err != nil {
		return RequestTemplate{}, errors.New("save PostgreSQL request template")
	}
	if err := tx.Commit(); err != nil {
		return RequestTemplate{}, errors.New("commit PostgreSQL request template")
	}
	return template, nil
}

func (s *PostgresStore) GetRequestTemplate(id string) (RequestTemplate, error) {
	if err := s.checkOpen(); err != nil {
		return RequestTemplate{}, err
	}
	template, err := scanPostgresRequestTemplate(s.db.QueryRow(`SELECT `+postgresRequestTemplateColumns+` FROM factory_request_templates WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return RequestTemplate{}, ErrNotFound
	}
	if err != nil {
		return RequestTemplate{}, errors.New("read PostgreSQL request template")
	}
	return template, nil
}

func (s *PostgresStore) ListRequestTemplates(repository string) ([]RequestTemplate, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	query := `SELECT ` + postgresRequestTemplateColumns + ` FROM factory_request_templates ORDER BY created_at,id`
	args := []any{}
	if repository != "" {
		query = `SELECT ` + postgresRequestTemplateColumns + ` FROM factory_request_templates WHERE project=$1 ORDER BY created_at,id`
		args = append(args, repository)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, errors.New("list PostgreSQL request templates")
	}
	defer rows.Close()
	templates := []RequestTemplate{}
	for rows.Next() {
		template, scanErr := scanPostgresRequestTemplate(rows)
		if scanErr != nil {
			return nil, errors.New("read PostgreSQL request templates")
		}
		templates = append(templates, template)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read PostgreSQL request templates")
	}
	return templates, nil
}

func (s *PostgresStore) UpdateRequestTemplate(id, actor string, operator bool, input RequestTemplateInput) (RequestTemplate, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return RequestTemplate{}, ErrNotFound
	}
	if err := s.checkAccepting(); err != nil {
		return RequestTemplate{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresRequestTemplateTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RequestTemplate{}, errors.New("begin PostgreSQL request template change")
	}
	defer tx.Rollback()
	current, err := lockRequestTemplateRow(ctx, tx, id)
	if err != nil {
		return RequestTemplate{}, err
	}
	if err := authorizeRequestTemplateChange(current.CreatedBy, actor, operator); err != nil {
		return RequestTemplate{}, err
	}
	input, err = normalizeRequestTemplateInput(input, s.config.MaxTaskBytes)
	if err != nil {
		return RequestTemplate{}, err
	}
	if input.Repository != current.Repository {
		return RequestTemplate{}, ErrInvalidInput
	}
	template, err := scanPostgresRequestTemplate(tx.QueryRowContext(ctx, `UPDATE factory_request_templates SET name=$2,task=$3,agent=$4,updated_at=clock_timestamp() WHERE id=$1 RETURNING `+postgresRequestTemplateColumns,
		id, input.Name, input.Task, input.Agent))
	if err != nil {
		return RequestTemplate{}, errors.New("update PostgreSQL request template")
	}
	if err := tx.Commit(); err != nil {
		return RequestTemplate{}, errors.New("commit PostgreSQL request template")
	}
	return template, nil
}

func (s *PostgresStore) DeleteRequestTemplate(id, actor string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return ErrNotFound
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), postgresRequestTemplateTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin PostgreSQL request template change")
	}
	defer tx.Rollback()
	current, err := lockRequestTemplateRow(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := authorizeRequestTemplateChange(current.CreatedBy, actor, operator); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_request_templates WHERE id=$1`, id); err != nil {
		return errors.New("delete PostgreSQL request template")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit PostgreSQL request template")
	}
	return nil
}

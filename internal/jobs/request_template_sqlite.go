package restjobs

import (
	"database/sql"
	"errors"
	"time"
)

var _ RequestTemplateStore = (*SQLiteStore)(nil)

const sqliteRequestTemplateColumns = `id,project,name,task,agent,created_by,created_at,updated_at`

type sqliteRequestTemplateRow interface {
	Scan(dest ...any) error
}

func scanSQLiteRequestTemplate(row sqliteRequestTemplateRow) (RequestTemplate, error) {
	var template RequestTemplate
	var created, updated string
	if err := row.Scan(&template.ID, &template.Repository, &template.Name, &template.Task, &template.Agent, &template.CreatedBy, &created, &updated); err != nil {
		return RequestTemplate{}, err
	}
	var err error
	if template.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return RequestTemplate{}, err
	}
	if template.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return RequestTemplate{}, err
	}
	return template, nil
}

// readSQLiteRequestTemplate reads one template without taking s.mu, so callers
// that already hold the store lock can use it.
func (s *SQLiteStore) readSQLiteRequestTemplate(id string) (RequestTemplate, error) {
	template, err := scanSQLiteRequestTemplate(s.db.QueryRow(`SELECT `+sqliteRequestTemplateColumns+` FROM factory_request_templates WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return RequestTemplate{}, ErrNotFound
	}
	if err != nil {
		return RequestTemplate{}, errors.New("read SQLite request template")
	}
	return template, nil
}

func (s *SQLiteStore) CreateRequestTemplate(actor string, input RequestTemplateInput) (RequestTemplate, error) {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return RequestTemplate{}, ErrManagerClosed
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM factory_request_templates`).Scan(&count); err != nil {
		return RequestTemplate{}, errors.New("count SQLite request templates")
	}
	if count >= MaxRequestTemplates {
		return RequestTemplate{}, ErrRequestTemplateLimit
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.Exec(`INSERT INTO factory_request_templates(id,project,name,task,agent,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`, id, input.Repository, input.Name, input.Task, input.Agent, actor, now, now); err != nil {
		return RequestTemplate{}, errors.New("save SQLite request template")
	}
	return s.readSQLiteRequestTemplate(id)
}

func (s *SQLiteStore) GetRequestTemplate(id string) (RequestTemplate, error) {
	if err := s.checkOpen(); err != nil {
		return RequestTemplate{}, err
	}
	return s.readSQLiteRequestTemplate(id)
}

func (s *SQLiteStore) ListRequestTemplates(repository string) ([]RequestTemplate, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	query := `SELECT ` + sqliteRequestTemplateColumns + ` FROM factory_request_templates ORDER BY created_at,id`
	args := []any{}
	if repository != "" {
		query = `SELECT ` + sqliteRequestTemplateColumns + ` FROM factory_request_templates WHERE project=? ORDER BY created_at,id`
		args = append(args, repository)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, errors.New("list SQLite request templates")
	}
	defer rows.Close()
	templates := []RequestTemplate{}
	for rows.Next() {
		template, scanErr := scanSQLiteRequestTemplate(rows)
		if scanErr != nil {
			return nil, errors.New("read SQLite request templates")
		}
		templates = append(templates, template)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read SQLite request templates")
	}
	return templates, nil
}

func (s *SQLiteStore) UpdateRequestTemplate(id, actor string, operator bool, input RequestTemplateInput) (RequestTemplate, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return RequestTemplate{}, ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return RequestTemplate{}, ErrManagerClosed
	}
	current, err := s.readSQLiteRequestTemplate(id)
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
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.db.Exec(`UPDATE factory_request_templates SET name=?,task=?,agent=?,updated_at=? WHERE id=?`, input.Name, input.Task, input.Agent, now, id); err != nil {
		return RequestTemplate{}, errors.New("update SQLite request template")
	}
	return s.readSQLiteRequestTemplate(id)
}

func (s *SQLiteStore) DeleteRequestTemplate(id, actor string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return ErrManagerClosed
	}
	current, err := s.readSQLiteRequestTemplate(id)
	if err != nil {
		return err
	}
	if err := authorizeRequestTemplateChange(current.CreatedBy, actor, operator); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM factory_request_templates WHERE id=?`, id); err != nil {
		return errors.New("delete SQLite request template")
	}
	return nil
}

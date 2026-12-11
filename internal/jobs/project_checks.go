package restjobs

import (
	"database/sql"
	"errors"
	"time"
)

// Project check presets tell the Worker how to check a project that has no
// operator-configured verification_checks. Automatic is the default.
const (
	ProjectChecksAutomatic = "automatic"
	ProjectChecksWebsite   = "website"
	ProjectChecksNone      = "none"
)

// ValidProjectChecksPreset reports whether preset is one of the fixed choices.
func ValidProjectChecksPreset(preset string) bool {
	switch preset {
	case ProjectChecksAutomatic, ProjectChecksWebsite, ProjectChecksNone:
		return true
	}
	return false
}

// ProjectCheckPresetStore persists one check preset per project alias. A project
// with no saved preset uses automatic. Permission checks happen in the API layer.
type ProjectCheckPresetStore interface {
	ProjectCheckPreset(alias string) (string, error)
	SetProjectCheckPreset(alias, preset string) error
}

var (
	_ ProjectCheckPresetStore = (*LocalManager)(nil)
	_ ProjectCheckPresetStore = (*SQLiteStore)(nil)
	_ ProjectCheckPresetStore = (*PostgresStore)(nil)
)

func validProjectCheckPresetInput(alias, preset string) error {
	if !validText(alias, 1, maxAliasBytes, false) || !ValidProjectChecksPreset(preset) {
		return ErrInvalidInput
	}
	return nil
}

// ProjectCheckPreset returns the saved preset for alias, or automatic when none is saved.
func (m *LocalManager) ProjectCheckPreset(alias string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", ErrManagerClosed
	}
	if preset, ok := m.projectCheckPresets[alias]; ok {
		return preset, nil
	}
	return ProjectChecksAutomatic, nil
}

// SetProjectCheckPreset saves the preset for alias.
func (m *LocalManager) SetProjectCheckPreset(alias, preset string) error {
	if err := validProjectCheckPresetInput(alias, preset); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	m.projectCheckPresets[alias] = preset
	return nil
}

// ProjectCheckPreset returns the saved preset for alias, or automatic when none is saved.
func (s *SQLiteStore) ProjectCheckPreset(alias string) (string, error) {
	if err := s.checkOpen(); err != nil {
		return "", err
	}
	var preset string
	err := s.db.QueryRow(`SELECT preset FROM factory_project_check_presets WHERE alias=?`, alias).Scan(&preset)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectChecksAutomatic, nil
	}
	if err != nil {
		return "", errors.New("read SQLite project check preset")
	}
	return preset, nil
}

// SetProjectCheckPreset saves the preset for alias.
func (s *SQLiteStore) SetProjectCheckPreset(alias, preset string) error {
	if err := validProjectCheckPresetInput(alias, preset); err != nil {
		return err
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO factory_project_check_presets(alias,preset,updated_at) VALUES(?,?,?) ON CONFLICT(alias) DO UPDATE SET preset=excluded.preset, updated_at=excluded.updated_at`, alias, preset, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return errors.New("save SQLite project check preset")
	}
	return nil
}

// ProjectCheckPreset returns the saved preset for alias, or automatic when none is saved.
func (s *PostgresStore) ProjectCheckPreset(alias string) (string, error) {
	if err := s.checkOpen(); err != nil {
		return "", err
	}
	var preset string
	err := s.db.QueryRow(`SELECT preset FROM factory_project_check_presets WHERE alias=$1`, alias).Scan(&preset)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectChecksAutomatic, nil
	}
	if err != nil {
		return "", errors.New("read PostgreSQL project check preset")
	}
	return preset, nil
}

// SetProjectCheckPreset saves the preset for alias.
func (s *PostgresStore) SetProjectCheckPreset(alias, preset string) error {
	if err := validProjectCheckPresetInput(alias, preset); err != nil {
		return err
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO factory_project_check_presets(alias,preset,updated_at) VALUES($1,$2,$3) ON CONFLICT(alias) DO UPDATE SET preset=EXCLUDED.preset, updated_at=EXCLUDED.updated_at`, alias, preset, time.Now().UTC())
	if err != nil {
		return errors.New("save PostgreSQL project check preset")
	}
	return nil
}

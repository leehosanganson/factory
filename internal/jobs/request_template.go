package restjobs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrRequestTemplateForbidden = errors.New("request template change is not allowed")
	ErrRequestTemplateLimit     = errors.New("request template limit reached")
)

// MaxRequestTemplateNameRunes bounds a template name in characters.
const MaxRequestTemplateNameRunes = 80

// MaxRequestTemplates bounds how many templates one server keeps.
const MaxRequestTemplates = 500

// RequestTemplate is saved request wording for one project. Every submitter
// and operator can read and use it; only its creator or an operator changes it.
// Agent is empty when the template leaves the choice to Automatic.
type RequestTemplate struct {
	ID         string    `json:"id"`
	Repository string    `json:"project"`
	Name       string    `json:"name"`
	Task       string    `json:"task"`
	Agent      string    `json:"agent"`
	CreatedBy  string    `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// RequestTemplateInput holds the editable fields of a template. The project is
// fixed when the template is created.
type RequestTemplateInput struct {
	Repository string
	Name       string
	Task       string
	Agent      string
}

// RequestTemplateStore persists request templates. Permission checks take the
// acting principal and whether it is an operator, so they are atomic with the write.
type RequestTemplateStore interface {
	CreateRequestTemplate(actor string, input RequestTemplateInput) (RequestTemplate, error)
	GetRequestTemplate(id string) (RequestTemplate, error)
	ListRequestTemplates(repository string) ([]RequestTemplate, error)
	UpdateRequestTemplate(id, actor string, operator bool, input RequestTemplateInput) (RequestTemplate, error)
	DeleteRequestTemplate(id, actor string, operator bool) error
}

var _ RequestTemplateStore = (*LocalManager)(nil)

func normalizeRequestTemplateInput(input RequestTemplateInput, maxTaskBytes int) (RequestTemplateInput, error) {
	input.Repository = strings.TrimSpace(input.Repository)
	input.Name = strings.TrimSpace(input.Name)
	input.Task = strings.TrimSpace(input.Task)
	input.Agent = strings.TrimSpace(input.Agent)
	if !validText(input.Repository, 1, maxAliasBytes, false) ||
		input.Name == "" || utf8.RuneCountInString(input.Name) > MaxRequestTemplateNameRunes || !validText(input.Name, 1, 4*MaxRequestTemplateNameRunes, false) ||
		input.Task == "" || !validText(input.Task, 1, maxTaskBytes, true) ||
		!ValidAgentName(input.Agent) {
		return RequestTemplateInput{}, ErrInvalidInput
	}
	return input, nil
}

// authorizeRequestTemplateChange lets the creator or an operator change a template.
func authorizeRequestTemplateChange(createdBy, actor string, operator bool) error {
	if operator || createdBy == actor {
		return nil
	}
	return ErrRequestTemplateForbidden
}

func newRequestTemplateID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("create request template identity: %w", err)
	}
	return "tpl_" + hex.EncodeToString(value[:]), nil
}

func sortRequestTemplates(templates []RequestTemplate) {
	sort.SliceStable(templates, func(i, j int) bool {
		if !templates[i].CreatedAt.Equal(templates[j].CreatedAt) {
			return templates[i].CreatedAt.Before(templates[j].CreatedAt)
		}
		return templates[i].ID < templates[j].ID
	})
}

func matchesRequestTemplateProject(template RequestTemplate, repository string) bool {
	return repository == "" || template.Repository == repository
}

// CreateRequestTemplate saves a template for the actor. The legacy shared token
// has no identity of its own, so it may not create templates.
func (m *LocalManager) CreateRequestTemplate(actor string, input RequestTemplateInput) (RequestTemplate, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID {
		return RequestTemplate{}, ErrInvalidInput
	}
	input, err = normalizeRequestTemplateInput(input, m.config.MaxTaskBytes)
	if err != nil {
		return RequestTemplate{}, err
	}
	id, err := newRequestTemplateID()
	if err != nil {
		return RequestTemplate{}, err
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return RequestTemplate{}, ErrManagerClosed
	}
	if len(m.requestTemplates) >= MaxRequestTemplates {
		return RequestTemplate{}, ErrRequestTemplateLimit
	}
	template := RequestTemplate{
		ID: id, Repository: input.Repository, Name: input.Name, Task: input.Task, Agent: input.Agent,
		CreatedBy: actor, CreatedAt: now, UpdatedAt: now,
	}
	m.requestTemplates[id] = template
	return template, nil
}

// GetRequestTemplate returns one template, or ErrNotFound.
func (m *LocalManager) GetRequestTemplate(id string) (RequestTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	template, ok := m.requestTemplates[id]
	if !ok {
		return RequestTemplate{}, ErrNotFound
	}
	return template, nil
}

// ListRequestTemplates returns templates for one project, or all of them when repository is empty.
func (m *LocalManager) ListRequestTemplates(repository string) ([]RequestTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	templates := []RequestTemplate{}
	for _, template := range m.requestTemplates {
		if matchesRequestTemplateProject(template, repository) {
			templates = append(templates, template)
		}
	}
	sortRequestTemplates(templates)
	return templates, nil
}

// UpdateRequestTemplate replaces the name, task and agent of a template. The project cannot change.
func (m *LocalManager) UpdateRequestTemplate(id, actor string, operator bool, input RequestTemplateInput) (RequestTemplate, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return RequestTemplate{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return RequestTemplate{}, ErrManagerClosed
	}
	template, ok := m.requestTemplates[id]
	if !ok {
		return RequestTemplate{}, ErrNotFound
	}
	if err := authorizeRequestTemplateChange(template.CreatedBy, actor, operator); err != nil {
		return RequestTemplate{}, err
	}
	input, err = normalizeRequestTemplateInput(input, m.config.MaxTaskBytes)
	if err != nil {
		return RequestTemplate{}, err
	}
	if input.Repository != template.Repository {
		return RequestTemplate{}, ErrInvalidInput
	}
	template.Name, template.Task, template.Agent = input.Name, input.Task, input.Agent
	template.UpdatedAt = time.Now().UTC()
	m.requestTemplates[id] = template
	return template, nil
}

// DeleteRequestTemplate removes a template the actor may change.
func (m *LocalManager) DeleteRequestTemplate(id, actor string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	template, ok := m.requestTemplates[id]
	if !ok {
		return ErrNotFound
	}
	if err := authorizeRequestTemplateChange(template.CreatedBy, actor, operator); err != nil {
		return err
	}
	delete(m.requestTemplates, id)
	return nil
}

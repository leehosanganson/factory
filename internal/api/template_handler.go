package restapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const maxRequestTemplateNameRunes = restjobs.MaxRequestTemplateNameRunes

// requestTemplateResponse is one saved request. CreatedBy is shown only to the
// creator and to operators; everyone else sees who may change it through CanEdit.
type requestTemplateResponse struct {
	ID        string    `json:"id"`
	Project   string    `json:"project"`
	Name      string    `json:"name"`
	Task      string    `json:"task"`
	Agent     string    `json:"agent"`
	CanEdit   bool      `json:"can_edit"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func requestTemplateView(template restjobs.RequestTemplate, caller restserver.Principal) requestTemplateResponse {
	canEdit := caller.Role == "operator" || template.CreatedBy == caller.ID
	response := requestTemplateResponse{
		ID: template.ID, Project: template.Repository, Name: template.Name, Task: template.Task, Agent: template.Agent,
		CanEdit: canEdit, CreatedAt: template.CreatedAt, UpdatedAt: template.UpdatedAt,
	}
	if canEdit {
		response.CreatedBy = template.CreatedBy
	}
	return response
}

// templateWriter reports whether caller may create or change templates. The
// legacy shared token has no identity, so it is treated as outside the product.
func templateWriter(caller restserver.Principal) bool {
	return (caller.Role == "submitter" || caller.Role == "operator") && caller.ID != "legacy-shared"
}

func isTemplatesPath(path string) bool {
	return path == "/v1/templates" || strings.HasPrefix(path, "/v1/templates/")
}

// templateRouteAllowed reports whether the path and method exist for templates.
// Operators, submitters and the dashboard all use the same route table.
func templateRouteAllowed(path, method string) bool {
	if path == "/v1/templates" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/v1/templates/") {
		id := strings.TrimPrefix(path, "/v1/templates/")
		return id != "" && !strings.Contains(id, "/") && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete)
	}
	return false
}

func (h *Handler) templateStore(w http.ResponseWriter) (restjobs.RequestTemplateStore, bool) {
	store, ok := h.manager.(restjobs.RequestTemplateStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "templates_unavailable", "Request templates are not available on this server.")
		return nil, false
	}
	return store, true
}

func (h *Handler) serveTemplates(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	if caller.Role != "submitter" && caller.Role != "operator" {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	path := r.URL.Path
	if path != "/v1/templates" {
		if tail := strings.TrimPrefix(path, "/v1/templates/"); tail == "" || strings.Contains(tail, "/") {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
	}
	if !templateRouteAllowed(path, r.Method) {
		if path == "/v1/templates" {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
		} else {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPut+", "+http.MethodDelete)
		}
		return
	}
	store, ok := h.templateStore(w)
	if !ok {
		return
	}
	if path == "/v1/templates" {
		if r.Method == http.MethodPost {
			h.createRequestTemplate(w, r, caller, store)
			return
		}
		h.listRequestTemplates(w, r, caller, store)
		return
	}
	id := strings.TrimPrefix(path, "/v1/templates/")
	switch r.Method {
	case http.MethodGet:
		template, err := store.GetRequestTemplate(id)
		if err != nil {
			h.writeManagerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Template requestTemplateResponse `json:"template"`
		}{requestTemplateView(template, caller)})
	case http.MethodPut:
		h.updateRequestTemplate(w, r, id, caller, store)
	case http.MethodDelete:
		if !templateWriter(caller) {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		if err := store.DeleteRequestTemplate(id, caller.ID, caller.Role == "operator"); err != nil {
			h.writeManagerError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) listRequestTemplates(w http.ResponseWriter, r *http.Request, caller restserver.Principal, store restjobs.RequestTemplateStore) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	project := ""
	for key, values := range query {
		if key != "project" || len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		project = strings.TrimSpace(values[0])
	}
	templates, err := store.ListRequestTemplates(project)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := make([]requestTemplateResponse, 0, len(templates))
	for _, template := range templates {
		response = append(response, requestTemplateView(template, caller))
	}
	writeJSON(w, http.StatusOK, struct {
		Templates []requestTemplateResponse `json:"templates"`
	}{response})
}

func (h *Handler) createRequestTemplate(w http.ResponseWriter, r *http.Request, caller restserver.Principal, store restjobs.RequestTemplateStore) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	input, ok := h.decodeRequestTemplateInput(w, r)
	if !ok {
		return
	}
	template, err := store.CreateRequestTemplate(caller.ID, input)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Template requestTemplateResponse `json:"template"`
	}{requestTemplateView(template, caller)})
}

func (h *Handler) updateRequestTemplate(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal, store restjobs.RequestTemplateStore) {
	if !templateWriter(caller) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	// Check ownership before reading the body, so a non-owner gets 403 whatever the body says.
	existing, err := store.GetRequestTemplate(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if caller.Role != "operator" && existing.CreatedBy != caller.ID {
		h.writeManagerError(w, restjobs.ErrRequestTemplateForbidden)
		return
	}
	input, ok := h.decodeRequestTemplateInput(w, r)
	if !ok {
		return
	}
	template, err := store.UpdateRequestTemplate(id, caller.ID, caller.Role == "operator", input)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Template requestTemplateResponse `json:"template"`
	}{requestTemplateView(template, caller)})
}

// decodeRequestTemplateInput reads and checks the JSON body shared by create and
// update. Limits are checked here so the reader gets a specific message.
func (h *Handler) decodeRequestTemplateInput(w http.ResponseWriter, r *http.Request) (restjobs.RequestTemplateInput, bool) {
	var body struct {
		Project string `json:"project"`
		Name    string `json:"name"`
		Task    string `json:"task"`
		Agent   string `json:"agent"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"project", "name", "task", "agent"}, &body) {
		return restjobs.RequestTemplateInput{}, false
	}
	input := restjobs.RequestTemplateInput{Repository: strings.TrimSpace(body.Project), Name: strings.TrimSpace(body.Name), Task: strings.TrimSpace(body.Task), Agent: strings.TrimSpace(body.Agent)}
	if input.Name == "" || utf8.RuneCountInString(input.Name) > maxRequestTemplateNameRunes {
		writeError(w, http.StatusBadRequest, "invalid_template_name", "Give the saved request a name of 1 to 80 characters.")
		return restjobs.RequestTemplateInput{}, false
	}
	if input.Task == "" || len(input.Task) > h.config.MaxTaskBytes {
		writeError(w, http.StatusBadRequest, "invalid_template_task", "The saved request's wording is empty or too long.")
		return restjobs.RequestTemplateInput{}, false
	}
	if !h.repositoryAllowed(input.Repository) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return restjobs.RequestTemplateInput{}, false
	}
	if !restjobs.ValidAgentName(input.Agent) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return restjobs.RequestTemplateInput{}, false
	}
	if message := h.agentChoiceError(input.Agent); message != "" {
		writeError(w, http.StatusBadRequest, "invalid_agent", message)
		return restjobs.RequestTemplateInput{}, false
	}
	return input, true
}

// decodeStrictJSON applies the same strict JSON rules as schedule bodies:
// an application/json content type, no duplicate keys, and only the allowed fields.
func decodeStrictJSON(w http.ResponseWriter, r *http.Request, max int, allowedFields []string, destination any) bool {
	contentTypes := r.Header.Values("Content-Type")
	mediaType := ""
	var err error
	if len(contentTypes) == 1 {
		mediaType, _, err = mime.ParseMediaType(contentTypes[0])
	} else {
		err = errors.New("invalid content type")
	}
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(max)))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return false
	}
	if err = validateJSONShape(body); err != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return false
	}
	allowed := make(map[string]bool, len(allowedFields))
	for _, name := range allowedFields {
		allowed[name] = true
	}
	for name := range fields {
		if !allowed[name] {
			writeError(w, http.StatusBadRequest, "unknown_field", "Request contains an unsupported field.")
			return false
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(destination) != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return false
	}
	return true
}

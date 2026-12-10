package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
)

type templateTestResponse struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Name      string `json:"name"`
	Task      string `json:"task"`
	Agent     string `json:"agent"`
	CanEdit   bool   `json:"can_edit"`
	CreatedBy string `json:"created_by"`
}

func templateTestHandler(t *testing.T) *Handler {
	t.Helper()
	return newPrincipalTestHandler(t, newTestManager(t, managerConfig(4, 8, 8)),
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
	)
}

func createTemplateForTest(t *testing.T, handler http.Handler, token, body string) templateTestResponse {
	t.Helper()
	response := principalRequest(handler, http.MethodPost, "/v1/templates", body, token)
	if response.Code != http.StatusCreated {
		t.Fatalf("create template status=%d body=%s", response.Code, response.Body.String())
	}
	var decoded struct {
		Template templateTestResponse `json:"template"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded.Template
}

func errorCodeOf(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var decoded struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("error body %q is not JSON: %v", response.Body.String(), err)
	}
	return decoded.Error.Code
}

const templateTestBody = `{"project":"widget","name":"Opening hours","task":"Update the opening hours on the contact page"}`

func TestRequestTemplatePermissionsAcrossSubmitterOperatorAndOutsider(t *testing.T) {
	handler := templateTestHandler(t)
	created := createTemplateForTest(t, handler, namedPrincipalToken("alice"), templateTestBody)
	if !created.CanEdit || created.CreatedBy != "alice" || created.Project != "widget" || created.Agent != "" {
		t.Fatalf("creator view = %+v", created)
	}
	path := "/v1/templates/" + created.ID
	update := `{"project":"widget","name":"Hours","task":"New hours"}`

	teammate := principalRequest(handler, http.MethodGet, "/v1/templates?project=widget", "", namedPrincipalToken("bob"))
	if teammate.Code != http.StatusOK {
		t.Fatalf("teammate list status=%d body=%s", teammate.Code, teammate.Body.String())
	}
	var listed struct {
		Templates []templateTestResponse `json:"templates"`
	}
	if err := json.Unmarshal(teammate.Body.Bytes(), &listed); err != nil || len(listed.Templates) != 1 {
		t.Fatalf("teammate list = %s err=%v", teammate.Body.String(), err)
	}
	if seen := listed.Templates[0]; seen.CanEdit || seen.CreatedBy != "" || seen.Name != "Opening hours" {
		t.Fatalf("teammate sees %+v, want usable but not editable and no creator", seen)
	}

	if response := principalRequest(handler, http.MethodPut, path, update, namedPrincipalToken("bob")); response.Code != http.StatusForbidden || errorCodeOf(t, response) != "forbidden" {
		t.Fatalf("teammate update status=%d body=%s, want 403 forbidden", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodDelete, path, "", namedPrincipalToken("bob")); response.Code != http.StatusForbidden {
		t.Fatalf("teammate delete status=%d, want 403", response.Code)
	}

	if response := principalRequest(handler, http.MethodPut, path, update, namedPrincipalToken("alice")); response.Code != http.StatusOK {
		t.Fatalf("creator update status=%d body=%s", response.Code, response.Body.String())
	}
	operatorView := principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken("admin"))
	if operatorView.Code != http.StatusOK || !strings.Contains(operatorView.Body.String(), `"created_by":"alice"`) || !strings.Contains(operatorView.Body.String(), `"name":"Hours"`) {
		t.Fatalf("operator view = %s", operatorView.Body.String())
	}
	if response := principalRequest(handler, http.MethodDelete, path, "", namedPrincipalToken("admin")); response.Code != http.StatusNoContent {
		t.Fatalf("operator delete status=%d body=%s, want 204", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodGet, path, "", namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("deleted template status=%d, want 404", response.Code)
	}
}

func TestRequestTemplateOperatorCanEditAnotherSubmittersTemplate(t *testing.T) {
	handler := templateTestHandler(t)
	created := createTemplateForTest(t, handler, namedPrincipalToken("bob"), templateTestBody)
	response := principalRequest(handler, http.MethodPut, "/v1/templates/"+created.ID, `{"project":"widget","name":"Operator edit","task":"Operator task"}`, namedPrincipalToken("admin"))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"name":"Operator edit"`) {
		t.Fatalf("operator update status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestRequestTemplateOutsidersAndLegacyTokenCannotWrite(t *testing.T) {
	handler := templateTestHandler(t)
	created := createTemplateForTest(t, handler, namedPrincipalToken("alice"), templateTestBody)

	if response := principalRequest(handler, http.MethodGet, "/v1/templates", "", "not-a-token"); response.Code != http.StatusUnauthorized {
		t.Fatalf("outsider list status=%d, want 401", response.Code)
	}
	if response := principalRequest(handler, http.MethodPost, "/v1/templates", templateTestBody, testAPIKey); response.Code != http.StatusNotFound {
		t.Fatalf("legacy shared create status=%d body=%s, want 404", response.Code, response.Body.String())
	}
	if response := principalRequest(handler, http.MethodDelete, "/v1/templates/"+created.ID, "", testAPIKey); response.Code != http.StatusNotFound {
		t.Fatalf("legacy shared delete status=%d, want 404", response.Code)
	}
}

func TestRequestTemplateValidationAtTheAPIBoundary(t *testing.T) {
	handler := templateTestHandler(t)
	longName := strings.Repeat("n", 81)
	for _, tc := range []struct {
		name string
		body string
		code string
		want int
	}{
		{"blank name", `{"project":"widget","name":"  ","task":"task"}`, "invalid_template_name", http.StatusBadRequest},
		{"name over 80 characters", `{"project":"widget","name":"` + longName + `","task":"task"}`, "invalid_template_name", http.StatusBadRequest},
		{"blank task", `{"project":"widget","name":"name","task":"   "}`, "invalid_template_task", http.StatusBadRequest},
		{"task over the request limit", `{"project":"widget","name":"name","task":"` + strings.Repeat("t", 129) + `"}`, "invalid_template_task", http.StatusBadRequest},
		{"unknown project", `{"project":"nope","name":"name","task":"task"}`, "invalid_request", http.StatusBadRequest},
		{"unknown agent", `{"project":"widget","name":"name","task":"task","agent":"codex"}`, "invalid_agent", http.StatusBadRequest},
		{"unknown field", `{"project":"widget","name":"name","task":"task","owner":"bob"}`, "unknown_field", http.StatusBadRequest},
		{"malformed json", `{"project":`, "malformed_json", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := principalRequest(handler, http.MethodPost, "/v1/templates", tc.body, namedPrincipalToken("alice"))
			if response.Code != tc.want || errorCodeOf(t, response) != tc.code {
				t.Fatalf("status=%d body=%s, want %d %s", response.Code, response.Body.String(), tc.want, tc.code)
			}
		})
	}

	r := httptest.NewRequest(http.MethodPost, "/v1/templates", strings.NewReader(templateTestBody))
	r.Header.Set("Authorization", "Bearer "+namedPrincipalToken("alice"))
	r.Header.Set("Content-Type", "text/plain")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, r)
	if response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text body status=%d, want 415", response.Code)
	}

	if response := principalRequest(handler, http.MethodGet, "/v1/templates?project=widget&limit=5", "", namedPrincipalToken("alice")); response.Code != http.StatusBadRequest {
		t.Fatalf("list with unknown query status=%d, want 400", response.Code)
	}
	if response := principalRequest(handler, http.MethodPut, "/v1/templates/tpl_missing", templateTestBody, namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("update missing template status=%d, want 404", response.Code)
	}
	if response := principalRequest(handler, http.MethodPatch, "/v1/templates", "", namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("submitter patch list status=%d, want 404 from the submitter route table", response.Code)
	}
	if response := principalRequest(handler, http.MethodPatch, "/v1/templates", "", namedPrincipalToken("admin")); response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("patch list status=%d allow=%q, want 405", response.Code, response.Header().Get("Allow"))
	}
	if response := principalRequest(handler, http.MethodPatch, "/v1/templates/tpl_x/extra", "", namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("nested template path status=%d, want 404", response.Code)
	}
}

func TestRequestTemplateListFiltersByProject(t *testing.T) {
	handler := newPrincipalTestHandler(t, newTestManager(t, managerConfig(4, 8, 8)),
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
	)
	createTemplateForTest(t, handler, namedPrincipalToken("alice"), templateTestBody)
	response := principalRequest(handler, http.MethodGet, "/v1/templates", "", namedPrincipalToken("alice"))
	if response.Code != http.StatusOK || strings.Count(response.Body.String(), `"project":"widget"`) != 1 {
		t.Fatalf("all templates = %s", response.Body.String())
	}
	if response := principalRequest(handler, http.MethodGet, "/v1/templates?project=other", "", namedPrincipalToken("alice")); response.Code != http.StatusOK || response.Body.String() != `{"templates":[]}`+"\n" {
		t.Fatalf("other project templates = %q", response.Body.String())
	}
}

func TestDashboardRoutesServeTemplatesToSubmittersAndOperators(t *testing.T) {
	handler := templateTestHandler(t)
	dashboardSubmitter := restserver.Principal{ID: "alice", Role: "submitter"}

	r := httptest.NewRequest(http.MethodPost, "/v1/templates", strings.NewReader(templateTestBody))
	r.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(response, r, dashboardSubmitter)
	if response.Code != http.StatusCreated {
		t.Fatalf("dashboard submitter create status=%d body=%s", response.Code, response.Body.String())
	}
	var decoded struct {
		Template templateTestResponse `json:"template"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}

	r = httptest.NewRequest(http.MethodDelete, "/v1/templates/"+decoded.Template.ID, nil)
	response = httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: "bob", Role: "submitter"})
	if response.Code != http.StatusForbidden {
		t.Fatalf("dashboard teammate delete status=%d, want 403", response.Code)
	}

	r = httptest.NewRequest(http.MethodPatch, "/v1/templates/"+decoded.Template.ID, nil)
	response = httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(response, r, dashboardSubmitter)
	if response.Code != http.StatusNotFound {
		t.Fatalf("dashboard submitter patch status=%d, want 404", response.Code)
	}
}

func TestRequestTemplateUpdateChecksOwnershipBeforeBody(t *testing.T) {
	handler := templateTestHandler(t)
	created := createTemplateForTest(t, handler, namedPrincipalToken("alice"), templateTestBody)
	path := "/v1/templates/" + created.ID
	for _, body := range []string{`{not json`, `{"project":"widget","name":"","task":"x"}`} {
		response := principalRequest(handler, http.MethodPut, path, body, namedPrincipalToken("bob"))
		if response.Code != http.StatusForbidden || errorCodeOf(t, response) != "forbidden" {
			t.Fatalf("teammate update with body %q status=%d body=%s, want 403 forbidden", body, response.Code, response.Body.String())
		}
	}
}

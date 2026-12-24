package agentmcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

type reply struct {
	ID     json.RawMessage `json:"id"`
	Result map[string]any  `json:"result"`
	Error  *struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	} `json:"error"`
}

func post(t *testing.T, factory Factory, body string, headers ...string) (*httptest.ResponseRecorder, reply) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/ui/api/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	Serve(w, r, factory)
	var answer reply
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			t.Fatalf("answer %q: %v", w.Body, err)
		}
	}
	return w, answer
}

// current writes a request as a client of the current version does.
func current(method, name, rest string) (body string, headers []string) {
	body = `{"jsonrpc":"2.0","id":7,"method":"` + method + `","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"` + currentVersion + `"}` + rest + `}}`
	headers = []string{"MCP-Protocol-Version", currentVersion, "Mcp-Method", method}
	if name != "" {
		headers = append(headers, "Mcp-Name", name)
	}
	return body, headers
}

func TestCurrentClient(t *testing.T) {
	body, headers := current("server/discover", "", "")
	w, answer := post(t, Factory{}, body, headers...)
	if w.Code != http.StatusOK || string(answer.ID) != "7" || answer.Result["resultType"] != "complete" || answer.Result["instructions"] == "" {
		t.Fatalf("discover: %d %s", w.Code, w.Body)
	}
	if versions := answer.Result["supportedVersions"].([]any); len(versions) != 3 || versions[0] != currentVersion {
		t.Errorf("versions %v", versions)
	}

	body, headers = current("tools/list", "", "")
	_, answer = post(t, Factory{}, body, headers...)
	if answer.Result["cacheScope"] != "private" || answer.Result["ttlMs"] == nil || len(answer.Result["tools"].([]any)) != len(toolList) {
		t.Errorf("tools/list: %v", answer.Result)
	}

	body, headers = current("initialize", "", "")
	if w, answer = post(t, Factory{}, body, headers...); w.Code != http.StatusNotFound || answer.Error == nil || answer.Error.Code != codeMethodNotFound {
		t.Errorf("a current client has no initialize: %d %s", w.Code, w.Body)
	}
}

func TestOlderClient(t *testing.T) {
	for _, tc := range []struct{ asks, gets string }{{"2025-06-18", "2025-06-18"}, {"2025-11-25", "2025-11-25"}, {"2024-11-05", "2025-11-25"}, {currentVersion, "2025-11-25"}} {
		w, answer := post(t, Factory{}, `{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"`+tc.asks+`","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`)
		if w.Code != http.StatusOK || answer.Result["protocolVersion"] != tc.gets || answer.Result["resultType"] != nil {
			t.Errorf("%s: %d %s", tc.asks, w.Code, w.Body)
		}
	}
	if w, _ := post(t, Factory{}, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "MCP-Protocol-Version", "2025-06-18"); w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Errorf("notification: %d %q", w.Code, w.Body)
	}
	_, answer := post(t, Factory{}, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "MCP-Protocol-Version", "2025-06-18")
	if len(answer.Result["tools"].([]any)) != len(toolList) || answer.Result["ttlMs"] != nil {
		t.Errorf("tools/list: %v", answer.Result)
	}
	if w, answer := post(t, Factory{}, `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`); w.Code != http.StatusOK || answer.Error.Code != codeMethodNotFound {
		t.Errorf("unknown method: %d %s", w.Code, w.Body)
	}
	if _, answer := post(t, Factory{}, `{"jsonrpc":"2.0","id":4,"method":"ping"}`); answer.Error != nil || answer.Result == nil {
		t.Errorf("ping: %+v", answer)
	}
}

func TestRefusedRequests(t *testing.T) {
	list, headers := current("tools/list", "", "")
	call, _ := current("tools/call", "list_people", `,"name":"list_people"`)
	future := strings.ReplaceAll(list, currentVersion, "2027-01-01")
	for name, tc := range map[string]struct {
		body    string
		headers []string
		status  int
		code    int
	}{
		"not JSON":                    {`{`, nil, 400, codeParse},
		"a batch":                     {`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, nil, 400, codeInvalidRequest},
		"no version":                  {`{"id":1,"method":"ping"}`, nil, 400, codeInvalidRequest},
		"an object as id":             {`{"jsonrpc":"2.0","id":{},"method":"ping"}`, nil, 400, codeInvalidRequest},
		"no headers":                  {list, nil, 400, codeHeaderMismatch},
		"another method in headers":   {list, []string{"MCP-Protocol-Version", currentVersion, "Mcp-Method", "ping"}, 400, codeHeaderMismatch},
		"no tool name in headers":     {call, []string{"MCP-Protocol-Version", currentVersion, "Mcp-Method", "tools/call"}, 400, codeHeaderMismatch},
		"a header without the body's": {`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, headers, 400, codeHeaderMismatch},
		"a future version":            {future, []string{"MCP-Protocol-Version", "2027-01-01", "Mcp-Method", "tools/list"}, 400, codeUnsupportedVersion},
		"an unknown tool":             {`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"merge"}}`, nil, 200, codeInvalidParams},
		"too large":                   {`{"jsonrpc":"2.0","id":1,"method":"` + strings.Repeat("a", MaxRequestBytes) + `"}`, nil, 413, codeInvalidRequest},
		"another content type":        {list, []string{"Content-Type", "text/plain"}, 415, codeInvalidRequest},
	} {
		t.Run(name, func(t *testing.T) {
			w, answer := post(t, Factory{}, tc.body, tc.headers...)
			if w.Code != tc.status || answer.Error == nil || answer.Error.Code != tc.code {
				t.Errorf("%d %s, want %d %d", w.Code, w.Body, tc.status, tc.code)
			}
			if tc.code == codeUnsupportedVersion && (answer.Error.Data["requested"] != "2027-01-01" || len(answer.Error.Data["supported"].([]any)) != 3) {
				t.Errorf("data %v", answer.Error.Data)
			}
		})
	}
	w := httptest.NewRecorder()
	Serve(w, httptest.NewRequest(http.MethodGet, "/ui/api/mcp", nil), Factory{})
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodPost {
		t.Errorf("GET: %d", w.Code)
	}
}

func TestToolList(t *testing.T) {
	name := regexp.MustCompile(`^[a-z_]{1,64}$`)
	if len(toolsByName) != len(toolList) {
		t.Fatal("two tools have the same name")
	}
	for _, tool := range toolList {
		if !name.MatchString(tool.Name) || tool.Title == "" || !strings.HasSuffix(tool.Description, ".") {
			t.Errorf("%s: %q %q", tool.Name, tool.Title, tool.Description)
		}
		for argument, property := range tool.InputSchema["properties"].(map[string]any) {
			if description := property.(map[string]any)["description"].(string); !strings.HasSuffix(description, ".") {
				t.Errorf("%s: %s is described as %q", tool.Name, argument, description)
			}
		}
	}
	// Every connected agent carries this list along, so it stays small.
	if size := len(encode(toolList)); size > 20000 {
		t.Errorf("the tools take %d bytes", size)
	}
	schema := toolsByName["edit_page"].InputSchema
	if required := schema["required"].([]string); strings.Join(required, " ") != "notebook page old_text new_text" || schema["additionalProperties"] != false {
		t.Errorf("edit_page: %v", schema)
	}
}

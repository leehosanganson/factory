package restapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProvenanceTitleByteBoundary(t *testing.T) {
	handler := newTestHandler(t, newTestManager(t, managerConfig(4, 4, 8)), nil)
	handler.config.MaxRequestBodyBytes = 8192
	requestBody := func(value string) string {
		body, err := json.Marshal(map[string]any{
			"repository": "widget",
			"task":       "bounded title test",
			"issue":      42,
			"issue_provenance": map[string]any{
				"tracker": "github", "source_repository": "acme/widget", "issue_number": 42,
				"version": strings.Repeat("a", 64), "url": "https://github.com/acme/widget/issues/42", "title": value,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	if response := postJob(handler, requestBody(strings.Repeat("é", 2048)), "title-at-byte-limit"); response.Code != 202 {
		t.Fatalf("2048 two-byte characters (4096 UTF-8 bytes) status=%d, body=%s; want accepted", response.Code, response.Body.String())
	}
	assertError(t, postJob(handler, requestBody(strings.Repeat("é", 2049)), "title-over-byte-limit"), 400, "invalid_request")
}

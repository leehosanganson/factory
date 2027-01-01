package restapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

func postHarness(t *testing.T, h *Handler, body string) int {
	t.Helper()
	r := httptest.NewRequest("POST", "/v1/harness", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, r)
	return w.Code
}

func harnessSnapshot(t *testing.T, h *Handler) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeAsDashboardOperator(w, httptest.NewRequest("GET", "/v1/harness", nil))
	var body map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("snapshot: %d %s", w.Code, w.Body.String())
	}
	return body
}

func TestHarnessReportCarriesFailureReasonAndWorkerModels(t *testing.T) {
	h := newRemoteWorkerHandler(t, &remoteWorkerStoreFake{}).(*Handler)
	h.config.DashboardOperatorID = "operator"
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "harness.json")
	if code := postHarness(t, h, `{"action":"save","revision":0,"provider":"litellm","model":"chatgpt/gpt-6-astra"}`); code != 200 {
		t.Fatalf("save: %d", code)
	}
	if code := postHarness(t, h, `{"action":"validate","revision":1}`); code != 200 {
		t.Fatalf("validate: %d", code)
	}
	report := func(extra string) int {
		body := fmt.Sprintf(`{"worker_id":"worker-1","boot_id":"boot-1","revision":1,"validation":%d,%s}`, testAgentFor(h).settings.Validation, extra)
		return remoteRequest(h, "/v1/worker/harness", body, remoteTestSecret).Code
	}
	settings := func() map[string]any { return harnessSnapshot(t, h)["settings"].(map[string]any) }

	if code := report(`"result":"failed","reason":"credentials_unavailable","models":[{"provider":"litellm","model":"chatgpt/gpt-6-astra"}]`); code != 200 {
		t.Fatalf("failed report: %d", code)
	}
	snapshot := harnessSnapshot(t, h)
	if settings()["failure_reason"] != "credentials_unavailable" || settings()["status"] != "failed" {
		t.Fatalf("reason not stored: %+v", settings())
	}
	if models, _ := snapshot["worker_models"].([]any); len(models) != 1 {
		t.Fatalf("worker models not returned: %+v", snapshot)
	}
	if code := report(`"result":"failed","reason":"made_up_reason"`); code != 400 {
		t.Fatalf("invalid reason status %d", code)
	}
	if code := report(`"result":"idle","models":[{"provider":"bad;id","model":"model"}]`); code != 400 {
		t.Fatalf("invalid model status %d", code)
	}
	tooMany := strings.TrimSuffix(strings.Repeat(`{"provider":"p","model":"m"},`, maxHarnessModels+1), ",")
	if code := report(`"result":"idle","models":[` + tooMany + `]`); code != 400 {
		t.Fatalf("oversized model list status %d", code)
	}

	if code := postHarness(t, h, `{"action":"validate","revision":1}`); code != 200 {
		t.Fatalf("second validate: %d", code)
	}
	if _, ok := settings()["failure_reason"]; ok {
		t.Fatalf("reason survived a new validation: %+v", settings())
	}
	if code := report(`"result":"failed","reason":"timeout"`); code != 200 {
		t.Fatalf("timeout report: %d", code)
	}
	if code := postHarness(t, h, `{"action":"save","revision":1,"provider":"litellm","model":"other"}`); code != 200 {
		t.Fatalf("save: %d", code)
	}
	if _, ok := settings()["failure_reason"]; ok {
		t.Fatalf("reason survived a save: %+v", settings())
	}

	if code := postHarness(t, h, `{"action":"validate","revision":2}`); code != 200 {
		t.Fatalf("third validate: %d", code)
	}
	legacy := fmt.Sprintf(`{"worker_id":"worker-1","boot_id":"boot-1","revision":2,"validation":%d,"result":"passed"}`, testAgentFor(h).settings.Validation)
	if code := remoteRequest(h, "/v1/worker/harness", legacy, remoteTestSecret).Code; code != 200 || settings()["status"] != "passed" {
		t.Fatalf("old-style report rejected or ignored: %d %+v", code, settings())
	}
}

func TestHarnessReportAcceptsEveryWorkerFailureReason(t *testing.T) {
	for _, reason := range []string{harness.ReasonUnknownProvider, harness.ReasonCredentialsUnavailable, harness.ReasonAuthenticationRejected, harness.ReasonModelUnavailable, harness.ReasonProviderUnreachable, harness.ReasonQuotaExhausted, harness.ReasonTimeout, harness.ReasonUnknown} {
		if !validHarnessReport(harnessReport{Result: "failed", Reason: reason}) {
			t.Errorf("Controller rejects Worker reason %q", reason)
		}
	}
}

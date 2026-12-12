package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// chooseRequest posts a hand choice with a JSON body and an optional Idempotency-Key header.
func chooseRequest(handler *Handler, path, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	response := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(response, req)
	return response
}

// chooseAnswer sends a hand choice and answers the Worker's call with result.
func chooseAnswer(t *testing.T, handler *Handler, path, key, body string, result notebookResultDTO) (*httptest.ResponseRecorder, notebookOpDeliver) {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	notebookWorkerSync(handler)
	go func() {
		answered <- chooseRequest(handler, path, key, body)
	}()
	call := awaitNotebookCall(t, handler)
	result.ID = call.ID
	notebookWorkerSync(handler, result)
	return <-answered, call
}

func TestNotebookChooseSendsTheChoiceAndReplaysItsAnswer(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "choose-original", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + jobID + "/choose"

	response, call := chooseAnswer(t, handler, path, "choose-1", `{"choice":"both"}`, notebookResultDTO{OK: true, Message: "Done.", Data: json.RawMessage(`{"done":true}`)})
	args := string(call.Args)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"done":true`) {
		t.Fatalf("choose status %d body=%s", response.Code, response.Body.String())
	}
	if call.Kind != "choose" || !strings.Contains(args, `"choice":"both"`) || !strings.Contains(args, `"request":"Draft the plan"`) || !strings.Contains(args, `"short_id":"`+jobID[:8]+`"`) {
		t.Fatalf("choose call = %+v", call)
	}

	replay := chooseRequest(handler, path, "choose-1", `{"choice":"both"}`)
	if replay.Code != http.StatusOK || !strings.Contains(replay.Body.String(), `"done":true`) {
		t.Fatalf("replay status %d body=%s", replay.Code, replay.Body.String())
	}
	if ops := notebookWorkerSync(handler).Ops; len(ops) != 0 {
		t.Fatalf("a replayed choice queued %d calls", len(ops))
	}
	other := chooseRequest(handler, path, "choose-1", `{"choice":"mine"}`)
	if other.Code != http.StatusConflict || !strings.Contains(other.Body.String(), `"code":"idempotency_conflict"`) {
		t.Fatalf("changed choice status %d body=%s", other.Code, other.Body.String())
	}
}

func TestNotebookChooseRefusesBadRequestsBeforeQueueingAnything(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "choose-bad", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + jobID + "/choose"

	cases := []struct {
		name, key, body string
	}{
		{"no key", "", `{"choice":"mine"}`},
		{"blank key", "  ", `{"choice":"mine"}`},
		{"unknown choice", "choose-bad-1", `{"choice":"merge"}`},
		{"no choice", "choose-bad-2", `{}`},
		{"not json", "choose-bad-3", `choice=mine`},
	}
	for _, tc := range cases {
		response := chooseRequest(handler, path, tc.key, tc.body)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_request"`) {
			t.Fatalf("%s: status %d body=%s", tc.name, response.Code, response.Body.String())
		}
	}
	if ops := notebookWorkerSync(handler).Ops; len(ops) != 0 {
		t.Fatalf("refused choices queued %d calls", len(ops))
	}
}

func TestNotebookChooseWireRefusals(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	jobID := finishedNotebookJob(t, handler, "choose-wire", "plan", "Draft the plan")
	path := "/v1/folder/notebooks/plan/results/" + jobID + "/choose"

	cases := []struct {
		name   string
		result notebookResultDTO
		status int
		code   string
	}{
		{"handled", notebookResultDTO{OK: false, Code: "result_handled", Message: projectsfolder.ErrResultHandled.Error()}, http.StatusConflict, "result_handled"},
		{"kept", notebookResultDTO{OK: false, Code: "result_kept", Message: projectsfolder.ErrResultKept.Error()}, http.StatusConflict, "result_kept"},
		{"superseded", notebookResultDTO{OK: false, Code: "result_superseded", Message: projectsfolder.ErrResultSuperseded.Error()}, http.StatusConflict, "result_superseded"},
		{"restored", notebookResultDTO{OK: false, Code: "result_restored", Message: projectsfolder.ErrResultRestored.Error()}, http.StatusConflict, "result_restored"},
		{"settled elsewhere", notebookResultDTO{OK: false, Code: "result_settled_elsewhere", Message: projectsfolder.ErrSettledElsewhere.Error()}, http.StatusConflict, "result_settled_elsewhere"},
		{"both too long", notebookResultDTO{OK: false, Code: "keep_both_too_long", Message: projectsfolder.ErrKeepBothTooLong.Error()}, http.StatusConflict, "keep_both_too_long"},
		{"no clash", notebookResultDTO{OK: false, Code: "no_clash", Message: projectsfolder.ErrNoClash.Error()}, http.StatusConflict, "notebook_no_clash"},
		{"full", notebookResultDTO{OK: false, Code: "notebook_full", Message: projectsfolder.ErrNotebookFull.Error()}, http.StatusConflict, "notebook_full"},
		{"missing", notebookResultDTO{OK: false, Code: "not_found", Message: projectsfolder.ErrResultMissing.Error()}, http.StatusNotFound, "not_found"},
	}
	for i, tc := range cases {
		key := "choose-wire-" + tc.code
		response, _ := chooseAnswer(t, handler, path, key, `{"choice":"factory"}`, tc.result)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), `"code":"`+tc.code+`"`) {
			t.Fatalf("%s (%d): status %d body=%s", tc.name, i, response.Code, response.Body.String())
		}
	}
}

func TestNotebookChooseMessagesUsePlainWords(t *testing.T) {
	messages := []string{(&projectsfolder.BothTooLongError{Page: "welcome.md"}).Error()}
	for _, err := range projectsfolder.NotebookErrors {
		messages = append(messages, err.Error())
	}
	for _, message := range messages {
		if notebookWordingPattern.MatchString(message) {
			t.Fatalf("message %q uses a banned word", message)
		}
	}
}

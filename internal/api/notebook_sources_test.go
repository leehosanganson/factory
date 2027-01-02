package restapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// sourcesTestHandler is a notebook handler whose folder report holds the notebook plan and the plain project site.
func sourcesTestHandler(t *testing.T) *Handler {
	t.Helper()
	handler, _ := sourcesTestHandlerAt(t, true)
	return handler
}

// sourcesTestHandlerAt returns the handler and its clock, after a folder report from a Worker that
// takes sources or not.
func sourcesTestHandlerAt(t *testing.T, takesSources bool) (*Handler, *time.Time) {
	t.Helper()
	clock := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", NotebookSources: takesSources, Projects: []FolderProject{
		{Name: "plan", State: "ready", Versioned: true, Kind: "notebook"},
		{Name: "site", State: "ready", Versioned: true},
	}})
	return handler, &clock
}

// noteSourcesHandler has the notebook plan in the database with the documents named, and the code project site in a
// folder report.
func noteSourcesHandler(t *testing.T, documents ...string) *Handler {
	t.Helper()
	clock := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	handler, notes := noteTestHandler(t, &clock, nil)
	handler.config.FileStore = filestore.NewFolder(t.TempDir())
	for _, name := range documents {
		file := restjobs.NoteFile{Key: "key-" + name, Notebook: "plan", Kind: restjobs.NoteSource, Name: name}
		if err := errors.Join(notes.BeginNoteFile(t.Context(), file), notes.PublishNoteFile(t.Context(), file.Key)); err != nil {
			t.Fatal(err)
		}
	}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}})
	return handler
}

func postHandOff(handler *Handler, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/threads", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(response, req)
	return response
}

func TestHandOffWithSourcesStoresThemOnTheJob(t *testing.T) {
	handler := noteSourcesHandler(t, "paper.pdf", "Prices 2026.csv", "Notes.docx")
	response := postHandOff(handler, `{"repository":"plan","task":"Summarise","sources":["paper.pdf","Prices 2026.csv","Notes.docx"]}`, "sources-ok")
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
	}
	var created struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	stored, err := handler.manager.Get(created.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored.Request.Sources, []string{"paper.pdf", "Prices 2026.csv", "Notes.docx"}) {
		t.Fatalf("stored sources = %v", stored.Request.Sources)
	}
	// The same key with other sources is a different request.
	if again := postHandOff(handler, `{"repository":"plan","task":"Summarise","sources":["paper.pdf"]}`, "sources-ok"); again.Code != http.StatusConflict {
		t.Fatalf("same key with other sources: status = %d body = %s, want 409", again.Code, again.Body.String())
	}
}

func TestHandOffRefusesBadSources(t *testing.T) {
	handler := noteSourcesHandler(t, "a.pdf")
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = `"f` + strings.Repeat("x", i) + `.txt"`
	}
	name, many, there := "cannot be used", "at most 10", "no longer there"
	cases := map[string][2]string{
		"traversal":    {`{"repository":"plan","task":"x","sources":["../secret.pdf"]}`, name},
		"folder":       {`{"repository":"plan","task":"x","sources":["a/b.pdf"]}`, name},
		"hidden":       {`{"repository":"plan","task":"x","sources":[".env.txt"]}`, name},
		"type":         {`{"repository":"plan","task":"x","sources":["run.sh"]}`, name},
		"duplicate":    {`{"repository":"plan","task":"x","sources":["a.pdf","a.pdf"]}`, name},
		"too many":     {`{"repository":"plan","task":"x","sources":[` + strings.Join(tooMany, ",") + `]}`, many},
		"not notebook": {`{"repository":"site","task":"x","sources":["a.pdf"]}`, "only be given to a hand-off on a notebook"},
		"not a list":   {`{"repository":"plan","task":"x","sources":"a.pdf"}`, "Request is invalid."},
		"not there":    {`{"repository":"plan","task":"x","sources":["b.pdf"]}`, there},
	}
	for label, tc := range cases {
		if response := postHandOff(handler, tc[0], "bad-"+label); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), tc[1]) {
			t.Errorf("%s: status = %d body = %s, want 400 saying %q", label, response.Code, response.Body.String(), tc[1])
		}
	}
}

func TestFollowUpRefusesSources(t *testing.T) {
	handler := noteSourcesHandler(t, "a.pdf")
	manager := handler.manager.(*restjobs.LocalManager)
	_, threadID := completeThreadJob(t, manager, "sources-first", "", "plan", nil)
	if response := postFollowup(handler, threadID, `{"repository":"plan","task":"more","sources":["a.pdf"]}`, "sources-more"); response.Code != http.StatusBadRequest {
		t.Fatalf("follow-up with sources: status = %d body = %s", response.Code, response.Body.String())
	}
}

func TestSourcesListQueuesItsCall(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	response, call := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/sources", "", notebookResultDTO{OK: true, Message: "Listed.", Data: json.RawMessage(`{"sources":[{"file":"paper.pdf","size":12}],"truncated":false,"skipped":[]}`)})
	if call.Kind != "list_sources" || call.Notebook != "plan" || response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"file":"paper.pdf"`) || !strings.Contains(response.Body.String(), `"folder":"projects/plan/sources"`) {
		t.Fatalf("call = %+v status = %d body = %s", call, response.Code, response.Body.String())
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		if refused := operatorRequest(handler, method, "/v1/folder/notebooks/plan/sources", "{}"); refused.Code != http.StatusNotFound {
			t.Fatalf("%s sources status = %d, want 404", method, refused.Code)
		}
	}
}

func TestReviewNamesTheSourcesTheHandOffGave(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	job, _, err := handler.manager.AdmitAs("review-sources", "alice", restjobs.Request{Repository: "plan", Task: "Summarise", Sources: []string{"paper.pdf"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := handler.manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	response, _ := historyAnswer(t, handler, http.MethodGet, "/v1/folder/notebooks/plan/results/"+job.ID, "", notebookResultDTO{OK: true, Message: "Reviewed.", Data: json.RawMessage(`{"kept":false,"pages":[],"truncated":false}`)})
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"sources":["paper.pdf"]`) {
		t.Fatalf("review status = %d body = %s", response.Code, response.Body.String())
	}
}

// sourcesClaim admits a hand-off with sources and claims it as a folder Worker that sends the given notebook_sources flag.
func sourcesClaim(t *testing.T, notebookSources bool) (*httptest.ResponseRecorder, *followupClaimStore) {
	t.Helper()
	handler := sourcesTestHandler(t)
	manager := handler.manager.(*restjobs.LocalManager)
	if _, _, err := manager.AdmitThreadAs("claim-sources", "admin", restjobs.Request{Repository: "plan", Task: "Summarise", Sources: []string{"paper.pdf"}}); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	claim.Attempt.WorkerID, claim.Attempt.BootID = "worker-one", "boot-one"
	claim.Attempt.Generation, claim.Attempt.OwnerToken = 1, strings.Repeat("a", 64)
	store := &followupClaimStore{claim: claim}
	handler.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}
	handler.config.RepositoryAliases = map[string]struct{}{"widget": {}}
	handler.config.MaxTaskBytes = 4096
	flag := ""
	if notebookSources {
		flag = `,"notebook_sources":true`
	}
	body := `{"claim_id":"claim-sources","worker_id":"worker-one","boot_id":"boot-one","repositories":["widget"],"thread_sessions":true,"execution_ready":true,"folder_projects":true` + flag + `}`
	req := httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.remoteClaim(response, req, store)
	return response, store
}

// The claim JSON a Worker that takes sources reads carries the sources of a hand-off.
func TestSourcesAppearInTheClaimJSON(t *testing.T) {
	response, store := sourcesClaim(t, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"sources":["paper.pdf"]`) || store.finishCalls != 0 {
		t.Fatalf("claim status = %d body = %s finishes = %d", response.Code, response.Body.String(), store.finishCalls)
	}
}

// A Worker that does not say it takes sources never gets a hand-off with sources: the job fails at the claim.
func TestAClaimFromAWorkerWithoutSourcesFailsTheHandOff(t *testing.T) {
	response, store := sourcesClaim(t, false)
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Fatalf("claim status = %d body = %s, want 204 with no job", response.Code, response.Body.String())
	}
	if store.finishCalls != 1 || store.finishStatus != restjobs.StatusFailed || !validRemoteEvidence(store.finishEvidence) {
		t.Fatalf("finish calls = %d status = %s evidence = %+v, want one failed finish", store.finishCalls, store.finishStatus, store.finishEvidence)
	}
}

func TestHandOffWithSourcesNeedsAWorkerThatTakesThem(t *testing.T) {
	handler, _ := sourcesTestHandlerAt(t, false)
	response := postHandOff(handler, `{"repository":"plan","task":"x","sources":["a.pdf"]}`, "old-worker")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Factory's helper for this notebook is too old to give the agent sources.") {
		t.Fatalf("old Worker: status = %d body = %s", response.Code, response.Body.String())
	}
	if plain := postHandOff(handler, `{"repository":"plan","task":"x"}`, "old-worker-plain"); plain.Code != http.StatusAccepted {
		t.Fatalf("a hand-off without sources on an old Worker: status = %d body = %s", plain.Code, plain.Body.String())
	}
}

func TestHandOffWithSourcesOnAStaleReportSaysTheNotebookIsUnreachable(t *testing.T) {
	handler, clock := sourcesTestHandlerAt(t, true)
	*clock = clock.Add(folderReportTTL + time.Second)
	// Admission refuses a repository the stale report no longer lists before it reads the sources, so this
	// is the report going stale between those two reads.
	message := handler.notebookSourcesError(t.Context(), restjobs.Request{Repository: "plan", Task: "x", Sources: []string{"a.pdf"}})
	if !strings.Contains(message, "can't be reached right now") {
		t.Fatalf("stale report message = %q", message)
	}
}

const testUpload = "0123456789abcdef0123456789abcdef"

func uploadBody(file string, offset int, data []byte, done bool) string {
	body, _ := json.Marshal(map[string]any{"upload": testUpload, "file": file, "offset": offset, "data": base64.StdEncoding.EncodeToString(data), "done": done})
	return string(body)
}

func TestAddSourcePassesEachPieceToTheWorker(t *testing.T) {
	handler := sourcesTestHandler(t)
	piece := []byte("%PDF-1.7\n" + strings.Repeat("x", 100))
	response, call := historyAnswer(t, handler, http.MethodPost, "/v1/folder/notebooks/plan/sources", uploadBody("Survey 2026.pdf", 0, piece, true), notebookResultDTO{OK: true, Message: "Added.", Data: json.RawMessage(`{"file":"Survey 2026.pdf","size":110,"done":true}`)})
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"size":110`) {
		t.Fatalf("status = %d body = %s", response.Code, response.Body.String())
	}
	var args struct {
		Upload string `json:"upload"`
		File   string `json:"file"`
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
		Done   bool   `json:"done"`
	}
	if err := json.Unmarshal(call.Args, &args); err != nil || call.Kind != "add_source" || call.Notebook != "plan" || args.Upload != testUpload || args.File != "Survey 2026.pdf" || string(args.Data) != string(piece) || !args.Done {
		t.Fatalf("call = %+v args = %+v err = %v", call, args, err)
	}

	aborted, call := historyAnswer(t, handler, http.MethodPost, "/v1/folder/notebooks/plan/sources", `{"upload":"`+testUpload+`","abort":true}`, notebookResultDTO{OK: true, Message: "Stopped.", Data: json.RawMessage(`{"aborted":true}`)})
	if aborted.Code != http.StatusOK || call.Kind != "abort_source" || string(call.Args) != `{"upload":"`+testUpload+`"}` {
		t.Fatalf("abort status = %d call = %+v", aborted.Code, call)
	}
}

// A Word file passes the Controller's checks and reaches the Worker, which reads its text.
func TestAddSourcePassesAWordFileToTheWorker(t *testing.T) {
	handler := sourcesTestHandler(t)
	piece := []byte("PK\x03\x04" + strings.Repeat("x", 100))
	response, call := historyAnswer(t, handler, http.MethodPost, "/v1/folder/notebooks/plan/sources", uploadBody("Budget 2026.docx", 0, piece, true), notebookResultDTO{OK: true, Message: "Added.", Data: json.RawMessage(`{"file":"Budget 2026.docx","size":104,"done":true}`)})
	if response.Code != http.StatusOK || call.Kind != "add_source" || !strings.Contains(string(call.Args), `"file":"Budget 2026.docx"`) {
		t.Fatalf("status = %d body = %s call = %+v", response.Code, response.Body.String(), call)
	}
}

func TestAddSourceRefusesBadPiecesBeforeTheWorker(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	cases := []struct {
		name, body string
		status     int
		message    string
	}{
		{"wrong type", uploadBody("notes.doc", 0, []byte("x"), true), http.StatusBadRequest, "This kind of file can't be added. Use PDF, Word (.docx), text, Markdown or CSV."},
		{"bad name", uploadBody("-draft.pdf", 0, []byte("%PDF-"), true), http.StatusBadRequest, "Rename the file, then add it again."},
		{"traversal", uploadBody("../paper.pdf", 0, []byte("%PDF-"), true), http.StatusBadRequest, "Rename the file"},
		{"too large", uploadBody("big.pdf", projectsfolder.MaxSourceBytes, []byte("x"), true), http.StatusRequestEntityTooLarge, projectsfolder.ErrSourceUploadTooLarge.Error()},
		{"big piece", uploadBody("a.pdf", 0, make([]byte, projectsfolder.MaxSourceChunkBytes+1), false), http.StatusBadRequest, ""},
		{"negative offset", uploadBody("a.pdf", -1, []byte("x"), true), http.StatusBadRequest, ""},
		{"bad upload id", `{"upload":"../x","file":"a.pdf","offset":0,"data":"eA==","done":true}`, http.StatusBadRequest, ""},
		{"unknown field", `{"upload":"` + testUpload + `","file":"a.pdf","offset":0,"data":"eA==","done":true,"path":"/etc"}`, http.StatusBadRequest, ""},
		{"abort with data", `{"upload":"` + testUpload + `","abort":true,"data":"eA=="}`, http.StatusBadRequest, ""},
	}
	for _, tc := range cases {
		response := operatorRequest(handler, http.MethodPost, "/v1/folder/notebooks/plan/sources", tc.body)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.message) {
			t.Errorf("%s: status = %d body = %s, want %d with %q", tc.name, response.Code, response.Body.String(), tc.status, tc.message)
		}
	}
	if pending := notebookWorkerSync(handler); len(pending.Ops) != 0 {
		t.Fatalf("a refused piece reached the Worker: %+v", pending.Ops)
	}
}

func TestAddSourceAnswersTheWorkersRefusalsPlainly(t *testing.T) {
	handler := sourcesTestHandler(t)
	cases := []struct {
		result notebookResultDTO
		status int
		code   string
	}{
		{notebookResultDTO{Code: "source_exists", Message: (&projectsfolder.SourceExistsError{File: "a.pdf"}).Error()}, http.StatusConflict, "source_exists"},
		{notebookResultDTO{Code: "unsupported", Message: projectsfolder.ErrSourceKindMismatch.Error()}, http.StatusUnprocessableEntity, "unsupported"},
		{notebookResultDTO{Code: "source_too_large", Message: projectsfolder.ErrSourceUploadTooLarge.Error()}, http.StatusRequestEntityTooLarge, "source_too_large"},
		{notebookResultDTO{Code: "upload_lost", Message: projectsfolder.ErrSourceUploadLost.Error()}, http.StatusConflict, "upload_lost"},
		{notebookResultDTO{Code: "uploads_busy", Message: projectsfolder.ErrSourceUploadsBusy.Error()}, http.StatusConflict, "notebook_busy"},
		// A Worker from before added files does not know the call, and the person is told to update it.
		{notebookResultDTO{Code: "invalid", Message: notebookKindUnknownMessage}, http.StatusBadRequest, "worker_outdated"},
	}
	for _, tc := range cases {
		response, _ := historyAnswer(t, handler, http.MethodPost, "/v1/folder/notebooks/plan/sources", uploadBody("a.pdf", 0, []byte("%PDF-1.7"), true), tc.result)
		var answer struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || response.Code != tc.status || answer.Error.Code != tc.code || answer.Error.Message == "" {
			t.Errorf("%s: status = %d body = %s", tc.result.Code, response.Code, response.Body.String())
		}
		if tc.code == "worker_outdated" && !strings.Contains(answer.Error.Message, "Update") {
			t.Errorf("outdated message = %q", answer.Error.Message)
		}
	}
}

// Pieces of files are large, so one sync hands the Worker no more than its answer limit can hold:
// a second large call waits for the next sync instead of making the answer too large to read.
func TestNotebookSyncHandsLargeCallsOneAtATime(t *testing.T) {
	handler := sourcesTestHandler(t)
	notebookWorkerSync(handler)
	large := json.RawMessage(`{"data":"` + strings.Repeat("A", notebookDeliverBytes/2+1) + `"}`)
	for range 2 {
		if _, err := handler.notebooks.enqueue("add_source", "plan", large); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := handler.notebooks.enqueue("list_pages", "plan", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{1, 2, 0} {
		if got := len(notebookWorkerSync(handler).Ops); got != want {
			t.Fatalf("sync %d delivered %d calls, want %d", i, got, want)
		}
	}
}

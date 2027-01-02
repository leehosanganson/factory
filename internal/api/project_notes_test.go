package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

type projectNotesStore interface {
	restjobs.Manager
	restjobs.ProjectAccessStore
	restjobs.ProjectGroupStore
}

// unreadGroups is a store that cannot answer which projects there are.
type unreadGroups struct{ projectNotesStore }

func (unreadGroups) StoredProjectGroups(context.Context) (restjobs.ProjectAccessState, []restjobs.ProjectGroup, error) {
	return restjobs.ProjectAccessState{AllOpen: true}, nil, errors.New("the database is away")
}

func TestSQLiteProjectNotesInTheClaim(t *testing.T) {
	store, handler := newSQLiteWebhookHandler(t, 4096, 2048)
	// Only PostgreSQL hands jobs to remote Workers, so here the job is made up and SQLite only knows the project.
	runProjectNotesInTheClaim(t, store, handler, func(id, alias string) {
		claim := restjobs.AttemptClaim{
			Job:     restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: alias, Task: "Do it"}},
			Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-one", BootID: "boot-one"},
		}
		handler.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: &followupClaimStore{claim: claim}}
	})
}

func TestPostgresProjectNotesInTheClaim(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	store.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	runProjectNotesInTheClaim(t, store, handler, func(id, alias string) {
		if _, _, err := store.AdmitSessionThreadAs(id, "admin", restjobs.Request{Repository: alias, Task: "Do it"}); err != nil {
			t.Fatal(err)
		}
	})
}

// The project holds a code folder, the server's own repository, and four notebooks. The Worker does not hold "away".
func runProjectNotesInTheClaim(t *testing.T, store projectNotesStore, handler *Handler, admitJob func(id, alias string)) {
	ctx := t.Context()
	notebook := func(name, title string) FolderProject {
		return FolderProject{Name: name, Title: title, State: "ready", Kind: "notebook", Versioned: true}
	}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "site", State: "ready", Versioned: true}, notebook("plan", "Our plan"), notebook("ideas", "Ideas"), notebook("secret", "Secret"), notebook("elsewhere", "Another project"),
	}})
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-two", BootID: "boot-two", Projects: []FolderProject{notebook("away", "Away")}})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var project string
	place := func(aliases ...string) func(context.Context, *restjobs.ProjectGroupTx) error {
		return func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
			for _, alias := range aliases {
				if err := tx.PlaceFolder(ctx, alias, project, false); err != nil {
					return err
				}
			}
			return nil
		}
	}
	check(store.ChangeProjectGroups(ctx, "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) (err error) {
		project, err = tx.Create(ctx, "Home", "")
		return err
	}))
	limit := func(alias string, members ...string) {
		t.Helper()
		state, err := store.ProjectAccess(ctx)
		check(err)
		_, err = store.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: alias, Limited: true, Members: members, Revision: state.Projects[alias].Revision, KnownAliases: []string{"widget", "site", "plan", "ideas", "secret", "away", "elsewhere"}, ChangedBy: "admin"})
		check(err)
	}
	claims := 0
	// ask claims as a Worker that says flags, until the job is finished. It returns the answer's status and notes.
	ask := func(claimID, flags string) (int, any, string) {
		t.Helper()
		body := `{"claim_id":"` + claimID + `","worker_id":"worker-one","boot_id":"boot-one","repositories":["widget"],"thread_sessions":true,"execution_ready":true` + flags + `}`
		response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
		var answer map[string]any
		check(json.Unmarshal(response.Body.Bytes(), &answer))
		if attempt, ok := answer["attempt"].(map[string]any); ok {
			job := answer["job"].(map[string]any)["request"].(map[string]any)["repository"].(string)
			handle := restjobs.AttemptHandle{JobID: attempt["job_id"].(string), Generation: 1, OwnerToken: attempt["owner_token"].(string), WorkerID: "worker-one", BootID: "boot-one"}
			check(handler.config.RemoteWorkerAPI.Store.FinishRemoteAttempt(handle, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureStart, Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}))
			return response.Code, answer["project_notes"], job
		}
		return response.Code, answer["project_notes"], ""
	}
	admit := func(alias string) string {
		t.Helper()
		claims++
		id := "claim-" + alias + "-" + strings.Repeat("i", claims)
		admitJob(id, alias)
		return id
	}
	// A limited folder runs only on a sandboxed Worker.
	const takesNotes = `,"folder_projects":true,"project_notes":true,"sandboxed":true`
	want := func(step, alias string, notes ...string) {
		t.Helper()
		var list any
		for _, note := range notes {
			name, title, _ := strings.Cut(note, "=")
			rows, _ := list.([]any)
			list = append(rows, map[string]any{"alias": name, "title": title})
		}
		if code, got, job := ask(admit(alias), takesNotes); code != http.StatusOK || job != alias || !reflect.DeepEqual(got, list) {
			t.Errorf("%s: claim of %q = %d with notes %v, want %v", step, job, code, got, list)
		}
	}

	want("in no project", "site")
	check(store.ChangeProjectGroups(ctx, "admin", place("site", "widget", "plan", "ideas", "secret", "away")))
	want("nothing is limited", "site", "ideas=Ideas", "plan=Our plan", "secret=Secret")
	want("the server's own repository", "widget", "ideas=Ideas", "plan=Our plan", "secret=Secret")
	want("a hand-off gets the other notebooks", "plan", "ideas=Ideas", "secret=Secret")
	limit("secret", "alice")
	want("a limited notebook and open code", "site", "ideas=Ideas", "plan=Our plan")
	limit("site", "alice", "bob")
	want("fewer people may open the notebook", "site", "ideas=Ideas", "plan=Our plan")
	limit("secret", "alice", "bob", "dana")
	want("all of its people may open the notebook", "site", "ideas=Ideas", "plan=Our plan", "secret=Secret")
	if code, got, _ := ask(admit("widget"), `,"folder_projects":true`); code != http.StatusOK || got != nil {
		t.Errorf("a Worker from before notes: %d with %v, want no field it would reject", code, got)
	}
	id := admit("widget")
	handler.manager = unreadGroups{store}
	if code, got, job := ask(id, takesNotes); code != http.StatusServiceUnavailable || got != nil || job != "" {
		t.Errorf("projects cannot be read: %d with job %q and notes %v, want 503 with neither", code, job, got)
	}
	handler.manager = store
	if code, got, job := ask(id, takesNotes); code != http.StatusOK || job != "widget" || len(got.([]any)) != 2 {
		t.Errorf("asked again: %d with job %q and notes %v, want the same job with two", code, job, got)
	}
}

// The memory store has no projects, so a claim is as it was.
func TestTheMemoryStoreGivesNoProjectNotes(t *testing.T) {
	handler := noteSourcesHandler(t)
	if notes, err := handler.projectNotes(t.Context(), "site", "worker-one", []string{"plan"}); err != nil || notes != nil {
		t.Fatalf("%T gives %v, %v", handler.manager, notes, err)
	}
}

// A mentioned agent reads the notes a run of the same person would. A Worker that answers from text alone gets none.
func TestAReplyGetsTheProjectsNotesWithItsProject(t *testing.T) {
	store, handler := newSQLiteWebhookHandler(t, 4096, 2048)
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{
		{Name: "plan", Title: "Our plan", State: "ready", Kind: "notebook", Versioned: true},
	}})
	if err := store.ChangeProjectGroups(t.Context(), "admin", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
		project, err := tx.Create(ctx, "Home", "")
		return errors.Join(err, tx.PlaceFolder(ctx, "widget", project, false), tx.PlaceFolder(ctx, "plan", project, false))
	}); err != nil {
		t.Fatal(err)
	}
	ticket, _, err := store.CreateTicketAs("ticket", "admin", restjobs.Ticket{Repository: "widget", Task: "Do it"})
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]string{"project_replies": `"project_notes":[{"alias":"plan","title":"Our plan"}]`, "reply_jobs": ""} {
		claim := restjobs.AttemptClaim{
			Job: restjobs.Snapshot{ID: remoteTestJobID, CreatedAt: time.Now(), Request: restjobs.Request{Repository: "widget",
				Reply: &restjobs.ReplyRef{ThreadID: ticket.Thread.ID, Agent: "pi", AgentName: "Pi", RequestedBy: "admin"}}},
			Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-one", BootID: "boot-one"},
		}
		handler.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: &followupClaimStore{claim: claim}}
		body := `{"claim_id":"claim-one","worker_id":"worker-one","boot_id":"boot-one","repositories":["widget"],"folder_projects":true,"project_notes":true,"` + kind + `":true}`
		response := remoteRequest(handler, "/v1/worker/claims", body, remoteTestSecret)
		if got := response.Body.String(); response.Code != http.StatusOK || !strings.Contains(got, want) || strings.Contains(got, `"project_notes"`) != (want != "") {
			t.Errorf("%s: claim %d: %s", kind, response.Code, got)
		}
	}
}

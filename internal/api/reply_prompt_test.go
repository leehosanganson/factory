package restapi

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type replyPromptStore interface {
	restjobs.Manager
	restjobs.ThreadStore
	restjobs.ProjectAccessStore
	RecordVerificationEvidence(string, restjobs.VerificationEvidence) error
}

func TestReplyPromptFollowsThePersonWhoAsked(t *testing.T) {
	config := restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8, MaxTaskBytes: 128}
	t.Run("memory", func(t *testing.T) { checkReplyPromptAccess(t, newTestManager(t, config)) })
	t.Run("SQLite", func(t *testing.T) {
		store, err := restjobs.OpenSQLiteStore(filepath.Join(webhookPrivateDir(t), "reply.db"), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		checkReplyPromptAccess(t, store)
	})
}

func TestPostgresReplyPromptFollowsThePersonWhoAsked(t *testing.T) {
	checkReplyPromptAccess(t, newPostgresAPIStore(t, 1, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8, MaxTaskBytes: 128}))
}

func checkReplyPromptAccess(t *testing.T, store replyPromptStore) {
	h := newPrincipalTestHandler(t, store,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true}, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "carol", Role: "submitter", Enabled: true})
	h.config.People = []Person{{ID: "admin", Role: "operator", Enabled: true}, {ID: "alice", Role: "submitter", Enabled: true}, {ID: "bob", Role: "submitter", Enabled: true}, {ID: "carol", Role: "submitter", Enabled: true}}
	ticket, _, err := store.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "widget", Task: "Title\nThe <details>", Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	prompt := func(person string) (string, error) {
		text, _, err := h.replyPrompt(t.Context(), restjobs.Request{Repository: "widget", Task: "\nend", Reply: &restjobs.ReplyRef{ThreadID: ticket.Thread.ID, Agent: "pi", AgentName: "Pi", RequestedBy: person}}, false, false)
		return text, err
	}
	check := func(want string) {
		t.Helper()
		for person, text := range map[string]bool{"alice": true, "bob": true, "admin": true, "carol": false} {
			got, err := prompt(person)
			if err != nil {
				t.Fatalf("%s: %v", person, err)
			}
			if !strings.Contains(got, "Ticket title: Title\n") || !strings.HasSuffix(got, "\nend") || !strings.Contains(got, want) {
				t.Errorf("%s got %s", person, got)
			}
			if strings.Contains(got, "<ticket>Title\nThe &lt;details&gt;</ticket>") != text || strings.Contains(got, "details") != text || strings.Contains(got, "sees only the title") == text {
				t.Errorf("%s reads the text: %v, got %s", person, text, got)
			}
		}
	}
	check("You are Pi,")

	thread, job, _, err := store.AdmitThreadJobAs(ticket.Thread.ID, "run", "alice", restjobs.Request{Repository: "widget", Task: "Title\nThe <details>"})
	if err != nil || len(thread.Jobs) != 1 {
		t.Fatalf("run %+v: %v", thread, err)
	}
	earlier := func(want string) {
		t.Helper()
		request := restjobs.Request{Repository: "widget", Reply: &restjobs.ReplyRef{ThreadID: ticket.Thread.ID, Agent: "pi", AgentName: "Pi", RequestedBy: "carol"}}
		got, work, err := h.replyPrompt(t.Context(), request, true, false)
		if err != nil || work != want || !strings.Contains(got, "your own copy of the project") || strings.Contains(got, "no tools") {
			t.Fatalf("work of %q, want %q: %v\n%s", work, want, err, got)
		}
		if _, work, err := h.replyPrompt(t.Context(), request, false, false); err != nil || work != "" {
			t.Fatalf("a reply without the project names the work of %q: %v", work, err)
		}
	}
	earlier("") // A run that is not over can change the ticket's files at any time.
	if _, err := store.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordVerificationEvidence(job.ID, restjobs.VerificationEvidence{Reply: "All 3 pages <done>", Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(job.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	earlier(ticket.Thread.ID)
	check("<answer>All 3 pages &lt;done&gt;</answer>")

	_, err = store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: "widget", Limited: true, Members: []string{"alice"}, ChangedBy: "admin"})
	if errors.Is(err, restjobs.ErrProjectAccessUnsupported) {
		return // The memory store has no limited projects.
	} else if err != nil {
		t.Fatal(err)
	}
	for person, want := range map[string]error{"alice": nil, "admin": nil, "bob": restjobs.ErrNotFound, "carol": restjobs.ErrNotFound} {
		if got, err := prompt(person); !errors.Is(err, want) || want != nil && got != "" {
			t.Errorf("%s after the project closed: %q, %v", person, got, err)
		}
	}
}

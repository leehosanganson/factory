package restjobs

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

type noticeStore interface {
	Store
	ThreadStore
	EntryStore
	NotificationStore
}

func TestOpenNoticesMemory(t *testing.T) {
	runOpenNotices(t, testManager(t, Config{QueueCapacity: 32, MaxConcurrentJobs: 1, MaxRecords: 32}))
}

func TestOpenNoticesSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "inbox.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	runOpenNotices(t, store)
}

func TestPostgresOpenNotices(t *testing.T) { runOpenNotices(t, postgresTicketStore(t)) }

// An inbox leaves out what is about a closed ticket before it cuts a page, and keeps it stored.
func runOpenNotices(t *testing.T, store noticeStore) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var visible, everything []string
	give := func(key, repository string) {
		t.Helper()
		ticket, _, err := store.CreateTicketAs(key, "alice", Ticket{Repository: repository, Task: key, Owner: "bob"})
		check(err)
		everything = append(everything, ticket.Thread.ID)
		if repository != "secret" {
			visible = append(visible, ticket.Thread.ID)
		}
	}
	give("oldest", "secret")
	for _, key := range []string{"one", "two", "three"} {
		give(key, "widget")
		give(key+"-secret", "secret")
		give(key+"-secret-too", "secret")
	}
	mixed, _, err := store.AdmitThreadAs("mixed", "alice", Request{Repository: "widget", Task: "mixed"})
	check(err)
	_, _, _, err = store.AdmitThreadJobAs(mixed.Thread.ID, "follow", "alice", Request{Repository: "secret", Task: "follow"})
	check(err)
	_, err = store.AssignThreadOwnerAs(mixed.Thread.ID, "alice", false, "bob")
	check(err)
	everything = append(everything, mixed.Thread.ID)
	slices.Reverse(visible)
	slices.Reverse(everything)

	access := ProjectAccessState{Projects: map[string]ProjectAccess{"widget": {}, "secret": {Limited: true, Members: []string{"alice"}}}}
	list := func(open OpenProjects) (ids []string, pages int) {
		t.Helper()
		before := int64(0)
		for more := true; more; pages++ {
			page, err := store.ListNotificationsForPrincipal(t.Context(), "bob", open, before, 2)
			check(err)
			if len(page.Notifications) == 0 || page.HasMore && len(page.Notifications) != 2 || page.HasMore != (page.NextCursor != 0) {
				t.Errorf("page = %+v, want a full one while more follows", page)
			}
			for _, notice := range page.Notifications {
				ids = append(ids, notice.ThreadID)
			}
			before, more = page.NextCursor, page.HasMore
		}
		return ids, pages
	}
	if got, pages := list(access.OpenTo("bob")); !slices.Equal(got, visible) || pages != 2 {
		t.Errorf("notices = %v in %d pages, want %v in 2", got, pages, visible)
	}
	if page, err := store.ListNotificationsForPrincipal(t.Context(), "bob", OpenProjects{}, 0, 10); err != nil || len(page.Notifications) != 0 || page.HasMore || page.NextCursor != 0 {
		t.Errorf("no open project lists %+v, %v", page, err)
	}
	if got, _ := list(access.OpenTo("alice")); !slices.Equal(got, everything) {
		t.Errorf("open again = %v, want %v", got, everything)
	}
	if got, _ := list(OpenProjects{All: true}); !slices.Equal(got, everything) {
		t.Errorf("nothing limited = %v, want %v", got, everything)
	}
}

type noticeAccessStore interface {
	noticeStore
	ProjectAccessStore
	ScheduleStore
	ClaimNextAttempt() (AttemptClaim, error)
	FinishAttempt(AttemptHandle, Status) error
	SetProjectAdmin(func(string) bool)
	SetScheduleDirectory(ScheduleDirectory)
}

func eachNoticeAccessStore(t *testing.T, run func(t *testing.T, store noticeAccessStore, db *sql.DB)) {
	t.Run("SQLite", func(t *testing.T) {
		store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "notices.db"), testConfig())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		run(t, store, store.db)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		store := postgresTicketStore(t)
		run(t, store, store.db)
	})
}

// Each step is one thing that tells people about work in the project "secret".
var noticeSteps = []struct {
	name   string
	status ThreadStatus
	told   []string // With nothing limited.
	run    func(t *testing.T, store noticeAccessStore) (act func() error)
}{
	{"a comment", NotificationComment, []string{"bob", "carol", "root"}, func(t *testing.T, store noticeAccessStore) func() error {
		ticket := noticeTicket(t, store, "alice", "bob")
		return func() error {
			_, err := store.AddComment(t.Context(), Comment{ThreadID: ticket, Key: "comment", Author: "alice", Body: "@carol @root", Directory: MentionDirectory{
				{Mention: Mention{"person", "carol", "Carol"}}, {Mention: Mention{"person", "root", "Root"}},
			}})
			return err
		}
	}},
	{"an agent's reply", NotificationComment, []string{"bob"}, func(t *testing.T, store noticeAccessStore) func() error {
		ticket := noticeTicket(t, store, "bob", "")
		_, err := store.AddComment(t.Context(), Comment{ThreadID: ticket, Key: "ask", Author: "bob", Body: "@codex",
			Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: "codex"}}}, Reply: &ReplyPolicy{Repository: "secret", ReadyAgents: []string{"codex"}}})
		noticeCheck(t, err)
		reply, err := store.ClaimNextAttempt()
		if pg, ok := store.(*PostgresStore); ok {
			// Only an agent-aware Worker claims a reply there.
			reply, err = pg.ClaimRemoteAttemptWithHarness(t.Context(), "reply", "worker", "boot", []string{"secret"}, false, []string{"codex"}, []HarnessSelection{{Agent: "codex", Revision: 1, Provider: "local", Model: "test"}})
		}
		noticeCheck(t, err)
		return func() error { return store.FinishAttempt(reply.Attempt, StatusSucceeded) }
	}},
	{"a finished run", ThreadStatusDone, []string{"alice", "bob"}, func(t *testing.T, store noticeAccessStore) func() error {
		job := noticeRun(t, store)
		return func() error { return store.Finish(job, StatusSucceeded) }
	}},
	{"a question", ThreadStatusNeedsAnswer, []string{"alice", "bob"}, func(t *testing.T, store noticeAccessStore) func() error {
		job := noticeRun(t, store)
		noticeCheck(t, store.RecordVerificationEvidence(job, VerificationEvidence{Limitations: []string{LimitationAgentNotVerdict}, AwaitingAnswer: &AwaitingAnswer{Question: "Which?"}}))
		return func() error { return store.Finish(job, StatusSucceeded) }
	}},
	{"an assignment", NotificationAssigned, []string{"bob"}, func(t *testing.T, store noticeAccessStore) func() error {
		ticket := noticeTicket(t, store, "alice", "")
		return func() error {
			_, err := store.AssignThreadOwnerAs(ticket, "alice", false, "bob")
			return err
		}
	}},
	{"a new ticket", NotificationAssigned, []string{"bob"}, func(t *testing.T, store noticeAccessStore) func() error {
		return func() error {
			_, _, err := store.CreateTicketAs("new", "alice", Ticket{Repository: "secret", Task: "new", Owner: "bob"})
			return err
		}
	}},
	{"a scheduled ticket", NotificationAssigned, []string{"bob"}, func(t *testing.T, store noticeAccessStore) func() error {
		store.SetScheduleDirectory(bobDirectory(false))
		schedule, _, err := store.CreateSchedule("alice", "schedule", ScheduleInput{Cron: "* * * * *", Repository: "secret", Task: "new", Assignee: &ScheduleAssignee{Kind: "person", Owner: "bob"}})
		noticeCheck(t, err)
		return func() error {
			_, err := store.RunScheduleNow(schedule.ID, "alice", false)
			return err
		}
	}},
}

func noticeCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func noticeTicket(t *testing.T, store noticeAccessStore, submitter, owner string) string {
	t.Helper()
	ticket, _, err := store.CreateTicketAs("ticket", submitter, Ticket{Repository: "secret", Task: "ticket"})
	noticeCheck(t, err)
	if owner != "" {
		_, err = store.AssignThreadOwnerAs(ticket.Thread.ID, submitter, false, owner)
		noticeCheck(t, err)
	}
	return ticket.Thread.ID
}

// noticeRun is a running first run whose Thread alice created and bob is assigned.
func noticeRun(t *testing.T, store noticeAccessStore) string {
	t.Helper()
	thread, _, err := store.AdmitThreadAs("run", "alice", Request{Repository: "secret", Task: "run"})
	noticeCheck(t, err)
	_, err = store.AssignThreadOwnerAs(thread.Thread.ID, "alice", false, "bob")
	noticeCheck(t, err)
	_, err = store.ClaimNext()
	noticeCheck(t, err)
	return thread.Jobs[0].ID
}

// noticed lists who has a stored notice of one kind, hidden ones included.
func noticed(t *testing.T, store NotificationStore, status ThreadStatus) []string {
	t.Helper()
	people := []string{}
	for _, person := range []string{"alice", "bob", "carol", "root"} {
		page, err := store.ListNotificationsForPrincipal(t.Context(), person, OpenProjects{All: true}, 0, 50)
		noticeCheck(t, err)
		if slices.ContainsFunc(page.Notifications, func(n ThreadNotification) bool { return n.Status == status }) {
			people = append(people, person)
		}
	}
	return people
}

// Only people who may open the project when something happens are told about it. Without the access nobody is told and
// nothing happens, so trying again later tells them.
func TestPostgresAndSQLiteNoticesFollowProjectAccess(t *testing.T) {
	limited := func(members ...string) ProjectAccessChange {
		return ProjectAccessChange{Alias: "secret", Limited: true, Members: members, KnownAliases: []string{"widget"}}
	}
	for _, step := range noticeSteps {
		members := slices.DeleteFunc(slices.Clone(step.told), func(id string) bool { return id == "bob" || id == "carol" })
		for _, mode := range []struct {
			name   string
			change *ProjectAccessChange
			admin  bool
			told   []string
		}{
			{"nothing limited", nil, true, step.told},
			{"former and never members", ptr(limited("alice")), true, members},
			{"members", ptr(limited("alice", "bob", "carol")), true, step.told},
			// A separate Worker process cannot tell who the admin is, so it leaves the decision to the reader.
			{"admin unknown", ptr(limited("alice")), false, step.told},
		} {
			t.Run(step.name+"/"+mode.name, func(t *testing.T) {
				eachNoticeAccessStore(t, func(t *testing.T, store noticeAccessStore, db *sql.DB) {
					if mode.admin {
						store.SetProjectAdmin(func(id string) bool { return id == "root" })
					}
					act := step.run(t, store)
					if step.status == NotificationAssigned {
						if got := noticed(t, store, step.status); len(got) != 0 {
							t.Fatalf("told %v before", got)
						}
					}
					if mode.change != nil {
						setAccess(t, store, *mode.change)
					}
					_, err := db.Exec(`ALTER TABLE factory_project_members RENAME TO hidden_members`)
					noticeCheck(t, err)
					if err := act(); err == nil {
						t.Error("it went ahead without knowing who may open the project")
					}
					if got := noticed(t, store, step.status); len(got) != 0 {
						t.Errorf("told %v without the project access", got)
					}
					_, err = db.Exec(`ALTER TABLE hidden_members RENAME TO factory_project_members`)
					noticeCheck(t, err)
					noticeCheck(t, act())
					if got := noticed(t, store, step.status); !slices.Equal(got, mode.told) {
						t.Errorf("told %v, want %v", got, mode.told)
					}
				})
			})
		}
	}
}

func ptr[T any](value T) *T { return &value }

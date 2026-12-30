package restjobs

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// An issue starts work only while the person it is for may open the project. It is left alone until then.
func TestPostgresIssueNeedsAccessOfItsOwner(t *testing.T) {
	ctx := context.Background()
	pair := func(kind IntakeOwnerKind) IntakeOwner {
		return IntakeOwner{SourceRepository: "acme/issues", TriggerLabel: "Ready", Kind: kind, Generation: 1}
	}
	digest, number := strings.Repeat("a", 64), 7
	issue := Request{Repository: "secret", Task: "fix", Issue: &number, IssueProvenance: &IssueProvenance{
		Tracker: "github", SourceRepository: "acme/issues", IssueNumber: number, Version: digest, URL: "https://github.com/acme/issues/issues/7", Title: "Fix",
	}}
	poll := func(person string) func(*PostgresStore, string) (ThreadSnapshot, bool, error) {
		return func(store *PostgresStore, key string) (ThreadSnapshot, bool, error) {
			return store.AdmitIssuePollerThread(ctx, key, person, issue, "Ready", pair(IntakeOwnerPoller))
		}
	}
	everyone := func(string) bool { return true }
	for _, way := range []struct {
		name  string
		kind  IntakeOwnerKind
		admit func(*PostgresStore, string) (ThreadSnapshot, bool, error)
	}{
		{"webhook", IntakeOwnerWebhook, func(store *PostgresStore, key string) (ThreadSnapshot, bool, error) {
			return store.AdmitGitHubIssueWebhook(ctx, key, digest, "bob", Request{Repository: "secret", Task: "fix"}, pair(IntakeOwnerWebhook))
		}},
		{"the server's poller", IntakeOwnerPoller, poll("bob")},
		{"a poller of its own", IntakeOwnerPoller, poll("github-issue-poller")},
	} {
		for _, test := range []struct {
			name    string
			people  ProjectPeople
			members []string // Nil limits nothing.
			bob     bool     // Whether bob may open the project.
		}{
			{"nothing limited", accounts(), nil, true},
			{"never a member", rootAdmin, []string{"alice"}, false},
			{"a member", rootAdmin, []string{"bob"}, true},
			{"a member without an account", accounts("alice"), []string{"bob"}, false},
			{"the admin", ProjectPeople{IsAdmin: func(id string) bool { return id == "bob" }, IsEnabled: everyone}, []string{"alice"}, true},
			{"a former admin", rootAdmin, []string{}, false},
		} {
			t.Run(way.name+"/"+test.name, func(t *testing.T) {
				store := postgresTicketStore(t)
				alone := way.name == "a poller of its own"
				if !alone {
					store.SetProjectPeople(test.people)
				}
				_, err := store.RegisterIntakeOwner(ctx, "acme/issues", "Ready", way.kind)
				noticeCheck(t, err)
				_, err = store.SaveIntakeSource(ctx, "acme/issues", "Ready", "bob", true)
				noticeCheck(t, err)
				limit := func(revision int64, members ...string) {
					setAccess(t, store, ProjectAccessChange{Alias: "secret", Limited: true, Members: members, Revision: revision})
				}
				if test.members != nil {
					limit(0, test.members...)
				}

				unread(t, store.db, func() error {
					_, _, err := way.admit(store, "one")
					if errors.Is(err, ErrIntakeOwnerNoAccess) {
						t.Error("a failed read was taken for no access")
					}
					return err
				})
				_, _, err = way.admit(store, "one")
				if may := test.members == nil || test.bob && !alone; may != (err == nil) || !may && !errors.Is(err, ErrIntakeOwnerNoAccess) {
					t.Fatalf("admission = %v, want allowed %t", err, may)
				} else if !may {
					var made int
					noticeCheck(t, store.db.QueryRow(`SELECT (SELECT COUNT(*) FROM factory_jobs)+(SELECT COUNT(*) FROM factory_threads)+(SELECT COUNT(*) FROM factory_job_issue_provenance)+(SELECT COUNT(*) FROM factory_issue_poller_outcomes)+(SELECT COUNT(*) FROM factory_github_issue_webhook_deliveries)`).Scan(&made))
					if made != 0 {
						t.Errorf("a refused issue left %d rows", made)
					}
					// The same issue starts work once the project is open to its owner.
					_, err := store.SetProjectAccess(ctx, ProjectAccessChange{Alias: "secret", Revision: 1, ChangedBy: "root"})
					noticeCheck(t, err)
					_, replayed, err := way.admit(store, "one")
					if err != nil || replayed {
						t.Fatalf("admission after access = %t, %v", replayed, err)
					}
				}

				// GitHub may deliver again what was admitted before.
				access, err := store.ProjectAccess(ctx)
				noticeCheck(t, err)
				limit(access.Projects["secret"].Revision, "carol")
				_, replayed, err := way.admit(store, "one")
				if test.people.IsAdmin("bob") && !alone {
					if err != nil || !replayed {
						t.Errorf("admin replay = %t, %v", replayed, err)
					}
				} else if replayed || !errors.Is(err, ErrIntakeOwnerNoAccess) {
					t.Errorf("replay after losing access = %t, %v", replayed, err)
				}
			})
		}
	}
}

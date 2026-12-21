package restjobs

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestCommentNotificationsMemory(t *testing.T) {
	checkCommentNotifications(t, testManager(t, testConfig()))
}
func TestPostgresCommentNotifications(t *testing.T) {
	checkCommentNotifications(t, postgresTicketStore(t))
}
func TestCommentNotificationsSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "comments.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	checkCommentNotifications(t, store)
}

func checkCommentNotifications(t *testing.T, s interface {
	ThreadStore
	EntryStore
	NotificationStore
}) {
	ctx := context.Background()
	ticket, _, err := s.CreateTicketAs("ticket", "alice", Ticket{Task: "Private", Repository: "widget"})
	if err != nil {
		t.Fatal(err)
	}
	id := ticket.Thread.ID
	assign := func(owner string) {
		t.Helper()
		if _, err := s.AssignThreadOwnerAs(id, "alice", false, owner); err != nil {
			t.Fatal(err)
		}
	}
	add := func(author, key string) {
		t.Helper()
		if _, err := s.AddComment(ctx, Comment{ThreadID: id, Author: author, Key: key, Body: "private comment"}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(owner string, count int) ThreadNotification {
		t.Helper()
		page, err := s.ListNotificationsForPrincipal(ctx, owner, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if count == 0 && len(page.Notifications) == 0 {
			return ThreadNotification{}
		}
		if len(page.Notifications) != 1 || page.Notifications[0].Status != "comment" || page.Notifications[0].ThreadID != id || page.Notifications[0].Count != count {
			t.Fatalf("%s: want count %d, got %+v", owner, count, page)
		}
		return page.Notifications[0]
	}
	add("bob", "first")
	first := check("alice", 1)
	check("bob", 0)
	assign("alice")
	add("bob", "second")
	add("bob", "second")
	second := check("alice", 2)
	if second.ID <= first.ID || second.CreatedAt.Before(first.CreatedAt) || second.PendingAfter(first.ID) || !second.PendingAfter(0) {
		t.Fatalf("group cursors: %+v then %+v", first, second)
	}
	assign("bob")
	add("carol", "third")
	check("alice", 3)
	check("bob", 1)
	check("carol", 0)
	add("alice", "fourth")
	check("alice", 3)
	check("bob", 2)
	add("bob", "fifth")
	check("alice", 4)
	check("bob", 2)

	// Age the stored notice rather than waiting five minutes.
	switch store := s.(type) {
	case *LocalManager:
		store.mu.Lock()
		for i := range store.notifications {
			store.notifications[i].CreatedAt = time.Unix(0, 0)
		}
		store.mu.Unlock()
	case *SQLiteStore:
		_, err = store.db.Exec(`UPDATE factory_thread_notifications SET created_at='1970-01-01T00:00:00Z'`)
	case *PostgresStore:
		_, err = store.db.Exec(`UPDATE factory_thread_notifications SET created_at='1970-01-01T00:00:00Z'`)
	}
	if err != nil {
		t.Fatal(err)
	}
	add("bob", "sixth")
	page, err := s.ListNotificationsForPrincipal(ctx, "alice", 0, 10)
	if err != nil || len(page.Notifications) != 2 || page.Notifications[0].Count != 1 || page.Notifications[1].Count != 4 {
		t.Fatalf("expired group: %+v %v", page, err)
	}
}

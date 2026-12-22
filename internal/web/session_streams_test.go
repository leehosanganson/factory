package restweb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// countedSessions counts the reads that reach the database.
type countedSessions struct {
	restjobs.DashboardSessionStore
	reads atomic.Int64
}

func (s *countedSessions) DashboardSession(ctx context.Context, hash string, now time.Time) (restjobs.DashboardSession, error) {
	s.reads.Add(1)
	return s.DashboardSessionStore.DashboardSession(ctx, hash, now)
}

func wantStreamEnd(t *testing.T, why string, stream <-chan struct{}) {
	t.Helper()
	select {
	case <-stream:
	case <-time.After(streamSessionRead + 5*time.Second):
		t.Fatalf("the stream stayed open after %s", why)
	}
}

func TestSQLiteEndedSessionEndsItsStream(t *testing.T) {
	onDurableStores(t, "SQLite", testEndedSessionEndsItsStream)
}
func TestPostgresEndedSessionEndsItsStream(t *testing.T) {
	onDurableStores(t, "Postgres", testEndedSessionEndsItsStream)
}

func testEndedSessionEndsItsStream(t *testing.T, database sessionDatabase) {
	c, _ := accountController(t, database)
	sessions := &countedSessions{DashboardSessionStore: c.store}
	c.KeepSessions(sessions)
	server := httptest.NewServer(c)
	t.Cleanup(server.Close)

	owner := mustSignIn(t, c, "owner", teammateOperatorPassword)
	signedOut := mustSignIn(t, c, "owner", teammateOperatorPassword)
	password := func(s webSession, current, next string) {
		t.Helper()
		if w := s.send(t, c, http.MethodPost, changePasswordPath, `{"current_password":"`+current+`","new_password":"`+next+`"}`); w.Code != http.StatusOK {
			t.Fatalf("change password: %d %s", w.Code, w.Body)
		}
	}
	const sam, dana = "a password that sam chose", "a password that dana chose"
	starting := addTeammate(t, c, owner, "sam")
	password(mustSignIn(t, c, "sam", starting), starting, sam)
	starting = addTeammate(t, c, owner, "dana")
	password(mustSignIn(t, c, "dana", starting), starting, dana)
	removed, laptop, phone := mustSignIn(t, c, "sam", sam), mustSignIn(t, c, "dana", dana), mustSignIn(t, c, "dana", dana)

	ownerStream, signedOutStream := openEvents(t, server, owner), openEvents(t, server, signedOut)
	removedStream, laptopStream, phoneStream := openEvents(t, server, removed), openEvents(t, server, laptop), openEvents(t, server, phone)

	// Sign-out on another Controller that shares the database; this one learns of it from the store alone.
	if err := c.store.EndDashboardSession(context.Background(), sessionHash(signedOut.cookie.Value), ""); err != nil {
		t.Fatal(err)
	}
	wantStreamEnd(t, "sign-out", signedOutStream)
	if w := owner.send(t, c, http.MethodPost, teammateRemovePath, `{"username":"sam"}`); w.Code != http.StatusOK {
		t.Fatalf("remove: %d", w.Code)
	}
	wantStreamEnd(t, "the account was removed", removedStream)
	password(laptop, dana, "another password that dana chose")
	wantStreamEnd(t, "the password changed in another browser", phoneStream)

	before := sessions.reads.Load()
	const idle = 3 * streamSessionRead
	time.Sleep(idle)
	// Two streams are left. Each reads at most once per streamSessionRead.
	if reads := sessions.reads.Load() - before; reads < 1 || reads > 2*(int64(idle/streamSessionRead)+1) {
		t.Fatalf("two idle streams read the database %d times in %v", reads, idle)
	}
	select {
	case <-laptopStream:
		t.Fatal("the browser that changed the password lost its stream")
	case <-ownerStream:
		t.Fatal("another person's stream ended")
	default:
	}
}

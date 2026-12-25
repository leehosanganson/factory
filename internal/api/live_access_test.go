package restapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// accessHarness is a page of the notebook "plan" that alice and bob have open, with a clock the test moves.
type accessHarness struct {
	*liveHarness
	store *leakStore
	// signedOut are the people whose browser session ended.
	signedOut sync.Map
}

func newAccessHarness(t *testing.T) *accessHarness {
	t.Helper()
	store := &leakStore{leakDatabase: sqliteLiveStore(t, filepath.Join(webhookPrivateDir(t), "access.db"))}
	pages := &recordingPages{fakePages: &fakePages{pages: map[string]string{"plan/pages/welcome.md": "abc"}}}
	x := &accessHarness{liveHarness: newStoredLiveHarness(t, store, pages, &fakeResults{}).liveHarness, store: store}
	x.clock = &manualLiveClock{now: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)}
	x.handler.live.clock = x.clock
	x.handler.live.access.reuse = time.Millisecond
	x.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := r.Header.Get("X-Test-User")
		if user == "admin" {
			x.handler.ServeAsDashboardOperator(w, r)
			return
		}
		r = r.WithContext(WithSessionCheck(r.Context(), func() bool { _, ended := x.signedOut.Load(user); return !ended }))
		x.handler.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: user, Role: "submitter"})
	}))
	t.Cleanup(x.server.Close)
	return x
}

func (x *accessHarness) limit(members ...string) {
	x.t.Helper()
	state, err := x.store.leakDatabase.ProjectAccess(context.Background())
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err := x.store.SetProjectAccess(context.Background(), restjobs.ProjectAccessChange{
		Alias: "plan", Limited: true, Members: members, Revision: state.Projects["plan"].Revision, KnownAliases: []string{"plan"}, ChangedBy: "admin",
	}); err != nil {
		x.t.Fatal(err)
	}
}

// refused checks that the page answers user as a page of a notebook that does not exist.
func (x *accessHarness) refused(user string, snapshot livepage.Snapshot) {
	x.t.Helper()
	body := fmt.Sprintf(`{"epoch":%q,"base_rev":1,"client_id":%q,"step_id":"late","changes":[[0,"late"],3]}`, snapshot.Epoch, snapshot.You.ClientID)
	for method, path := range map[string]string{"GET": "", "POST": "/steps"} {
		status, header, data := x.send(user, method, livePath+path, "late", body)
		noStatus, noHeader, missing := x.send(user, method, strings.Replace(livePath, "plan", "ghost", 1)+path, "late", body)
		header.Del("Date")
		noHeader.Del("Date")
		if status != http.StatusNotFound || status != noStatus || string(data) != string(missing) || fmt.Sprint(header) != fmt.Sprint(noHeader) {
			x.t.Errorf("%s %s as %s = %d %v %s, for no notebook %d %v %s", method, path, user, status, header, data, noStatus, noHeader, missing)
		}
	}
}

// wantEndWithout reads the stream to its end, which must come within seconds and before the text.
func (s *liveStream) wantEndWithout(text string) {
	s.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; {
		if time.Now().After(deadline) {
			s.t.Fatal("the stream stays open")
		}
		frame, ok := s.nextAny()
		if !ok {
			return
		}
		if strings.Contains(string(frame.data), text) {
			s.t.Fatalf("the stream still carries %s %s", frame.event, frame.data)
		}
	}
}

// Someone who lost the notebook, or whose session ended, is off the page before anything new is sent. The others go
// on, and nothing anyone typed is lost.
func TestLivePageEndsWhenItsPersonMayNotSeeIt(t *testing.T) {
	for name, tc := range map[string]struct {
		lose  func(x *accessHarness)
		event bool
	}{
		"access lost, at the next event":   {func(x *accessHarness) { x.limit("alice") }, true},
		"access lost, at the next ping":    {func(x *accessHarness) { x.limit("alice") }, false},
		"session ended, at the next event": {func(x *accessHarness) { x.signedOut.Store("bob", true) }, true},
		"session ended, at the next ping":  {func(x *accessHarness) { x.signedOut.Store("bob", true) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			x := newAccessHarness(t)
			if !tc.event {
				x.handler.live.ping = 20 * time.Millisecond
			}
			x.limit("alice", "bob")
			alice, bob := x.open("alice"), x.open("bob")
			aliceStream, bobStream := x.streamFor("alice", alice), x.streamFor("bob", bob)
			x.mustStep("bob", bob, 0, "b1", `[3,[0," by bob"]]`)
			for _, stream := range []*liveStream{aliceStream, bobStream} {
				if step := stepsOf(t, stream.next()).Steps[0]; step.Rev != 1 {
					t.Fatalf("bob's step = %+v", step)
				}
			}

			tc.lose(x)
			time.Sleep(5 * time.Millisecond) // Past the reuse of the last read.
			if tc.event {
				x.mustStep("alice", alice, 1, "a1", `[[0,"later "],10]`)
			}
			bobStream.wantEndWithout("later")
			deadline := time.Now().Add(5 * time.Second)
			for left := false; !left; {
				frame, ok := aliceStream.nextAny()
				if !ok || time.Now().After(deadline) {
					t.Fatalf("alice does not see bob leave; her stream is open: %t", ok)
				}
				left = frame.event == livepage.EventParticipantLeave && strings.Contains(string(frame.data), bob.You.ClientID)
			}
			if people := x.session().Participants(); len(people) != 1 || people[0].User.ID != "alice" {
				t.Fatalf("on the page = %+v, want alice alone", people)
			}
			if strings.HasPrefix(name, "access") {
				x.refused("bob", bob)
			}

			rev := x.session().State().Rev
			text := x.session().State().Text
			x.mustStep("alice", alice, rev, "a2", fmt.Sprintf(`[%d,[0,"!"]]`, len(text)))
			// The timed save runs without a person, and keeps what bob typed.
			x.clock.Advance(liveCheckpointIdle)
			if saved := x.pages.disk(); saved != text+"!" || !strings.Contains(saved, " by bob") {
				t.Fatalf("saved %q, want %q", saved, text+"!")
			}
		})
	}
}

// The last person on the page loses access. What they typed is saved without them.
func TestLivePageKeepsTheTextOfThoseWhoLeft(t *testing.T) {
	x := newAccessHarness(t)
	x.handler.live.ping = 20 * time.Millisecond
	bob := x.open("bob")
	stream := x.streamFor("bob", bob)
	x.mustStep("bob", bob, 0, "b1", `[3,[0," by bob"]]`)
	x.limit("alice")
	stream.wantEndWithout("nothing")
	x.waitForStreams(0)
	x.clock.Advance(liveLeaveAfter + liveDropAfter + time.Second)
	if saved := x.pages.disk(); saved != "abc by bob" {
		t.Fatalf("saved %q", saved)
	}
	if page := x.open("alice"); page.Text != "abc by bob" || len(page.Participants) != 1 {
		t.Fatalf("alice opens %+v", page)
	}
}

// While the project access cannot be read, an open page stays open and gets nothing but pings. What happened meanwhile
// follows in order, or never when access was lost.
func TestLivePageWaitsWhileTheAccessCannotBeRead(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("lost %t", lost), func(t *testing.T) {
			x := newAccessHarness(t)
			x.handler.live.ping = 20 * time.Millisecond
			x.limit("bob")
			admin, bob := x.open("admin"), x.open("bob")
			stream := x.streamFor("bob", bob)
			x.mustStep("bob", bob, 0, "b1", `[3,[0,"d"]]`)
			stepsOf(t, stream.next())

			x.store.fail.Store(true)
			time.Sleep(5 * time.Millisecond) // Past the reuse of the last read.
			x.mustStep("admin", admin, 1, "a1", `[4,[0,"later"]]`)
			x.mustStep("admin", admin, 2, "a2", `[9,[0,"last"]]`)
			for pings := 0; pings < 3; {
				frame, ok := stream.nextAny()
				if !ok || frame.event == livepage.EventSteps {
					t.Fatalf("while the access cannot be read: open %t, %s %s", ok, frame.event, frame.data)
				}
				if frame.event == livepage.EventPing {
					pings++
				}
			}
			status, data := x.step("bob", bob, 3, "b2", `[13,[0,"?"]]`)
			wantLiveError(t, status, data, http.StatusServiceUnavailable, "projects_unavailable")
			if people := x.session().Participants(); len(people) != 2 {
				t.Fatalf("on the page = %+v, want both", people)
			}

			if lost {
				x.limit("alice")
			}
			x.store.fail.Store(false)
			if lost {
				stream.wantEndWithout("la")
				return
			}
			for rev := 2; rev <= 3; rev++ {
				if step := stepsOf(t, stream.next()).Steps[0]; step.Rev != rev {
					t.Fatalf("after the outage = %+v, want revision %d", step, rev)
				}
			}
			if step := x.mustStep("bob", bob, 3, "b2", `[13,[0,"?"]]`); step.Rev != 4 || x.session().State().Text != "abcdlaterlast?" {
				t.Fatalf("bob goes on with %+v, text %q", step, x.session().State().Text)
			}
		})
	}
}

// Typing and open streams share one read for liveAccessReuse. Every other request reads for itself.
func TestTypingReadsTheAccessOnceInAWhile(t *testing.T) {
	x := newAccessHarness(t)
	access := &x.handler.live.access
	access.reuse = time.Hour
	x.limit("alice", "bob")
	alice, bob := x.open("alice"), x.open("bob")
	x.streamFor("alice", alice)
	stream := x.streamFor("bob", bob)
	x.store.reads.Store(0)
	for rev := range 20 {
		x.mustStep("bob", bob, rev, fmt.Sprintf("b%d", rev), fmt.Sprintf(`[%d,[0,"d"]]`, rev+3))
		if status, _, data := x.send("alice", "POST", livePath+"/presence", "", fmt.Sprintf(`{"epoch":%q,"client_id":%q,"cursor":null}`, alice.Epoch, alice.You.ClientID)); status != http.StatusNoContent {
			t.Fatalf("presence = %d %s", status, data)
		}
	}
	for steps := 0; steps < 20; {
		if stream.next().event == livepage.EventSteps {
			steps++
		}
	}
	if reads := x.store.reads.Load(); reads > 1 {
		t.Fatalf("two people typing read the access %d times, want once", reads)
	}

	x.limit("alice")
	if status, _, _ := x.send("bob", "GET", livePath, "", ""); status != http.StatusNotFound {
		t.Fatalf("bob opens the page again: %d", status)
	}
	if status, _, _ := x.send("bob", "POST", livePath+"/save", "s1", fmt.Sprintf(`{"epoch":%q}`, bob.Epoch)); status != http.StatusNotFound {
		t.Fatalf("bob saves: %d", status)
	}
	x.mustStep("bob", bob, 20, "soon-after", `[23,[0,"d"]]`)
	access.mu.Lock()
	access.until = time.Time{}
	access.mu.Unlock()
	x.refused("bob", bob)
}

package restserver

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// memberStore has the admin "owner" and the members Tom Becker (tom) and Dana Lee (dana), who may invite.
func memberStore(t *testing.T) (*AccountStore, string) {
	t.Helper()
	store, path := newAccountStore(t, nil)
	for username, name := range map[string]string{"tom": "Tom Becker", "dana": "Dana Lee"} {
		if _, _, err := store.AddTeammate(name, username); err != nil {
			t.Fatal(err)
		}
	}
	setMembersCanInvite(t, store, true, 0)
	return store, path
}

// joinsAs are the two ways to join under a username: with a password, or through a sign-in provider.
var joinsAs = map[string]func(store *AccountStore, token string, name *string, username string) (Account, error){
	"password": func(store *AccountStore, token string, name *string, username string) (Account, error) {
		return store.AcceptInvite(token, name, username, inviteePassword)
	},
	"provider": func(store *AccountStore, token string, name *string, username string) (Account, error) {
		return store.AcceptInviteWithIdentity(token, name, username, Identity{Provider: "github", Subject: "id-" + username, Label: username})
	},
}

func setMembersCanInvite(t *testing.T, store *AccountStore, on bool, wantCancelled int) {
	t.Helper()
	if cancelled, err := store.SetMembersCanInvite(on); err != nil || cancelled != wantCancelled {
		t.Fatalf("switch to %v: %d cancelled, %v; want %d", on, cancelled, err, wantCancelled)
	}
}

func memberInvite(t *testing.T, store *AccountStore, by string) (Invite, string) {
	t.Helper()
	invite, token, err := store.CreateInvite("", by, 7)
	if err != nil {
		t.Fatal(err)
	}
	return invite, token
}

// refusedEverywhere checks that token is refused at every step of joining, like an unknown link, and shows no names.
func refusedEverywhere(t *testing.T, store *AccountStore, token string) {
	t.Helper()
	before := len(store.Teammates())
	if check, err := store.CheckInvite(token); accountCode(err) != "invite_invalid" || check != (InviteCheck{}) {
		t.Fatalf("check: %+v %v", check, err)
	}
	if err := store.CheckInviteChoices(token, nil, "newcomer"); accountCode(err) != "invite_invalid" {
		t.Fatalf("check choices: %v", err)
	}
	if _, err := store.AcceptInvite(token, nil, "newcomer", inviteePassword); accountCode(err) != "invite_invalid" {
		t.Fatalf("accept: %v", err)
	}
	if _, err := store.AcceptInviteWithIdentity(token, nil, "newcomer", danaGoogle); accountCode(err) != "invite_invalid" {
		t.Fatalf("accept with a provider: %v", err)
	}
	if got := len(store.Teammates()); got != before {
		t.Fatalf("a refused link made an account: %d, want %d", got, before)
	}
}

func TestMembersInviteOnlyWhileTheAdminAllowsIt(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	if _, _, err := store.AddTeammate("Tom Becker", "tom"); err != nil {
		t.Fatal(err)
	}
	if store.MembersCanInvite() || store.CanInvite("tom") || !store.CanInvite("owner") {
		t.Fatal("members can invite before the admin allows it")
	}
	if _, _, err := store.CreateInvite("", "tom", 7); accountCode(err) != "forbidden" {
		t.Fatalf("invite while off: %v", err)
	}
	setMembersCanInvite(t, store, true, 0)
	if !store.CanInvite("tom") {
		t.Fatal("a member cannot invite after the admin allowed it")
	}
	memberInvite(t, store, "tom")
	for _, nobody := range []string{"nobody", "TOM"} {
		if _, _, err := store.CreateInvite("", nobody, 7); accountCode(err) != "forbidden" || store.CanInvite(nobody) {
			t.Fatalf("%s may invite: %v", nobody, err)
		}
	}
}

func TestAMembersInviteMakesAnOrdinaryMemberAndKeepsWhoInvitedThem(t *testing.T) {
	for how, join := range joinsAs {
		t.Run(how, func(t *testing.T) {
			store, path := memberStore(t)
			_, token := memberInvite(t, store, "tom")
			check, err := store.CheckInvite(token)
			if err != nil || check.Inviter != "Tom Becker" {
				t.Fatalf("the invite page names %q as the inviter: %v", check.Inviter, err)
			}
			account, err := join(store, token, nil, "riley")
			if err != nil {
				t.Fatal(err)
			}
			if account.Principal != (Principal{ID: "tm-riley", Role: "submitter"}) {
				t.Fatalf("the new account is %+v", account.Principal)
			}
			for _, teammate := range OpenAccountStore(path, "admin", nil).Teammates() {
				want := ""
				if teammate.Username == "riley" {
					want = "tom"
				}
				if teammate.InvitedBy != want {
					t.Errorf("%s was invited by %q, want %q", teammate.Username, teammate.InvitedBy, want)
				}
			}
			if name := store.ShownName("tom"); name != "Tom Becker" {
				t.Fatalf("shown name %q", name)
			}
		})
	}
}

func TestShownNamesFallBackToAdminAndTheUsername(t *testing.T) {
	store, _ := newAccountStore(t, nil)
	if got := store.ShownName("owner"); got != "Admin" {
		t.Fatalf("an admin without a name shows as %q", got)
	}
	if got := store.ShownName("nobody"); got != "" {
		t.Fatalf("an unknown account shows as %q", got)
	}
}

func TestAMemberHasFewerAndShorterInvitesThanTheAdmin(t *testing.T) {
	store, _ := memberStore(t)
	for _, days := range []int{0, 8, 14, 15} {
		if _, _, err := store.CreateInvite("", "tom", days); accountCode(err) != "invalid_expiry" {
			t.Fatalf("%d days: %v", days, err)
		}
	}
	first, _ := memberInvite(t, store, "tom")
	for range maxMemberInvites - 1 {
		memberInvite(t, store, "tom")
	}
	if _, _, err := store.CreateInvite("", "tom", 1); accountCode(err) != "invite_limit" || !strings.Contains(err.Error(), "You have 5 open invites") {
		t.Fatalf("a sixth invite: %v", err)
	}
	// The limit is each member's own, and the admin keeps theirs.
	memberInvite(t, store, "dana")
	for range maxMemberInvites + 1 {
		if _, _, err := store.CreateInvite("", "owner", MaxInviteDays); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.RevokeInvite(first.ID, "tom", false); err != nil {
		t.Fatal(err)
	}
	memberInvite(t, store, "tom")
}

func TestConcurrentInvitesDoNotPassTheMembersLimit(t *testing.T) {
	store, _ := memberStore(t)
	var wg sync.WaitGroup
	for range 3 * maxMemberInvites {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = store.CreateInvite("", "tom", 7)
		}()
	}
	wg.Wait()
	if got := len(store.PendingInvites("tom", false)); got != maxMemberInvites {
		t.Fatalf("%d open invites, want %d", got, maxMemberInvites)
	}
}

func TestAMemberSeesAndRevokesOnlyTheirOwnInvites(t *testing.T) {
	store, _ := memberStore(t)
	admins, _ := createInvite(t, store, "", 7)
	danas, danasToken := memberInvite(t, store, "dana")
	toms, tomsToken := memberInvite(t, store, "tom")
	if got := store.PendingInvites("tom", false); len(got) != 1 || got[0].ID != toms.ID {
		t.Fatalf("tom sees %+v", got)
	}
	if got := store.PendingInvites("owner", true); len(got) != 3 || got[1].CreatedBy != "dana" {
		t.Fatalf("the admin sees %+v", got)
	}
	if got := store.PendingInvites("nobody", false); len(got) != 0 {
		t.Fatalf("a stranger sees %+v", got)
	}
	unknown := store.RevokeInvite("0123456789abcdef", "tom", false)
	if accountCode(unknown) != "not_found" {
		t.Fatalf("unknown invite: %v", unknown)
	}
	for _, other := range []string{admins.ID, danas.ID} {
		if err := store.RevokeInvite(other, "tom", false); accountCode(err) != "not_found" || err.Error() != unknown.Error() {
			t.Fatalf("another person's invite answers %v, an unknown one %v", err, unknown)
		}
	}
	if _, err := store.CheckInvite(danasToken); err != nil {
		t.Fatalf("a refused revoke stopped the invite: %v", err)
	}
	if err := store.RevokeInvite(toms.ID, "tom", false); err != nil {
		t.Fatal(err)
	}
	refusedEverywhere(t, store, tomsToken)
	if err := store.RevokeInvite(danas.ID, "owner", true); err != nil {
		t.Fatalf("the admin cannot revoke a member's invite: %v", err)
	}
	refusedEverywhere(t, store, danasToken)
}

// A member who makes and revokes invites all day must not use up the room the admin needs.
func TestRevokedMemberInvitesTakeNoRoom(t *testing.T) {
	store, path := memberStore(t)
	for range 20 {
		invite, _ := memberInvite(t, store, "tom")
		if err := store.RevokeInvite(invite.ID, "tom", false); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "token_hash") {
		t.Fatal("revoked member invites stay in the file")
	}
}

func TestTurningMemberInvitesOffCancelsTheirLinksForGood(t *testing.T) {
	store, path := memberStore(t)
	_, admins := createInvite(t, store, "", 7)
	_, used := memberInvite(t, store, "tom")
	if _, err := store.AcceptInvite(used, nil, "riley", inviteePassword); err != nil {
		t.Fatal(err)
	}
	_, toms := memberInvite(t, store, "tom")
	_, danas := memberInvite(t, store, "dana")
	setMembersCanInvite(t, store, false, 2)
	reopened := OpenAccountStore(path, "admin", nil)
	for _, on := range []bool{false, true} {
		if on {
			setMembersCanInvite(t, reopened, true, 0)
		}
		if reopened.MembersCanInvite() != on {
			t.Fatalf("the switch reads %v", !on)
		}
		refusedEverywhere(t, reopened, toms)
		refusedEverywhere(t, reopened, danas)
		if _, err := reopened.CheckInvite(admins); err != nil {
			t.Fatalf("the admin's own invite stopped working: %v", err)
		}
	}
}

// Even an open member invite left in the file by something else is refused while the switch
// is off, and turning the switch on does not bring it back.
func TestAMemberInviteLeftInTheFileIsRefusedWhileOff(t *testing.T) {
	store, path := memberStore(t)
	_, token := memberInvite(t, store, "tom")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	off := strings.Replace(string(data), `"members_can_invite":true,`, "", 1)
	if off == string(data) {
		t.Fatal("the switch is not in the file")
	}
	if err := os.WriteFile(path, []byte(off), 0600); err != nil {
		t.Fatal(err)
	}
	store = OpenAccountStore(path, "admin", nil)
	refusedEverywhere(t, store, token)
	if got := store.PendingInvites("owner", true); len(got) != 0 {
		t.Fatalf("the admin sees %+v", got)
	}
	setMembersCanInvite(t, store, true, 0)
	refusedEverywhere(t, store, token)
}

func TestRemovingAMemberCancelsTheirInvites(t *testing.T) {
	store, _ := memberStore(t)
	_, toms := memberInvite(t, store, "tom")
	_, danas := memberInvite(t, store, "dana")
	if _, cancelled, err := store.RemoveTeammate("tom"); err != nil || cancelled != 1 {
		t.Fatalf("remove: %d cancelled, %v", cancelled, err)
	}
	refusedEverywhere(t, store, toms)
	if _, _, err := store.CreateInvite("", "tom", 7); accountCode(err) != "forbidden" || store.CanInvite("tom") {
		t.Fatalf("a removed member can invite: %v", err)
	}
	if _, err := store.CheckInvite(danas); err != nil {
		t.Fatalf("another member's invite stopped working: %v", err)
	}
	if _, cancelled, err := store.RemoveTeammate("tom"); err != nil || cancelled != 0 {
		t.Fatalf("second removal: %d cancelled, %v", cancelled, err)
	}
}

// Whichever comes first wins whole: a link accepted at the same time as a switch-off or a
// removal either made its account or was cancelled, never both and never neither.
func TestAcceptRacingTheEndOfAnInviteIsAllOrNothing(t *testing.T) {
	ends := map[string]func(*AccountStore) (int, error){
		"switch off": func(s *AccountStore) (int, error) { return s.SetMembersCanInvite(false) },
		"removal": func(s *AccountStore) (int, error) {
			_, cancelled, err := s.RemoveTeammate("tom")
			return cancelled, err
		},
	}
	for ending, end := range ends {
		for how, join := range joinsAs {
			t.Run(ending+" "+how, func(t *testing.T) {
				for round := range 4 {
					store, _ := memberStore(t)
					_, token := memberInvite(t, store, "tom")
					var wg sync.WaitGroup
					var joinErr, endErr error
					var cancelled int
					wg.Add(2)
					go func() {
						defer wg.Done()
						_, joinErr = join(store, token, nil, "newcomer")
					}()
					go func() {
						defer wg.Done()
						// Later rounds end the invite while the password is being hashed.
						time.Sleep(time.Duration(round) * 20 * time.Millisecond)
						cancelled, endErr = end(store)
					}()
					wg.Wait()
					if endErr != nil || joinErr != nil && accountCode(joinErr) != "invite_invalid" {
						t.Fatalf("join %v, end %v", joinErr, endErr)
					}
					joined := len(store.Teammates()) == 3
					if joined != (joinErr == nil) || joined == (cancelled == 1) {
						t.Fatalf("joined %v (%v) with %d invites cancelled", joined, joinErr, cancelled)
					}
					if _, err := join(store, token, nil, "second"); accountCode(err) != "invite_invalid" {
						t.Fatalf("the link still works: %v", err)
					}
				}
			})
		}
	}
}

func TestAMemberCannotPutATakenNameOnAnInvite(t *testing.T) {
	for how, join := range joinsAs {
		t.Run(how, func(t *testing.T) {
			store, _ := memberStore(t)
			for i, name := range []string{"Dana Lee", "Admin", "owner"} {
				_, token, err := store.CreateInvite(name, "tom", 7)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := join(store, token, nil, fmt.Sprintf("person%d", i)); accountCode(err) != "name_taken" {
					t.Fatalf("an account named %q: %v", name, err)
				}
			}
			_, token, err := store.CreateInvite("Riley Chen", "tom", 7)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := join(store, token, nil, "riley"); err != nil {
				t.Fatalf("a free name: %v", err)
			}
		})
	}
}

// An older Factory refuses fields it does not know, so the file has the new ones only once they are used.
func TestTheFileHasNoMemberInviteFieldsUntilTheyAreUsed(t *testing.T) {
	store, path := newAccountStore(t, nil)
	if _, _, err := store.AddTeammate("Tom Becker", "tom"); err != nil {
		t.Fatal(err)
	}
	fields := func() (bool, bool) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(data), "members_can_invite"), strings.Contains(string(data), "invited_by")
	}
	if on, invited := fields(); on || invited {
		t.Fatal("an untouched file has the new fields")
	}
	setMembersCanInvite(t, store, true, 0)
	if on, _ := fields(); !on {
		t.Fatal("the switch was not saved")
	}
	setMembersCanInvite(t, store, false, 0)
	if on, invited := fields(); on || invited {
		t.Fatal("the switch stays in the file after it is turned off")
	}
}

func TestBadMemberInviteFieldsMakeTheFileInvalid(t *testing.T) {
	store, path := memberStore(t)
	_, token := memberInvite(t, store, "tom")
	if _, err := store.AcceptInvite(token, nil, "riley", inviteePassword); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	good := string(data)
	for label, bad := range map[string]string{
		"switch is not yes or no": strings.Replace(good, `"members_can_invite":true`, `"members_can_invite":"true"`, 1),
		"switch given twice":      strings.Replace(good, `"members_can_invite":true`, `"members_can_invite":true,"members_can_invite":true`, 1),
		"inviter is not a name":   strings.Replace(good, `"invited_by":"tom"`, `"invited_by":true`, 1),
		"inviter is empty":        strings.Replace(good, `"invited_by":"tom"`, `"invited_by":""`, 1),
	} {
		if bad == good {
			t.Fatalf("%s: the file was not changed", label)
		}
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if OpenAccountStore(path, "admin", nil).Ready() {
			t.Errorf("%s: the account file loaded", label)
		}
	}
	operator := passwordRecord(t, "owner", "admin", operatorPassword)
	writeAccountFile(t, path, map[string]any{"version": 1, "members_can_invite": true, "accounts": []any{operator}})
	if OpenAccountStore(path, "admin", nil).Ready() {
		t.Error("a version 1 file with the switch loaded")
	}
}

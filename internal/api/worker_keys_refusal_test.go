package restapi

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// These tests check what the API does with each answer of the key store. That PostgreSQL gives these answers is checked by
// the tests with Postgres in their name.

const (
	joinTestTicket = "11111111-1111-4111-8111-111111111111"
	joinTestJob    = "22222222-2222-4222-8222-222222222222"
)

// workerKeysFake keeps codes and keys in memory. With err it answers nothing else.
type workerKeysFake struct {
	liveNotesFake
	err       error
	prefixes  []string // of every code that was offered
	inUse     int      // how many offered codes have a first group that is in use
	codes     map[string]*restjobs.WorkerCode
	owners    map[string]string // computers by the hash of their key
	joins     []restjobs.WorkerJoin
	jobs      map[string][]string // what each computer ran
	ticket    restjobs.ThreadSnapshot
	ticketErr error
}

func (f *workerKeysFake) CreateWorkerCode(_ context.Context, code restjobs.WorkerCode) (time.Time, error) {
	f.prefixes = append(f.prefixes, code.Prefix)
	if f.err != nil {
		return time.Time{}, f.err
	}
	if f.inUse > 0 {
		f.inUse--
		return time.Time{}, restjobs.ErrNotFound
	}
	code.ExpiresAt = time.Now().Add(restjobs.WorkerCodeLifetime)
	f.codes[code.ID] = &code
	return code.ExpiresAt, nil
}

func (f *workerKeysFake) WorkerCode(_ context.Context, id string) (restjobs.WorkerCode, error) {
	if f.err != nil {
		return restjobs.WorkerCode{}, f.err
	}
	if code := f.codes[id]; code != nil {
		return *code, nil
	}
	return restjobs.WorkerCode{}, restjobs.ErrNotFound
}

func (f *workerKeysFake) JoinWorker(_ context.Context, join restjobs.WorkerJoin) (string, error) {
	f.joins = append(f.joins, join)
	if f.err != nil {
		return "", f.err
	}
	for _, code := range f.codes {
		if code.Prefix == join.Prefix && code.Hash == join.CodeHash && !code.Expired && code.WorkerID == "" {
			code.WorkerID = join.Name
			f.owners[join.KeyHash] = join.Name
			return join.Name, nil
		}
	}
	return "", restjobs.ErrWorkerCodeRefused
}

func (f *workerKeysFake) WorkerKeyOwner(_ context.Context, keyHash string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if id := f.owners[keyHash]; id != "" {
		return id, nil
	}
	return "", restjobs.ErrNotFound
}

func (f *workerKeysFake) NameSharedWorker(_ context.Context, ids []string) (bool, error) {
	for _, owner := range f.owners {
		if slices.Contains(ids, owner) {
			return false, f.err
		}
	}
	return true, f.err
}

func (f *workerKeysFake) JoinedWorkers(context.Context) ([]restjobs.JoinedWorker, error) {
	var joined []restjobs.JoinedWorker
	for _, owner := range f.owners {
		joined = append(joined, restjobs.JoinedWorker{ID: owner, JoinedAt: time.Now()})
	}
	return joined, f.err
}

func (f *workerKeysFake) RemoveJoinedWorker(_ context.Context, id string) error {
	if f.err != nil {
		return f.err
	}
	for key, owner := range f.owners {
		if owner == id {
			delete(f.owners, key)
			return nil
		}
	}
	return restjobs.ErrNotFound
}

func (f *workerKeysFake) JobsOfWorker(_ context.Context, id string, jobs []string) ([]string, error) {
	return slices.DeleteFunc(slices.Clone(jobs), func(job string) bool { return !slices.Contains(f.jobs[id], job) }), f.err
}

func (f *workerKeysFake) GetThread(string) (restjobs.ThreadSnapshot, error) {
	return f.ticket, f.ticketErr
}

func (f *workerKeysFake) JobThreadID(context.Context, string) (string, error) { return "", nil }

func (f *workerKeysFake) Deliveries(context.Context, []string) (map[string]restjobs.Delivery, error) {
	return nil, nil
}

func newJoinTestHandler(t *testing.T, store RemoteWorkerStore) *Handler {
	t.Helper()
	h := newPrincipalTestHandler(t, newTestManager(t, managerConfig(2, 10, 10)),
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true})
	h.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}
	return takesComputers(h)
}

func newFakeJoinFixture(t *testing.T) (*workerKeysFake, *Handler) {
	t.Helper()
	store := &workerKeysFake{codes: map[string]*restjobs.WorkerCode{}, owners: map[string]string{}, jobs: map[string][]string{}}
	return store, newJoinTestHandler(t, store)
}

func wantAnswer(t *testing.T, what string, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status || code != "" && !strings.Contains(w.Body.String(), `"`+code+`"`) {
		t.Errorf("%s: %d %s, want %d %s", what, w.Code, w.Body, status, code)
	}
}

func TestOnlyAnAdminReachesCodesAndJoinedComputers(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	key := testWorkerKey("a")
	joinTestComputer(t, h, key, "desk")
	made := makeWorkerCode(t, h)
	offered := len(store.prefixes)
	for _, call := range [][2]string{{"POST", "/v1/worker-codes"}, {"GET", "/v1/worker-codes/" + made.ID}, {"GET", "/v1/joined-computers"}, {"DELETE", "/v1/joined-computers/desk"}} {
		if w := asMember(h, call[0], call[1], ""); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
			t.Errorf("a member: %s %s: %d %s", call[0], call[1], w.Code, w.Body)
		}
		for name, token := range map[string]string{"nobody": "", "a member's token": namedPrincipalToken("alice"), "the shared secret": remoteTestSecret, "a computer's key": key} {
			if w := principalRequest(h, call[0], call[1], "", token); w.Code < 400 || w.Code >= 500 {
				t.Errorf("%s: %s %s: %d %s", name, call[0], call[1], w.Code, w.Body)
			}
		}
	}
	if len(store.prefixes) != offered || len(store.owners) != 1 {
		t.Errorf("a refused request changed something: %v %v", store.prefixes, store.owners)
	}
}

func TestAServerWithoutPostgreSQLTakesNoComputers(t *testing.T) {
	h := newJoinTestHandler(t, &remoteWorkerStoreFake{})
	id := strings.Repeat("a", 32)
	wantAnswer(t, "make a code", asAdmin(h, "POST", "/v1/worker-codes", ""), http.StatusConflict, "workers_off")
	wantAnswer(t, "read a code", asAdmin(h, "GET", "/v1/worker-codes/"+id, ""), http.StatusNotFound, "not_found")
	wantAnswer(t, "remove a computer", asAdmin(h, "DELETE", "/v1/joined-computers/desk", ""), http.StatusNotFound, "not_found")
	wantAnswer(t, "join", tryJoin(h, "K7QM-2XPD-9HTV", testWorkerKey("a"), "desk"), http.StatusNotFound, "not_found")
	wantAnswer(t, "a key", remoteRequest(h, "/v1/worker/probe", "", testWorkerKey("a")), http.StatusUnauthorized, "unauthenticated")
	wantAnswer(t, "the shared secret", remoteRequest(h, "/v1/worker/probe", "", remoteTestSecret), http.StatusNoContent, "")
	if w := asAdmin(h, "GET", "/v1/joined-computers", ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"can_join":false,"computers":[],"local_only":false}` {
		t.Errorf("list: %d %s", w.Code, w.Body)
	}
}

func TestACodeNeedsTheRepositoryThatJoinedComputersUse(t *testing.T) {
	_, h := newFakeJoinFixture(t)
	delete(h.config.RepositoryAliases, joinedRepository)
	wantAnswer(t, "make a code", asAdmin(h, "POST", "/v1/worker-codes", ""), http.StatusConflict, "workers_off")
	wantAnswer(t, "join", tryJoin(h, "K7QM-2XPD-9HTV", testWorkerKey("a"), "desk"), http.StatusNotFound, "not_found")
}

func TestACodeSaysHowToReachAndTrustTheServer(t *testing.T) {
	_, h := newFakeJoinFixture(t)
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	var broken error
	h.config.RemoteWorkerAPI.Certificate = func() (string, error) { return fingerprint, broken }
	secure := func(r *http.Request) { r.TLS = &tls.ConnectionState{} }
	ask := func(host string, change func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/worker-codes", nil)
		r.Host = host
		change(r)
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		return w
	}
	for name, test := range map[string]struct {
		change           func(*http.Request)
		address, command string
	}{
		"TLS here":               {secure, "https://factory.example:8443", "factory worker join https://factory.example:8443 --certificate " + fingerprint},
		"TLS at the proxy":       {func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }, "https://factory.example:8443", "factory worker join https://factory.example:8443 --certificate " + fingerprint},
		"the browser says":       {func(r *http.Request) { r.Header.Set("Origin", "https://factory.example:8443") }, "https://factory.example:8443", "factory worker join https://factory.example:8443 --certificate " + fingerprint},
		"plain HTTP":             {func(*http.Request) {}, "http://factory.example:8443", "factory worker join http://factory.example:8443"},
		"the Origin is not here": {func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.example") }, "http://factory.example:8443", "factory worker join http://factory.example:8443"},
	} {
		w := ask("factory.example:8443", test.change)
		var made workerCodeView
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &made) != nil || made.Address != test.address || made.Command != test.command {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	wantAnswer(t, "an address that is a command", ask("factory.example;reboot", secure), http.StatusBadRequest, "invalid_request")
	broken = errors.New("gone")
	wantAnswer(t, "without its certificate file", ask("factory.example", secure), http.StatusServiceUnavailable, "service_unavailable")
}

func TestACodeWithAUsedFirstGroupIsMadeAgain(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	store.inUse = 2
	made := makeWorkerCode(t, h)
	if len(store.prefixes) != 3 || !strings.HasPrefix(made.Code, store.prefixes[2]+"-") {
		t.Errorf("offered %v, answered %s", store.prefixes, made.Code)
	}
	wantAnswer(t, "join with the last code", tryJoin(h, made.Code, testWorkerKey("a"), "desk"), http.StatusOK, "desk")
	store.inUse = 100
	wantAnswer(t, "every first group in use", asAdmin(h, "POST", "/v1/worker-codes", ""), http.StatusServiceUnavailable, "service_unavailable")
	store.err = restjobs.ErrWorkerCodesFull
	wantAnswer(t, "too many codes wait", asAdmin(h, "POST", "/v1/worker-codes", ""), http.StatusConflict, "too_many")
}

func TestAWrongUsedOrOldCodeGetsTheSameRefusal(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	status := func(id string) string {
		t.Helper()
		var view workerCodeView
		w := asAdmin(h, "GET", "/v1/worker-codes/"+id, "")
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Code != "" || view.Command != "" {
			t.Fatalf("status: %d %s", w.Code, w.Body)
		}
		return view.Status + " " + view.WorkerID
	}
	used, old, good := makeWorkerCode(t, h), makeWorkerCode(t, h), makeWorkerCode(t, h)
	// A person can type it in small letters and without the lines.
	first := tryJoin(h, strings.ToLower(strings.ReplaceAll(used.Code, "-", " ")), testWorkerKey("a"), "Desk.Home.Arpa")
	if first.Code != http.StatusOK || strings.TrimSpace(first.Body.String()) != `{"repositories":["local"],"worker_id":"desk"}` || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("join: %d %s", first.Code, first.Body)
	}
	store.codes[old.ID].Expired = true
	for id, want := range map[string]string{used.ID: "used desk", old.ID: "expired ", good.ID: "waiting "} {
		if got := status(id); got != want {
			t.Errorf("status %q, want %q", got, want)
		}
	}
	wantAnswer(t, "a code that nobody made", asAdmin(h, "GET", "/v1/worker-codes/"+strings.Repeat("a", 32), ""), http.StatusNotFound, "not_found")

	// The same first group with another end, which has characters that a code can have.
	nearly := good.Code[:5] + "2222-2222"
	same := ""
	for name, code := range map[string]string{"used": used.Code, "too old": old.Code, "nearly right": nearly, "not a code": "; rm", "a letter that no code has": "OOOO-OOOO-OOOO", "empty": ""} {
		w := tryJoin(h, code, testWorkerKey("b"), "desk")
		wantAnswer(t, name, w, http.StatusForbidden, "code_refused")
		if same == "" {
			same = w.Body.String()
		}
		if w.Body.String() != same {
			t.Errorf("%s has an answer of its own: %s", name, w.Body)
		}
	}
	wantAnswer(t, "a refused key", remoteRequest(h, "/v1/worker/probe", "", testWorkerKey("b")), http.StatusUnauthorized, "unauthenticated")
	// Each of them was told to the store, which counts the wrong ones.
	if len(store.joins) != 7 {
		t.Errorf("the store heard of %d tries", len(store.joins))
	}
}

func TestTheStoreNeverGetsACodeOrAKey(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	key := testWorkerKey("a")
	made := makeWorkerCode(t, h)
	wantAnswer(t, "join", tryJoin(h, made.Code, key, "desk"), http.StatusOK, "desk")
	given := fmt.Sprintf("%+v %+v", *store.codes[made.ID], store.joins)
	for _, secret := range []string{made.Code, readWorkerCode(made.Code), key, strings.Repeat("a", 64)} {
		if strings.Contains(given, secret) {
			t.Errorf("the store got %q", secret)
		}
	}
	// The hash needs the server's secret: with another secret the same code is another hash.
	before := store.joins[0].CodeHash
	if other := (&RemoteWorkerAPIConfig{Secret: []byte("another secret")}).hashWorkerCode(readWorkerCode(made.Code)); other == before {
		t.Error("the hash of a code does not depend on the secret")
	}
	h.config.RemoteWorkerAPI.HashCode = func(string) string { return "of the secret file" }
	tryJoin(h, made.Code, key, "desk")
	if got := store.joins[1].CodeHash; got != "of the secret file" {
		t.Errorf("the configured hash was not used: %q", got)
	}
}

func TestABadJoinRequestIsNotATry(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	code := makeWorkerCode(t, h).Code
	for name, test := range map[string]struct {
		body   string
		status int
	}{
		"a big body":        {`{"code":"` + strings.Repeat("A", maxWorkerJoinBytes) + `"}`, http.StatusRequestEntityTooLarge},
		"another field":     {fmt.Sprintf(`{"code":%q,"key":%q,"worker_id":"desk"}`, code, testWorkerKey("a")), http.StatusBadRequest},
		"a weak key":        {fmt.Sprintf(`{"code":%q,"key":"secret"}`, code), http.StatusBadRequest},
		"the shared secret": {fmt.Sprintf(`{"code":%q,"key":%q}`, code, remoteTestSecret), http.StatusBadRequest},
		"no JSON":           {`code`, http.StatusBadRequest},
		"nothing":           {``, http.StatusBadRequest},
	} {
		wantAnswer(t, name, remoteRequest(h, workerJoinPath, test.body, ""), test.status, "")
	}
	if len(store.joins) != 0 {
		t.Errorf("the store heard of %+v", store.joins)
	}
}

func TestTooManyJoinsAreToldToWait(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	code := makeWorkerCode(t, h).Code
	wantBusy := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		wantAnswer(t, what, w, http.StatusTooManyRequests, "too_many_tries")
		if w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", what)
		}
	}
	for range maxWorkerJoinsAtOnce {
		h.joins <- struct{}{}
	}
	wantBusy("a fifth computer at the same moment", tryJoin(h, code, testWorkerKey("a"), "desk"))
	if len(store.joins) != 0 {
		t.Error("a computer that must wait reached the store")
	}
	for range maxWorkerJoinsAtOnce {
		<-h.joins
	}
	store.err = restjobs.ErrWorkerCodeLimited
	// More tries than there are places: each of them gives its place back.
	for range maxWorkerJoinsAtOnce + 1 {
		wantBusy("too many wrong codes", tryJoin(h, code, testWorkerKey("a"), "desk"))
	}
	store.err = nil
	wantAnswer(t, "after the wait", tryJoin(h, code, testWorkerKey("a"), "desk"), http.StatusOK, "desk")
}

func TestAWrongCodeCountsForTheAddressWithoutItsPort(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	from := func(address string) string {
		r := httptest.NewRequest("POST", workerJoinPath, strings.NewReader(fmt.Sprintf(`{"code":"nonsense","key":%q}`, testWorkerKey("c"))))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Test-Address", "198.51.100.7")
		r.RemoteAddr = address
		wantAnswer(t, address, serve(h, r), http.StatusForbidden, "code_refused")
		return store.joins[len(store.joins)-1].Address
	}
	for given, want := range map[string]string{"192.0.2.1:4000": "192.0.2.1", "[2001:db8::1]:5000": "2001:db8::1", "a-socket": "a-socket"} {
		if got := from(given); got != want {
			t.Errorf("%s counts for %q, want %q", given, got, want)
		}
	}
	// Behind a proxy the server knows better who it was.
	h.config.RemoteWorkerAPI.ClientAddress = func(r *http.Request) string { return r.Header.Get("X-Test-Address") }
	if got := from("192.0.2.1:4000"); got != "198.51.100.7" {
		t.Errorf("behind a proxy it counts for %q", got)
	}
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestTheStoreHearsWhichNamesWouldConfuse(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	h.harness.mu.Lock()
	h.setComputeLocked("Mac-Mini", computeRecord{name: "Studio"})
	h.harness.mu.Unlock()
	tryJoin(h, makeWorkerCode(t, h).Code, testWorkerKey("a"), "studio")
	for _, name := range []string{"mac-mini", "studio"} {
		if !store.joins[0].Taken[name] {
			t.Errorf("%q is free: %v", name, store.joins[0].Taken)
		}
	}
	for given, want := range map[string]string{"": "computer", "Ärger!": "rger", "My Mac.local": "my-mac", "--": "computer", strings.Repeat("x", 80): strings.Repeat("x", 60), strings.Repeat("x", 59) + "-y": strings.Repeat("x", 59)} {
		if got := joinedName(given); got != want {
			t.Errorf("name %q: %q, want %q", given, got, want)
		}
	}
}

func TestAKeySpeaksOnlyForItsComputer(t *testing.T) {
	_, h := newFakeJoinFixture(t)
	key := testWorkerKey("a")
	joinTestComputer(t, h, key, "desk")
	joinTestComputer(t, h, testWorkerKey("b"), "shelf")
	wantAnswer(t, "probe", remoteRequest(h, "/v1/worker/probe", "", key), http.StatusNoContent, "")
	for _, path := range workerPaths(t) {
		if path == workerCleanupPath {
			continue // It names a ticket: see TestAComputerHearsOnlyOfATicketThatItRan.
		}
		for name, body := range map[string]string{
			"another joined computer": `{"worker_id":"shelf"}`,
			"a shared computer":       `{"worker_id":"worker-one"}`,
			"other letters":           `{"worker_id":"DESK"}`,
			"a former name":           `{"worker_id":"desk","former_worker_ids":["worker-one"]}`,
			"no computer":             `{}`,
			"not a name":              `{"worker_id":7}`,
		} {
			wantAnswer(t, path+" with "+name, remoteRequest(h, path, body, key), http.StatusForbidden, "wrong_computer")
		}
	}
	shared := func(body string) *httptest.ResponseRecorder {
		return remoteRequest(h, folderSyncPath, body, remoteTestSecret)
	}
	wantAnswer(t, "the shared secret as a joined computer", shared(`{"worker_id":"desk"}`), http.StatusForbidden, "wrong_computer")
	wantAnswer(t, "the shared secret that was a joined computer", shared(`{"worker_id":"worker-one","former_worker_ids":["desk"]}`), http.StatusForbidden, "wrong_computer")
	wantAnswer(t, "the shared secret as its own computer", shared(`{"worker_id":"worker-one","boot_id":"boot","projects":[],"truncated":false,"results":[]}`), http.StatusOK, "")

	for name, bad := range map[string]string{"nobody's key": testWorkerKey("c"), "a short key": key[:40], "capitals": strings.ToUpper(key), "no key": ""} {
		wantAnswer(t, name, remoteRequest(h, "/v1/worker/probe", "", bad), http.StatusUnauthorized, "unauthenticated")
	}
	h.config.RemoteWorkerAPI = nil
	wantAnswer(t, "no Worker API", remoteRequest(h, "/v1/worker/probe", "", key), http.StatusNotFound, "not_found")
}

func TestARemovedComputerLosesItsKeyAndWhatItSaid(t *testing.T) {
	_, h := newFakeJoinFixture(t)
	key := testWorkerKey("a")
	joinTestComputer(t, h, key, "desk")
	report := `{"worker_id":"desk","boot_id":"boot","projects":[{"name":"garden","state":"ready","versioned":true}],"truncated":false,"results":[]}`
	wantAnswer(t, "report", remoteRequest(h, folderSyncPath, report, key), http.StatusOK, "")
	h.harness.mu.Lock()
	h.setComputeLocked("desk", computeRecord{name: "Big desk", seen: time.Now()})
	h.harness.mu.Unlock()
	var list struct{ Computers []joinedComputerView }
	w := asAdmin(h, "GET", "/v1/joined-computers", "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Computers) != 1 || list.Computers[0].ID != "desk" || list.Computers[0].Name != "Big desk" || list.Computers[0].LastSeenAt == nil {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}

	wantAnswer(t, "remove", asAdmin(h, "DELETE", "/v1/joined-computers/desk", ""), http.StatusNoContent, "")
	wantAnswer(t, "its next report", remoteRequest(h, folderSyncPath, report, key), http.StatusUnauthorized, "unauthenticated")
	wantAnswer(t, "remove again", asAdmin(h, "DELETE", "/v1/joined-computers/desk", ""), http.StatusNotFound, "not_found")
	if w := asAdmin(h, "GET", "/v1/joined-computers", ""); strings.TrimSpace(w.Body.String()) != `{"can_join":true,"computers":[],"local_only":false}` {
		t.Errorf("still listed: %s", w.Body)
	}
	if h.folders.mu.Lock(); len(h.folders.projects) != 0 {
		t.Errorf("its folders stay: %+v", h.folders.projects)
	}
	h.folders.mu.Unlock()
	if _, known := computeOf(t, h)["desk"]; known {
		t.Error("the computer is still known")
	}
}

func TestAKeyEndsAlsoWhenTheNameCannotBeTakenOutOfTheSettings(t *testing.T) {
	_, h := newFakeJoinFixture(t)
	key := testWorkerKey("a")
	joinTestComputer(t, h, key, "desk")
	h.harness.mu.Lock()
	h.setComputeLocked("desk", computeRecord{name: "Big desk"})
	h.harness.mu.Unlock()
	h.config.HarnessSettingsFile = filepath.Join(t.TempDir(), "missing", "harness.json")
	wantAnswer(t, "remove", asAdmin(h, "DELETE", "/v1/joined-computers/desk", ""), http.StatusNoContent, "")
	wantAnswer(t, "its key", remoteRequest(h, "/v1/worker/probe", "", key), http.StatusUnauthorized, "unauthenticated")
	if got := computeOf(t, h)["desk"].Name; got != "Big desk" {
		t.Errorf("the list and the settings file differ: the name is %q", got)
	}
}

func TestAJoinedComputerReportsOnlyItsOwnFoldersAndRuns(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	key := testWorkerKey("a")
	joinTestComputer(t, h, key, "desk")
	store.jobs["desk"] = []string{joinTestJob}
	h.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}})
	body := fmt.Sprintf(`{"worker_id":"desk","boot_id":"boot","projects":[{"name":"site","state":"ready","versioned":true},{"name":"garden","state":"ready","versioned":true}],"truncated":false,"results":[],"published":[{"job_id":%q,"project":"garden"},{"job_id":%q,"project":"site"}]}`, joinTestJob, joinTestTicket)
	wantAnswer(t, "report", remoteRequest(h, folderSyncPath, body, key), http.StatusOK, "")
	h.folders.mu.Lock()
	for name, want := range map[string]string{"site": "worker-one", "garden": "desk"} {
		if holder, _ := h.folders.holderLocked(name); holder != want {
			t.Errorf("%s is on %q, want %q", name, holder, want)
		}
	}
	h.folders.mu.Unlock()

	r := httptest.NewRequest("POST", folderSyncPath, nil)
	r = r.WithContext(context.WithValue(r.Context(), workerCallerKey{}, workerCaller{joined: "desk", store: store}))
	request := folderSyncRequest{WorkerID: "desk", Published: []folderPublishedDTO{{JobID: joinTestJob}, {JobID: joinTestTicket}}}
	if !h.limitFolderReport(httptest.NewRecorder(), r, &request) || len(request.Published) != 1 || request.Published[0].JobID != joinTestJob {
		t.Errorf("another computer's run stays in the report: %+v", request.Published)
	}
	store.err = errors.New("down")
	w := httptest.NewRecorder()
	if h.limitFolderReport(w, r, &request) {
		t.Error("the report was taken without knowing whose runs they are")
	}
	wantAnswer(t, "the store is down", w, http.StatusServiceUnavailable, "service_unavailable")
}

func TestAComputerHearsOnlyOfATicketThatItRan(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	desk, shelf := testWorkerKey("a"), testWorkerKey("b")
	joinTestComputer(t, h, desk, "desk")
	joinTestComputer(t, h, shelf, "shelf")
	store.jobs["desk"] = []string{joinTestJob}
	done := time.Now()
	store.ticket = restjobs.ThreadSnapshot{Thread: restjobs.Thread{ID: joinTestTicket, CompletedAt: &done}, Jobs: []restjobs.Snapshot{{
		ID: joinTestJob, Status: restjobs.StatusSucceeded, Request: restjobs.Request{Repository: "widget"}, Provider: &restjobs.ProviderOutcome{Commit: "abc123"},
	}}}
	ask := func(key string) *httptest.ResponseRecorder {
		return remoteRequest(h, workerCleanupPath, fmt.Sprintf(`{"id":%q}`, joinTestTicket), key)
	}
	wantAnswer(t, "the computer that ran it", ask(desk), http.StatusOK, "abc123")
	wantAnswer(t, "the shared secret", ask(remoteTestSecret), http.StatusOK, "abc123")
	wantAnswer(t, "another computer", ask(shelf), http.StatusNoContent, "")
	wantAnswer(t, "not an ID", remoteRequest(h, workerCleanupPath, `{"id":"../etc"}`, desk), http.StatusBadRequest, "invalid_request")
	store.ticket.Thread.CompletedAt = nil
	wantAnswer(t, "a ticket that is not finished", ask(desk), http.StatusNoContent, "")
	store.ticketErr = restjobs.ErrNotFound
	wantAnswer(t, "a ticket that is not there", ask(desk), http.StatusNoContent, "")
	store.ticketErr = errors.New("down")
	wantAnswer(t, "a ticket that cannot be read", ask(desk), http.StatusServiceUnavailable, "unavailable")
}

// A database that is away is never "wrong key" or "wrong code", or a computer would throw its good key away.
func TestAStoreThatIsAwayIsNotARefusal(t *testing.T) {
	store, h := newFakeJoinFixture(t)
	key := testWorkerKey("a")
	joinTestComputer(t, h, key, "desk")
	made := makeWorkerCode(t, h)
	store.err = errors.New("password=hunter2 refused")
	for name, w := range map[string]*httptest.ResponseRecorder{
		"make a code":       asAdmin(h, "POST", "/v1/worker-codes", ""),
		"read a code":       asAdmin(h, "GET", "/v1/worker-codes/"+made.ID, ""),
		"list":              asAdmin(h, "GET", "/v1/joined-computers", ""),
		"remove":            asAdmin(h, "DELETE", "/v1/joined-computers/desk", ""),
		"join":              tryJoin(h, made.Code, testWorkerKey("b"), "shelf"),
		"a key":             remoteRequest(h, "/v1/worker/probe", "", key),
		"the shared secret": remoteRequest(h, folderSyncPath, `{"worker_id":"worker-one"}`, remoteTestSecret),
	} {
		wantAnswer(t, name, w, http.StatusServiceUnavailable, "service_unavailable")
		if strings.Contains(w.Body.String(), "hunter2") {
			t.Errorf("%s shows the store's error: %s", name, w.Body)
		}
	}
	store.err = nil
	wantAnswer(t, "the key afterwards", remoteRequest(h, "/v1/worker/probe", "", key), http.StatusNoContent, "")
}

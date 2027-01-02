package restapi

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const testWrongComputer = `"wrong_computer"`

func testWorkerKey(digit string) string { return workerKeyPrefix + strings.Repeat(digit, 64) }

func newJoinFixture(t *testing.T) (*restjobs.PostgresStore, *sql.DB, *Handler) {
	t.Helper()
	store, db := newPostgresAPIDatabase(t, 4, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 4, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	return store, db, takesComputers(newPostgresRemoteWorkerHandler(t, store))
}

// takesComputers gives a handler the repository that every computer that joins works in.
func takesComputers(handler *Handler) *Handler {
	handler.config.RepositoryAliases[joinedRepository] = struct{}{}
	handler.config.DashboardOperatorID = "admin"
	return handler
}

func makeWorkerCode(t *testing.T, h *Handler) workerCodeView {
	t.Helper()
	var made workerCodeView
	w := asAdmin(h, "POST", "/v1/worker-codes", "")
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &made) != nil || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("make a code: %d %s", w.Code, w.Body)
	}
	return made
}

func tryJoin(h *Handler, code, key, name string) *httptest.ResponseRecorder {
	return remoteRequest(h, workerJoinPath, fmt.Sprintf(`{"code":%q,"key":%q,"name":%q}`, code, key, name), "")
}

// joinTestComputer returns the name that the computer got.
func joinTestComputer(t *testing.T, h *Handler, key, name string) string {
	t.Helper()
	w := tryJoin(h, makeWorkerCode(t, h).Code, key, name)
	var answer struct {
		WorkerID string `json:"worker_id"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &answer) != nil || answer.WorkerID == "" {
		t.Fatalf("join: %d %s", w.Code, w.Body)
	}
	return answer.WorkerID
}

func claimAs(h *Handler, key, worker, claim string) *httptest.ResponseRecorder {
	return remoteRequest(h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":%q,"worker_id":%q,"boot_id":"boot-one","repositories":["widget"],"thread_sessions":true,"execution_ready":true}`, claim, worker), key)
}

func TestPostgresOnlyAnAdminMakesAWorkerCode(t *testing.T) {
	_, _, h := newJoinFixture(t)
	id := strings.Repeat("a", 32)
	for _, call := range [][2]string{{"POST", "/v1/worker-codes"}, {"GET", "/v1/worker-codes/" + id}, {"GET", "/v1/joined-computers"}, {"DELETE", "/v1/joined-computers/desk"}} {
		if w := asMember(h, call[0], call[1], ""); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
			t.Errorf("a member: %s %s: %d %s", call[0], call[1], w.Code, w.Body)
		}
		for _, token := range []string{"", namedPrincipalToken("alice"), remoteTestSecret} {
			if w := principalRequest(h, call[0], call[1], "", token); w.Code < 400 || w.Code >= 500 {
				t.Errorf("token %q: %s %s: %d %s", token, call[0], call[1], w.Code, w.Body)
			}
		}
	}

	made := makeWorkerCode(t, h)
	if len(made.Code) != 14 || readWorkerCode(made.Code) == "" || made.Status != "waiting" || made.Address != "http://example.com" || made.Certificate != "" ||
		made.Command != "factory worker join http://example.com" || time.Until(made.ExpiresAt) > restjobs.WorkerCodeLifetime+time.Minute || time.Until(made.ExpiresAt) < restjobs.WorkerCodeLifetime-time.Minute {
		t.Fatalf("made %+v", made)
	}
	if other := makeWorkerCode(t, h); other.Code == made.Code || other.ID == made.ID {
		t.Fatalf("the same code twice: %+v", other)
	}
}

func TestPostgresAWorkerCodeSaysHowToReachAndTrustTheServer(t *testing.T) {
	_, _, h := newJoinFixture(t)
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	var broken error
	h.config.RemoteWorkerAPI.Certificate = func() (string, error) { return fingerprint, broken }
	ask := func(change func(*http.Request)) (int, workerCodeView) {
		r := httptest.NewRequest("POST", "/v1/worker-codes", nil)
		r.Host = "factory.example:8443"
		change(r)
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		var made workerCodeView
		_ = json.Unmarshal(w.Body.Bytes(), &made)
		return w.Code, made
	}
	for name, change := range map[string]func(*http.Request){
		"TLS here":         func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
		"TLS at the proxy": func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") },
		"the browser says": func(r *http.Request) { r.Header.Set("Origin", "https://factory.example:8443") },
	} {
		code, made := ask(change)
		if code != http.StatusCreated || made.Address != "https://factory.example:8443" || made.Certificate != fingerprint || made.Command != "factory worker join https://factory.example:8443 --certificate "+fingerprint {
			t.Errorf("%s: %d %+v", name, code, made)
		}
	}
	// zsh takes [::1] for a pattern of files.
	if _, made := ask(func(r *http.Request) { r.Host, r.TLS = "[::1]:8443", &tls.ConnectionState{} }); !strings.HasPrefix(made.Command, "factory worker join 'https://[::1]:8443' --certificate ") || strings.Contains(made.Command, made.Code) || made.Address != "https://[::1]:8443" {
		t.Errorf("an IPv6 address: %+v", made)
	}
	// Plain HTTP shows no certificate, and another site's Origin says nothing about this one.
	if code, made := ask(func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.example") }); code != http.StatusCreated || made.Address != "http://factory.example:8443" || made.Certificate != "" {
		t.Errorf("HTTP: %d %+v", code, made)
	}
	if code, _ := ask(func(r *http.Request) { r.Host = "factory.example;reboot" }); code != http.StatusBadRequest {
		t.Errorf("an address that is a command: %d", code)
	}
	broken = fmt.Errorf("gone")
	if code, _ := ask(func(r *http.Request) { r.TLS = &tls.ConnectionState{} }); code != http.StatusServiceUnavailable {
		t.Errorf("without its certificate file: %d", code)
	}
}

func TestPostgresJoinedComputersSaysWhenToOfferCodes(t *testing.T) {
	_, _, h := newJoinFixture(t)
	for host, local := range map[string]bool{"localhost:8443": true, "127.0.0.1": true, "[::1]": true, "factory.example": false} {
		r := httptest.NewRequest("GET", "/v1/joined-computers", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeAsDashboardOperator(w, r)
		var list struct {
			CanJoin   bool `json:"can_join"`
			LocalOnly bool `json:"local_only"`
		}
		if json.Unmarshal(w.Body.Bytes(), &list) != nil || !list.CanJoin || list.LocalOnly != local {
			t.Errorf("joined computers at %s: %d %s", host, w.Code, w.Body)
		}
	}
}

func TestPostgresAServerThatTakesNoComputersMakesNoCode(t *testing.T) {
	_, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.DashboardOperatorID = "admin"
	if w := asAdmin(h, "POST", "/v1/worker-codes", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"workers_off"`) {
		t.Errorf("without the repository local: %d %s", w.Code, w.Body)
	}
	if w := tryJoin(h, "K7QM-2XPD-9HTV", testWorkerKey("a"), "desk"); w.Code != http.StatusNotFound {
		t.Errorf("join without the repository local: %d %s", w.Code, w.Body)
	}
	h.config.RemoteWorkerAPI = nil
	takesComputers(h)
	if w := asAdmin(h, "POST", "/v1/worker-codes", ""); w.Code != http.StatusConflict {
		t.Errorf("without the Worker API: %d %s", w.Code, w.Body)
	}
	if w := asAdmin(h, "GET", "/v1/joined-computers", ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"can_join":false,"computers":[],"local_only":false}` {
		t.Errorf("list without the Worker API: %d %s", w.Code, w.Body)
	}
}

func TestPostgresAComputerJoinsOnce(t *testing.T) {
	var logged bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(writer) })
	_, db, h := newJoinFixture(t)
	status := func(id string) string {
		t.Helper()
		w := asAdmin(h, "GET", "/v1/worker-codes/"+id, "")
		logged.WriteString(w.Body.String())
		var view workerCodeView
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("status: %d %s", w.Code, w.Body)
		}
		return view.Status + " " + view.WorkerID
	}
	made, old := makeWorkerCode(t, h), makeWorkerCode(t, h)
	if got := status(made.ID); got != "waiting " {
		t.Fatalf("a new code is %q", got)
	}
	key := testWorkerKey("a")
	// A person can type it in small letters and without the lines.
	first := tryJoin(h, strings.ToLower(strings.ReplaceAll(made.Code, "-", "")), key, "Desk.Home.Arpa")
	if first.Code != http.StatusOK || strings.TrimSpace(first.Body.String()) != `{"repositories":["local"],"worker_id":"desk"}` {
		t.Fatalf("join: %d %s", first.Code, first.Body)
	}
	if got := status(made.ID); got != "used desk" {
		t.Fatalf("a used code is %q", got)
	}
	// The answer was lost: the same computer asks again.
	if again := tryJoin(h, made.Code, key, "desk"); again.Code != http.StatusOK || again.Body.String() != first.Body.String() {
		t.Fatalf("again: %d %s", again.Code, again.Body)
	}
	if _, err := db.Exec(`UPDATE factory_worker_codes SET expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, old.ID); err != nil {
		t.Fatal(err)
	}
	if got := status(old.ID); got != "expired " {
		t.Fatalf("an old code is %q", got)
	}
	wrong := made.Code[:12] + "22"
	if wrong == made.Code {
		wrong = made.Code[:12] + "33"
	}
	var same string
	for name, code := range map[string]string{"used": made.Code, "too old": old.Code, "nearly right": wrong, "nobody's": "2222-2222-2222", "no code": "; rm", "empty": ""} {
		w := tryJoin(h, code, testWorkerKey("b"), "desk")
		logged.WriteString(w.Body.String())
		same = cmp.Or(same, w.Body.String())
		if w.Code != http.StatusForbidden || w.Body.String() != same || !strings.Contains(same, `"code_refused"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := remoteRequest(h, "/v1/worker/probe", "", testWorkerKey("b")); w.Code != http.StatusUnauthorized {
		t.Fatalf("a refused key works: %d", w.Code)
	}
	logged.WriteString(asAdmin(h, "GET", "/v1/joined-computers", "").Body.String())
	logged.WriteString(asAdmin(h, "GET", "/v1/compute", "").Body.String())
	for _, secret := range []string{key, strings.Repeat("a", 64), made.Code, readWorkerCode(made.Code), old.Code, hashWorkerKey(key)} {
		if strings.Contains(logged.String(), secret) {
			t.Errorf("an answer or the log has %q", secret)
		}
	}
}

func TestPostgresTheJoinRouteIsSmallAndLimited(t *testing.T) {
	_, _, h := newJoinFixture(t)
	made := makeWorkerCode(t, h)
	for name, body := range map[string]string{
		"a big body":        `{"code":"` + strings.Repeat("A", maxWorkerJoinBytes) + `"}`,
		"another field":     fmt.Sprintf(`{"code":%q,"key":%q,"worker_id":"desk"}`, made.Code, testWorkerKey("a")),
		"a weak key":        fmt.Sprintf(`{"code":%q,"key":"secret"}`, made.Code),
		"no JSON":           `code`,
		"the shared secret": fmt.Sprintf(`{"code":%q,"key":%q}`, made.Code, remoteTestSecret),
	} {
		if w := remoteRequest(h, workerJoinPath, body, ""); w.Code < 400 || w.Code >= 500 || w.Code == http.StatusForbidden {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest("GET", workerJoinPath, nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", get.Code)
	}

	// Two addresses behind one proxy count apart.
	h.config.RemoteWorkerAPI.ClientAddress = func(r *http.Request) string { return r.Header.Get("X-Test-Address") }
	from := func(address, code string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", workerJoinPath, strings.NewReader(fmt.Sprintf(`{"code":%q,"key":%q,"name":"desk"}`, code, testWorkerKey("c"))))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Test-Address", address)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var last *httptest.ResponseRecorder
	for range 11 {
		last = from("192.0.2.1", "nonsense")
	}
	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" || !strings.Contains(last.Body.String(), `"too_many_tries"`) {
		t.Fatalf("the 11th wrong code: %d %s", last.Code, last.Body)
	}
	if w := from("192.0.2.2", "nonsense"); w.Code != http.StatusForbidden {
		t.Errorf("another address: %d", w.Code)
	}
	if w := from("192.0.2.1", made.Code); w.Code != http.StatusTooManyRequests || w.Body.String() != last.Body.String() {
		t.Errorf("the right code from the same address: %d %s", w.Code, w.Body)
	}
	if w := from("192.0.2.2", made.Code); w.Code != http.StatusOK {
		t.Errorf("the right code from another address: %d %s", w.Code, w.Body)
	}

	for range maxWorkerJoinsAtOnce {
		h.joins <- struct{}{}
	}
	if w := from("192.0.2.3", makeWorkerCode(t, h).Code); w.Code != http.StatusTooManyRequests {
		t.Errorf("a fifth computer at the same moment: %d", w.Code)
	}
}

func TestPostgresWrongCodesCountForAnAddressAndNotForAConnection(t *testing.T) {
	_, _, h := newJoinFixture(t)
	from := func(address, code string) int {
		r := httptest.NewRequest("POST", workerJoinPath, strings.NewReader(fmt.Sprintf(`{"code":%q,"key":%q,"name":"desk"}`, code, testWorkerKey("c"))))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = address
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for i := range 10 {
		if got := from(fmt.Sprintf("[2001:db8::1]:%d", 4000+i), "nonsense"); got != http.StatusForbidden {
			t.Fatalf("wrong code %d: %d", i, got)
		}
	}
	if got := from("[2001:db8::1]:5000", "nonsense"); got != http.StatusTooManyRequests {
		t.Errorf("the 11th from another port: %d", got)
	}
	if got := from("[2001:db8::2]:5000", "nonsense"); got != http.StatusForbidden {
		t.Errorf("another address: %d", got)
	}
}

// An idle computer with the shared secret is known to one server only, and a server forgets it when it starts again.
func TestPostgresAnIdleSharedComputerKeepsItsNameAtEveryServer(t *testing.T) {
	store, _, h := newJoinFixture(t)
	other := takesComputers(newPostgresRemoteWorkerHandler(t, store))
	claim := func(server *Handler, name string) {
		t.Helper()
		body := `{"claim_id":"claim-` + name + `","worker_id":"Desk","former_worker_ids":["Shelf"],"boot_id":"boot-one","repositories":["widget"]}`
		if w := remoteRequest(server, "/v1/worker/claims", body, remoteTestSecret); w.Code != http.StatusNoContent {
			t.Fatalf("the shared computer, %s: %d %s", name, w.Code, w.Body)
		}
	}
	claim(h, "before")
	for i, name := range []string{"desk", "shelf"} {
		if got := joinTestComputer(t, other, testWorkerKey(fmt.Sprint(i)), name); got != name+"-2" {
			t.Errorf("the new computer at the other server is %q", got)
		}
	}
	claim(h, "after")
	claim(other, "at-the-other")
}

func TestPostgresOneOfManyJoinsWinsOverTwoServers(t *testing.T) {
	store, _, h := newJoinFixture(t)
	other := takesComputers(newPostgresRemoteWorkerHandler(t, store))
	code := makeWorkerCode(t, h).Code
	var wait sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wait.Add(1)
		go func() {
			defer wait.Done()
			codes[i] = tryJoin([]*Handler{h, other}[i%2], code, testWorkerKey(fmt.Sprintf("%x", i)), "desk").Code
		}()
	}
	wait.Wait()
	won := 0
	for _, code := range codes {
		if code == http.StatusOK {
			won++
		} else if code != http.StatusForbidden {
			t.Errorf("a late computer: %d", code)
		}
	}
	if won != 1 {
		t.Fatalf("%d computers joined with one code: %v", won, codes)
	}
}

func TestPostgresAComputerWithAUsedNameGetsANumber(t *testing.T) {
	_, _, h := newJoinFixture(t)
	// A computer with the shared secret that never ran anything.
	if w := claimAs(h, remoteTestSecret, "Desk", "claim-shared"); w.Code != http.StatusNoContent {
		t.Fatalf("shared claim: %d %s", w.Code, w.Body)
	}
	if got := joinTestComputer(t, h, testWorkerKey("a"), "desk"); got != "desk-2" {
		t.Errorf("beside a shared computer: %q", got)
	}
	if got := joinTestComputer(t, h, testWorkerKey("b"), "desk"); got != "desk-3" {
		t.Errorf("the third: %q", got)
	}
	if w := claimAs(h, remoteTestSecret, "Desk", "claim-shared-2"); w.Code != http.StatusNoContent {
		t.Errorf("the shared computer lost its name: %d %s", w.Code, w.Body)
	}
	for given, want := range map[string]string{"": "computer", "Ärger!": "rger", "My Mac.local": "my-mac", "--": "computer", strings.Repeat("x", 80): strings.Repeat("x", 60)} {
		if got := joinedName(given); got != want {
			t.Errorf("name %q: %q, want %q", given, got, want)
		}
	}
}

// workerPaths are all the routes for Workers, so that a new one is in these tests from its first day.
func workerPaths(t *testing.T) []string {
	t.Helper()
	var paths []string
	for _, route := range routes {
		if route.callers&workerToken != 0 && route.path != "/v1/worker/probe" {
			path := strings.NewReplacer("{attempt}", "11111111-1111-4111-8111-111111111111", "{call?}", "take").Replace(route.path)
			if strings.Contains(path, "{") {
				t.Fatalf("give %s a value here", route.path)
			}
			paths = append(paths, path)
		}
	}
	if len(paths) < 15 {
		t.Fatalf("only %d Worker routes", len(paths))
	}
	return paths
}

func TestPostgresAKeyIsTiedToItsComputerOnEveryRoute(t *testing.T) {
	_, _, h := newJoinFixture(t)
	key, other := testWorkerKey("a"), testWorkerKey("b")
	desk, shelf := joinTestComputer(t, h, key, "desk"), joinTestComputer(t, h, other, "shelf")
	if w := remoteRequest(h, "/v1/worker/probe", "", key); w.Code != http.StatusNoContent {
		t.Fatalf("probe with the new key: %d %s", w.Code, w.Body)
	}
	for _, path := range workerPaths(t) {
		for name, body := range map[string]string{
			"another joined computer": fmt.Sprintf(`{"worker_id":%q}`, shelf),
			"a shared computer":       `{"worker_id":"worker-one"}`,
			"other letters":           fmt.Sprintf(`{"worker_id":%q}`, strings.ToUpper(desk)),
			"its name, then another":  fmt.Sprintf(`{"worker_id":%q,"Worker_ID":%q}`, desk, shelf),
			"a former name":           fmt.Sprintf(`{"worker_id":%q,"former_worker_ids":[%q]}`, desk, "worker-one"),
			"no computer":             `{}`,
			"two values":              fmt.Sprintf(`{"worker_id":%q}{"worker_id":%q}`, desk, shelf),
		} {
			w := remoteRequest(h, path, body, key)
			if path == workerCleanupPath && name == "no computer" {
				continue // It names a ticket. See the test of the cleanup.
			}
			if name == "two values" && w.Code == http.StatusBadRequest {
				continue // It is refused before anybody asks who it is.
			}
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), testWrongComputer) {
				t.Errorf("%s as %s: %d %s", path, name, w.Code, w.Body)
			}
		}
		if w := remoteRequest(h, path, fmt.Sprintf(`{"worker_id":%q}`, desk), key); strings.Contains(w.Body.String(), testWrongComputer) || w.Code == http.StatusUnauthorized {
			t.Errorf("%s as itself: %d %s", path, w.Code, w.Body)
		}
		if w := remoteRequest(h, path, fmt.Sprintf(`{"worker_id":%q}`, desk), testWorkerKey("f")); w.Code != http.StatusUnauthorized {
			t.Errorf("%s with an unknown key: %d %s", path, w.Code, w.Body)
		}
		// The shared secret does all it did, but not under the name of a computer that joined.
		for _, body := range []string{fmt.Sprintf(`{"worker_id":%q}`, desk), fmt.Sprintf(`{"worker_id":%q}`, strings.ToUpper(desk)), fmt.Sprintf(`{"worker_id":"worker-one","former_worker_ids":[%q]}`, desk)} {
			if w := remoteRequest(h, path, body, remoteTestSecret); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), testWrongComputer) {
				t.Errorf("%s: the shared secret with %s: %d %s", path, body, w.Code, w.Body)
			}
		}
		if w := remoteRequest(h, path, `{"worker_id":"worker-one"}`, remoteTestSecret); strings.Contains(w.Body.String(), testWrongComputer) || w.Code == http.StatusUnauthorized {
			t.Errorf("%s: the shared secret as before: %d %s", path, w.Code, w.Body)
		}
	}
}

func claimedBy(t *testing.T, h *Handler, key, worker, claim string) postgresHTTPWorkerClaim {
	t.Helper()
	w := claimAs(h, key, worker, claim)
	var got postgresHTTPWorkerClaim
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Attempt.WorkerID != worker {
		t.Fatalf("claim of %s: %d %s", worker, w.Code, w.Body)
	}
	return got
}

func attemptBody(claim postgresHTTPWorkerClaim, worker string) string {
	return fmt.Sprintf(`{"generation":%d,"owner_token":%q,"worker_id":%q,"boot_id":%q}`, claim.Attempt.Generation, claim.Attempt.OwnerToken, worker, claim.Attempt.BootID)
}

func TestPostgresARemovedComputerStopsInTheMiddleOfItsRun(t *testing.T) {
	store, db, h := newJoinFixture(t)
	restarted := takesComputers(newPostgresRemoteWorkerHandler(t, store))
	key, other := testWorkerKey("a"), testWorkerKey("b")
	desk, shelf := joinTestComputer(t, h, key, "desk"), joinTestComputer(t, h, other, "shelf")
	for _, id := range []string{"one", "two", "three"} {
		if _, _, err := store.AdmitAs(id, "admin", restjobs.Request{Repository: "widget", Task: "Work"}); err != nil {
			t.Fatal(err)
		}
	}
	lost, kept, shared := claimedBy(t, h, key, desk, "claim-a"), claimedBy(t, h, other, shelf, "claim-b"), claimedBy(t, h, remoteTestSecret, "worker-one", "claim-c")
	beat := func(h *Handler, key string, claim postgresHTTPWorkerClaim, as string) int {
		return remoteRequest(h, "/v1/worker/attempts/"+claim.Job.ID+"/heartbeat", attemptBody(claim, as), key).Code
	}
	// Even with all that the run's own computer knows, another one cannot touch it.
	if code := beat(h, key, kept, desk); code < 400 || code >= 500 {
		t.Errorf("a heartbeat for the run of another computer: %d", code)
	}
	if w := remoteRequest(h, "/v1/worker/attempts/"+kept.Job.ID+"/finish", postgresHTTPFinishBody(kept), key); w.Code != http.StatusForbidden {
		t.Errorf("the end of the run of another computer: %d %s", w.Code, w.Body)
	}
	// A server that started again, or a second one, knows the keys as well.
	if code := beat(restarted, key, lost, desk); code >= 300 {
		t.Fatalf("heartbeat at the other server: %d", code)
	}

	listed := asAdmin(h, "GET", "/v1/joined-computers", "").Body.String()
	if !strings.Contains(listed, `"id":"desk"`) || !strings.Contains(listed, `"id":"shelf"`) || strings.Contains(listed, "worker-one") || !strings.Contains(listed, `"online":true`) {
		t.Errorf("the list: %s", listed)
	}
	if w := asAdmin(h, "DELETE", "/v1/joined-computers/"+desk, ""); w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if w := asAdmin(h, "DELETE", "/v1/joined-computers/"+desk, ""); w.Code != http.StatusNotFound {
		t.Errorf("remove again: %d", w.Code)
	}
	if w := asAdmin(h, "DELETE", "/v1/joined-computers/worker-one", ""); w.Code != http.StatusNotFound {
		t.Errorf("remove a shared computer: %d", w.Code)
	}
	for _, server := range []*Handler{h, restarted} {
		if code := beat(server, key, lost, desk); code != http.StatusUnauthorized {
			t.Errorf("heartbeat of a removed computer: %d", code)
		}
		if w := remoteRequest(server, "/v1/worker/attempts/"+lost.Job.ID+"/finish", postgresHTTPFinishBody(lost), key); w.Code != http.StatusUnauthorized {
			t.Errorf("result of a removed computer: %d", w.Code)
		}
		if w := claimAs(server, key, desk, "claim-late"); w.Code != http.StatusUnauthorized {
			t.Errorf("claim of a removed computer: %d", w.Code)
		}
	}
	// Nobody has the lease any more, so the run ends as that of a lost Worker.
	if _, err := db.Exec(`UPDATE factory_rest_worker_ownership SET lease_until=clock_timestamp()-interval '1 second' WHERE job_id=$1`, lost.Job.ID); err != nil {
		t.Fatal(err)
	}
	if !store.RecoveryNeeded(lost.Job.ID) || store.RecoveryNeeded(kept.Job.ID) {
		t.Error("the run of the removed computer is not lost, or that of another one is")
	}
	for key, claim := range map[string]postgresHTTPWorkerClaim{other: kept, remoteTestSecret: shared} {
		if w := remoteRequest(h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", postgresHTTPFinishBody(claim), key); w.Code >= 300 {
			t.Errorf("another computer could not go on: %d %s", w.Code, w.Body)
		}
	}
	if listed := asAdmin(h, "GET", "/v1/joined-computers", "").Body.String(); strings.Contains(listed, `"desk"`) || !strings.Contains(listed, `"shelf"`) {
		t.Errorf("the list afterwards: %s", listed)
	}
	// The name stays with the runs it has. A computer that joins again gets a new one.
	if got := joinTestComputer(t, h, testWorkerKey("c"), "desk"); got != "desk-2" {
		t.Errorf("joined again as %q", got)
	}
	if w := claimAs(h, remoteTestSecret, desk, "claim-name"); w.Code != http.StatusForbidden {
		t.Errorf("the shared secret took the name of a removed computer: %d", w.Code)
	}
}

func TestPostgresAComputerHearsOnlyOfTicketsItWorkedOn(t *testing.T) {
	store, _, h := newJoinFixture(t)
	key, other := testWorkerKey("a"), testWorkerKey("b")
	desk, _ := joinTestComputer(t, h, key, "desk"), joinTestComputer(t, h, other, "shelf")
	ticket, _, err := store.AdmitThreadAs("ticket", "admin", restjobs.Request{Repository: "widget", Task: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	var claim postgresHTTPWorkerClaim
	claimed := remoteRequest(h, "/v1/worker/claims", fmt.Sprintf(`{"claim_id":"claim-a","worker_id":%q,"boot_id":"boot-one","repositories":["widget"]}`, desk), key)
	if claimed.Code != http.StatusOK || json.Unmarshal(claimed.Body.Bytes(), &claim) != nil {
		t.Fatalf("claim: %d %s", claimed.Code, claimed.Body)
	}
	if w := remoteRequest(h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", postgresHTTPFinishBody(claim), key); w.Code >= 300 {
		t.Fatalf("finish: %d %s", w.Code, w.Body)
	}
	if _, err := store.CompleteThreadAs(ticket.Thread.ID, "admin", true); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"id":%q}`, ticket.Thread.ID)
	shared := remoteRequest(h, workerCleanupPath, body, remoteTestSecret)
	if shared.Code != http.StatusOK {
		t.Fatalf("cleanup with the shared secret: %d %s", shared.Code, shared.Body)
	}
	if w := remoteRequest(h, workerCleanupPath, body, key); w.Code != shared.Code || w.Body.String() != shared.Body.String() {
		t.Errorf("cleanup on its own computer: %d %s", w.Code, w.Body)
	}
	if w := remoteRequest(h, workerCleanupPath, body, other); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Errorf("cleanup on another computer: %d %s", w.Code, w.Body)
	}
	if ran, err := store.JobsOfWorker(context.Background(), desk, []string{claim.Job.ID}); err != nil || len(ran) != 1 {
		t.Errorf("its jobs: %v %v", ran, err)
	}
}

func TestPostgresAJoinedComputerReportsOnlyItsOwnFolders(t *testing.T) {
	_, _, h := newJoinFixture(t)
	key := testWorkerKey("a")
	desk := joinTestComputer(t, h, key, "desk")
	h.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "site", State: "ready", Versioned: true}}})
	w := remoteRequest(h, folderSyncPath, fmt.Sprintf(`{"worker_id":%q,"boot_id":"boot-two","projects":[{"name":"site","state":"ready","versioned":true},{"name":"garden","state":"ready","versioned":true}],"truncated":false,"results":[],"published":[{"job_id":"11111111-1111-4111-8111-111111111111","project":"site"}]}`, desk), key)
	if w.Code != http.StatusOK {
		t.Fatalf("report: %d %s", w.Code, w.Body)
	}
	h.folders.mu.Lock()
	defer h.folders.mu.Unlock()
	for name, want := range map[string]string{"site": "worker-one", "garden": desk} {
		if holder, _ := h.folders.holderLocked(name); holder != want {
			t.Errorf("%s is on %q, want %q", name, holder, want)
		}
	}
}

// Two computers tell of a folder that nobody had, at the same moment: one of them has it.
func TestPostgresOneOfTwoComputersGetsANewFolder(t *testing.T) {
	_, _, h := newJoinFixture(t)
	keys := []string{testWorkerKey("a"), testWorkerKey("b")}
	names := []string{joinTestComputer(t, h, keys[0], "desk"), joinTestComputer(t, h, keys[1], "shelf")}
	for round := range 150 {
		folder := fmt.Sprintf("site-%d", round)
		start := make(chan struct{})
		var wait sync.WaitGroup
		for i := range names {
			wait.Go(func() {
				<-start
				if w := remoteRequest(h, folderSyncPath, fmt.Sprintf(`{"worker_id":%q,"boot_id":"boot","projects":[{"name":%q,"state":"ready","versioned":true}],"truncated":false,"results":[]}`, names[i], folder), keys[i]); w.Code != http.StatusOK {
					t.Errorf("report: %d %s", w.Code, w.Body)
				}
			})
		}
		close(start)
		wait.Wait()
		h.folders.mu.Lock()
		has := len(h.folders.workers[names[0]].projects) + len(h.folders.workers[names[1]].projects)
		h.folders.mu.Unlock()
		if has != 1 {
			t.Fatalf("round %d: %d computers have the new folder", round, has)
		}
	}
}

func TestOnlyTheTakerAnswersForAFolderAction(t *testing.T) {
	now := time.Now()
	folders := newFolderRegistry(func() time.Time { return now })
	report := func(worker string, results ...folderResultDTO) folderSyncResponse {
		return folders.sync(folderSyncRequest{WorkerID: worker, BootID: "boot", Projects: []FolderProject{{Name: map[string]string{"desk": "site", "shelf": "garden"}[worker], State: "ready", Versioned: true}}, Results: results})
	}
	report("desk")
	report("shelf")
	folders.mu.Lock()
	action := &folderAction{ID: "act-1", Kind: "commit", Alias: "site", Status: "queued", CreatedAt: now, UpdatedAt: now}
	folders.actions = append(folders.actions, action)
	folders.mu.Unlock()
	if got := report("desk"); len(got.Actions) != 1 {
		t.Fatalf("the action was not given: %+v", got)
	}
	report("shelf", folderResultDTO{ID: "act-1", OK: true})
	if action.Status != "running" {
		t.Fatalf("another computer ended the action: %s", action.Status)
	}
	report("desk", folderResultDTO{ID: "act-1", OK: true})
	if action.Status != "done" {
		t.Fatalf("its own computer could not end it: %s", action.Status)
	}
}

func TestOnlyTheTakerAnswersANotebookCall(t *testing.T) {
	now := time.Now()
	n := newNotebookRegistry(func() time.Time { return now })
	mine := func(string, string) bool { return true }
	n.sync(notebookSyncRequest{WorkerID: "desk", BootID: "boot"}, mine)
	op, err := n.enqueue("tree", "plan", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := n.sync(notebookSyncRequest{WorkerID: "desk", BootID: "boot"}, mine); len(got.Ops) != 1 {
		t.Fatalf("the call was not given: %+v", got)
	}
	n.sync(notebookSyncRequest{WorkerID: "shelf", BootID: "boot", Results: []notebookResultDTO{{ID: op.id, OK: true, Data: json.RawMessage(`"false"`)}}}, mine)
	if len(op.result.data) != 0 {
		t.Fatal("another computer answered the call")
	}
	n.sync(notebookSyncRequest{WorkerID: "desk", BootID: "boot", Results: []notebookResultDTO{{ID: op.id, OK: true, Data: json.RawMessage(`"true"`)}}}, mine)
	if string(op.result.data) != `"true"` {
		t.Fatalf("its own computer could not answer: %s", op.result.data)
	}
}

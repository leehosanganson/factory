package restapi

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
)

// A computer joins with a code that an admin made, and gets a key of its own. Every Worker request with that key is tied to
// that computer here, in one place, before a handler uses what the request says. The shared secret still works for the
// computers that have it.

const (
	workerJoinPath    = "/v1/worker/join"
	workerCleanupPath = "/v1/worker/cleanup"
	// A code has three groups of four of these characters, without the ones that look alike. The first group only finds the
	// code. The other two are 40 random bits.
	workerCodeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	workerCodeGroup    = 4
	workerCodeLength   = 3 * workerCodeGroup
	workerKeyPrefix    = "fwk_"

	maxWorkerJoinBytes   = 2 << 10
	workerJoinReadTime   = 5 * time.Second
	maxWorkerJoinsAtOnce = 4
	// Room for a number behind the name, and for a container's suffix.
	maxJoinedNameLength = 60
	joinedRepository    = "local"
)

var (
	workerKeyPattern     = regexp.MustCompile(`^fwk_[0-9a-f]{64}$`)
	workerAddressPattern = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:[0-9]{1,5})?$`)
	unusableNameRunes    = regexp.MustCompile(`[^a-z0-9]+`)
)

func (h *Handler) workerKeys() (restjobs.WorkerKeyStore, bool) {
	if h.config.RemoteWorkerAPI == nil {
		return nil, false
	}
	store, ok := h.config.RemoteWorkerAPI.Store.(restjobs.WorkerKeyStore)
	return store, ok
}

func hashWorkerKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// hashWorkerCode hashes a code under the shared Worker secret, which the database does not have. A code is short, so a plain
// hash of it could be guessed.
func (c *RemoteWorkerAPIConfig) hashWorkerCode(code string) string {
	if c.HashCode != nil {
		return c.HashCode(code)
	}
	mac := hmac.New(sha256.New, c.Secret)
	mac.Write([]byte(code))
	return hex.EncodeToString(mac.Sum(nil))
}

func newWorkerCode() string {
	random := make([]byte, workerCodeLength)
	_, _ = rand.Read(random) // It never fails.
	for i := range random {
		random[i] = workerCodeAlphabet[int(random[i])%len(workerCodeAlphabet)]
	}
	return string(random)
}

func showWorkerCode(code string) string {
	return code[:workerCodeGroup] + "-" + code[workerCodeGroup:2*workerCodeGroup] + "-" + code[2*workerCodeGroup:]
}

// readWorkerCode takes a code as a person types it. It is empty when it cannot be one.
func readWorkerCode(typed string) string {
	code := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(typed))
	if len(code) != workerCodeLength || strings.Trim(code, workerCodeAlphabet) != "" {
		return ""
	}
	return code
}

type workerCodeView struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
	WorkerID  string    `json:"worker_id,omitempty"`
	// These are only in the answer that made the code.
	Code        string `json:"code,omitempty"`
	Address     string `json:"address,omitempty"`
	Certificate string `json:"certificate,omitempty"`
	Command     string `json:"command,omitempty"`
}

func workerKeysAway(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "service_unavailable", "The computers could not be read. Try again.")
}

// createWorkerCode makes a code with which one computer can join, and the line to run there.
func createWorkerCode(h *Handler, c routeCall) {
	c.w.Header().Set("Cache-Control", "no-store")
	store, ok := h.workerKeys()
	if !ok {
		writeError(c.w, http.StatusConflict, "workers_off", "This server takes no other computers. Turn on remote_worker_api in its settings first.")
		return
	}
	if _, offered := h.config.RepositoryAliases[joinedRepository]; !offered {
		writeError(c.w, http.StatusConflict, "workers_off", "This server has no repository \"local\" in its settings, which every computer that joins needs.")
		return
	}
	address := serverAddress(c.r)
	if address == "" {
		writeError(c.w, http.StatusBadRequest, "invalid_request", "The address of this server is not clear from the request.")
		return
	}
	certificate := ""
	if read := h.config.RemoteWorkerAPI.Certificate; read != nil && strings.HasPrefix(address, "https:") {
		var err error
		if certificate, err = read(); err != nil {
			writeError(c.w, http.StatusServiceUnavailable, "service_unavailable", "The certificate file of this server could not be read. Check remote_worker_api.certificate_file.")
			return
		}
	}
	id, err := randomHex()
	if err != nil {
		workerKeysAway(c.w)
		return
	}
	var code string
	var ends time.Time
	// Another code can have the same first group.
	for range 5 {
		code = newWorkerCode()
		ends, err = store.CreateWorkerCode(c.r.Context(), restjobs.WorkerCode{ID: id, Prefix: code[:workerCodeGroup], Hash: h.config.RemoteWorkerAPI.hashWorkerCode(code), CreatedBy: c.caller.ID})
		if !errors.Is(err, restjobs.ErrNotFound) {
			break
		}
	}
	if errors.Is(err, restjobs.ErrWorkerCodesFull) {
		writeError(c.w, http.StatusConflict, "too_many", "Too many codes wait for a computer. Use one of them, or wait 15 minutes.")
		return
	}
	if err != nil {
		workerKeysAway(c.w)
		return
	}
	shown := showWorkerCode(code)
	// Without the code, which everybody on that computer could read in the command while it runs. The command asks for it.
	command := "factory worker join " + restserver.ShellWord(address)
	if certificate != "" {
		command += " --certificate " + certificate
	}
	writeJSON(c.w, http.StatusCreated, workerCodeView{ID: id, Status: "waiting", ExpiresAt: ends, Code: shown, Address: address, Certificate: certificate, Command: command})
}

// serverAddress is where the admin's browser or program reached this server. It only goes back to that admin.
func serverAddress(r *http.Request) string {
	if !workerAddressPattern.MatchString(r.Host) {
		return ""
	}
	if origin, err := url.Parse(r.Header.Get("Origin")); err == nil && origin.Host == r.Host && (origin.Scheme == "https" || origin.Scheme == "http") {
		return origin.Scheme + "://" + r.Host
	}
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func getWorkerCode(h *Handler, c routeCall) {
	store, ok := h.workerKeys()
	if !ok {
		writeNotFound(c.w)
		return
	}
	code, err := store.WorkerCode(c.r.Context(), c.params["id"])
	if errors.Is(err, restjobs.ErrNotFound) {
		writeNotFound(c.w)
		return
	}
	if err != nil {
		workerKeysAway(c.w)
		return
	}
	view := workerCodeView{ID: code.ID, Status: "waiting", ExpiresAt: code.ExpiresAt, WorkerID: code.WorkerID}
	if code.WorkerID != "" {
		view.Status = "used"
	} else if code.Expired {
		view.Status = "expired"
	}
	writeJSON(c.w, http.StatusOK, view)
}

type joinedComputerView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	JoinedAt   time.Time  `json:"joined_at"`
	Online     bool       `json:"online"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

func listJoinedComputers(h *Handler, c routeCall) {
	views := []joinedComputerView{}
	store, enabled := h.workerKeys()
	if enabled {
		joined, err := store.JoinedWorkers(c.r.Context())
		if err != nil {
			workerKeysAway(c.w)
			return
		}
		h.harness.mu.Lock()
		for _, worker := range joined {
			record := h.harness.compute[worker.ID]
			view := joinedComputerView{ID: worker.ID, Name: cmp.Or(record.name, worker.ID), JoinedAt: worker.JoinedAt, Online: h.workerThereLocked(worker.ID)}
			if !record.seen.IsZero() {
				seen := record.seen.UTC()
				view.LastSeenAt = &seen
			}
			views = append(views, view)
		}
		h.harness.mu.Unlock()
	}
	_, local := h.config.RepositoryAliases[joinedRepository]
	writeJSON(c.w, http.StatusOK, map[string]any{
		"computers": views, "can_join": enabled && local, "local_only": loopbackOrigin(serverAddress(c.r)),
	})
}

// removeJoinedComputer ends the key of a computer. A run it has now ends like that of any Worker that is gone: nothing of it
// is accepted any more, and its lease runs out.
func removeJoinedComputer(h *Handler, c routeCall) {
	store, ok := h.workerKeys()
	if !ok {
		writeNotFound(c.w)
		return
	}
	id := c.params["id"]
	if err := store.RemoveJoinedWorker(c.r.Context(), id); errors.Is(err, restjobs.ErrNotFound) {
		writeNotFound(c.w)
		return
	} else if err != nil {
		workerKeysAway(c.w)
		return
	}
	h.folders.forgetWorker(id)
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	h.forgetWorkerLocked(id)
	// Its agents stay, and so does the name a person gave the computer that they belong to.
	if record, known := h.harness.compute[id]; known && !h.hasMadeAgentsLocked(id) {
		delete(h.harness.compute, id)
		if record.kept() && h.saveHarnessLocked() != nil {
			h.setComputeLocked(id, record) // The key has ended all the same. Only the name is still in the list of computers.
		}
	}
	c.w.WriteHeader(http.StatusNoContent)
}

func (f *folderRegistry) forgetWorker(id string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.workers, id)
	delete(f.lastKnown, id)
	f.joinReportsLocked(nil, f.now())
}

// joinWorker trades a code for a key. It is the only Worker route without sign-in, so it says little: a code that is wrong,
// used or too old gets the same answer.
func joinWorker(h *Handler, c routeCall) {
	c.w.Header().Set("Cache-Control", "no-store")
	store, ok := h.workerKeys()
	if _, offered := h.config.RepositoryAliases[joinedRepository]; !ok || !offered {
		writeNotFound(c.w)
		return
	}
	_ = http.NewResponseController(c.w).SetReadDeadline(time.Now().Add(workerJoinReadTime))
	var input struct {
		Code string `json:"code"`
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	if !decodeRemoteWorkerJSON(c.w, c.r, &input, maxWorkerJoinBytes) {
		return
	}
	if !workerKeyPattern.MatchString(input.Key) {
		writeError(c.w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	busy := func() {
		c.w.Header().Set("Retry-After", "60")
		writeError(c.w, http.StatusTooManyRequests, "too_many_tries", "Too many tries. Wait 15 minutes, and then ask for a new code.")
	}
	select {
	case h.joins <- struct{}{}:
		defer func() { <-h.joins }()
	default:
		busy()
		return
	}
	// What is not a code still counts as a wrong one.
	code := cmp.Or(readWorkerCode(input.Code), strings.Repeat("-", workerCodeLength))
	// Without the port, which is another one for each connection.
	address, _, err := net.SplitHostPort(c.r.RemoteAddr)
	if err != nil {
		address = c.r.RemoteAddr
	}
	if h.config.RemoteWorkerAPI.ClientAddress != nil {
		address = h.config.RemoteWorkerAPI.ClientAddress(c.r)
	}
	id, err := store.JoinWorker(c.r.Context(), restjobs.WorkerJoin{
		Prefix: code[:workerCodeGroup], CodeHash: h.config.RemoteWorkerAPI.hashWorkerCode(code), KeyHash: hashWorkerKey(input.Key),
		Name: joinedName(input.Name), Taken: h.knownComputerNames(), Address: address,
	})
	switch {
	case errors.Is(err, restjobs.ErrWorkerCodeRefused):
		writeError(c.w, http.StatusForbidden, "code_refused", "The code is wrong, was already used, or is older than 15 minutes.")
	case errors.Is(err, restjobs.ErrWorkerCodeLimited):
		busy()
	case err != nil:
		workerKeysAway(c.w)
	default:
		writeJSON(c.w, http.StatusOK, map[string]any{"worker_id": id, "repositories": []string{joinedRepository}})
	}
}

// joinedName makes a usable name of what a computer calls itself.
func joinedName(name string) string {
	name, _, _ = strings.Cut(strings.ToLower(name), ".")
	name = strings.Trim(unusableNameRunes.ReplaceAllString(name, "-"), "-")
	if len(name) > maxJoinedNameLength {
		name = strings.TrimRight(name[:maxJoinedNameLength], "-")
	}
	return cmp.Or(name, "computer")
}

// knownComputerNames are more names, in lower case, that would be confusing for a new computer: those an admin gave, and the
// computers of agents. The IDs that Workers use are in the store, which decides.
func (h *Handler) knownComputerNames() map[string]bool {
	known := map[string]bool{}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for id := range h.harness.isolation {
		known[strings.ToLower(id)] = true
	}
	for id, record := range h.harness.compute {
		known[strings.ToLower(id)], known[strings.ToLower(record.name)] = true, true
	}
	for _, agent := range h.harness.agents {
		known[strings.ToLower(agent.created.worker)] = true
	}
	return known
}

// workerCaller is who sent a Worker request. It is in the request's context.
type workerCaller struct {
	// joined is the computer whose own key was used. It is empty for the shared secret.
	joined string
	store  restjobs.WorkerKeyStore
}

type workerCallerKey struct{}

func callerOf(r *http.Request) workerCaller {
	caller, _ := r.Context().Value(workerCallerKey{}).(workerCaller)
	return caller
}

// authenticateWorker answers a request without a good credential itself. The key is read from the store each time, so a
// removed computer stops at its next request in every server process.
func (h *Handler) authenticateWorker(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	config := h.config.RemoteWorkerAPI
	refused := func() (*http.Request, bool) {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "Worker authentication is required.")
		return nil, false
	}
	if config == nil || config.Store == nil {
		return refused()
	}
	store, _ := h.workerKeys()
	caller := workerCaller{store: store}
	if !authenticateRemoteWorker(r, config.Secret, config.Authenticate) {
		var key string
		if store == nil || !authenticateRemoteWorker(r, nil, func(token string) bool { key = token; return workerKeyPattern.MatchString(token) }) {
			return refused()
		}
		id, err := store.WorkerKeyOwner(r.Context(), hashWorkerKey(key))
		if errors.Is(err, restjobs.ErrNotFound) {
			return refused()
		}
		if err != nil {
			workerKeysAway(w)
			return nil, false
		}
		caller.joined = id
	}
	return r.WithContext(context.WithValue(r.Context(), workerCallerKey{}, caller)), true
}

// workerMaySay checks the computer that a Worker's request names, for decodeRemoteWorkerJSON, through which every Worker
// request goes, except remoteCheckout, which names it in a header. With its own key a computer can only name itself. With the shared secret it cannot name one that joined.
// It answers a refused request itself.
func workerMaySay(w http.ResponseWriter, r *http.Request, body []byte) bool {
	caller := callerOf(r)
	if caller.store == nil {
		return true
	}
	refused := func() bool {
		writeError(w, http.StatusForbidden, "wrong_computer", "This key belongs to another computer.")
		return false
	}
	// The handler decodes the same bytes with the same rules, so it finds the same computer.
	var named struct {
		WorkerID string   `json:"worker_id"`
		Former   []string `json:"former_worker_ids"`
	}
	err := json.Unmarshal(body, &named)
	if caller.joined != "" {
		// This one names a ticket and no computer. Its handler asks ranByCaller.
		if r.URL.Path == workerCleanupPath && named.WorkerID == "" {
			return true
		}
		if err != nil || named.WorkerID != caller.joined || len(named.Former) > 0 {
			return refused()
		}
		return true
	}
	ids := slices.DeleteFunc(append(named.Former, named.WorkerID), func(id string) bool { return !remoteWorkerIDPattern.MatchString(id) })
	free, err := caller.store.NameSharedWorker(r.Context(), ids)
	if err != nil {
		workerKeysAway(w)
		return false
	}
	return free || refused()
}

// ranByCaller leaves those jobs that the computer of this request ran. With the shared secret it leaves all.
func ranByCaller(r *http.Request, jobs []string) ([]string, error) {
	caller := callerOf(r)
	if caller.joined == "" {
		return jobs, nil
	}
	return caller.store.JobsOfWorker(r.Context(), caller.joined, jobs)
}

// limitFolderReport takes out of a joined computer's report the results of jobs it did not run. What it says of a folder that
// another computer has now is taken out by folderRegistry.sync. It answers a failed request itself.
func (h *Handler) limitFolderReport(w http.ResponseWriter, r *http.Request, request *folderSyncRequest) bool {
	caller := callerOf(r)
	if caller.joined == "" {
		return true
	}
	jobs := make([]string, len(request.Published))
	for i, published := range request.Published {
		jobs[i] = published.JobID
	}
	ran, err := ranByCaller(r, jobs)
	if err != nil {
		workerKeysAway(w)
		return false
	}
	request.Published = slices.DeleteFunc(request.Published, func(published folderPublishedDTO) bool { return !slices.Contains(ran, published.JobID) })
	request.ownFoldersOnly = true
	return true
}

package gateway

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GrantRequest is the admin API's request to issue a token: the attempt, the
// providers it may call, its lifetime, its budget, and the provider keys for
// this grant only. Its formatting never shows the keys.
type GrantRequest struct {
	JobID      string     `json:"job_id"`
	Generation int64      `json:"generation"`
	Providers  []Provider `json:"providers"`
	TTLSeconds int64      `json:"ttl_seconds"`
	// MaxRequests and MaxRequestBytes default to the admin API's defaults
	// when zero.
	MaxRequests     int                 `json:"max_requests,omitempty"`
	MaxRequestBytes int64               `json:"max_bytes,omitempty"`
	Keys            map[Provider]string `json:"keys,omitempty"`
	// Tunnel asks for a tunnel grant; see Grant.Tunnel. It must not come
	// with Keys.
	Tunnel bool `json:"tunnel,omitempty"`
}

func (r GrantRequest) String() string {
	keys := make([]string, 0, len(r.Keys))
	for provider := range r.Keys {
		keys = append(keys, string(provider))
	}
	slices.Sort(keys)
	return fmt.Sprintf("grant request job=%s generation=%d providers=%v ttl=%ds max_requests=%d max_request_bytes=%d keys_for=%v tunnel=%t",
		r.JobID, r.Generation, r.Providers, r.TTLSeconds, r.MaxRequests, r.MaxRequestBytes, keys, r.Tunnel)
}

func (r GrantRequest) GoString() string { return r.String() }

// IssuedGrant is the admin API's reply to a GrantRequest.
type IssuedGrant struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Budget is what is left of a grant when it is revoked.
type Budget struct {
	Requests int
	Bytes    int64
}

// revokeReply is the admin API's reply to a revoke that ended a grant. An older
// gateway sends no body.
type revokeReply struct {
	RequestsLeft *int   `json:"requests_left,omitempty"`
	BytesLeft    *int64 `json:"bytes_left,omitempty"`
}

// Health is the admin API's health reply: the providers the gateway has an
// upstream for.
type Health struct {
	Status    string     `json:"status"`
	Providers []Provider `json:"providers"`
}

// AdminConfig configures the admin API.
type AdminConfig struct {
	// Secret is the bearer secret every admin call must present: at least 32
	// printable characters without spaces.
	Secret string
	// DefaultMaxRequests and DefaultMaxRequestBytes are a grant's budget when
	// the request names none. Defaults: 2,000 requests and 256 MiB.
	DefaultMaxRequests     int
	DefaultMaxRequestBytes int64
}

const (
	adminBodyLimit = 64 << 10
	maxGrantTTL    = 24 * time.Hour
	// After adminMaxFailures failed authentications within
	// adminFailureWindow, the admin API refuses every call for
	// adminCooldown, the right secret included, so guessing gains nothing.
	adminMaxFailures   = 20
	adminFailureWindow = time.Minute
	adminCooldown      = time.Minute
	// settleTimeout bounds how long a revoke waits for the grant's in-flight
	// requests, which the revoke has just stopped.
	settleTimeout = 2 * time.Second
)

// AdminHandler returns the admin API: issue and revoke grants, and health.
// Serve it on its own listener, reachable only by the worker; never on the
// sandbox network. Every call needs the bearer secret, and repeated failures
// make it refuse all calls for a while.
func (gw *Gateway) AdminHandler(cfg AdminConfig) (http.Handler, error) {
	return gw.adminHandler(cfg, time.Now)
}

func (gw *Gateway) adminHandler(cfg AdminConfig, now func() time.Time) (http.Handler, error) {
	if len(cfg.Secret) < 32 || !keyPattern.MatchString(cfg.Secret) {
		return nil, errors.New("gateway admin secret must be at least 32 printable characters without spaces")
	}
	if cfg.DefaultMaxRequests < 0 || cfg.DefaultMaxRequestBytes < 0 {
		return nil, errors.New("gateway default budgets must not be negative")
	}
	a := &admin{
		gw:           gw,
		secretHash:   sha256.Sum256([]byte(cfg.Secret)),
		maxRequests:  cmp.Or(cfg.DefaultMaxRequests, 2000),
		maxReqBytes:  cmp.Or(cfg.DefaultMaxRequestBytes, 256<<20),
		providerList: gw.providerList(),
		now:          now,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", a.health)
	mux.HandleFunc("/v1/grants", a.issue)
	mux.HandleFunc("/v1/grants/revoke", a.revoke)
	return a.authenticate(mux), nil
}

type admin struct {
	gw           *Gateway
	secretHash   [sha256.Size]byte
	maxRequests  int
	maxReqBytes  int64
	providerList []Provider
	now          func() time.Time

	// Guarded by mu.
	mu           sync.Mutex
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
}

func (gw *Gateway) providerList() []Provider {
	list := make([]Provider, 0, len(gw.upstreams))
	for provider := range gw.upstreams {
		list = append(list, provider)
	}
	slices.Sort(list)
	return list
}

// authenticate compares hashes of the presented and configured secrets in
// constant time, so neither the content nor the length leaks.
func (a *admin) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if wait := a.throttled(); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			writeError(w, http.StatusTooManyRequests, "gateway admin API is refusing calls after repeated failed authentication; try again later")
			return
		}
		presented := ""
		if auth := r.Header.Get("Authorization"); len(auth) > len("Bearer ") && strings.EqualFold(auth[:len("Bearer ")], "Bearer ") {
			presented = auth[len("Bearer "):]
		}
		sum := sha256.Sum256([]byte(presented))
		if presented == "" || subtle.ConstantTimeCompare(sum[:], a.secretHash[:]) != 1 {
			a.failed()
			writeError(w, http.StatusUnauthorized, "gateway admin secret is not valid")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// throttled reports how long the admin API still refuses calls.
func (a *admin) throttled() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return max(a.blockedUntil.Sub(a.now()), 0)
}

// failed counts a failed authentication and starts the cooldown when there
// have been too many within the window.
func (a *admin) failed() {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if now.Sub(a.windowStart) > adminFailureWindow {
		a.failures, a.windowStart = 0, now
	}
	a.failures++
	if a.failures >= adminMaxFailures {
		a.failures, a.blockedUntil = 0, now.Add(adminCooldown)
		a.gw.log.Printf("model gateway admin: %d failed authentications within %s; refusing admin calls for %s", adminMaxFailures, adminFailureWindow, adminCooldown)
	}
}

func (a *admin) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, msgMethod)
		return
	}
	writeJSON(w, Health{Status: "ok", Providers: a.providerList})
}

func (a *admin) issue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, msgMethod)
		return
	}
	var req GrantRequest
	if status, message := decodeAdmin(w, r, &req); status != 0 {
		writeError(w, status, message)
		return
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if req.TTLSeconds <= 0 || ttl > maxGrantTTL {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("ttl_seconds must be between 1 and %d", int64(maxGrantTTL/time.Second)))
		return
	}
	if req.MaxRequests < 0 || req.MaxRequestBytes < 0 {
		writeError(w, http.StatusBadRequest, "budgets must not be negative")
		return
	}
	expiresAt := time.Now().Add(ttl)
	token, err := a.gw.Issue(Grant{
		JobID: req.JobID, Generation: req.Generation, Providers: req.Providers, ExpiresAt: expiresAt,
		MaxRequests:     cmp.Or(req.MaxRequests, a.maxRequests),
		MaxRequestBytes: cmp.Or(req.MaxRequestBytes, a.maxReqBytes),
		Keys:            req.Keys,
		Tunnel:          req.Tunnel,
	})
	clear(req.Keys)
	if err != nil {
		// Issue's errors never contain a key.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.gw.log.Printf("model gateway admin: issued grant job=%s generation=%d providers=%v expires_in=%s tunnel=%t", req.JobID, req.Generation, req.Providers, ttl, req.Tunnel)
	writeJSON(w, IssuedGrant{Token: token, ExpiresAt: expiresAt.UTC()})
}

func (a *admin) revoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, msgMethod)
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if status, message := decodeAdmin(w, r, &req); status != 0 {
		writeError(w, status, message)
		return
	}
	entry, left := a.gw.revoke(req.Token)
	if entry == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	a.gw.log.Printf("model gateway admin: revoked grant job=%s generation=%d", entry.jobID, entry.generation)
	writeJSON(w, revokeReply{RequestsLeft: &left.Requests, BytesLeft: &left.Bytes})
}

// revoke is Revoke that returns the grant the token was for, or nil, and what
// was left of its budget once its in-flight requests ended. A request that does
// not end in time counts with all the bytes it reserved, so the answer is never
// more than what was left.
func (gw *Gateway) revoke(token string) (*grant, Budget) {
	gw.mu.Lock()
	id, entry := gw.lookupLocked(token)
	if entry == nil {
		gw.mu.Unlock()
		return nil, Budget{}
	}
	gw.dropLocked(id, entry)
	var idle chan struct{}
	if entry.inFlight > 0 {
		idle = make(chan struct{})
		entry.idle = idle
	}
	gw.mu.Unlock()
	if idle != nil {
		select {
		case <-idle:
		case <-time.After(settleTimeout):
		}
	}
	gw.mu.Lock()
	defer gw.mu.Unlock()
	left := Budget{Requests: entry.requestsLeft, Bytes: entry.bytesLeft}
	// What is left may go to another grant, so a tunnel still closing gets none of it.
	entry.requestsLeft, entry.bytesLeft = 0, 0
	return entry, left
}

// decodeAdmin reads one JSON object with known fields only into dst.
func decodeAdmin(w http.ResponseWriter, r *http.Request, dst any) (int, string) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, adminBodyLimit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return http.StatusRequestEntityTooLarge, "admin request body is too large"
	}
	if err != nil {
		return http.StatusBadRequest, "admin request body could not be read"
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil || decoder.Decode(new(any)) != io.EOF {
		return http.StatusBadRequest, "admin request must be one JSON object with known fields"
	}
	return 0, ""
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

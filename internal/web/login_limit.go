package restweb

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Sign-in failure limits. A client is one IPv4 address or one IPv6 /64. One
// client reaches its limit long before a username's, so a single client
// cannot lock a teammate out, and every lockout ends after at most maxLockout.
const (
	clientFailureLimit   = 5
	usernameFailureLimit = 20
	// failureWindow is how long after the last failure the count is kept.
	failureWindow = 15 * time.Minute
	firstLockout  = time.Minute
	maxLockout    = 15 * time.Minute
	// maxTrackedSignInKeys bounds memory; expired entries go first, then the oldest.
	maxTrackedSignInKeys = 10000
)

type failureRecord struct {
	count  int
	last   time.Time
	locked time.Time
}

// signInLimits counts recent sign-in failures by client and by username. The
// Handler's mutex guards it.
type signInLimits struct {
	entries map[string]*failureRecord
	// logKey keys the username digests in the log, so the log cannot be
	// matched against a list of likely usernames.
	logKey []byte
}

func newSignInLimits() *signInLimits {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return &signInLimits{entries: make(map[string]*failureRecord), logKey: key}
}

func (l *signInLimits) expired(record *failureRecord, now time.Time) bool {
	return now.Sub(record.last) >= failureWindow && !now.Before(record.locked)
}

// lockedUntil reports when key's lockout ends; a zero or past time means it is not locked.
func (l *signInLimits) lockedUntil(key string, now time.Time) time.Time {
	record, ok := l.entries[key]
	if !ok {
		return time.Time{}
	}
	if l.expired(record, now) {
		delete(l.entries, key)
		return time.Time{}
	}
	return record.locked
}

// fail records a failure for key. From limit failures on, key is locked for
// firstLockout, doubling with each further failure up to maxLockout.
func (l *signInLimits) fail(key string, limit int, now time.Time) *failureRecord {
	record, ok := l.entries[key]
	if ok && l.expired(record, now) {
		ok = false
	}
	if !ok {
		if _, present := l.entries[key]; !present && len(l.entries) >= maxTrackedSignInKeys {
			l.evict(now)
		}
		record = &failureRecord{}
		l.entries[key] = record
	}
	record.count++
	record.last = now
	if over := record.count - limit; over >= 0 {
		lockout := maxLockout
		if over < 4 {
			lockout = min(firstLockout<<over, maxLockout)
		}
		record.locked = now.Add(lockout)
	}
	return record
}

func (l *signInLimits) evict(now time.Time) {
	var oldestKey string
	var oldest time.Time
	for key, record := range l.entries {
		if l.expired(record, now) {
			delete(l.entries, key)
			continue
		}
		if oldestKey == "" || record.last.Before(oldest) {
			oldestKey, oldest = key, record.last
		}
	}
	if len(l.entries) >= maxTrackedSignInKeys {
		delete(l.entries, oldestKey)
	}
}

func (l *signInLimits) usernameKey(username string) string {
	mac := hmac.New(sha256.New, l.logKey)
	mac.Write([]byte(username))
	return "user:" + hex.EncodeToString(mac.Sum(nil)[:6])
}

// signInLock refuses a password sign-in from a locked client or for a locked
// username before any password work, and returns the keys to record the
// outcome under. When it refuses, it has already written the reply.
func (h *Handler) signInLock(w http.ResponseWriter, r *http.Request, username string) (client, user string, allowed bool) {
	client, user = "ip:"+h.clientAddress(r), h.limits.usernameKey(username)
	h.mu.Lock()
	now := h.now()
	until := h.limits.lockedUntil(client, now)
	if userUntil := h.limits.lockedUntil(user, now); userUntil.After(until) {
		until = userUntil
	}
	h.mu.Unlock()
	if !until.After(now) {
		return client, user, true
	}
	h.logf("sign-in refused while locked: client %s, account %s, %s left", strings.TrimPrefix(client, "ip:"), strings.TrimPrefix(user, "user:"), until.Sub(now).Round(time.Second))
	tooManySignIns(w, until.Sub(now))
	return client, user, false
}

// signInFailed records a wrong username or password and logs it.
func (h *Handler) signInFailed(client, user string) {
	h.mu.Lock()
	now := h.now()
	byClient := *h.limits.fail(client, clientFailureLimit, now)
	byUser := *h.limits.fail(user, usernameFailureLimit, now)
	h.mu.Unlock()
	state := ""
	if byClient.locked.After(now) || byUser.locked.After(now) {
		state = ", now locked"
	}
	h.logf("sign-in failed: client %s failures %d, account %s failures %d%s", strings.TrimPrefix(client, "ip:"), byClient.count, strings.TrimPrefix(user, "user:"), byUser.count, state)
}

// signInSucceeded forgets the client's and the username's failures.
func (h *Handler) signInSucceeded(client, user string) {
	h.mu.Lock()
	delete(h.limits.entries, client)
	delete(h.limits.entries, user)
	h.mu.Unlock()
}

func tooManySignIns(w http.ResponseWriter, wait time.Duration) {
	seconds := int((wait + time.Second - 1) / time.Second)
	minutes := (seconds + 59) / 60
	unit := "minutes"
	if minutes == 1 {
		unit = "minute"
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	http.Error(w, fmt.Sprintf("Too many sign-in attempts. Try again in %d %s.", minutes, unit), http.StatusTooManyRequests)
}

// clientAddress names the client a sign-in limit applies to. It is the
// connection's address, or, for a connection from the trusted web proxy, the
// right-most X-Forwarded-For entry, which the proxy itself added. An IPv6
// client is its /64, since one host usually holds a whole /64.
func (h *Handler) clientAddress(r *http.Request) string {
	address := r.RemoteAddr
	if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	if h.front.fromProxy(r) {
		forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
		last := strings.TrimSpace(forwarded[strings.LastIndex(forwarded, ",")+1:])
		if net.ParseIP(last) != nil {
			address = last
		}
	}
	ip := net.ParseIP(address)
	if ip == nil {
		return address
	}
	if ip.To4() == nil {
		return (&net.IPNet{IP: ip.Mask(net.CIDRMask(64, 128)), Mask: net.CIDRMask(64, 128)}).String()
	}
	return ip.String()
}

package restapi

import (
	"context"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/webpush"
)

// Browser push lets a browser show a notification when one of its person's
// requests finishes, even when no Factory tab is open. The browser gives
// Factory a subscription (an address at its push service, such as Google's,
// Mozilla's or Apple's); Factory signs and encrypts each message for it.

const (
	browserPushAdditionalData = "factory-browser-push-v1"
	maxBrowserPushFileBytes   = 1 << 20
	maxPushPerPerson          = 10
	maxPushSubscriptions      = 500
	pushMessageTTL            = 24 * time.Hour
	// pushSubject tells push services who sends the messages (RFC 8292).
	pushSubject = "https://github.com/leehosanganson/factory"
)

type pushSubscription struct {
	Subscription webpush.Subscription `json:"subscription"`
	Owner        string               `json:"owner"`
	Origin       string               `json:"origin,omitempty"`
	After        int64                `json:"after"`
	SavedAt      time.Time            `json:"saved_at"`
}

type browserPushState struct {
	Key           []byte             `json:"key"`
	Subscriptions []pushSubscription `json:"subscriptions"`
}

type browserPush struct {
	mu            sync.Mutex
	path          string
	aead          cipher.AEAD
	keys          webpush.Keys
	subscriptions []pushSubscription
	// attempts counts failed sends of the oldest unsent entry, per endpoint.
	attempts map[string]int
	client   *http.Client
	// send is webpush.Send; tests replace it to reach a local server.
	send func(ctx context.Context, client *http.Client, keys webpush.Keys, sub webpush.Subscription, payload []byte, subject string, ttl time.Duration) (int, error)
}

// BrowserPushStatus is what the browser needs to subscribe.
type BrowserPushStatus struct {
	Available  bool   `json:"available"`
	PublicKey  string `json:"public_key,omitempty"`
	Subscribed *bool  `json:"subscribed,omitempty"`
}

func newBrowserPush(path string, secret [32]byte) (*browserPush, error) {
	aead, err := newSealer(secret)
	if err != nil {
		return nil, err
	}
	push := &browserPush{path: path, aead: aead, attempts: map[string]int{}, send: webpush.Send, client: &http.Client{Timeout: alertSendTimeout}}
	plain, err := readSealedFile(path, aead, browserPushAdditionalData, maxBrowserPushFileBytes, "browser notifications")
	if err != nil {
		return nil, err
	}
	if plain == nil {
		// The signing key is made once and kept, because every browser's
		// subscription is tied to it.
		if push.keys, err = webpush.GenerateKeys(); err != nil {
			return nil, err
		}
		return push, push.saveLocked()
	}
	var state browserPushState
	if json.Unmarshal(plain, &state) != nil {
		return nil, errors.New("invalid browser notifications file")
	}
	if push.keys, err = webpush.ParseKeys(state.Key); err != nil {
		return nil, errors.New("invalid browser notifications file")
	}
	for _, sub := range state.Subscriptions {
		if sub.Owner != "" && sub.Subscription.Validate() == nil {
			push.subscriptions = append(push.subscriptions, sub)
		}
	}
	return push, nil
}

func (p *browserPush) saveLocked() error {
	key, err := p.keys.MarshalBinary()
	if err != nil {
		return err
	}
	plain, err := json.Marshal(browserPushState{Key: key, Subscriptions: p.subscriptions})
	if err != nil {
		return err
	}
	return writeSealedFile(p.path, p.aead, browserPushAdditionalData, plain)
}

func (p *browserPush) findLocked(endpoint string) int {
	for i, sub := range p.subscriptions {
		if sub.Subscription.Endpoint == endpoint {
			return i
		}
	}
	return -1
}

func (p *browserPush) removeLocked(endpoint string) {
	if i := p.findLocked(endpoint); i >= 0 {
		p.subscriptions = append(p.subscriptions[:i], p.subscriptions[i+1:]...)
	}
	delete(p.attempts, endpoint)
}

// subscribeLocked saves a browser for owner. A browser that subscribes again
// keeps its place, so nothing is sent twice or skipped.
func (p *browserPush) subscribeLocked(sub pushSubscription) {
	if i := p.findLocked(sub.Subscription.Endpoint); i >= 0 {
		existing := p.subscriptions[i]
		p.subscriptions = append(p.subscriptions[:i], p.subscriptions[i+1:]...)
		if existing.Owner == sub.Owner {
			sub.After = existing.After
		}
	}
	p.subscriptions = append(p.subscriptions, sub)
	// The oldest browsers make room when a person or the server has too many.
	count := 0
	for i := len(p.subscriptions) - 1; i >= 0; i-- {
		if p.subscriptions[i].Owner != sub.Owner {
			continue
		}
		if count++; count > maxPushPerPerson {
			p.removeLocked(p.subscriptions[i].Subscription.Endpoint)
		}
	}
	for len(p.subscriptions) > maxPushSubscriptions {
		p.removeLocked(p.subscriptions[0].Subscription.Endpoint)
	}
}

type pushPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url,omitempty"`
	Tag   string `json:"tag,omitempty"`
}

func (p *browserPush) deliver(ctx context.Context, sub webpush.Subscription, message pushPayload) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_, err = p.send(ctx, p.client, p.keys, sub, payload, pushSubject, pushMessageTTL)
	return err
}

func (h *Handler) serveBrowserPush(w http.ResponseWriter, r *http.Request, caller string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	push := h.push
	if r.Method == http.MethodGet {
		if push == nil {
			writeJSON(w, http.StatusOK, BrowserPushStatus{})
			return
		}
		writeJSON(w, http.StatusOK, BrowserPushStatus{Available: true, PublicKey: push.keys.PublicKey()})
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "GET, POST")
		return
	}
	if push == nil {
		writeError(w, http.StatusServiceUnavailable, "browser_push_unavailable", "Notifications when Factory is closed are not available on this server.")
		return
	}
	var input struct {
		Action       string                `json:"action"`
		Subscription *webpush.Subscription `json:"subscription,omitempty"`
		Endpoint     string                `json:"endpoint,omitempty"`
		Origin       string                `json:"origin,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, 8192) {
		return
	}
	subscribed := false
	switch input.Action {
	case "subscribe":
		if input.Subscription == nil || input.Endpoint != "" || !validAlertOrigin(input.Origin) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
			return
		}
		if input.Subscription.Validate() != nil {
			writeError(w, http.StatusBadRequest, "invalid_push_subscription", "This browser's notification service is not supported. Use a recent Chrome, Edge, Firefox or Safari.")
			return
		}
		after, err := h.newestNotification(r.Context(), caller)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "browser_push_unavailable", "Notifications when Factory is closed are not available on this server.")
			return
		}
		push.mu.Lock()
		push.subscribeLocked(pushSubscription{Subscription: *input.Subscription, Owner: caller, Origin: input.Origin, After: after, SavedAt: h.now().UTC()})
		err = push.saveLocked()
		push.mu.Unlock()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "browser_push_unavailable", "Factory could not save this browser.")
			return
		}
		subscribed = true
	case "unsubscribe":
		if input.Endpoint == "" || input.Subscription != nil || input.Origin != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
			return
		}
		push.mu.Lock()
		var err error
		if i := push.findLocked(input.Endpoint); i >= 0 && push.subscriptions[i].Owner == caller {
			push.removeLocked(input.Endpoint)
			err = push.saveLocked()
		}
		push.mu.Unlock()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "browser_push_unavailable", "Factory could not forget this browser.")
			return
		}
	case "test":
		if input.Endpoint == "" || input.Subscription != nil || input.Origin != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
			return
		}
		push.mu.Lock()
		var sub pushSubscription
		found := false
		if i := push.findLocked(input.Endpoint); i >= 0 && push.subscriptions[i].Owner == caller {
			sub, found = push.subscriptions[i], true
		}
		push.mu.Unlock()
		if !found {
			writeError(w, http.StatusConflict, "browser_push_not_subscribed", "Turn on notifications in this browser first.")
			return
		}
		err := push.deliver(r.Context(), sub.Subscription, pushPayload{Title: "Factory test notification", Body: "Notifications from Factory reach this browser.", URL: pageLink(sub.Origin), Tag: "factory-test"})
		if errors.Is(err, webpush.ErrGone) {
			push.mu.Lock()
			push.removeLocked(input.Endpoint)
			_ = push.saveLocked()
			push.mu.Unlock()
			writeError(w, http.StatusBadGateway, "browser_push_failed", "This browser no longer accepts notifications from Factory. Turn notifications off, then on again.")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, "browser_push_failed", "The browser's notification service did not accept the test. Try again in a minute.")
			return
		}
		subscribed = true
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
		return
	}
	writeJSON(w, http.StatusOK, BrowserPushStatus{Available: true, PublicKey: push.keys.PublicKey(), Subscribed: &subscribed})
}

// SendBrowserPush sends each subscribed browser a notification for every
// request of its person that finished since the last one sent. A browser
// whose push service says it is gone is forgotten. A message that keeps
// failing is skipped after a few attempts. What each person may open is read
// again for every round. If that fails, nothing about their projects is sent
// and the next round tries again.
func (h *Handler) SendBrowserPush(ctx context.Context) error {
	push := h.push
	if push == nil {
		return nil
	}
	push.mu.Lock()
	subscriptions := append([]pushSubscription(nil), push.subscriptions...)
	push.mu.Unlock()
	type inbox struct {
		entries []restjobs.ThreadNotification
		whole   bool // Nothing is left out of entries.
		err     error
	}
	inboxes := map[string]inbox{}
	access := h.accessReader()
	var firstErr error
	for _, sub := range subscriptions {
		box, ok := inboxes[sub.Owner]
		if !ok {
			person := h.backgroundViewer(sub.Owner, access)
			var page restjobs.NotificationPage
			page, box.err = person.Notices(ctx, 0, restjobs.MaxNotificationListLimit)
			if errors.Is(box.err, errNotificationsUnavailable) {
				return nil
			}
			open, _ := person.openProjects()
			box.entries, box.whole = page.Notifications, open.All
			inboxes[sub.Owner] = box
		}
		err := box.err
		if err == nil {
			err = h.sendBrowserPushTo(ctx, push, sub, box.entries, box.whole)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *Handler) sendBrowserPushTo(ctx context.Context, push *browserPush, sub pushSubscription, entries []restjobs.ThreadNotification, whole bool) error {
	after := sub.After
	// An in-memory inbox starts again from 1 after a restart; every entry in it is then new. An inbox with hidden
	// entries can also end before the last one sent, and its entries are not new.
	if whole && len(entries) > 0 && entries[0].ID < after {
		after = 0
	}
	pending := make([]restjobs.ThreadNotification, 0, alertBatch)
	for i := len(entries) - 1; i >= 0; i-- {
		if entry := entries[i]; entry.PendingAfter(after) && len(pending) < alertBatch {
			pending = append(pending, entry)
		}
	}
	endpoint := sub.Subscription.Endpoint
	for _, entry := range pending {
		message := h.notificationAlert(sub.Owner, entry, pageLink(sub.Origin), true)
		sendErr := push.deliver(ctx, sub.Subscription, pushPayload{Title: message.Title, Body: message.Body, URL: message.Link, Tag: entry.ThreadID})
		push.mu.Lock()
		i := push.findLocked(endpoint)
		// Stop if the browser was forgotten or now belongs to someone else.
		if i < 0 || push.subscriptions[i].Owner != sub.Owner {
			push.mu.Unlock()
			return nil
		}
		if errors.Is(sendErr, webpush.ErrGone) {
			push.removeLocked(endpoint)
			err := push.saveLocked()
			push.mu.Unlock()
			return err
		}
		if sendErr != nil {
			push.attempts[endpoint]++
			if push.attempts[endpoint] < alertAttemptsPerEntry {
				push.mu.Unlock()
				return sendErr
			}
		}
		delete(push.attempts, endpoint)
		push.subscriptions[i].After = entry.ID
		err := push.saveLocked()
		push.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

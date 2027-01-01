package restapi

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// A phone alert is a short message Factory posts to a link the operator saves,
// such as an ntfy topic or a Slack or Discord webhook, when one of their
// requests finishes. The link is a secret: it is sealed on disk and never
// returned to the browser.

const (
	maxAlertURLBytes      = 2048
	maxAlertFileBytes     = 16 << 10
	maxAlertTitleRunes    = 120
	maxAlertNotebookRunes = 60
	alertSendTimeout      = 10 * time.Second
	alertBatch            = 10
	alertAttemptsPerEntry = 3
	alertAdditionalData   = "factory-phone-alerts-v1"
)

type alertTarget struct {
	URL     string    `json:"url"`
	Owner   string    `json:"owner"`
	Origin  string    `json:"origin,omitempty"`
	After   int64     `json:"after"`
	SavedAt time.Time `json:"saved_at"`
	// TimeZone is the IANA zone of the browser that saved the link. Notebook reminders use it; empty means UTC.
	TimeZone string `json:"time_zone,omitempty"`
	// ReminderDay is the local date of the last notebook reminder check, and Reminded the lines already sent that day.
	ReminderDay string   `json:"reminder_day,omitempty"`
	Reminded    []string `json:"reminded,omitempty"`
}

type sealedAlertFile struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
	Sealed  []byte `json:"sealed"`
}

// readSealedFile opens a file written by writeSealedFile. A missing file
// returns nil and no error.
func readSealedFile(path string, aead cipher.AEAD, additionalData string, limit int, name string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New(name + " unavailable")
	}
	var file sealedAlertFile
	if len(data) > limit || json.Unmarshal(data, &file) != nil || file.Version != 1 || len(file.Nonce) != aead.NonceSize() {
		return nil, errors.New("invalid " + name + " file")
	}
	plain, err := aead.Open(nil, file.Nonce, file.Sealed, []byte(additionalData))
	if err != nil {
		return nil, errors.New(name + " cannot be opened with this model key secret")
	}
	return plain, nil
}

// writeSealedFile seals plain and replaces path atomically.
func writeSealedFile(path string, aead cipher.AEAD, additionalData string, plain []byte) error {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	data, err := json.Marshal(sealedAlertFile{Version: 1, Nonce: nonce, Sealed: aead.Seal(nil, nonce, plain, []byte(additionalData))})
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".sealed-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func newSealer(secret [32]byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(secret[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

type phoneAlerts struct {
	mu       sync.Mutex
	path     string
	aead     cipher.AEAD
	target   *alertTarget
	attempts int
	// lastFailure is a fixed sentence about the latest send that did not work.
	lastFailure   string
	lastFailureAt time.Time
	client        *http.Client
	// reminderAttempts counts failed sends of the next notebook reminder; reminderRetryAt holds back the next reminder check.
	reminderAttempts int
	reminderRetryAt  time.Time
}

// PhoneAlertStatus is all the browser learns about the saved alert link.
type PhoneAlertStatus struct {
	Available     bool       `json:"available"`
	Configured    bool       `json:"configured"`
	Service       string     `json:"service,omitempty"`
	Host          string     `json:"host,omitempty"`
	SavedAt       *time.Time `json:"saved_at,omitempty"`
	LastFailure   string     `json:"last_failure,omitempty"`
	LastFailureAt *time.Time `json:"last_failure_at,omitempty"`
}

func newPhoneAlerts(path string, secret [32]byte) (*phoneAlerts, error) {
	aead, err := newSealer(secret)
	if err != nil {
		return nil, err
	}
	alerts := &phoneAlerts{path: path, aead: aead, client: &http.Client{
		Timeout:       alertSendTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	plain, err := readSealedFile(path, aead, alertAdditionalData, maxAlertFileBytes, "phone alerts")
	if err != nil || plain == nil {
		return alerts, err
	}
	var target alertTarget
	if json.Unmarshal(plain, &target) != nil || validAlertURL(target.URL) != nil || target.Owner == "" {
		return nil, errors.New("invalid phone alerts file")
	}
	alerts.target = &target
	return alerts, nil
}

func (a *phoneAlerts) saveLocked(target *alertTarget) error {
	if target == nil {
		if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		a.target = nil
		return nil
	}
	plain, err := json.Marshal(target)
	if err != nil {
		return err
	}
	if err := writeSealedFile(a.path, a.aead, alertAdditionalData, plain); err != nil {
		return err
	}
	copied := *target
	a.target = &copied
	return nil
}

// validAlertURL accepts an absolute http or https link with a host.
func validAlertURL(raw string) error {
	if raw == "" || len(raw) > maxAlertURLBytes || strings.TrimSpace(raw) != raw {
		return errors.New("invalid")
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.Fragment != "" {
		return errors.New("invalid")
	}
	return nil
}

// validAlertOrigin accepts the browser's own address, used for the link in a message.
func validAlertOrigin(raw string) bool {
	if raw == "" {
		return true
	}
	parsed, err := url.Parse(raw)
	return err == nil && len(raw) <= 512 && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != "" && parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == "" && parsed.User == nil
}

// alertService names the message format a link expects. The host is lowercase
// and has no trailing dots, so NTFY.SH. and ntfy.sh name the same server.
func alertService(raw string) (service, host string) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", ""
	}
	host = strings.TrimRight(strings.ToLower(parsed.Hostname()), ".")
	switch {
	case host == "hooks.slack.com":
		return "slack", host
	case (host == "discord.com" || host == "discordapp.com") && strings.HasPrefix(parsed.Path, "/api/webhooks/"):
		return "discord", host
	default:
		return "ntfy", host
	}
}

// publicAlertRelay reports whether link may post to the public ntfy.sh service, where anyone who
// knows the link can read the messages. Messages sent there never name the request. That is ntfy.sh
// and any name under it. A host with characters outside ASCII also counts, because the HTTP client
// turns such a name into ASCII before connecting, and "ｎｔｆｙ.sh" or "ntfy。sh" become ntfy.sh.
func publicAlertRelay(link string) bool {
	service, host := alertService(link)
	if service != "ntfy" {
		return false
	}
	return host == "ntfy.sh" || strings.HasSuffix(host, ".ntfy.sh") || strings.ContainsFunc(host, func(r rune) bool { return r > unicode.MaxASCII })
}

type alertMessage struct {
	Title string
	Body  string
	Link  string
}

func cleanAlertText(text string, limit int) string {
	// Control characters cannot go in a header and are never useful in a message.
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		text = string(runes[:limit-1]) + "…"
	}
	return text
}

// send posts one message in the format the link's service expects. The error
// is a fixed sentence that never repeats the link.
func (a *phoneAlerts) send(ctx context.Context, link string, message alertMessage) error {
	service, _ := alertService(link)
	text := message.Title + "\n" + message.Body
	if message.Link != "" {
		text += "\nOpen Factory: " + message.Link
	}
	var body []byte
	contentType := "application/json"
	switch service {
	case "slack":
		body, _ = json.Marshal(map[string]string{"text": text})
	case "discord":
		body, _ = json.Marshal(map[string]string{"content": text})
	default:
		contentType = "text/plain; charset=utf-8"
		body = []byte(message.Body)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, link, bytes.NewReader(body))
	if err != nil {
		return errors.New("Factory could not use this link.")
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("User-Agent", "Factory")
	if service == "ntfy" {
		// ntfy reads RFC 2047 encoded headers, so titles in any language arrive intact.
		request.Header.Set("Title", mime.BEncoding.Encode("UTF-8", message.Title))
		if message.Link != "" {
			request.Header.Set("Click", message.Link)
		}
	}
	response, err := a.client.Do(request)
	if err != nil {
		return errors.New("Factory could not reach the alert service.")
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("The alert service did not accept the message (HTTP %d).", response.StatusCode)
	}
	return nil
}

func (a *phoneAlerts) status() PhoneAlertStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	status := PhoneAlertStatus{Available: true, Configured: a.target != nil}
	if a.target != nil {
		status.Service, status.Host = alertService(a.target.URL)
		saved := a.target.SavedAt
		status.SavedAt = &saved
		if a.lastFailure != "" {
			at := a.lastFailureAt
			status.LastFailure, status.LastFailureAt = a.lastFailure, &at
		}
	}
	return status
}

func (h *Handler) servePhoneAlerts(w http.ResponseWriter, r *http.Request, caller string) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	alerts := h.alerts
	if r.Method == http.MethodGet {
		if alerts == nil {
			writeJSON(w, http.StatusOK, PhoneAlertStatus{})
			return
		}
		writeJSON(w, http.StatusOK, alerts.status())
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "GET, POST")
		return
	}
	if alerts == nil {
		writeError(w, http.StatusServiceUnavailable, "phone_alerts_unavailable", "Phone alerts are not available on this server.")
		return
	}
	var input struct {
		Action   string `json:"action"`
		URL      string `json:"url,omitempty"`
		Origin   string `json:"origin,omitempty"`
		TimeZone string `json:"time_zone,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, 4096) {
		return
	}
	switch input.Action {
	case "save":
		if validAlertURL(input.URL) != nil {
			writeError(w, http.StatusBadRequest, "invalid_alert_link", "Paste a full link that starts with https:// or http://.")
			return
		}
		if !validAlertOrigin(input.Origin) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
			return
		}
		after, err := h.newestNotification(r.Context(), caller)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "phone_alerts_unavailable", "Phone alerts are not available on this server.")
			return
		}
		next := alertTarget{URL: input.URL, Owner: caller, Origin: input.Origin, After: after, SavedAt: h.now().UTC(), TimeZone: reminderZoneName(input.TimeZone)}
		alerts.mu.Lock()
		// A changed link keeps the lines already reminded today, so they are not sent again.
		if alerts.target != nil {
			next.ReminderDay, next.Reminded = alerts.target.ReminderDay, alerts.target.Reminded
		}
		err = alerts.saveLocked(&next)
		alerts.attempts, alerts.lastFailure = 0, ""
		alerts.reminderAttempts, alerts.reminderRetryAt = 0, time.Time{}
		alerts.mu.Unlock()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "phone_alerts_unavailable", "Factory could not save the alert link.")
			return
		}
	case "remove":
		if input.URL != "" || input.Origin != "" || input.TimeZone != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
			return
		}
		alerts.mu.Lock()
		err := alerts.saveLocked(nil)
		alerts.attempts, alerts.lastFailure = 0, ""
		alerts.mu.Unlock()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "phone_alerts_unavailable", "Factory could not remove the alert link.")
			return
		}
	case "test":
		if input.URL != "" || input.Origin != "" || input.TimeZone != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
			return
		}
		alerts.mu.Lock()
		target := alerts.target
		alerts.mu.Unlock()
		if target == nil {
			writeError(w, http.StatusConflict, "phone_alerts_not_configured", "Save an alert link first.")
			return
		}
		message := alertMessage{Title: "Factory test alert", Body: "Alerts from Factory reach this place.", Link: phoneLink(target.Origin)}
		if err := alerts.send(r.Context(), target.URL, message); err != nil {
			writeError(w, http.StatusBadGateway, "phone_alert_failed", err.Error())
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
		return
	}
	writeJSON(w, http.StatusOK, alerts.status())
}

// pageLink is the Factory address for a browser on the same machine. It may be
// a loopback address, which only that machine can open.
func pageLink(origin string) string {
	if origin == "" {
		return ""
	}
	return origin + "/ui/"
}

// phoneLink is the Factory address put in a message to a phone or chat. A
// loopback address (localhost, 127.0.0.0/8, ::1) opens only on the computer
// running Factory, so such a message carries no link.
func phoneLink(origin string) string {
	if loopbackOrigin(origin) {
		return ""
	}
	return pageLink(origin)
}

func loopbackOrigin(origin string) bool {
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// newestNotification is the inbox position a new link starts after, so saving
// a link never sends alerts for work that finished earlier. It counts hidden
// notices too: it is only a position, and no answer shows it.
func (h *Handler) newestNotification(ctx context.Context, owner string) (int64, error) {
	store, ok := h.manager.(restjobs.NotificationStore)
	if !ok {
		return 0, errors.New("notifications unavailable")
	}
	page, err := store.ListNotificationsForPrincipal(ctx, owner, restjobs.OpenProjects{All: true}, 0, 1)
	if err != nil {
		return 0, err
	}
	if len(page.Notifications) == 0 {
		return 0, nil
	}
	return page.Notifications[0].ID, nil
}

func (h *Handler) notificationAlert(owner string, entry restjobs.ThreadNotification, link string, named bool) alertMessage {
	if entry.Status == restjobs.NotificationComment {
		return alertMessage{Title: "New comment on a ticket", Body: "Open Factory to read the discussion.", Link: link}
	}
	if entry.Status == restjobs.NotificationAssigned {
		return h.assignmentAlert(owner, entry.ThreadID, link, named)
	}
	return h.alertForThread(owner, entry.ThreadID, link, entry.NeedsAnswer, named)
}

// assignmentAlert says that a ticket was assigned to owner, with its title when named.
func (h *Handler) assignmentAlert(owner, threadID, link string, named bool) alertMessage {
	title := "A ticket"
	if store, ok := h.manager.(restjobs.ThreadStore); ok && named {
		if snapshot, err := store.GetThreadForPrincipal(threadID, owner); err == nil {
			if label := restjobs.SnapshotTitle(snapshot); label != "" {
				title = alertSubject(label, "")
			}
		}
	}
	return alertMessage{Title: title + " was assigned to you", Body: "Open Factory to read it and start.", Link: link}
}

// alertForThread words a message about one finished request. Only the owner's
// own ticket is described, so the title is theirs to see. Without named, the
// message says only what happened: no ticket title and no notebook name in the link.
func (h *Handler) alertForThread(owner, threadID, link string, needsAnswer, named bool) alertMessage {
	title := "A ticket"
	outcome := "finished"
	review := ""
	if store, ok := h.manager.(interface {
		GetThreadForPrincipal(id, principalID string) (restjobs.ThreadSnapshot, error)
	}); ok {
		if snapshot, err := store.GetThreadForPrincipal(threadID, owner); err == nil {
			ctx := h.notebookOperation(context.Background())
			current := snapshot.Current()
			if label := restjobs.ThreadTitle(snapshot.Jobs); label != "" && named {
				title = alertSubject(label, h.notebookHandOffTitle(ctx, owner, current.Jobs))
			}
			if n := len(current.Jobs); n > 0 {
				switch current.Jobs[n-1].Status {
				case restjobs.StatusFailed:
					outcome = "failed"
				case restjobs.StatusCanceled:
					outcome = "canceled"
				}
			}
			// While one line of work asks, the others only tell that they failed.
			if n := len(current.Jobs); n < len(snapshot.Jobs) && snapshot.Thread.Status == restjobs.ThreadStatusNeedsAnswer {
				outcome = "failed"
			}
			if !needsAnswer && named {
				review = h.notebookReviewLink(ctx, owner, link, current.Jobs)
			}
		}
	}
	message := alertMessage{Link: link}
	// The question stays in Factory: alert services are outside the Controller.
	if needsAnswer {
		message.Title, message.Body = title+" needs your answer", "Open Factory to read the question and reply."
		return message
	}
	if review != "" {
		message.Title, message.Body, message.Link = title+" is ready for review", "Open Factory to review the changes. Nothing is kept until you choose.", review
		return message
	}
	switch outcome {
	case "failed":
		message.Title, message.Body = title+" stopped with a problem", "Open Factory to see what went wrong."
	case "canceled":
		message.Title, message.Body = title+" was canceled", "Open Factory to see where it stopped."
	default:
		message.Title, message.Body = title+" is finished", "Check the result before you use it."
	}
	return message
}

// alertSubject quotes a request's title. For a hand-off to a notebook it names the notebook after the
// title, and the request part is shortened so the whole subject stays within maxAlertTitleRunes.
func alertSubject(request, notebook string) string {
	name := cleanAlertText(notebook, maxAlertNotebookRunes)
	if name == "" {
		return `"` + cleanAlertText(request, maxAlertTitleRunes) + `"`
	}
	place := " in " + name
	return `"` + cleanAlertText(request, maxAlertTitleRunes-len([]rune(place))-2) + `"` + place
}

// notebookHandOffTitle is the display title of the notebook that the Thread's latest hand-off went to. It is
// empty unless the owner is the operator, since notebook names are for the operator only, and unless that
// notebook is ready in a fresh folder report. The folder report is already in memory, so no Worker call is made.
func (h *Handler) notebookHandOffTitle(ctx context.Context, owner string, jobs []restjobs.Snapshot) string {
	if owner == "" || h.config.DashboardOperatorID == "" || owner != h.config.DashboardOperatorID || len(jobs) == 0 {
		return ""
	}
	repository := jobs[len(jobs)-1].Request.Repository
	for _, notebook := range h.readyNotebooks(ctx) {
		if notebook.Name == repository {
			if cleanAlertText(notebook.Title, maxAlertNotebookRunes) != "" {
				return notebook.Title
			}
			return notebook.Name
		}
	}
	return ""
}

// notebookReviewLink is the link to the review of the operator's latest hand-off to a notebook when it
// succeeded. It is empty for anyone else, for a Thread that is not a notebook hand-off, and when the
// message has no link to build on. The link opens the review only; the result is not in the message.
func (h *Handler) notebookReviewLink(ctx context.Context, owner, link string, jobs []restjobs.Snapshot) string {
	if link == "" || h.config.DashboardOperatorID == "" || owner != h.config.DashboardOperatorID || len(jobs) == 0 {
		return ""
	}
	latest := jobs[len(jobs)-1]
	if latest.Status != restjobs.StatusSucceeded || !slices.Contains(h.readyNotebookNames(ctx), latest.Request.Repository) {
		return ""
	}
	return link + notebookReviewHash(latest.Request.Repository, latest.ID)
}

// notebookReviewHash is the part of a Factory link that opens one hand-off's review.
func notebookReviewHash(name, jobID string) string {
	return "#notebook/" + url.PathEscape(name) + "/result/" + url.PathEscape(jobID)
}

// SendPhoneAlerts posts a message for each of the owner's requests that
// finished since the last one sent. A message that keeps failing is skipped
// after a few attempts so one bad entry cannot block later alerts.
func (h *Handler) SendPhoneAlerts(ctx context.Context) error {
	alerts := h.alerts
	if alerts == nil {
		return nil
	}
	alerts.mu.Lock()
	var target alertTarget
	if alerts.target != nil {
		target = *alerts.target
	}
	alerts.mu.Unlock()
	if target.URL == "" {
		return nil
	}
	// Only the admin can save a link, but they may have stopped being the admin since.
	owner := h.backgroundViewer(target.Owner, h.accessReader())
	page, err := owner.Notices(ctx, 0, restjobs.MaxNotificationListLimit)
	if errors.Is(err, errNotificationsUnavailable) {
		return nil
	}
	if err != nil {
		return err
	}
	open, _ := owner.openProjects()
	// An in-memory inbox starts again from 1 after a restart; every entry in it is then new.
	if open.All && len(page.Notifications) > 0 && page.Notifications[0].ID < target.After {
		target.After = 0
	}
	pending := make([]restjobs.ThreadNotification, 0, alertBatch)
	for i := len(page.Notifications) - 1; i >= 0; i-- {
		if entry := page.Notifications[i]; entry.PendingAfter(target.After) && len(pending) < alertBatch {
			pending = append(pending, entry)
		}
	}
	for _, entry := range pending {
		sendErr := alerts.send(ctx, target.URL, h.notificationAlert(target.Owner, entry, phoneLink(target.Origin), !publicAlertRelay(target.URL)))
		alerts.mu.Lock()
		if alerts.target == nil || alerts.target.URL != target.URL || alerts.target.SavedAt != target.SavedAt {
			alerts.mu.Unlock()
			return nil
		}
		if sendErr != nil {
			alerts.attempts++
			alerts.lastFailure, alerts.lastFailureAt = sendErr.Error(), h.now().UTC()
			if alerts.attempts < alertAttemptsPerEntry {
				alerts.mu.Unlock()
				return sendErr
			}
		} else {
			alerts.lastFailure = ""
		}
		alerts.attempts = 0
		next := *alerts.target
		next.After = entry.ID
		saveErr := alerts.saveLocked(&next)
		alerts.mu.Unlock()
		if saveErr != nil {
			return saveErr
		}
		target.After = entry.ID
	}
	return nil
}

// RunPhoneAlerts sends phone alerts and browser notifications until ctx ends.
func (h *Handler) RunPhoneAlerts(ctx context.Context, done chan<- struct{}, interval time.Duration, logger *log.Logger) {
	defer close(done)
	if h.alerts == nil && h.push == nil {
		return
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if err := h.SendPhoneAlerts(ctx); err != nil && ctx.Err() == nil && logger != nil {
				logger.Printf("phone alert not sent; it will be retried")
			}
			if err := h.SendNotebookReminders(ctx); err != nil && ctx.Err() == nil && logger != nil {
				logger.Printf("notebook reminder not sent; it will be retried")
			}
			if err := h.SendBrowserPush(ctx); err != nil && ctx.Err() == nil && logger != nil {
				logger.Printf("browser notification not sent; it will be retried")
			}
			timer.Reset(interval)
		}
	}
}

package restapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// HarnessSettings contains no secrets, paths, commands, or provider endpoints.
type HarnessSettings struct {
	Revision   uint64     `json:"revision"`
	Provider   string     `json:"provider"`
	Model      string     `json:"model"`
	Validation uint64     `json:"validation"`
	Status     string     `json:"status"`
	Confirmed  bool       `json:"confirmed"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
	// FailureReason is a fixed enum from the Worker; it never carries Pi diagnostics.
	FailureReason string `json:"failure_reason,omitempty"`
}

// HarnessModel is one provider/model pair from the Worker's local Pi catalog.
type HarnessModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type harnessState struct {
	mu                sync.Mutex
	settings          HarnessSettings
	models            []HarnessModel
	worker, boot      string
	seen              time.Time
	validationStarted time.Time
	// reconfirm restores an operator's earlier confirmation once a fresh
	// validation passes, after a Controller restart or a new Worker boot.
	reconfirm bool
	// keyStore is nil when this server cannot store API keys.
	keyStore *modelKeyStore
	keys     map[string]modelKey
	// keyProviders are the providers whose API key the Worker can use.
	keyProviders []string
}
type harnessReport struct {
	WorkerID   string         `json:"worker_id"`
	BootID     string         `json:"boot_id"`
	Revision   uint64         `json:"revision"`
	Validation uint64         `json:"validation"`
	Result     string         `json:"result"`
	Reason     string         `json:"reason,omitempty"`
	Models     []HarnessModel `json:"models,omitempty"`
	// APIKeyProviders lists the providers whose API key the Worker's coding
	// agent can use when the operator saves one in the browser.
	APIKeyProviders []string `json:"api_key_providers,omitempty"`
}

const (
	maxHarnessModels      = 200
	maxHarnessReportBytes = 64 << 10
)

var harnessChoice = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
var harnessFailureReasons = map[string]bool{"unknown_provider": true, "credentials_unavailable": true, "authentication_rejected": true, "model_unavailable": true, "provider_unreachable": true, "timeout": true, "unknown": true}

// ValidHarnessChoice reports whether id is a bounded provider or model ID, not a URL or command.
func ValidHarnessChoice(id string) bool { return harnessChoice.MatchString(id) }

func validHarnessReport(report harnessReport) bool {
	if report.Reason != "" && !harnessFailureReasons[report.Reason] {
		return false
	}
	if len(report.Models) > maxHarnessModels || len(report.APIKeyProviders) > maxHarnessModels {
		return false
	}
	for _, provider := range report.APIKeyProviders {
		if !ValidHarnessChoice(provider) {
			return false
		}
	}
	for _, model := range report.Models {
		if !ValidHarnessChoice(model.Provider) || !ValidHarnessChoice(model.Model) {
			return false
		}
	}
	return true
}

func (h *Handler) loadHarnessSettings() error {
	if h.config.HarnessSettingsFile == "" {
		return nil
	}
	data, err := os.ReadFile(h.config.HarnessSettingsFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("harness settings unavailable")
	}
	var s HarnessSettings
	if len(data) > 4096 || json.Unmarshal(data, &s) != nil || s.Revision == 0 || !harnessChoice.MatchString(s.Provider) || !harnessChoice.MatchString(s.Model) {
		return errors.New("invalid harness settings")
	}
	confirmed := s.Confirmed
	s.Status = "unvalidated"
	s.Confirmed = false
	s.Validation = 0
	s.CheckedAt = nil
	s.FailureReason = ""
	h.harness.settings = s
	if confirmed {
		h.startRevalidationLocked()
	}
	return nil
}

func (h *Handler) harnessReady() bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	s := h.harness.settings
	return h.harnessReadyLocked(s)
}
func (h *Handler) harnessReadyLocked(s HarnessSettings) bool {
	if s.Revision == 0 {
		return h.config.HarnessSettingsFile == ""
	}
	return s.Confirmed && s.Status == "passed" && h.now().Sub(h.harness.seen) < 15*time.Second
}

// startRevalidationLocked asks the Worker to check a previously confirmed
// choice again; new work stays blocked until it passes.
func (h *Handler) startRevalidationLocked() {
	s := &h.harness.settings
	next := uint64(h.now().UnixMilli())
	if next <= s.Validation {
		next = s.Validation + 1
	}
	s.Validation = next
	s.Status = "pending"
	s.Confirmed = false
	s.CheckedAt = nil
	s.FailureReason = ""
	h.harness.validationStarted = h.now()
	h.harness.reconfirm = true
}

func (h *Handler) confirmHarness(revision, validation uint64) bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	s := &h.harness.settings
	if s.Revision != revision || s.Validation != validation || s.Status != "passed" || h.now().Sub(h.harness.seen) >= 15*time.Second {
		return false
	}
	s.Confirmed = true
	return true
}
func (h *Handler) applyHarnessReport(report harnessReport) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	s := &h.harness.settings
	h.harness.models = report.Models
	h.harness.keyProviders = report.APIKeyProviders
	if report.Revision != s.Revision || report.Validation != s.Validation {
		return
	}
	if h.harness.boot != "" && (h.harness.boot != report.BootID || h.harness.worker != report.WorkerID) {
		wasConfirmed := s.Confirmed || h.harness.reconfirm
		s.Confirmed = false
		s.Status = "unvalidated"
		s.CheckedAt = nil
		s.FailureReason = ""
		h.harness.reconfirm = false
		if wasConfirmed {
			h.startRevalidationLocked()
		}
		h.harness.worker, h.harness.boot = report.WorkerID, report.BootID
		h.harness.seen = h.now()
		return
	}
	h.harness.worker, h.harness.boot = report.WorkerID, report.BootID
	h.harness.seen = h.now()
	if report.Result == "passed" || report.Result == "failed" || report.Result == "execution_failed" {
		// A completed result is accepted once per validation request.
		if s.Status == "pending" {
			s.Status = report.Result
			now := h.now()
			s.CheckedAt = &now
			if report.Result == "passed" && h.harness.reconfirm {
				s.Confirmed = true
			}
			h.harness.reconfirm = false
		}
		if report.Result == "failed" || report.Result == "execution_failed" {
			s.Status = "failed"
			s.Confirmed = false
			// A failed check withdraws the saved confirmation, so a later
			// restart does not re-confirm a model that stopped working.
			_ = h.saveHarnessSettings(*s)
			s.FailureReason = ""
			if report.Result == "failed" {
				s.FailureReason = report.Reason
			}
		}
	}
}
func (h *Handler) harnessControl(w http.ResponseWriter, r *http.Request) {
	var report harnessReport
	if !decodeRemoteWorkerJSON(w, r, &report, maxHarnessReportBytes) {
		return
	}
	if !remoteWorkerIDPattern.MatchString(report.WorkerID) || !remoteWorkerIDPattern.MatchString(report.BootID) || (report.Result != "idle" && report.Result != "passed" && report.Result != "failed" && report.Result != "execution_failed") || !validHarnessReport(report) {
		writeError(w, 400, "invalid_request", "Invalid Worker report.")
		return
	}
	h.applyHarnessReport(report)
	h.harness.mu.Lock()
	reply := WorkerHarnessReply{HarnessSettings: h.harness.settings, APIKey: h.harness.keys[h.harness.settings.Provider].value}
	h.harness.mu.Unlock()
	writeJSON(w, 200, reply)
}
func (h *Handler) saveHarnessSettings(s HarnessSettings) error {
	if h.config.HarnessSettingsFile == "" {
		return nil
	}
	data, err := json.Marshal(HarnessSettings{Revision: s.Revision, Provider: s.Provider, Model: s.Model, Confirmed: s.Confirmed})
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(h.config.HarnessSettingsFile), ".harness-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), h.config.HarnessSettingsFile)
}
func (h *Handler) serveHarnessSettings(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, 400, "invalid_request", "Query parameters are not supported.")
		return
	}
	if r.Method == http.MethodGet {
		h.harness.mu.Lock()
		s := h.harness.settings
		models := append([]HarnessModel{}, h.harness.models...)
		fresh := h.now().Sub(h.harness.seen) < 15*time.Second
		saved := []SavedModelKey{}
		for provider, key := range h.harness.keys {
			saved = append(saved, SavedModelKey{Provider: provider, SavedAt: key.savedAt})
		}
		keyProviders := []string{}
		if h.harness.keyStore != nil {
			keyProviders = append(keyProviders, h.harness.keyProviders...)
		}
		h.harness.mu.Unlock()
		sort.Slice(saved, func(i, j int) bool { return saved[i].Provider < saved[j].Provider })
		writeJSON(w, 200, map[string]any{"settings": s, "worker_online": fresh, "execution_ready": h.CanExecute(), "worker_models": models, "saved_keys": saved, "api_key_providers": keyProviders})
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "GET, POST")
		return
	}
	var input struct {
		Action     string `json:"action"`
		Provider   string `json:"provider,omitempty"`
		Model      string `json:"model,omitempty"`
		Revision   uint64 `json:"revision"`
		Validation uint64 `json:"validation,omitempty"`
		// APIKey replaces, and RemoveKey deletes, the saved key for Provider.
		APIKey    string `json:"api_key,omitempty"`
		RemoveKey bool   `json:"remove_key,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, 4096) {
		return
	}
	h.harness.mu.Lock()
	s := h.harness.settings
	if input.Revision != s.Revision {
		h.harness.mu.Unlock()
		writeError(w, 409, "conflict", "Settings changed. Reload before trying again.")
		return
	}
	changeKey := input.APIKey != "" || input.RemoveKey
	if changeKey && input.Action != "save" {
		h.harness.mu.Unlock()
		writeError(w, 400, "invalid_request", "API keys are changed only when saving settings.")
		return
	}
	switch input.Action {
	case "save":
		if !harnessChoice.MatchString(input.Provider) || !harnessChoice.MatchString(input.Model) {
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "Provider and model must be bounded IDs, not URLs or commands.")
			return
		}
		switch {
		case changeKey && h.harness.keyStore == nil:
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "This server cannot store API keys.")
			return
		case input.APIKey != "" && input.RemoveKey:
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "Save or remove the API key, not both.")
			return
		case input.APIKey != "" && !validModelKey(input.APIKey):
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "That does not look like an API key. Paste the whole key, with no spaces.")
			return
		}
		s = HarnessSettings{Revision: s.Revision + 1, Provider: input.Provider, Model: input.Model, Status: "unvalidated"}
		h.harness.reconfirm = false
		if err := h.saveHarnessSettings(s); err != nil {
			h.harness.mu.Unlock()
			writeError(w, 503, "unavailable", "Settings could not be saved.")
			return
		}
		if changeKey {
			// The new revision is saved first, so the Worker checks the model
			// again before it uses a changed key for work.
			h.harness.settings = s
			keys := make(map[string]modelKey, len(h.harness.keys)+1)
			for provider, key := range h.harness.keys {
				keys[provider] = key
			}
			if input.RemoveKey {
				delete(keys, input.Provider)
			} else {
				keys[input.Provider] = modelKey{value: input.APIKey, savedAt: h.now().UTC()}
			}
			if err := h.harness.keyStore.save(keys); err != nil {
				h.harness.mu.Unlock()
				writeError(w, 503, "unavailable", "Your model choice was saved, but the API key could not be saved. Try again.")
				return
			}
			h.harness.keys = keys
		}
	case "validate":
		if s.Revision == 0 {
			h.harness.mu.Unlock()
			writeError(w, 409, "conflict", "Save settings first.")
			return
		}
		if s.Status == "pending" && h.now().Sub(h.harness.validationStarted) < 30*time.Second {
			h.harness.mu.Unlock()
			writeJSON(w, 200, s)
			return
		}
		next := uint64(h.now().UnixMilli())
		if next <= s.Validation {
			next = s.Validation + 1
		}
		s.Validation = next
		h.harness.validationStarted = h.now()
		h.harness.reconfirm = false
		s.Status = "pending"
		s.Confirmed = false
		s.CheckedAt = nil
		s.FailureReason = ""
		if err := h.saveHarnessSettings(s); err != nil {
			h.harness.mu.Unlock()
			writeError(w, 503, "unavailable", "Settings could not be saved.")
			return
		}
	case "confirm":
		if input.Validation != s.Validation || s.Status != "passed" || h.now().Sub(h.harness.seen) >= 15*time.Second {
			h.harness.mu.Unlock()
			writeError(w, 409, "not_ready", "Validate this configuration with an online Worker first.")
			return
		}
		s.Confirmed = true
		if err := h.saveHarnessSettings(s); err != nil {
			h.harness.mu.Unlock()
			writeError(w, 503, "unavailable", "Settings could not be saved.")
			return
		}
	default:
		h.harness.mu.Unlock()
		writeError(w, 400, "invalid_request", "Unsupported settings action.")
		return
	}
	h.harness.settings = s
	h.harness.mu.Unlock()
	writeJSON(w, 200, s)
}

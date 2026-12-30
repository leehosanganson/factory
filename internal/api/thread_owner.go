package restapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sort"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Person is a configured principal the server can name. It carries no
// credential: only the ID, the name shown for it, its role and whether it is enabled.
type Person struct {
	AccountName string
	ID          string
	Name        string
	Role        string
	Enabled     bool
}

// threadOwnerFields is the owner label a Thread projection carries. The owner is
// the person the request is assigned to; while it is, they may read and work on it as its submitter does.
type threadOwnerFields struct {
	Owner     string `json:"owner,omitempty"`
	OwnerName string `json:"owner_name,omitempty"`
	OwnerMine bool   `json:"owner_mine"`
}

// people returns the people the server can name right now.
func (h *Handler) people() []Person {
	if h.config.LivePeople != nil {
		return h.config.LivePeople()
	}
	return h.config.People
}

// PersonName resolves public names only. Sign-in and provider names are not part of Person.
func (h *Handler) PersonName(id string) string {
	if name := h.knownPersonName(id); name != "" {
		return name
	}
	return id
}

// knownPersonName is PersonName, but empty for somebody Factory has no name for, such as a removed person.
func (h *Handler) knownPersonName(id string) string {
	for _, p := range h.people() {
		if p.ID == id {
			if p.Role == "operator" && p.AccountName != "" {
				return p.AccountName
			}
			if p.Name != "" {
				return p.Name
			}
			if p.Role == "operator" {
				return "Admin"
			}
			break
		}
	}
	if id != "" && id == h.config.DashboardOperatorID {
		return "Admin"
	}
	return ""
}

// threadOwner projects a Thread's owner label for callerID; an unassigned Thread projects no owner.
func (h *Handler) threadOwner(owner, callerID string) threadOwnerFields {
	if owner == "" {
		return threadOwnerFields{}
	}
	return threadOwnerFields{Owner: owner, OwnerName: h.PersonName(owner), OwnerMine: owner == callerID}
}

// assignableOwner reports whether id names an enabled submitter or operator who may open the project alias.
func (h *Handler) assignableOwner(r *http.Request, id, alias string) bool {
	person, ok := h.enabledPerson(id)
	return ok && h.viewer(r, person).CanOpen(alias)
}

func (h *Handler) enabledPerson(id string) (restserver.Principal, bool) {
	for _, person := range h.people() {
		if person.ID == id {
			return restserver.Principal{ID: person.ID, Role: person.Role}, person.Enabled
		}
	}
	return restserver.Principal{}, false
}

// isAdmin is for work done while the person makes no request, so nothing else has checked that they are still enabled.
func (h *Handler) isAdmin(id string) bool {
	person, enabled := h.enabledPerson(id)
	if person.ID != "" && !enabled {
		return false
	}
	if person.Role == "operator" || id != "" && id == h.config.DashboardOperatorID {
		return true
	}
	// The shared API key acts as an operator without being a person, for as long as it is configured.
	_, shared := h.key.Fingerprint(restserver.Principal{ID: id, Role: "operator"})
	return shared && id == "legacy-shared"
}

type personView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type peopleResponse struct {
	People []personView `json:"people"`
}

// listPeople returns the enabled submitters and operators who can own a request,
// sorted by name. It exposes no role, credential or disabled principal. An agent
// of one project gets only those who may open a folder of it.
func (h *Handler) listPeople(w http.ResponseWriter, r *http.Request) {
	people := []personView{}
	for _, person := range h.people() {
		if !h.viewer(r, restserver.Principal{ID: person.ID, Role: person.Role}).sharesScope() {
			continue
		}
		if person.Enabled && (person.Role == "submitter" || person.Role == "operator") {
			people = append(people, personView{ID: person.ID, Name: h.PersonName(person.ID)})
		}
	}
	sort.Slice(people, func(i, j int) bool {
		if people[i].Name != people[j].Name {
			return people[i].Name < people[j].Name
		}
		return people[i].ID < people[j].ID
	})
	writeJSON(w, http.StatusOK, peopleResponse{People: people})
}

// threadOwnerInput requires the owner key; an empty string clears the owner. chosen comes only with the way back:
// the request then takes back the change that If-Match names, and false says that nobody had chosen yet, which is not
// the same as a cleared owner.
type threadOwnerInput struct {
	Shown   *restjobs.ShownAssignment `json:"shown"`
	Backlog *bool                     `json:"backlog"`
	Owner   *string                   `json:"owner"`
	Chosen  *bool                     `json:"chosen"`
}

// threadOwnerChange is what taking the change back needs: earlier is the body and revision the If-Match.
type threadOwnerChange struct {
	threadOwnerResponse
	Revision int64                `json:"revision,omitempty"`
	Earlier  restjobs.OwnerChoice `json:"earlier"`
}

type threadOwnerResponse struct {
	ID string `json:"id"`
	threadOwnerFields
}

func (h *Handler) setThreadWorking(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	var input struct {
		Working      *bool                     `json:"working"`
		IssueVersion string                    `json:"issue_version"`
		Shown        *restjobs.ShownAssignment `json:"shown"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"working", "shown", "issue_version"}, &input) {
		return
	}
	if input.Working == nil {
		writeError(w, 400, "invalid_request", "Supply working as true or false.")
		return
	}
	person := h.viewer(r, caller)
	store, ok := h.threadWriter(w, person)
	if !ok {
		return
	}
	thread, teammate, err := person.Thread(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	// A teammate can see conflicts but cannot take an unassigned ticket. The store
	// repeats the checks for writers under the same lock as the change.
	switch {
	case thread.Thread.CompletedAt != nil || !thread.PersonalWork():
		err = restjobs.ErrNotPlain
	case *input.Working && thread.Thread.Owner != "" && thread.Thread.Owner != caller.ID:
		err = restjobs.ErrOwnedByOther
	case teammate:
		err = restjobs.ErrNotFound
	case *input.Working && !h.assignableOwner(r, caller.ID, restjobs.ThreadRepository(thread)):
		err = restjobs.ErrNotFound
	default:
		var version string
		if *input.Working {
			version, ok = h.issueReview(w, r, person, thread, input.IssueVersion)
			if !ok {
				return
			}
		}
		thread, err = store.SetThreadWorkingAs(id, caller.ID, caller.Role == "operator", *input.Working, input.Shown.WithIssueReview(version))
	}
	switch {
	case errors.Is(err, restjobs.ErrNotPlain):
		writeError(w, 409, "not_plain", "This ticket is not available for personal work.")
	case errors.Is(err, restjobs.ErrOwnedByOther):
		writeError(w, 409, "owned_by_other", "Someone else owns this ticket.")
	case err != nil:
		h.writeManagerError(w, err)
	default:
		writeJSON(w, 200, threadOwnerResponse{ID: id, threadOwnerFields: h.threadOwner(thread.Thread.Owner, caller.ID)})
	}
}

// assignThreadOwner changes a Thread's owner label; an empty owner clears it.
// Only the submitter, the current owner, or an operator may change it; anyone
// else gets 404. The former owner loses what the assignment gave them.
func (h *Handler) assignThreadOwner(w http.ResponseWriter, r *http.Request, threadID string, caller restserver.Principal) {
	threadStore, ok := h.threadWriter(w, h.viewer(r, caller))
	if !ok {
		return
	}
	contentTypes := r.Header.Values("Content-Type")
	if len(contentTypes) != 1 {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	if mediaType, _, err := mime.ParseMediaType(contentTypes[0]); err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(h.config.MaxRequestBodyBytes)))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large.")
		} else {
			writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		}
		return
	}
	if !utf8.Valid(body) || validateJSONShape(body) != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	var input threadOwnerInput
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.Owner == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	owner := *input.Owner
	restore := input.Chosen != nil
	if restore && (input.Backlog != nil || !*input.Chosen && owner != "") {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var revision int64
	if restore {
		if revision, ok = scheduleIfMatch(w, r); !ok {
			return
		}
	}
	if owner != "" {
		// A ticket the caller cannot open has no project here, and the store refuses it below.
		thread, _, err := h.viewer(r, caller).Thread(threadID)
		if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
			h.writeManagerError(w, err)
			return
		}
		person, ok := h.enabledPerson(owner)
		if !ok || !h.viewer(r, person).opensThread(thread) {
			writeError(w, http.StatusBadRequest, "invalid_owner", "Owner must be an active person on this server, or empty to clear the owner.")
			return
		}
	}
	var snapshot restjobs.ThreadSnapshot
	if restore {
		snapshot, err = threadStore.RestoreThreadOwnerAs(threadID, caller.ID, caller.Role == "operator", restjobs.OwnerChoice{Owner: owner, Chosen: *input.Chosen}, revision, input.Shown)
	} else {
		snapshot, err = threadStore.AssignThreadOwnerWithBacklogAs(threadID, caller.ID, caller.Role == "operator", owner, input.Backlog, input.Shown)
		if err == restjobs.ErrNotPlain || err == restjobs.ErrOwnedByOther {
			writeError(w, 409, "cannot_move", "Only your own or unassigned Todo tickets can move in or out of Backlog.")
			return
		}
	}
	if errors.Is(err, restjobs.ErrOwnerConflict) {
		writeError(w, http.StatusConflict, "revision_conflict", "This ticket changed. Read it again.")
		return
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, threadOwnerChange{
		threadOwnerResponse: threadOwnerResponse{ID: snapshot.Thread.ID, threadOwnerFields: h.threadOwner(snapshot.Thread.Owner, caller.ID)},
		Revision:            snapshot.Thread.OwnerRevision(), Earlier: snapshot.EarlierOwner,
	})
}

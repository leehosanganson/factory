package restapi

import (
	"errors"
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Where the cards on a project's canvas stand. A card is a folder of the project, or a page, picture or request in one.
// Who sees the project page moves its cards. What they see of it is decided by canvasGate of access_projects.go, and no answer
// may tell of anything else.

// canvasAddress is the project page a canvas is on: a project, or a folder that stands alone. One of the two is set.
type canvasAddress struct {
	Project string `json:"project,omitempty"`
	Folder  string `json:"folder,omitempty"`
}

func (a canvasAddress) home() restjobs.CanvasHome {
	if a.Project != "" {
		return restjobs.ProjectCanvas(a.Project)
	}
	return restjobs.FolderCanvas(a.Folder)
}

type canvasResponse struct {
	// Editable is false when this server cannot keep places.
	Editable bool                   `json:"editable"`
	Places   []restjobs.CanvasPlace `json:"places"`
}

func (h *Handler) serveCanvas(w http.ResponseWriter, r *http.Request, at canvasAddress, caller restserver.Principal) {
	switch r.Method {
	case http.MethodPut:
		h.moveCards(w, r, at, caller)
	case http.MethodDelete:
		cleared, err := h.viewer(r, caller).ClearCanvas(r.Context(), at)
		if err != nil {
			h.writeProjectGroupError(w, err)
			return
		}
		h.threadEvents.canvasChanged(at, cleared)
		writeJSON(w, http.StatusOK, canvasResponse{Editable: true, Places: cleared})
	default:
		places, err := h.viewer(r, caller).Canvas(r.Context(), at)
		if errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
			writeJSON(w, http.StatusOK, canvasResponse{Places: []restjobs.CanvasPlace{}})
			return
		}
		if err != nil {
			h.writeProjectGroupError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, canvasResponse{Editable: true, Places: places})
	}
}

// canvasPlaceInput tells a missing item or number from an empty one.
type canvasPlaceInput struct {
	Folder string  `json:"folder"`
	Item   *string `json:"item"`
	X      *int    `json:"x"`
	Y      *int    `json:"y"`
}

func canvasPlaces(input []canvasPlaceInput) ([]restjobs.CanvasPlace, bool) {
	places := make([]restjobs.CanvasPlace, len(input))
	for i, place := range input {
		if place.Item == nil || place.X == nil || place.Y == nil {
			return nil, false
		}
		places[i] = restjobs.CanvasPlace{Folder: place.Folder, Item: *place.Item, X: *place.X, Y: *place.Y}
	}
	return places, true
}

// moveCards reads {"moved": [place...], "rest": [place...]}. rest are the cards the browser placed by itself: they stay
// where the person saw them, unless someone moved them before. The form is checked before anything is looked up, so a
// refusal of it says nothing about the project or its cards.
func (h *Handler) moveCards(w http.ResponseWriter, r *http.Request, at canvasAddress, caller restserver.Principal) {
	var input struct {
		Moved []canvasPlaceInput `json:"moved"`
		Rest  []canvasPlaceInput `json:"rest"`
	}
	// A full change is larger than the limit an operator may set for requests.
	if !decodeStrictJSON(w, r, maxRequestBodyBytes, []string{"moved", "rest"}, &input) {
		return
	}
	moved, movedOK := canvasPlaces(input.Moved)
	rest, restOK := canvasPlaces(input.Rest)
	if !movedOK || !restOK || restjobs.CheckCanvasPlaces(slices.Concat(moved, rest)) != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Send 1 to 2,000 different cards, each with its folder, item, x and y.")
		return
	}
	placed, err := h.viewer(r, caller).MoveCards(r.Context(), at, moved, rest)
	if err != nil {
		h.writeProjectGroupError(w, err)
		return
	}
	h.threadEvents.canvasChanged(at, placed)
	w.WriteHeader(http.StatusNoContent)
}

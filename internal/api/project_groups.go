package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Projects that hold several folders. What a person sees of them, and so everything decided or answered here, comes
// from ProjectGroups of access_projects.go. No answer may tell that a project or folder exists which the person cannot open: it
// answers like one that does not exist, and a folder in such a project like one that stands alone.

// maxProjectGroupsPerPerson counts the projects a person made and still sees. A limit for the whole server would tell
// how many others there are.
const maxProjectGroupsPerPerson = 100

var (
	errProjectGroupChanged   = errors.New("the project changed since it was read")
	errProjectGroupForbidden = errors.New("only the maker of a project or an admin may do this")
	errMainFolderByAgent     = errors.New("a connected agent may not choose or move a main folder")
	errProjectGroupLimit     = errors.New("this person made too many projects")
	errMainFolderStays       = errors.New("the main folder cannot leave while the project has other folders")
)

type projectGroupsResponse struct {
	// Editable is false when this server cannot keep projects.
	Editable bool               `json:"editable"`
	Projects []projectGroupView `json:"projects"`
	// Code is the code of every project the person may open, also of a server that cannot keep projects.
	Code []codeFolder `json:"code"`
}

type folderProjectResponse struct {
	Folder  string  `json:"folder"`
	Project *string `json:"project"`
	// LeftRevision is set when this very move took out a main folder: the revision of the project it left.
	LeftRevision *int64 `json:"left_revision"`
}

func (h *Handler) writeProjectGroupError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errProjectGroupChanged):
		writeError(w, http.StatusConflict, "revision_conflict", "Someone changed this. Check it and try again.")
	case errors.Is(err, errProjectGroupForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "Only the person who made this project, or an admin, can do this.")
	case errors.Is(err, errMainFolderByAgent):
		writeAgentRefusal(w, "The main folder decides who sees the project, so a person changes it in Factory.")
	case errors.Is(err, errProjectGroupLimit):
		writeError(w, http.StatusConflict, "project_limit", "You already have the most projects one person can make. Delete one you no longer need.")
	case errors.Is(err, errMainFolderStays):
		writeError(w, http.StatusConflict, "main_folder", "This is the main folder. Choose another main folder first, or move the others out.")
	case errors.Is(err, restjobs.ErrProjectGroupsUnsupported):
		writeError(w, http.StatusServiceUnavailable, "durable_store_required", "Projects with several folders require SQLite or PostgreSQL persistence.")
	case errors.Is(err, restjobs.ErrNotFound), errors.Is(err, restjobs.ErrInvalidInput), errors.Is(err, restjobs.ErrManagerClosed):
		h.writeManagerError(w, err)
	default:
		h.writeManagerError(w, errProjectsUnavailable)
	}
}

func (h *Handler) serveProjectGroups(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	if r.Method == http.MethodPost {
		h.createProjectGroup(w, r, caller)
		return
	}
	person := h.viewer(r, caller)
	seen, code, err := person.ProjectGroups(r.Context())
	if errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		writeJSON(w, http.StatusOK, projectGroupsResponse{Projects: []projectGroupView{}, Code: person.CodeFolders(r.Context())})
		return
	}
	if err != nil {
		h.writeProjectGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, projectGroupsResponse{Editable: true, Projects: seen, Code: code})
}

func (h *Handler) serveProjectGroup(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	if r.Method == http.MethodDelete {
		h.deleteProjectGroup(w, r, id, caller)
		return
	}
	h.updateProjectGroup(w, r, id, caller)
}

// knowsFolder reports whether a Worker or a connection offers a project or notebook of this name. It is asked before the
// store, whose transaction must not wait for anything else.
func (h *Handler) knowsFolder(alias string) bool {
	known, _ := h.knownProjects()
	return slices.ContainsFunc(known, func(project knownProject) bool { return project.alias == alias })
}

func projectGroupByID(seen []projectGroupView, id string) *projectGroupView {
	if at := slices.IndexFunc(seen, func(project projectGroupView) bool { return project.ID == id }); at >= 0 {
		return &seen[at]
	}
	return nil
}

// answer is a project of the change as the person sees it now.
func (c projectGroupChange) answer(ctx context.Context, id string) (projectGroupView, error) {
	seen, err := c.ProjectGroups(ctx)
	if err != nil {
		return projectGroupView{}, err
	}
	if project := projectGroupByID(seen, id); project != nil {
		return *project, nil
	}
	return projectGroupView{}, restjobs.ErrNotFound
}

func (h *Handler) createProjectGroup(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	var input struct {
		Name    string  `json:"name"`
		Picture string  `json:"picture"`
		Folder  *string `json:"folder"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"name", "picture", "folder"}, &input) {
		return
	}
	name, err := restjobs.ParseProjectGroupName(input.Name)
	if err != nil {
		writeProjectGroupName(w)
		return
	}
	if err := restjobs.CheckProjectPicture(input.Picture); err != nil {
		writeProjectPicture(w)
		return
	}
	// The main folder decides who sees the project, which a person chooses.
	if _, ok := actingAgent(r); ok && input.Folder != nil {
		writeAgentRefusal(w, "A person chooses a project's main folder in Factory. Make the project without one.")
		return
	}
	known := input.Folder != nil && h.knowsFolder(*input.Folder)
	var project projectGroupView
	err = h.viewer(r, caller).changeProjectGroups(r.Context(), func(ctx context.Context, change projectGroupChange) error {
		seen, err := change.ProjectGroups(ctx)
		if err != nil {
			return err
		}
		if input.Folder != nil {
			if !change.MayPlace(*input.Folder, known, seen) {
				return restjobs.ErrNotFound
			}
			if projectGroupOf(seen, *input.Folder) != nil {
				return errProjectGroupChanged // The person saw it standing alone.
			}
		}
		made := 0
		for _, project := range seen {
			if project.mine {
				made++
			}
		}
		if made >= maxProjectGroupsPerPerson {
			return errProjectGroupLimit
		}
		id, err := change.Create(ctx, name, input.Picture)
		if err != nil {
			return err
		}
		if input.Folder != nil {
			if err := change.PlaceFolder(ctx, *input.Folder, id, true); err != nil {
				return err
			}
		}
		project, err = change.answer(ctx, id)
		return err
	})
	if err != nil {
		h.writeProjectGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, project)
}

func writeProjectGroupName(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, "invalid_request", "A project name has 1 to 80 characters on one line.")
}

func writeProjectPicture(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, "invalid_request", "Choose one of the pictures Factory has.")
}

// updateProjectGroup changes the name, the picture and the main folder of a project, each only when it differs. Who sees
// the project may change its name and picture. The main folder decides who sees it, so only its maker and the admin choose that.
func (h *Handler) updateProjectGroup(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	var input struct {
		Name     string  `json:"name"`
		Picture  *string `json:"picture"` // Nothing keeps the stored one.
		Main     *string `json:"main"`
		Revision int64   `json:"revision"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"name", "picture", "main", "revision"}, &input) {
		return
	}
	name, err := restjobs.ParseProjectGroupName(input.Name)
	if err != nil {
		writeProjectGroupName(w)
		return
	}
	if input.Picture != nil {
		if err := restjobs.CheckProjectPicture(*input.Picture); err != nil {
			writeProjectPicture(w)
			return
		}
	}
	if input.Revision < 1 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Send the revision of the project you changed.")
		return
	}
	_, byAgent := actingAgent(r) // The main folder decides who sees the project, so a person chooses it.
	var project projectGroupView
	err = h.viewer(r, caller).changeProjectGroups(r.Context(), func(ctx context.Context, change projectGroupChange) error {
		before, err := change.answer(ctx, id)
		if err != nil {
			return err
		}
		if before.Revision != input.Revision {
			return errProjectGroupChanged
		}
		if input.Main != nil && (before.Main == nil || *before.Main != *input.Main) {
			if !slices.Contains(before.Folders, *input.Main) {
				return restjobs.ErrNotFound
			}
			if byAgent {
				return errMainFolderByAgent
			}
			if !before.CanManage {
				return errProjectGroupForbidden
			}
			if err := change.ChooseMain(ctx, id, *input.Main); err != nil {
				return err
			}
		}
		picture := before.Picture
		if input.Picture != nil {
			picture = *input.Picture
		}
		if name != before.Name || picture != before.Picture {
			if err := change.Relabel(ctx, id, name, picture); err != nil {
				return err
			}
		}
		project, err = change.answer(ctx, id)
		return err
	})
	if err != nil {
		h.writeProjectGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, project)
}

// deleteProjectGroup removes the project and nothing else. Its folders stand alone again.
func (h *Handler) deleteProjectGroup(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	err := h.viewer(r, caller).changeProjectGroups(r.Context(), func(ctx context.Context, change projectGroupChange) error {
		project, err := change.answer(ctx, id)
		if err != nil {
			return err
		}
		if !project.CanManage {
			return errProjectGroupForbidden
		}
		return change.Delete(ctx, id)
	})
	if err != nil {
		h.writeProjectGroupError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setFolderProject reads {"project": id|null, "from": id|null} and moves a folder into a project, or out of any. from is
// the project the folder is in as this person sees it. A folder in a project they cannot see stands alone to them, and
// moves like one that does: a refusal would tell of that project.
func (h *Handler) setFolderProject(w http.ResponseWriter, r *http.Request, alias string, caller restserver.Principal) {
	var input struct {
		Project json.RawMessage `json:"project"`
		From    json.RawMessage `json:"from"`
	}
	if !decodeStrictJSON(w, r, h.config.MaxRequestBodyBytes, []string{"project", "from"}, &input) {
		return
	}
	target, targetOK := nullableString(input.Project)
	from, fromOK := nullableString(input.From)
	empty := func(raw json.RawMessage, id string) bool { return id == "" && string(raw) != "null" }
	if !targetOK || !fromOK || empty(input.Project, target) || empty(input.From, from) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Name the project to move to and the one the folder is in now. Each is an ID or null.")
		return
	}
	_, byAgent := actingAgent(r)
	known := h.knowsFolder(alias)
	answer := folderProjectResponse{Folder: alias}
	err := h.viewer(r, caller).changeProjectGroups(r.Context(), func(ctx context.Context, change projectGroupChange) error {
		answer.LeftRevision = nil
		seen, err := change.ProjectGroups(ctx)
		if err != nil {
			return err
		}
		into := projectGroupByID(seen, target)
		if !change.MayPlace(alias, known, seen) || target != "" && into == nil {
			return restjobs.ErrNotFound
		}
		home := ""
		current := projectGroupOf(seen, alias)
		if current != nil {
			home = current.ID
		}
		if home != from {
			return errProjectGroupChanged
		}
		if home == target {
			return nil // Also for a folder whose project they cannot see. It stays there.
		}
		if current != nil && current.Main != nil && *current.Main == alias {
			if byAgent {
				return errMainFolderByAgent
			}
			if !current.CanManage {
				return errProjectGroupForbidden // Without it, others no longer see the project.
			}
			if len(current.Folders) > 1 {
				return errMainFolderStays
			}
			left := current.Revision + 1
			answer.LeftRevision = &left
		}
		// It never becomes the main folder by itself: that could show the project's name to more people.
		return change.PlaceFolder(ctx, alias, target, false)
	})
	if err != nil {
		h.writeProjectGroupError(w, err)
		return
	}
	if target != "" {
		answer.Project = &target
	}
	writeJSON(w, http.StatusOK, answer)
}

// placeNotebook puts a notebook that was just made into a project its maker sees, and reports whether it is there. The
// notebook exists either way. It never becomes the main folder, which could show the project's name to more people.
func (h *Handler) placeNotebook(ctx context.Context, notebook, id string, maker viewer) bool {
	if notebook == "" {
		return false
	}
	err := maker.changeProjectGroups(ctx, func(ctx context.Context, change projectGroupChange) error {
		seen, err := change.ProjectGroups(ctx)
		if err != nil {
			return err
		}
		// The project can be gone, or hidden from them, since the notebook was asked for.
		if projectGroupByID(seen, id) == nil || !change.MayPlace(notebook, true, seen) {
			return restjobs.ErrNotFound
		}
		return change.PlaceFolder(ctx, notebook, id, false)
	})
	if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
		log.Printf("a new notebook was not put in its project")
	}
	return err == nil
}

// leaveOldProject takes a new notebook out of the project that an older folder of the same name was in, and forgets the
// canvas of that folder, which names its pages. A folder deleted on disk tells nobody, so both can still be there.
func (h *Handler) leaveOldProject(ctx context.Context, notebook string, maker viewer) {
	if notebook == "" {
		return
	}
	err := maker.changeProjectGroups(ctx, func(ctx context.Context, change projectGroupChange) error {
		if err := change.PlaceFolder(ctx, notebook, "", false); err != nil {
			return err
		}
		return change.ForgetFolderCanvas(ctx, notebook)
	})
	if err != nil && !errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		log.Printf("a new notebook may still be in the project of an older one with the same name")
	}
}

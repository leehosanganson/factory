package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// An agent can leave tasks, notes and tickets in its hand-in folder. The Worker sends them inside the finish of a run
// that succeeded, and the Controller makes them before it records the finish:
//
//  1. BeginHandIn accepts the result. A run that was canceled or taken over ends here, with nothing made.
//  2. SettleHandIn records each decision except assignments and tasks. When something cannot be reached now, the Worker
//     gets 503 and sends the same finish again, so the run is not shown as done before its hand-in is decided.
//  3. The finish records the result, settles the assignments and tasks and adds the list to the answer in one transaction.
//
// A repeated request goes over the same steps. A ticket has an idempotency key from the run and the file, and a note is
// recognised by the name of its author, which has both too.
type handInStore interface {
	FinishHandInAttempt(restjobs.AttemptHandle, restjobs.VerificationEvidence, *restjobs.RemotePublicationResult, restjobs.HandInPlan) error
	BeginHandIn(a restjobs.AttemptHandle, files int) (restjobs.HandInState, error)
	PlaceHandIn(a restjobs.AttemptHandle, position int, notebook string) (string, error)
	SettleHandIn(a restjobs.AttemptHandle, position int, result string) (string, error)
}

const (
	// maxHandInNoteNames is how many names are tried for one note, as the connected agents do.
	maxHandInNoteNames = 20
	// maxShownRefusals keeps the list short enough for the answer it joins.
	maxShownRefusals = 10
	maxHandInTitle   = 60
	maxHandInName    = 40
)

var (
	// handInRequestTime is how long one request works on a hand-in. It is less than a Worker waits for its answer.
	handInRequestTime = 6 * time.Second
	// handInPatience is how long a file is tried again before the run ends without it.
	handInPatience = 2 * time.Minute

	errHandInWaits = errors.New("the hand-in cannot be made now")
)

// handInRefused is why a file was not made, in the words the person reads.
type handInRefused string

func (r handInRefused) Error() string { return string(r) }

var handInReasons = map[restjobs.HandInRefusal]string{
	restjobs.HandInLink:       "it is a link",
	restjobs.HandInNotFile:    "it is not a file",
	restjobs.HandInMisplaced:  "it is not a Markdown file in notes or tickets",
	restjobs.HandInTooMany:    "there were too many files",
	restjobs.HandInTooLarge:   "it is too long",
	restjobs.HandInNotText:    "it is not plain text",
	restjobs.HandInUnreadable: "it could not be read",
}

// mayHandIn says whether a run can leave notes and tickets: one that works on a ticket, and an agent that was mentioned.
// The combine of two results has nobody who asked for them.
func mayHandIn(job restjobs.Snapshot, onTicket bool) bool {
	return job.Request.Reply != nil || onTicket && job.Request.Combine == nil
}

func validHandIn(handIn restjobs.HandIn) bool {
	if len(handIn.Files) == 0 || len(handIn.Files) > restjobs.MaxHandInFiles || handIn.More < 0 || handIn.More > 1<<20 {
		return false
	}
	return !slices.ContainsFunc(handIn.Files, func(file restjobs.HandInFile) bool {
		known := file.Kind == restjobs.HandInNote || file.Kind == restjobs.HandInTicket || file.Kind == restjobs.HandInTasks && file.Name == "tasks.md"
		if file.Refused != "" {
			known = handInReasons[file.Refused] != "" && file.Text == "" && (known || file.Kind == "")
		}
		return !known || file.Name == "" || len(file.Name) > restjobs.MaxHandInNameBytes || strings.ContainsFunc(file.Name, unicode.IsControl)
	})
}

// takeHandIn makes the notes and tickets and leaves tasks and assignments for the finish transaction.
func (h *Handler) takeHandIn(ctx context.Context, records handInStore, attempt restjobs.AttemptHandle, handIn restjobs.HandIn, evidence *restjobs.VerificationEvidence, plan *restjobs.HandInPlan) error {
	ctx, cancel := context.WithTimeout(ctx, handInRequestTime)
	defer cancel()
	files := handIn.Files
	if handIn.More > 0 {
		files = append(slices.Clone(files), restjobs.HandInFile{Refused: restjobs.HandInTooMany})
	}
	state, err := records.BeginHandIn(attempt, len(files))
	if err != nil {
		return err
	}
	results := state.Results
	if slices.Contains(results, "") {
		run, err := h.handInRun(attempt.JobID)
		if err != nil {
			return err
		}
		ctx = h.notebookOperation(ctx)
		if err := h.checkLocations(ctx); err != nil {
			return errHandInWaits
		}
		// All assignments stay in this folder. Its location may have changed since the claim.
		if run.noPublish {
			if plan.Notebook, err = h.workedOnNotebook(ctx, run.folder, evidence); err != nil {
				return errHandInWaits
			}
		}
		run.person.locations = ctx
		run.evidence = evidence
		run.records, run.attempt, run.plan, run.late = records, attempt, plan, state.Age >= handInPatience
		refused := handInLimits(files, h.config.MaxTaskBytes)
		for i, file := range files {
			if results[i] != "" {
				continue
			}
			if ctx.Err() != nil {
				return errHandInWaits
			}
			var result string
			err := refused[i]
			if err == nil {
				result, err = run.make(ctx, i, file)
				if err == nil && result == "" { // Assignments and tasks need the final state of this run.
					continue
				}
			}
			var reason handInRefused
			if err != nil && !errors.As(err, &reason) {
				if !run.late || errors.Is(err, errLocationUnknown) || errors.Is(err, errNotebookMoving) {
					return errHandInWaits
				}
				reason = "Factory could not reach the project in time"
			}
			if reason != "" {
				result = "`" + shownLine(file.Name, maxHandInName) + "`: " + string(reason)
				if run.goal != "" && file.Name != "" {
					result = fmt.Sprintf("File %d: %s", i+1, reason)
				} else if file.Name == "" {
					result = fmt.Sprintf("%d more: %s", handIn.More, reason)
				}
				result = "-" + result
			} else {
				result = "+" + result
			}
			if results[i], err = records.SettleHandIn(attempt, i, result); err != nil {
				return errHandInWaits
			}
		}
	}
	plan.AddList, plan.Results = addHandIn, results
	return nil
}

// handInLimits says which files are over the limits. It reads only the request, so a repeated one decides the same.
func handInLimits(files []restjobs.HandInFile, maxTaskBytes int) []error {
	refused := make([]error, len(files))
	left := map[string]int{restjobs.HandInNote: restjobs.MaxHandInNotes, restjobs.HandInTicket: restjobs.MaxHandInTickets, restjobs.HandInTasks: 1}
	total := 0
	for i, file := range files {
		if file.Refused != "" {
			refused[i] = handInRefused(handInReasons[file.Refused])
			continue
		}
		limit, words := projectsfolder.MaxPageBytes, fmt.Sprintf("a run can make %d notes", restjobs.MaxHandInNotes)
		if file.Kind == restjobs.HandInTicket {
			limit, words = maxTaskBytes, fmt.Sprintf("a run can make %d tickets", restjobs.MaxHandInTickets)
		} else if file.Kind == restjobs.HandInTasks {
			limit, words = restjobs.MaxHandInBytes, "use one tasks.md file"
		}
		switch {
		case !utf8.ValidString(file.Text) || strings.ContainsRune(file.Text, 0):
			refused[i] = handInRefused(handInReasons[restjobs.HandInNotText])
		case len(file.Text) > limit:
			refused[i] = handInRefused(handInReasons[restjobs.HandInTooLarge])
		case left[file.Kind] == 0:
			refused[i] = handInRefused(words)
		case total+len(file.Text) > restjobs.MaxHandInBytes:
			refused[i] = handInRefused("the files are too long together")
		default:
			left[file.Kind]--
			total += len(file.Text)
		}
	}
	return refused
}

// handInRun is one run whose files are made now. The person's rights are read again for each request.
type handInRun struct {
	proposals           proposalStore
	h                   *Handler
	records             handInStore
	plan                *restjobs.HandInPlan
	evidence            *restjobs.VerificationEvidence
	attempt             restjobs.AttemptHandle
	job                 string
	thread, goal, agent string
	folder              string
	person              viewer
	enabled, reply      bool
	noPublish           bool
	label               string
	// late says that no more time is left to try again.
	late bool
}

func (h *Handler) handInRun(jobID string) (*handInRun, error) {
	job, err := h.manager.Get(jobID)
	if err != nil {
		return nil, err
	}
	threadID := ""
	onTicket := false
	if store, ok := h.manager.(restjobs.ThreadStore); ok && job.Request.Reply == nil {
		threadID, err = store.JobThreadID(context.Background(), jobID)
		if err != nil {
			return nil, err
		}
		onTicket = threadID != ""
	}
	if !mayHandIn(job, onTicket) {
		return nil, restjobs.ErrInvalidInput
	}
	agent := job.ClaimedAgent
	id, label := job.Submitter, ""
	if reply := job.Request.Reply; reply != nil {
		threadID, agent = reply.ThreadID, reply.Agent
		id, label = reply.RequestedBy, reply.AgentName
	} else if agent := job.ClaimedAgent; agent != "" {
		label = agentLabel(agent, h.agentStatuses())
	}
	goal := ""
	plans, ok := h.manager.(proposalStore)
	if ok && threadID != "" {
		goal, err = plans.PlanningGoal(threadID)
		if err != nil {
			return nil, err
		}
		if goal != "" && job.Request.Reply != nil {
			return nil, restjobs.ErrInvalidInput
		}
	}
	_, enabled := h.enabledPerson(id)
	return &handInRun{h: h, proposals: plans, thread: threadID, goal: goal, noPublish: job.Request.NoPublish, reply: job.Request.Reply != nil, agent: agent, job: job.ID, folder: job.Request.Repository, person: h.backgroundViewer(id, h.accessReader()), enabled: enabled || h.isAdmin(id), label: agentCreditName(label)}, nil
}

// workedOnNotebook says whether the folder of a run is a notebook, also when no Worker has reported its folders lately.
func (h *Handler) workedOnNotebook(ctx context.Context, folder string, evidence *restjobs.VerificationEvidence) (bool, error) {
	if err := h.refuseInDatabase(ctx, folder); errors.Is(err, errNotebookNotAvailable) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	return h.notebookResult(restjobs.Snapshot{Request: restjobs.Request{Repository: folder}, Verification: evidence}), nil
}

// noteHome is the notebook that takes the note of a run on folder. A run on a notebook keeps its note there, because the
// main notebook of the project may be open to more people. So while nobody knows what the folder is, as after a restart
// and before the Workers have reported, there is no answer: a reply does not say itself what it worked on.
func (h *Handler) noteHome(ctx context.Context, person viewer, folder string, evidence *restjobs.VerificationEvidence) (string, error) {
	if worked, err := h.workedOnNotebook(ctx, folder, evidence); err != nil || worked {
		return folder, err
	}
	projects, _ := h.knownProjects()
	at := slices.IndexFunc(projects, func(project knownProject) bool { return project.alias == folder })
	if at < 0 {
		return "", errProjectsUnavailable
	}
	if projects[at].notebook {
		return folder, nil
	}
	return person.noteNotebook(ctx, folder)
}

// agentCreditName is an agent's label without the marks that the credit of a ticket and of a note cannot hold.
func agentCreditName(label string) string {
	name := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if strings.ContainsRune("@<>,", r) {
			return ' '
		}
		return r
	}, label)), " ")
	if !restjobs.ValidAgentKeyName(name) {
		return "Agent"
	}
	return name
}

// make makes one note or ticket and returns its link. A handInRefused is final, and any other error asks for another try.
func (r *handInRun) make(ctx context.Context, position int, file restjobs.HandInFile) (string, error) {
	open, err := r.person.openProjects()
	if err != nil {
		return "", err
	}
	if !r.enabled || !open.All && !r.person.CanOpen(r.folder) {
		return "", handInRefused("the person who asked may not open this project any more")
	}
	if file.Kind == restjobs.HandInTicket {
		return r.give(ctx, position, file)
	}
	if file.Kind == restjobs.HandInTasks {
		return r.tasks(ctx, position, file.Text)
	}
	head, title, body := readHandIn(file.Text)
	if title == "" {
		return "", handInRefused("it has no title")
	}
	return r.note(ctx, position, head, title, body)
}

func (r *handInRun) tasks(ctx context.Context, position int, text string) (string, error) {
	if r.thread == "" {
		return "", handInRefused("there is no ticket to add it to")
	}
	if r.goal != "" {
		return "", handInRefused("a plan can only suggest new tickets")
	}
	f := &restjobs.HandInTaskFile{Position: position, ThreadID: r.thread, Actor: r.person.caller.ID, Operator: r.person.operator(), Agent: r.agent}
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(f.Lines) == restjobs.MaxHandInTasks {
			f.Lines = append(f.Lines, restjobs.HandInTask{Refusal: "a run can add only 10 tasks"})
			break
		}
		rest, prefix := strings.CutPrefix(line, "- [")
		name, body, ok := strings.Cut(rest, "] ")
		name = strings.TrimSpace(name)
		task := restjobs.HandInTask{Text: body, Title: linkWords.Replace(shownLine(body, maxHandInName))}
		if !prefix || !ok {
			task.Refusal = "use - [Name] followed by the task"
		} else if name != "" {
			matches := r.matches(name)
			if len(matches) != 1 {
				task.Refusal = "choose one available name"
			} else {
				task.Person, task.Agent = matches[0].owner, matches[0].agent
				if task.Agent != "" {
					if allowed, _ := r.h.assignmentIn(ctx, r.folder); !allowed {
						task.Refusal = "the person cannot start work here"
					}
				}
			}
		}
		f.Lines = append(f.Lines, task)
	}
	if len(f.Lines) == 0 {
		return "", handInRefused("there are no tasks")
	}
	r.plan.Tasks = f
	return "", nil
}

func (r *handInRun) ticket(ctx context.Context, position int, title, body string, assignment *restjobs.HandInAssignment) (string, error) {
	store, ok := r.h.manager.(restjobs.ThreadStore)
	if !ok {
		return "", errThreadsUnavailable
	}
	if allowed, _, err := r.h.repositoryAdmission(ctx, r.folder); errors.Is(err, errLocationUnknown) {
		return "", err
	} else if !allowed {
		return "", errHandInWaits
	}
	key := "hand-in:" + r.job + ":" + strconv.Itoa(position)
	created, _, err := threadChanges{person: r.person, store: store}.CreateTicketAs(key, r.person.caller.ID, restjobs.Ticket{
		Repository: r.folder, Task: strings.TrimSpace(title + "\n\n" + body), Via: r.label, Sessions: true,
	})
	switch {
	case errors.Is(err, restjobs.ErrIdempotencyConflict):
		return "", handInRefused("the earlier ticket does not match this file")
	case errors.Is(err, restjobs.ErrInvalidInput):
		return "", handInRefused("a ticket cannot hold this text")
	case err != nil:
		return "", err
	}
	assignment.ThreadID = created.Thread.ID
	return r.made(ctx, title, restjobs.AssetRef{Kind: restjobs.AssetTicket, Ref: created.Thread.ID})
}

func (r *handInRun) note(ctx context.Context, position int, head, title, body string) (string, error) {
	notebook, err := r.h.noteHome(ctx, r.person, r.folder, r.evidence)
	if err != nil {
		return "", err
	}
	if notebook, err = r.records.PlaceHandIn(r.attempt, position, notebook); err != nil {
		return "", err
	}
	// A retry keeps the first destination, even if another notebook was chosen today.
	if !r.person.CanOpen(notebook) {
		return "", handInRefused("the person who asked may not open this project any more")
	}
	content := head + "# " + title + "\n"
	if body != "" {
		content += "\n" + body + "\n"
	}
	author := "run-" + r.job + "-" + strconv.Itoa(position)
	for attempt := range maxHandInNoteNames {
		file := projectsfolder.PageFileName(title, attempt+1)
		_, err := r.h.newAgentPage(ctx, notebook, "pages/"+file, content, r.person.caller.ID, ActingAgent{ID: author, Name: r.label})
		var refusal *notebookCallError
		if errors.As(err, &refusal) {
			switch refusal.code {
			case "page_exists":
				// An earlier request may have made it, and someone may have written in it since.
				mine, err := r.h.wroteOwnPage(ctx, notebook, "pages/"+file, "connected-"+author)
				if err != nil {
					return "", err
				}
				if !mine {
					continue
				}
				err = nil
			case "page_too_large":
				return "", handInRefused(handInReasons[restjobs.HandInTooLarge])
			case "notebook_full", "notebook_too_large":
				return "", handInRefused("the notes have no room left")
			case "invalid", "unsupported", "not_notebook", "not_found", notebookNotAvailableCode:
				return "", handInRefused("the notes cannot take it")
			default:
				return "", err
			}
		} else if err != nil {
			return "", err
		}
		return r.made(ctx, title, restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: notebook + "/" + file})
	}
	return "", handInRefused("there are already many notes with this title")
}

// made puts a new note or ticket on the ticket of the run and returns its link. When that fails, the repeated finish
// finds the asset and tries again. In the end the asset counts as made without it.
func (r *handInRun) made(ctx context.Context, title string, ref restjobs.AssetRef) (string, error) {
	err := r.h.linkMade(ctx, r.thread, restjobs.ThreadAsset{AddedBy: r.agent, AddedByName: r.label, JobID: r.job}, ref)
	if err != nil {
		if !r.late {
			return "", errHandInWaits
		}
		log.Printf("hand-in: an asset of run %s is not on its ticket: %v", r.job, err)
	}
	return r.h.handInLink(title, ref), nil
}

// newAgentPage makes a page that an agent wrote for a person. It never changes a page that is there.
func (h *Handler) newAgentPage(ctx context.Context, notebook, pagePath, content, person string, agent ActingAgent) (json.RawMessage, error) {
	credit := h.contribution(person, "")
	credit.Agent, credit.Label, credit.Direct = "connected-"+agent.ID, agent.Name, true
	return h.pages.Save(ctx, notebook, pagePath, content, "", projectsfolder.EncodeContributors([]projectsfolder.Contribution{credit}))
}

// wroteOwnPage reports whether the agent has written a version of the page.
func (h *Handler) wroteOwnPage(ctx context.Context, notebook, pagePath, agent string) (bool, error) {
	data, err := h.backend.callNotebook(ctx, "history", notebook, map[string]string{"path": pagePath, "include_credits": "yes"})
	if err != nil {
		return false, err
	}
	var history struct {
		Versions []projectsfolder.Version `json:"versions"`
	}
	if err := json.Unmarshal(data, &history); err != nil {
		return false, err
	}
	for _, version := range history.Versions {
		if slices.ContainsFunc(projectsfolder.DecodeContributors(version.Credits), func(by projectsfolder.Contribution) bool { return by.Agent == agent }) {
			return true, nil
		}
	}
	return false, nil
}

// handInLink is the title as a link to the asset. Without the store's number the title stands alone.
func (h *Handler) handInLink(title string, ref restjobs.AssetRef) string {
	title = shownLine(title, maxHandInTitle)
	if id := h.assetIDs(ref)[ref]; id != "" {
		return "[" + linkWords.Replace(title) + "](#asset/" + id + ")"
	}
	return title
}

// shownLine is text as one short line without marks that would end a piece of code.
func shownLine(text string, limit int) string {
	text = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == '`' || !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, " "))), " ")
	if runes := []rune(text); len(runes) > limit {
		text = string(runes[:limit-1]) + "…"
	}
	return text
}

var linkWords = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)

// readHandIn takes a file apart: the head that names the type of a note, the first line as its title, and the rest.
func readHandIn(text string) (head, title, body string) {
	text = strings.TrimLeftFunc(strings.ReplaceAll(strings.TrimPrefix(text, "\uFEFF"), "\r\n", "\n"), unicode.IsSpace)
	if head, body = projectsfolder.SplitPageHead(text); head == "" {
		body = withoutUnknownHead(text)
	} else if !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	title, body, _ = strings.Cut(strings.TrimLeftFunc(body, unicode.IsSpace), "\n")
	if heading := strings.TrimLeft(title, "#"); heading == "" || heading[0] == ' ' || heading[0] == '\t' {
		title = heading
	}
	return head, strings.TrimSpace(title), strings.TrimSpace(body)
}

// withoutUnknownHead leaves out settings between two lines of dashes that Factory does not know, so that the title is
// the first line after them.
func withoutUnknownHead(text string) string {
	rest, found := strings.CutPrefix(text, "---\n")
	if !found {
		return text
	}
	settings, body, found := strings.Cut(rest, "\n---\n")
	if !found || slices.ContainsFunc(strings.Split(settings, "\n"), func(line string) bool {
		return line != "" && !strings.Contains(line, ":") && !strings.HasPrefix(strings.TrimSpace(line), "-")
	}) {
		return text
	}
	return body
}

// addHandIn puts the list of what was made and refused after the run's answer, which gives way when both are too long.
func addHandIn(evidence *restjobs.VerificationEvidence, results []string) {
	var made, refused []string
	suggestions := 0
	for _, result := range results {
		if strings.HasPrefix(result, "+Suggestion:") {
			suggestions++
		} else if link, ok := strings.CutPrefix(result, "+"); ok {
			made = append(made, "- "+link)
		} else {
			refused = append(refused, "- "+strings.TrimPrefix(result, "-"))
		}
	}
	if more := len(refused) - maxShownRefusals; more > 0 {
		refused = append(refused[:maxShownRefusals], fmt.Sprintf("- %d more", more))
	}
	var parts []string
	if suggestions == 1 {
		parts = append(parts, "Suggested 1 ticket.")
	} else if suggestions > 1 {
		parts = append(parts, fmt.Sprintf("Suggested %d tickets.", suggestions))
	}
	if len(made) > 0 {
		parts = append(parts, "Made:\n"+strings.Join(made, "\n"))
	}
	if len(refused) > 0 {
		parts = append(parts, "Not made:\n"+strings.Join(refused, "\n"))
	}
	list := strings.Join(parts, "\n\n")
	// A full set of tasks, tickets, names and refusals can exceed the answer on its own.
	if len(list) > restjobs.MaxTaskReplyBytes {
		list = strings.ToValidUTF8(list[:restjobs.MaxTaskReplyBytes-len("…")], "") + "…"
		evidence.ReplyTruncated = true
	}
	answer := strings.TrimSpace(evidence.Reply)
	const fence = "\n```"
	if room := restjobs.MaxTaskReplyBytes - len(list) - len("\n\n") - len(fence); len(answer) > room {
		answer, evidence.ReplyTruncated = strings.TrimSpace(strings.ToValidUTF8(answer[:max(room, 0)], "")), true
	}
	if strings.Count(answer, "```")%2 == 1 {
		answer += fence // The cut, or the agent, left a block of code open, which would swallow the list.
	}
	if answer != "" {
		list = answer + "\n\n" + list
	}
	evidence.Reply = list
}

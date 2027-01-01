package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/secretscan"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Decision is what a connected agent asks to keep. Replaces is the ID of an earlier decision, or empty.
type Decision struct{ Repository, Project, Title, Text, Replaces string }

const (
	maxDecisionText  = 2000
	maxDecisionTitle = 200
	// rememberTime ends one call, with its wait for another call about the same project.
	rememberTime = 45 * time.Second
)

// notKept is why a decision was not kept, in the words the agent reads.
type notKept string

func (n notKept) Error() string { return string(n) }

// decisionMissing answers alike for an ID that is deleted, hidden, of another project, or not of a decision.
const decisionMissing = notKept(`Not found. Nothing was kept. The ID in "replaces" is not a decision of this project that the person you act for can see.`)

// Remember keeps a decision as an ordinary page of the project. kept is false when the answer says why it was not kept.
// caller says who asks now, and fails once the agent is disconnected. It is asked again just before the page is made.
// After an error the same call can be sent again: it finds the page that the first one made.
func (h *Handler) Remember(ctx context.Context, caller func() (restserver.Principal, ActingAgent, error), decision Decision) (answer string, kept bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, rememberTime)
	defer cancel()
	answer, err = h.remember(ctx, caller, decision)
	var refusal notKept
	if errors.As(err, &refusal) {
		return string(refusal), false, nil
	}
	return answer, err == nil, err
}

func (h *Handler) remember(ctx context.Context, caller func() (restserver.Principal, ActingAgent, error), decision Decision) (string, error) {
	var principal restserver.Principal
	var agent ActingAgent
	open := func() (viewer, *projectGroupView, error) {
		var err error
		if principal, agent, err = caller(); err != nil {
			return viewer{}, nil, err
		}
		if agent.ReadOnly && !agent.MemoryOnly {
			return viewer{}, nil, notKept("This agent may only read.")
		}
		v, groups, err := h.memoryViewer(ctx, principal, agent)
		if err != nil {
			return viewer{}, nil, err
		}
		project, message := h.memoryProject(groups, MemoryRequest{Repository: decision.Repository, Project: decision.Project}, agent.Project)
		if project == nil {
			return viewer{}, nil, notKept("Not kept. " + message)
		}
		return v, project, nil
	}
	_, project, err := open()
	if err != nil {
		return "", err
	}
	title, text, err := checkedDecision(ctx, decision)
	if err != nil {
		return "", err
	}
	unlock, err := h.lockDecisions(ctx, project.ID)
	if err != nil {
		return "", err
	}
	defer unlock()
	// The project can have changed while this call waited.
	v, project, err := open()
	if err != nil {
		return "", err
	}

	items, _, gap := v.memoryNotes(ctx, project.Folders, "")
	if gap != "" {
		return "", notKept("Not kept. Factory must compare it with every decision of the project. " + gap)
	}
	items = slices.DeleteFunc(items, func(item memoryItem) bool { return item.kind != "decision" })
	if err := h.numberMemory(items); err != nil {
		return "", err
	}
	replaced := replacedDecisions(items)
	newest := func(id string) string {
		for range items { // A person can write two titles that replace each other.
			next, found := replaced[id]
			if !found {
				break
			}
			id = next
		}
		return id
	}

	old := strings.ToUpper(strings.TrimSpace(decision.Replaces))
	answer := func(id string) string {
		text := "Kept as " + id + " in " + project.Name + "."
		if old != "" {
			text += " It replaces " + old + "."
		}
		return text
	}
	if old != "" {
		if !slices.ContainsFunc(items, func(item memoryItem) bool { return item.id == old }) {
			return "", decisionMissing
		}
		title += " (replaces " + old + ")"
	}
	for _, item := range items {
		if item.title != title {
			continue
		}
		content, err := v.memoryPage(ctx, item.ref)
		if err != nil {
			return "", err
		}
		if !sameDecision(content, text) {
			continue
		}
		if by := newest(item.id); by != item.id {
			return "", notKept(fmt.Sprintf(`Not kept. %s said this, and %s has replaced it. Read %s and decide again. To change it, call again with "replaces": "%s".`, item.id, by, by, by))
		}
		return answer(item.id), nil
	}
	if by := newest(old); by != old {
		return "", notKept(fmt.Sprintf(`Not kept. %s has already replaced %s. Read %s and decide again. To change it, call again with "replaces": "%s".`, by, old, by, by))
	}
	for _, item := range items {
		if item.id != old && replaced[item.id] == "" && plainTitle(item.title) == plainTitle(title) {
			return "", notKept(fmt.Sprintf(`Not kept. %s already says this. Read it, or call again with "replaces": "%s".`, item.id, item.id))
		}
	}

	const noNotebook = notKept("Not kept. This project has no notebook to keep it in.")
	if len(project.Folders) == 0 {
		return "", noNotebook
	}
	notebook, err := v.noteNotebook(ctx, project.Folders[0])
	var none handInRefused
	switch {
	case errors.As(err, &none):
		return "", noNotebook
	case errors.Is(err, errProjectsUnavailable): // No Worker has said which notebooks there are.
		return "", notKept("Not kept. The project's notes cannot be reached now. Try again later.")
	case err != nil:
		return "", err
	}
	// The notes can have taken long to read. What was allowed at the start may not be now, and a notebook added since then
	// can hold this decision already.
	still := func() error {
		_, now, err := open()
		if err == nil && (now.ID != project.ID || !slices.Equal(slices.Sorted(slices.Values(now.Folders)), slices.Sorted(slices.Values(project.Folders)))) {
			err = notKept("Not kept. The project changed in the meantime. Send the same call again.")
		}
		return err
	}
	person := h.callerFor(principal, ActingAgent{}).ID
	file, err := v.savedDecision(ctx, notebook, title, text, old, person, agent, still)
	if err != nil {
		return "", err
	}
	return answer(cmp.Or(h.pageAssetID(notebook, file), "a page")), nil
}

// checkedDecision is the title and the text of a decision that can be kept. No error repeats them: they can hold a
// secret.
func checkedDecision(ctx context.Context, decision Decision) (title, text string, err error) {
	title = strings.TrimSpace(decision.Title)
	text = strings.TrimSpace(strings.ReplaceAll(decision.Text, "\r\n", "\n"))
	unfit := func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }
	switch {
	case title == "" || !utf8.ValidString(title) || strings.ContainsFunc(title, unicode.IsControl) || utf8.RuneCountInString(title) > maxDecisionTitle:
		return "", "", notKept(fmt.Sprintf("Not kept. The title is one line of 1 to %d characters that says what was decided.", maxDecisionTitle))
	case text == "" || !utf8.ValidString(text) || strings.ContainsFunc(text, unfit):
		return "", "", notKept("Not kept. The text is plain text that says why.")
	case utf8.RuneCountInString(text) > maxDecisionText:
		return "", "", notKept("Not kept. The text has more than 2,000 characters. Make an ordinary page for it, and keep only the decision and the reason here.")
	}
	// The reader of memory sees the title in this form, so the mark is looked for in it.
	title, text = quietText(strings.Join(strings.Fields(title), " ")), quietText(text)
	if replacesDecision.MatchString(title) {
		return "", "", notKept(`Not kept. Name the earlier decision in "replaces", not in the title.`)
	}
	found := secretscan.Scan(ctx, []secretscan.Piece{{Path: "title", Text: title}, {Path: "text", Text: text}})
	if found.Total > 0 {
		var kinds []string
		for _, finding := range found.Findings {
			if kind := strings.ToLower(finding.Kind[:1]) + finding.Kind[1:]; !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
		return "", "", notKept("Not kept. The title or the text looks like it holds a password or key: " + strings.Join(kinds, ", ") + ". Take it out and call again.")
	}
	if !found.Clean() {
		return "", "", errors.New("the text of a decision could not be checked for secrets")
	}
	return title, text, nil
}

var (
	datedMark = regexp.MustCompile(`(^|[^\pL\p{Nd}_@])@(\d{4}-\d{2}-\d{2})`)
	taskBox   = regexp.MustCompile(`(?m)^((?:[\t\p{Zs}]*(?:[>*+-]|\d+[.)]))+[\t\p{Zs}]+)((?:\[[ xX]\](?:[\t\p{Zs}]+|$))+)`)
	namedLink = regexp.MustCompile(`\[(?:[^\[\]\\\n]|\\[\[\]\\])*\](\(#asset/(A-[1-9][0-9]*)\))`)
)

// quietText is text that does nothing by itself on a page. A date with an @ would remind people on their phones, and a
// box would make a task, so words say whether it was ticked. A link to an asset shows its ID: the web app puts the title there for those who may open it.
func quietText(text string) string {
	text = datedMark.ReplaceAllString(text, "$1$2")
	text = taskBox.ReplaceAllStringFunc(text, func(line string) string {
		part := taskBox.FindStringSubmatch(line)
		if strings.ContainsAny(part[2], "xX") {
			return part[1] + "Done: "
		}
		return part[1] + "Not done: "
	})
	return namedLink.ReplaceAllString(text, "[$2]$1")
}

// lockDecisions lets one call at a time compare and keep a decision of a project. One Controller answers all agents, so
// one lock is enough.
func (h *Handler) lockDecisions(ctx context.Context, project string) (unlock func(), err error) {
	stored, _ := h.remembering.LoadOrStore(project, make(chan struct{}, 1))
	lock := stored.(chan struct{})
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// savedDecision makes the page and returns its file. still says just before each try whether it may.
func (v viewer) savedDecision(ctx context.Context, notebook, title, text, old, person string, agent ActingAgent, still func() error) (string, error) {
	by := shownLine(agent.Name, maxHandInTitle)
	if name := v.h.PersonName(person); name != person {
		by += ", for " + shownLine(name, maxHandInTitle)
	}
	line := "Kept on " + time.Now().UTC().Format(time.DateOnly) + " by " + linkWords.Replace(quietText(by)) + "."
	if old != "" {
		// The link puts this page among the ones that link to the old decision, whose own text stays as it is.
		line += " Replaces [" + old + "](#asset/" + old + ")."
	}
	content := projectsfolder.PageHead("decision") + "# " + title + "\n\n" + line + "\n\n" + text + "\n"
	for attempt := range maxHandInNoteNames {
		file := projectsfolder.PageFileName(title, attempt+1)
		if err := still(); err != nil {
			return "", err
		}
		_, err := v.h.newAgentPage(ctx, notebook, "pages/"+file, content, person, agent)
		if err == nil {
			return file, nil
		}
		var refusal *notebookCallError
		if !errors.As(err, &refusal) {
			return "", err
		}
		switch refusal.code {
		case "page_exists":
			// An earlier call may have made it after this one read the list.
			there, err := v.memoryPage(ctx, restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: notebook + "/" + file})
			var unread *notebookCallError
			switch {
			case errors.As(err, &unread) && unread.code == "not_found": // The page that is there has a name in other capitals.
			case err != nil: // It can be this decision, so another name could make a second page.
				return "", err
			case decisionTitle(there) == title && sameDecision(there, text):
				return file, nil
			}
		case "notebook_full", "notebook_too_large":
			return "", notKept("Not kept. The project's notes have no room left.")
		case "invalid", "unsupported", "not_notebook", "not_found", notebookNotAvailableCode:
			return "", notKept("Not kept. The project's notes cannot take it.")
		default:
			return "", err
		}
	}
	return "", notKept("Not kept. There are already many pages with this title. Choose another one.")
}

var keptLine = regexp.MustCompile(`^Kept on \d{4}-\d{2}-\d{2} by [^\n]*\n`)

func decisionTitle(content string) string {
	title, _, _ := strings.Cut(strings.TrimLeft(projectsfolder.PageBody(content), "\n"), "\n")
	return strings.TrimPrefix(title, "# ")
}

// sameDecision reports whether a page is a decision with this text, whoever kept it and when.
func sameDecision(content, text string) bool {
	if projectsfolder.PageType(content) != "decision" {
		return false
	}
	_, body, _ := strings.Cut(strings.TrimLeft(projectsfolder.PageBody(content), "\n"), "\n")
	body = keptLine.ReplaceAllString(strings.TrimLeft(body, "\n"), "")
	return slices.Equal(strings.Fields(body), strings.Fields(text))
}

// plainTitle is a title without capitals, punctuation and the mark of what it replaces. Two decisions with the same one
// are too close.
func plainTitle(title string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(replacesDecision.ReplaceAllString(title, " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	}), " ")
}

// memoryPage reads the text of a page the person may open.
func (v viewer) memoryPage(ctx context.Context, ref restjobs.AssetRef) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, assetPagesTimeout)
	defer cancel()
	notebook, file, _ := strings.Cut(ref.Ref, "/")
	data, err := v.openNotebook(ctx, "read_page", notebook, map[string]string{"path": "pages/" + file})
	if err != nil {
		return "", err
	}
	var page struct{ Content *string }
	if json.Unmarshal(data, &page) != nil || page.Content == nil {
		return "", errProjectsUnavailable
	}
	return *page.Content, nil
}

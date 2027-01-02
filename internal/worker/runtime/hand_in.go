package runtime

import (
	"cmp"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	"github.com/leehosanganson/factory/internal/workflow"
)

// A hand-in is the folder where an agent leaves the report on its turn, pull request text, tasks, notes and tickets. It is in the agent's own state folder, which
// every agent can write to: with no sandbox, in the host sandbox, and in the Docker sandbox, whose helper sends the
// state back. Proof and private files travel separately from notes and tickets.
type handInFolder struct {
	// state is the folder that the Worker opens, and name is the hand-in in it. Everything is read through the opened
	// folder, so a link that the agent put anywhere on the way cannot lead out of it.
	state, name string
	// seen is the folder as the agent sees it.
	seen                                            string
	notesAndTickets, publish, comment, files, tasks bool
	unreported                                      bool
	// report asks for the agent's report on its turn. A check hands in only that.
	report, check bool
	// criteria is how the agent was told to report on the success criteria, if it was.
	criteria restjobs.ReportFormat
}

var handInKinds = map[string]string{"notes": restjobs.HandInNote, "tickets": restjobs.HandInTicket}

// prepareHandIn makes an empty folder for the hand-in of a claim that allows one. It returns nil when there is none, and
// then the agent is not told of any.
func prepareHandIn(claim remoteWorkerClaim, stateDir string, sandboxed bool) *handInFolder {
	publish := claim.Publication != nil && claim.Publication.Provider != ""
	report := claim.HandInReport && !claim.Job.Request.Reply
	if !claim.HandIn && !publish && !report {
		return nil
	}
	folder := &handInFolder{report: report, check: claim.Review != nil, tasks: claim.HandInTasks, files: claim.ReturnFiles, comment: claim.Job.Request.Reply, notesAndTickets: claim.HandIn, publish: publish, state: stateDir, name: sandbox.HandInDir, seen: filepath.Join(stateDir, sandbox.HandInDir)}
	_, folder.criteria = restjobs.CriteriaInstructions(claim.AgentPrompt)
	if sandboxed {
		folder.name, folder.seen = path.Join(sandboxStateDir, sandbox.HandInDir), sandbox.AgentHandInDir
	}
	err := folder.remove()
	if err == nil {
		err = folder.open(func(root *os.Root) error {
			if err := root.MkdirAll(path.Join(folder.name, "evidence"), 0700); err != nil {
				return err
			}
			if !claim.HandIn {
				return nil
			}
			if folder.files {
				if err := root.MkdirAll(path.Join(folder.name, "files"), 0700); err != nil {
					return err
				}
			}
			for kind := range handInKinds {
				if err := root.MkdirAll(path.Join(folder.name, kind), 0o700); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil {
		log.Printf("job %s: its hand-in folder could not be made, so the agent works without it", claim.Job.ID)
		return nil
	}
	return folder
}

// dir is the folder on this machine, or empty when there is none.
func (f *handInFolder) dir() string {
	if f == nil {
		return ""
	}
	return filepath.Join(f.state, filepath.FromSlash(f.name))
}

func (f *handInFolder) open(use func(*os.Root) error) error {
	root, err := os.OpenRoot(f.state)
	if err != nil {
		return err
	}
	defer root.Close()
	return use(root)
}

// remove removes the folder with everything in it, also what an earlier run left. It follows no link, and a folder that
// the agent locked is opened again.
func (f *handInFolder) remove() error {
	if f == nil {
		return nil
	}
	return f.open(func(root *os.Root) error {
		return removeLocked(root, f.name)
	})
}

func removeLocked(root *os.Root, name string) error {
	_ = fs.WalkDir(root.FS(), name, func(name string, entry fs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() {
			_ = root.Chmod(name, 0o700)
		}
		return nil
	})
	return root.RemoveAll(name)
}

// drop removes the folder at the end of a run.
func (f *handInFolder) drop(claim remoteWorkerClaim) {
	if f.remove() != nil {
		log.Printf("job %s: its hand-in folder could not be removed", claim.Job.ID)
	}
}

// pullRequest is local to the Worker. It never uses space in the Controller's hand-in.
func (f *handInFolder) pullRequest(redact func(string) string) string {
	if f == nil || !f.publish {
		return ""
	}
	var text string
	_ = f.open(func(root *os.Root) error {
		info, err := root.Lstat(f.name)
		if err != nil || !info.IsDir() {
			return nil
		}
		_ = root.Chmod(f.name, 0700)
		text, _ = f.readText(root, path.Join(f.name, sandbox.PullRequestFile), redact)
		return nil
	})
	return text
}

// turnReport returns the agent's report on its turn, or nil for one that is missing or not in its exact form.
func (f *handInFolder) turnReport(redact func(string) string) *restjobs.AgentReport {
	if f == nil || !f.report {
		return nil
	}
	var report *restjobs.AgentReport
	_ = f.open(func(root *os.Root) error {
		if info, err := root.Lstat(f.name); err != nil || !info.IsDir() {
			return nil
		}
		_ = root.Chmod(f.name, 0o700)
		if text, refused := readHandInFile(root, path.Join(f.name, sandbox.HandInReport), true); refused == "" {
			report = restjobs.ParseAgentReport([]byte(text), func(text string) string { return redact(workflow.TerminalSafeText(text)) })
		}
		return nil
	})
	return report
}

// dropTurnReport removes the report of an earlier turn, which says nothing about the next one, also from a folder that
// the agent locked.
func dropTurnReport(task harness.Task) error {
	name, err := filepath.Rel(task.StateDir, task.HandInDir)
	if task.HandInDir == "" || err != nil {
		return nil
	}
	root, err := os.OpenRoot(task.StateDir)
	if err != nil {
		return err
	}
	defer root.Close()
	name = filepath.ToSlash(name)
	info, err := root.Lstat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err != nil || !info.IsDir() {
		// Nothing is read from what is not a folder.
		return nil
	}
	_ = root.Chmod(name, 0o700)
	return removeLocked(root, path.Join(name, sandbox.HandInReport))
}

// reportPrompt names the form of a report. Its limits are those of restjobs.ParseAgentReport.
func (f *handInFolder) reportPrompt() string {
	text := "At the end of your turn, write one JSON object to " + f.seen + "/" + sandbox.HandInReport + " that says where the work stands. It approves and completes nothing. " +
		"Use plain text and only these fields. Factory ignores a report with another field or over a limit, in characters:\n" +
		"- `state`: `finished`, `partial` (something is left) or `needs_you` (only a person can unblock you).\n" +
		"- `result` (240): what exists now. `left` (160): what is left or what you could not check; always with `partial`. `details` (4000): optional.\n" +
		"- Only with `needs_you`: `blocker` (160), `tried` (160), `need` (120, the question to the person), and optional `steps` (240), `choices` (2 to 5 different `{\"label\": 60, \"meaning\": 160}`) and `pick` (the number of the choice you prefer). `result` is optional if you could not start. The ticket then waits for the answer.\n" +
		"- If you cannot find something that the work needs, name it in `left` or ask with `needs_you`. Do not make it up.\n"
	if f.check {
		text += "- Ask with `needs_you` only if a person must decide before you can check. Otherwise your answer is the check's report, as described below.\n"
	}
	return text + "\n"
}

// read returns what the agent left, or nil when it left nothing. Only tasks.md and regular files directly in notes and tickets have
// their text; of everything else only the name goes on, for the person to see. No link is followed.
func (f *handInFolder) read(redact func(string) string) *restjobs.HandIn {
	if f == nil || !f.notesAndTickets {
		return nil
	}
	left := &restjobs.HandIn{}
	size := 0
	add := func(kind, name, text string, refused restjobs.HandInRefusal) {
		if len(left.Files) == restjobs.MaxHandInFiles {
			left.More++
			return
		}
		if refused == "" {
			if size+len(text) > restjobs.MaxHandInBytes {
				text, refused = "", restjobs.HandInTooLarge
			}
			size += len(text)
		}
		name = redact(oneLine(strings.ToValidUTF8(name, " ")))
		for len(name) > restjobs.MaxHandInNameBytes {
			_, last := utf8.DecodeLastRuneInString(name)
			name = name[:len(name)-last]
		}
		left.Files = append(left.Files, restjobs.HandInFile{Kind: kind, Name: cmp.Or(name, "file"), Text: text, Refused: refused})
	}
	err := f.open(func(root *os.Root) error {
		top, err := readHandInDir(root, f.name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		for _, entry := range top {
			name := entry.Name()
			kind, known := handInKinds[name]
			switch {
			case name == sandbox.PullRequestFile || name == sandbox.HandInReport || name == "evidence" || f.files && (name == "files" || name == ".withheld"):
				continue
			case name == "tasks.md":
				if f.tasks {
					text, refused := f.readText(root, path.Join(f.name, name), redact)
					add(restjobs.HandInTasks, name, text, refused)
				}
			case name == sandbox.HandInLinks && entry.IsDir():
				if f.tasks {
					if _, err := root.Lstat(path.Join(f.name, name, "tasks.md")); err == nil {
						add(restjobs.HandInTasks, "tasks.md", "", restjobs.HandInLink)
					}
				}
				for _, kindDir := range []string{"notes", "tickets"} {
					links, _ := readHandInDir(root, path.Join(f.name, name, kindDir))
					for _, link := range links {
						add(handInKinds[kindDir], link.Name(), "", restjobs.HandInLink)
					}
				}
			case !known || !entry.IsDir():
				refused := restjobs.HandInMisplaced
				if entry.Type()&fs.ModeSymlink != 0 {
					refused = restjobs.HandInLink
				}
				add("", name, "", refused)
			default:
				files, err := readHandInDir(root, path.Join(f.name, name))
				if err != nil {
					return err
				}
				for _, file := range files {
					text, refused := f.readText(root, path.Join(f.name, name, file.Name()), redact)
					add(kind, file.Name(), text, refused)
				}
			}
		}
		return nil
	})
	if err != nil {
		add("", sandbox.HandInDir, "", restjobs.HandInUnreadable)
	}
	if len(left.Files) == 0 {
		return nil
	}
	return left
}

// handedInFiles reports whether the agent left a note, task or ticket that the Controller can make.
func handedInFiles(left *restjobs.HandIn) bool {
	return left != nil && slices.ContainsFunc(left.Files, func(file restjobs.HandInFile) bool { return file.Refused == "" })
}

// readHandInDir lists a folder by name. A folder that the agent locked is opened again.
func readHandInDir(root *os.Root, name string) ([]fs.DirEntry, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("not a folder")
	}
	_ = root.Chmod(name, 0o700)
	return fs.ReadDir(root.FS(), name)
}

// readText returns the text of a file as people may see it: without secrets, and without a report on the success
// criteria. Only a file with such a report is cleaned of terminal codes; every other file stays as the agent wrote it.
func (f *handInFolder) readText(root *os.Root, name string, redact func(string) string) (string, restjobs.HandInRefusal) {
	text, refused := readHandInFile(root, name, false)
	if refused != "" {
		return "", refused
	}
	report := restjobs.ParseCriteria(text, f.criteria, false, func(text string) string { return redact(workflow.TerminalSafeText(text)) })
	if report.Found() {
		return report.Text, ""
	}
	return redact(text), ""
}

// readHandInFile returns the text of a file, or why it is refused. The checks are on the opened file, so nothing that
// changes the folder meanwhile gets around them. Only the agent's report may be something else than Markdown.
func readHandInFile(root *os.Root, name string, report bool) (text string, refused restjobs.HandInRefusal) {
	info, err := root.Lstat(name)
	switch {
	case err != nil:
		return "", restjobs.HandInUnreadable
	case info.Mode()&fs.ModeSymlink != 0:
		return "", restjobs.HandInLink
	case !info.Mode().IsRegular():
		return "", restjobs.HandInNotFile
	case !strings.EqualFold(path.Ext(name), ".md") && !report:
		return "", restjobs.HandInMisplaced
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", restjobs.HandInUnreadable
	}
	defer file.Close()
	if info, err = file.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", restjobs.HandInNotFile
	}
	// Another name for a file can be a name for one outside the folder.
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Nlink > 1 {
		return "", restjobs.HandInLink
	}
	data, err := io.ReadAll(io.LimitReader(file, restjobs.MaxHandInBytes+1))
	switch {
	case err != nil:
		return "", restjobs.HandInUnreadable
	case len(data) > restjobs.MaxHandInBytes:
		return "", restjobs.HandInTooLarge
	case !utf8.Valid(data) || strings.ContainsRune(string(data), 0):
		return "", restjobs.HandInNotText
	}
	return string(data), ""
}

// prompt tells the agent about the folder. notebook says that the run changes the pages of a notebook, whose changes a
// person approves, so an ordinary note stays one of those. It goes before everything that can speak of the folder.
func (f *handInFolder) prompt(notebook bool) string {
	if f == nil {
		return ""
	}
	text := ""
	if f.publish {
		text = "If this project has pull request rules (check CONTRIBUTING and the pull request template), write the title on the first line and the description below it in " + f.seen + "/" + sandbox.PullRequestFile + ". Use {number} for the request's own number. Follow CONTRIBUTING's evidence table: one row per requirement, how tried, what was seen, result and lasting test or why none. Name gaps. Do not claim tests you did not run.\n\n"
	}
	if !f.comment && !f.check && (f.notesAndTickets || f.publish) {
		text += "For proof, put sample-data images or clips in " + f.seen + "/evidence/. In report table rows use ![caption](evidence/name.png) or [Video: caption](evidence/name.webm).\n\n"
	}
	if f.report {
		text += f.reportPrompt()
	}
	if !f.notesAndTickets {
		return text
	}
	if f.files {
		text += "Return PNG, JPG, WebP, GIF, AVIF, MP4, WebM, FIG, PDF or ZIP files in " + f.seen + "/files/.\nUse up to 40 files, 50 MB each, 200 MB total. The same path updates a file.\n"
	}
	text += "You can make new notes and new tickets in this project, but only when the task, a comment or your instructions ask for them. " +
		"Your hand-in folder for them is " + f.seen + ". Write one Markdown file for each new note, such as " + f.seen + "/notes/decision.md, and one for each new ticket, such as " + f.seen + "/tickets/export.md. Make a folder that is missing.\n" +
		"- The first line of the file is the title. Everything after it is the text.\n" +
		"- To mark a note as a decision or as research, put three lines above its title: `---`, then `type: decision` or `type: research`, then `---`.\n" +
		"- Use plain files: no links and no folders of your own. A run can make 5 notes and 10 tickets.\n" +
		"- Factory makes them when you have finished well, and lists them with links below your answer, so do not say yourself that they exist already. A ticket without an assignment waits in Todo. You cannot edit or remove a note or ticket this way.\n"
	if f.tasks {
		text += "- Add tasks to this ticket only if the task, a comment or your instructions ask for them, or the plan needs them. Write up to 10 lines in " + f.seen + "/tasks.md.\n" +
			"- Use '- [Name] Do this' with a listed agent or person, or '- [] Do this' for nobody. Each task waits for all earlier tasks.\n"
	}
	if notebook {
		text += "- The pages in your current folder are something else: a person approves your changes to them. When you are asked to write or change a note, do that in your current folder, as always. Use " + f.seen + "/notes only for a note that must be there at once, without approval.\n"
	}
	return text + "\n"
}

// handInLost says in the answer that the Controller did not take the hand-in, which happens when it went back to an
// older version during the run.
const handInLost = "The new notes, tickets and tasks of this run were not made: Factory could not take them."

func withHandInLost(reply string) string {
	if room := restjobs.MaxTaskReplyBytes - len(handInLost) - len("\n\n"); len(reply) > room {
		reply = strings.ToValidUTF8(reply[:room], "")
	}
	return strings.TrimSpace(reply + "\n\n" + handInLost)
}

package restapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// rawReads reach stored work or a notebook without asking who wants it. accessGateFiles ask.
//
// The guard only compares names, so these need a reviewer: a store kept under another name, a new read in a place
// rawReadsAllowed already lists (above all a route in notebook_projects.go before its check), and a method of
// accessGateFiles that forgets CanOpen, unless access_test.go calls it.
var rawReads = []string{
	"manager", "pages", "backend", "notes", "workerOnly",
	"notebookCall", "awaitNotebookCall", "answerNotebookCall", "callNotebook", "enqueue",
	"readyNotebooks", "readyNotebookNames", "databaseNotebooks", "claimableFolderNames", "readyNames", "reportedNames", "folderAliases",
	"ProjectNames", "WorkingCopy", "WorkingNote", "WorkingPicture", "SubmitNotes", "ReviewProposal", "ReviewPicture", "DecideProposal",
	"StoredProjectGroups", "StoredCanvas", "ChangeProjectGroups",
}

// accessGateFiles are the only files of the access gate: access.go and its subject files.
var accessGateFiles = []string{
	"access.go",
	"access_events.go",
	"access_notes.go",
	"access_projects.go",
	"access_runs.go",
	"access_tickets.go",
}

// rawReadsAllowed lists the only places outside accessGateFiles that may use rawReads, and why. A key is a whole
// file, or one function of a file. Prefer a viewer method in accessGateFiles to a new line here.
var rawReadsAllowed = map[string]string{
	// No person asks: work the server does on its own.
	"phone_alerts.go":                    "builds the operator's alerts",
	"github_checks.go pollGitHubChecks":  "checks the current delivery in the background without a viewer",
	"merged_reviews.go RunMergedReviews": "checks published results without a viewer",
	"merged_reviews.go savedReview":      "a published request selected by the Controller or already visible to its holder",
	"phone_reminders.go":                 "builds the operator's reminders",
	"remote_worker_api.go":               "a Worker claims a run",
	"github_issue_webhook.go":            "GitHub delivers an issue",
	"past_tickets.go pastTickets":        "a Worker claims a run; sharedFolders and HoldsThread limit what it gets",

	// Only an administrator reaches these routes.
	"intake_handler.go":                         "issue intake settings, and the poller",
	"project_checks.go serveProjectChecks":      "a project's checks",
	"project_people.go":                         "who may open each project",
	"git_link_projects.go namesForNewProject":   "names that a new repository must not take",
	"github_handler.go connectGitHub":           "GitHub settings",
	"github_handler.go cancelQueuedProjectJobs": "stops the runs of a removed project",
	"handler.go listWorkerSessions":             "Workers",
	"handler.go listJobs":                       "all runs",
	"handler.go getOperations":                  "totals",
	"handler.go resolveInterrupted":             "recovery",
	"handler.go reconcileProvider":              "recovery",
	"handler.go getProviderRecovery":            "recovery",

	"note_review.go decideDatabaseResult":     "serveNotebookResult checks current job and notebook access; transaction checks again",
	"note_review.go reviewDatabaseResult":     "serveNotebookResult checks current notebook and job access; checks again after reading",
	"live_database_delegations.go ResultPage": "the store gives a run without a ticket only to the person who asked, while they may open the notebook",
	"live_database_delegations.go Discard":    "drops the server's own copy of a finished run without a ticket, and returns nothing",
	"worker_notes.go readingNotebooks":        "database homes filtered by sharedFolders for the claimed job",
	"worker_notes.go remoteNotes":             "shared notebooks or the working copy authorized by the current attempt",
	"worker_notes.go remoteNoteFile":          "working picture pinned to the authorized attempt",
	"worker_notes.go remoteNoteResult":        "store checks the live attempt and current ticket access",
	// serveNotebook asks CanOpen before any of these.
	"notebook_projects.go":                  "holds that check, and defines the notebook calls",
	"notebook_choose.go":                    "review of a result",
	"notebook_combine.go":                   "combine of a result",
	"notebook_transfer.go showMove":         "operator token or dashboard admin only, with accessNotebook",
	"notebook_transfer.go transfer":         "the server's own move of one notebook, no caller",
	"notebook_transfer.go batch":            "copy into the authorized import only",
	"notebook_transfer.go freeze":           "freeze the authorized import only",
	"notebook_transfer.go cleanTransfer":    "delete only reserved keys returned by abort",
	"notebook_transfer.go abortTransfer":    "recover an unfinished copy without exposing its data",
	"notebook_transfer.go recoverTransfers": "startup and retry cleanup, no caller",
	"notebook_move_start.go":                "the server's own search for a notebook to move, no caller",
	"notebook_move.go checkNotebookMove":    "operator token or dashboard admin only; checks notebook location before reading jobs",
	"notebook_docx.go":                      "download of a page",
	"notebook_sources.go":                   "sources of a notebook, and the check of a hand-off's sources",
	"notebook_files.go withPictures":        "pictures in the page list, after the check in serveNotebook",
	"notebook_files.go listSources":         "list of the sources, after the check in serveNotebook",
	"notebook_files.go noteFileFrom":        "readNoteFile, and remoteNoteFile of worker_notes.go, which asks before and after",
	"notebook_files.go pictureData":         "a picture, after the check in serveNotebook; asks again after the read",
	"notebook_files.go serveSource":         "a source, after the check in serveNotebook; asks again after the read",
	"notebook_upload.go addNotebookFile":    "an upload, after the check in serveNotebook",
	"notebook_upload.go addStoredFile":      "a piece of an upload that addNotebookFile takes",
	"notebook_upload.go storeNoteFile":      "the finished upload; asks again before it is shown",
	"livepages.go":                          "live pages, and their saves",
	"livedelegations.go":                    "work handed off from a live page",
	"pagestore.go":                          "defines the page store",
	"notebook_database.go":                  "defines the page store of the database, and picks it or the Worker",

	"assets.go moveAssetIDs": "IDs of files that a kept result renamed, after the check of its two callers in serveNotebook",

	"thread_assets.go linkMade": "what a run made, on the ticket of that run; asks no right to the ticket, which records its runs whoever started them",
	"thread_assets.go linkKept": "finds the ticket of a kept result; serveNotebook checked the notebook, and nothing asks for a right to the ticket",

	"agent_access.go agentPage": "a connected agent's change to a page, after the check in serveNotebook",
	"hand_in.go handInRun":      "a Worker finishes a run",
	"hand_in.go ticket":         "a new ticket, after the check in make",
	"hand_in.go newAgentPage":   "a new page, after the check in serveNotebook or noteNotebook, or in the notebook of the run itself",
	"hand_in.go wroteOwnPage":   "whether a repeated finish made its page before, in the notebook that note() chose",

	// Each limits the answer to the person in another way.
	"thread_events.go streamThreadEvents": "SeesThreads filters the changes",
	"job_news.go watchJob":                "says only when to read again; streamEvents reads through JobStream, which checks",
	"dashboard_thread.go interrupted":     "a ticket that is already open",
	"dashboard_job.go writeDashboardJob":  "a run that is already open",

	// These define the lists.
	"notebook_working.go readyNotebookNames": "names of readyNotebooks",
	"notebook_working.go readyNotebooks":     "adds the notebooks of the database; its callers are checked",
	"execution_readiness.go ProjectNames":    "asks CanOpen",
	"folder_projects.go":                     "what a Worker may claim",
}

func TestOnlyTheGateReadsStoredWork(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, gate := range accessGateFiles {
		if !slices.Contains(paths, gate) {
			t.Errorf("accessGateFiles lists %q, which does not exist: remove the line", gate)
		}
	}
	used := map[string]bool{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") || slices.Contains(accessGateFiles, path) {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, use := range rawReadsIn(t, path, source) {
			switch {
			case rawReadsAllowed[path] != "":
				used[path] = true
			case rawReadsAllowed[path+" "+use.function] != "":
				used[path+" "+use.function] = true
			default:
				t.Errorf("%s: %s uses .%s without asking who may see it: use h.viewer(r, caller) from access.go", use.at, use.function, use.name)
			}
		}
	}
	for place := range rawReadsAllowed {
		if !used[place] {
			t.Errorf("rawReadsAllowed lists %q, which no longer needs it: remove the line", place)
		}
	}
}

func TestTheGuardSeesARawRead(t *testing.T) {
	source := `package restapi
func (h *Handler) peek(id string) { store := h.manager; _, _ = store.Get(id) }
func (r registry) look() { r.h.readyNotebooks() }
func (h *Handler) fine(manager int) { manager++ }`
	var got []string
	for _, use := range rawReadsIn(t, "peek.go", []byte(source)) {
		got = append(got, use.function+" "+use.name)
	}
	if want := []string{"peek manager", "look readyNotebooks"}; !slices.Equal(got, want) {
		t.Fatalf("raw reads = %q, want %q", got, want)
	}
}

type rawRead struct {
	at             token.Position
	function, name string
}

func rawReadsIn(t *testing.T, path string, source []byte) (found []rawRead) {
	t.Helper()
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, path, source, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, declaration := range file.Decls {
		function := "a package variable"
		if declared, ok := declaration.(*ast.FuncDecl); ok {
			function = declared.Name.Name
		}
		ast.Inspect(declaration, func(node ast.Node) bool {
			if selected, ok := node.(*ast.SelectorExpr); ok && slices.Contains(rawReads, selected.Sel.Name) {
				found = append(found, rawRead{files.Position(selected.Sel.Pos()), function, selected.Sel.Name})
			}
			return true
		})
	}
	return found
}

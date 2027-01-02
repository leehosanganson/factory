package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func notebookCallFor(t *testing.T, id, kind, notebook string, args any) notebookCall {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return notebookCall{ID: id, Kind: kind, Notebook: notebook, Args: raw}
}

func TestMoveOversizedFolder(t *testing.T) {
	root := t.TempDir()
	f, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.NewNotebookNamed(t.Context(), "plan", "Plan", "blank"); err != nil {
		t.Fatal(err)
	}
	for i := range projectsfolder.DefaultLimits.MaxFiles + 1 {
		if err := os.WriteFile(filepath.Join(root, "plan/pages", fmt.Sprint(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	op := notebookCallFor(t, "one", "move_list", "plan", projectsfolder.MoveRequest{})
	op.move = &projectsfolder.MoveReader{}
	if res := deliverNow(t.Context(), root, op); res.OK || res.Code != "notebook_too_large" {
		t.Fatal(res.Code)
	}
}

func TestMoveCallsThroughTheFolder(t *testing.T) {
	root := t.TempDir()
	folder, err := projectsfolder.Open(root, projectsfolder.DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	name, err := folder.NewNotebook(t.Context(), "Plan", "blank")
	if err != nil {
		t.Fatal(err)
	}
	var reader projectsfolder.MoveReader
	call := func(kind string, q any) notebookResult {
		op := notebookCallFor(t, "one", kind, name, q)
		op.move = &reader
		return deliverNow(t.Context(), root, op)
	}
	result := call("move_list", projectsfolder.MoveRequest{})
	var list projectsfolder.MoveList
	if !result.OK || json.Unmarshal(result.Data, &list) != nil || len(list.Items) != 1 {
		t.Fatal(result)
	}
	q := projectsfolder.MoveRequest{Head: list.Head}
	result = call("move_read", q)
	var piece projectsfolder.MovePiece
	if !result.OK || json.Unmarshal(result.Data, &piece) != nil || piece.SHA256 != list.Items[0].SHA256 || len(piece.Data) != list.Items[0].Size {
		t.Fatal(result)
	}
	q.Index = 1
	q.Verify = true
	if !call("move_list", q).OK || call("move_read", projectsfolder.MoveRequest{Head: list.Head}).OK {
		t.Fatal("finished inventory reused")
	}
}

func TestNotebookCallsRoundTripThroughTheFolder(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	created := deliverNow(ctx, root, notebookCallFor(t, "c1", "create", "", map[string]string{"title": "Home renovation", "template": "house-renovation"}))
	if !created.OK {
		t.Fatalf("create: %+v", created)
	}
	var made struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(created.Data, &made); err != nil || made.Name == "" {
		t.Fatalf("create data=%s err=%v", created.Data, err)
	}

	named := notebookCallFor(t, "c1b", "create_named", "home-renovation-k3f9xz", map[string]string{"title": "Home renovation", "template": "blank"})
	if made := deliverNow(ctx, root, named); !made.OK || string(made.Data) != `{"name":"home-renovation-k3f9xz","title":"Home renovation"}` {
		t.Fatalf("create under a chosen name: %+v", made)
	}
	if again := deliverNow(ctx, root, named); again.OK {
		t.Fatalf("create under a taken name: %+v", again)
	}

	search := deliverNow(ctx, root, notebookCallFor(t, "find", "search_pages", "", map[string]string{"q": "budget"}))
	if !search.OK || !strings.Contains(string(search.Data), `"file":"budget.md"`) {
		t.Fatalf("search: %+v", search)
	}
	links := deliverNow(ctx, root, notebookCallFor(t, "links", "page_links", made.Name, map[string]string{"path": "pages/budget.md"}))
	if !links.OK || !strings.Contains(string(links.Data), `"links":[`) {
		t.Fatalf("links: %+v", links)
	}
	listed := deliverNow(ctx, root, notebookCallFor(t, "c2", "list_pages", made.Name, map[string]string{}))
	if !listed.OK || !strings.Contains(string(listed.Data), `"file":`) {
		t.Fatalf("list: %+v", listed)
	}

	if strings.Contains(string(listed.Data), `"links"`) {
		t.Fatalf("a list that did not ask for links has them: %s", listed.Data)
	}
	if err := os.WriteFile(filepath.Join(root, made.Name, "pages", "links.md"), []byte("# Links\n[[budget]]\n> [Old](#asset/A-42) [New](#asset/A-42) `[code](#asset/A-5)`\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linked := deliverNow(ctx, root, notebookCallFor(t, "c2l", "list_pages", made.Name, map[string]string{"links": "true"}))
	if !linked.OK || !strings.Contains(string(linked.Data), `"links":["budget.md"]`) {
		t.Fatalf("list with links: %+v", linked)
	}
	assets := deliverNow(ctx, root, notebookCallFor(t, "c2a", "list_pages", made.Name, map[string]string{"links": "assets"}))
	if !assets.OK || !strings.Contains(string(assets.Data), `"links.md":[42]`) {
		t.Fatalf("asset links: %s", assets.Data)
	}
	var many strings.Builder
	for i := range 50 {
		file := fmt.Sprintf("n%d.md", i)
		if err := os.WriteFile(filepath.Join(root, made.Name, "pages", file), []byte("# Note"), 0600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&many, "[n](%s) ", file)
	}
	many.WriteString("[[budget]] [Other](#asset/A-43)")
	if err := os.WriteFile(filepath.Join(root, made.Name, "pages", "links.md"), []byte(many.String()), 0600); err != nil {
		t.Fatal(err)
	}
	graph := deliverNow(ctx, root, notebookCallFor(t, "graph", "list_pages", made.Name, map[string]string{"links": "assets"}))
	if !strings.Contains(string(graph.Data), `"truncated":true`) {
		t.Error("missing truncation flag at 51st file")
	}
	incoming := deliverNow(ctx, root, notebookCallFor(t, "incoming", "list_pages", made.Name, map[string]string{"links": "A-42", "file": "budget.md"}))
	if !strings.Contains(string(incoming.Data), `"links.md":[42]`) || strings.Contains(string(incoming.Data), `"n0.md"`) {
		t.Error("expected only links.md to the 51st destination")
	}
	for i := range 50 {
		if err := os.Remove(filepath.Join(root, made.Name, "pages", fmt.Sprintf("n%d.md", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(root, made.Name, "pages", "links.md")); err != nil {
		t.Fatal(err)
	}

	var pages struct {
		Pages []notebookPageDTO `json:"pages"`
	}
	if err := json.Unmarshal(listed.Data, &pages); err != nil || len(pages.Pages) == 0 {
		t.Fatalf("list data=%s err=%v", listed.Data, err)
	}
	file := "pages/" + pages.Pages[0].File

	read := deliverNow(ctx, root, notebookCallFor(t, "c3", "read_page", made.Name, map[string]string{"path": file}))
	if !read.OK {
		t.Fatalf("read: %+v", read)
	}
	var page struct {
		Page    notebookPageDTO `json:"page"`
		Content string          `json:"content"`
	}
	if err := json.Unmarshal(read.Data, &page); err != nil || page.Page.Hash == "" {
		t.Fatalf("read data=%s err=%v", read.Data, err)
	}

	saved := deliverNow(ctx, root, notebookCallFor(t, "c4", "save_page", made.Name, map[string]string{"path": file, "content": "# Saved\n", "base_hash": page.Page.Hash}))
	if !saved.OK {
		t.Fatalf("save: %+v", saved)
	}

	stale := deliverNow(ctx, root, notebookCallFor(t, "c5", "save_page", made.Name, map[string]string{"path": file, "content": "# Again\n", "base_hash": page.Page.Hash}))
	if stale.OK || stale.Code != "page_changed" || stale.Message == "" {
		t.Fatalf("stale save: %+v", stale)
	}
}

// An older Controller names no notebooks, so the Worker searches them all and answers as it always did.
func TestNotebookSearchLooksWhereTheControllerSays(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	for _, title := range []string{"Open plan", "Other plan"} {
		if made := deliverNow(ctx, root, notebookCallFor(t, title, "create", "", map[string]string{"title": title, "template": "house-renovation"})); !made.OK {
			t.Fatalf("create: %+v", made)
		}
	}
	for args, want := range map[string]string{
		`{"q":"budget"}`: "open-plan other-plan",
		`{"q":"budget","notebooks":["open-plan"]}`:   "open-plan limited",
		`{"q":"budget","notebooks":[]}`:              "limited",
		`{"q":"budget","notebooks":["no-such-one"]}`: "limited",
	} {
		result := deliverNow(ctx, root, notebookCall{ID: "s", Kind: "search_pages", Args: json.RawMessage(args)})
		got := []string{}
		for _, word := range []string{"open-plan", "other-plan", "limited"} {
			if strings.Contains(string(result.Data), `"`+word+`"`) {
				got = append(got, word)
			}
		}
		if !result.OK || strings.Join(got, " ") != want {
			t.Errorf("%s: %s, want %s", args, result.Data, want)
		}
	}
}

func TestNotebookCallDropsLateCallsWithoutRunningThem(t *testing.T) {
	root := t.TempDir()
	call := notebookCallFor(t, "late", "create", "", map[string]string{"title": "Trip"})
	call.QueuedMS = notebookCallMaxQueued.Milliseconds() + 1
	result := deliverNow(context.Background(), root, call)
	if result.OK || result.Code != "timeout" || result.Message != notebookTimeoutMessage {
		t.Fatalf("late call: %+v", result)
	}
	scan, _ := scanProjectsFolder(context.Background(), root)
	if len(scan) != 0 {
		t.Fatalf("a late call changed the folder: %+v", scan)
	}
}

func TestNotebookUnknownKindIsRefused(t *testing.T) {
	result := deliverNow(context.Background(), t.TempDir(), notebookCall{ID: "x", Kind: "delete_everything", Args: json.RawMessage("{}")})
	if result.OK || result.Code != "invalid" || result.Message != errNotebookKindUnknown.Error() {
		t.Fatalf("unknown kind: %+v", result)
	}
}

func TestNotebookMessagesMapToPlainWords(t *testing.T) {
	cases := []error{
		projectsfolder.ErrPageChanged, projectsfolder.ErrPageExists, projectsfolder.ErrPageNotFound,
		projectsfolder.ErrNotebookFull, projectsfolder.ErrDirty, projectsfolder.ErrTooLarge,
		projectsfolder.ErrSecretsTracked, projectsfolder.ErrUnsafeGitConfig, projectsfolder.ErrRootInvalid, projectsfolder.ErrVersionNotFound,
		projectsfolder.ErrNotNotebook, projectsfolder.ErrBadName, projectsfolder.ErrBadInput, errors.New("boom"),
		projectsfolder.ErrResultKept, projectsfolder.ErrResultRestored, projectsfolder.ErrResultNotKept, projectsfolder.ErrResultMissing, projectsfolder.ErrResultUnsupported,
		projectsfolder.ErrChangesClash, projectsfolder.ErrPagesChangedSince,
		projectsfolder.ErrResultHandled, projectsfolder.ErrResultReleased, projectsfolder.ErrNoClash, projectsfolder.ErrSettledElsewhere,
		projectsfolder.ErrBadPictureName, projectsfolder.ErrPictureKind, projectsfolder.ErrPictureTooLarge, projectsfolder.ErrPictureMissing,
		projectsfolder.ErrPictureUnsupported, projectsfolder.ErrPicturesFull, projectsfolder.ErrPicturesNoRoom, projectsfolder.ErrPictureUploadsBusy,
	}
	banned := regexp.MustCompile(`(?i)\b(chat(s|ted|ting)?|chatbot(s)?|assistant(s)?|repositor(y|ies)|repos?|branch(es|ed|ing)?|commit(s|ted|ting)?|merg(e|es|ed|ing)|conflict(s|ed|ing)?|revert(s|ed|ing)?|diffs?|git|version[ -]control|pull requests?|ask factory)\b`)
	for _, err := range cases {
		code, message := notebookMessage(err)
		if code == "" || message == "" {
			t.Fatalf("%v: empty code or message", err)
		}
		if banned.MatchString(message) {
			t.Fatalf("%v: message %q uses a banned word", err, message)
		}
	}
}

// deliverNow runs one call as if it had just been received from the Controller.
func deliverNow(ctx context.Context, root string, call notebookCall) notebookResult {
	return runNotebookDelivery(ctx, root, call, time.Now())
}

// runtimeGit runs git in a notebook's folder with a fixed identity, for setting up results.
func runtimeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "-c", "commit.gpgSign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// publishRuntimeResult makes one commit on the notebook's current version, as a job would, and
// stores it as the result under factory/<short>. The notebook's checkout is left as it was.
func publishRuntimeResult(t *testing.T, dir, short string, edit func(string)) {
	t.Helper()
	branch := runtimeGit(t, dir, "symbolic-ref", "--short", "HEAD")
	base := runtimeGit(t, dir, "rev-parse", "HEAD")
	runtimeGit(t, dir, "checkout", "-q", "--detach", base)
	edit(dir)
	runtimeGit(t, dir, "add", "-A")
	runtimeGit(t, dir, "commit", "-q", "-m", "Job result")
	tip := runtimeGit(t, dir, "rev-parse", "HEAD")
	runtimeGit(t, dir, "checkout", "-q", branch)
	runtimeGit(t, dir, "update-ref", "refs/heads/factory/"+short, tip)
}

// roundTrip encodes a result the way the Worker sends it and decodes it again.
func roundTrip(t *testing.T, result notebookResult) notebookResult {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var back notebookResult
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	return back
}

func createRuntimeNotebook(t *testing.T, root string) (string, string) {
	t.Helper()
	created := deliverNow(context.Background(), root, notebookCallFor(t, "make", "create", "", map[string]string{"title": "Plan", "template": "blank"}))
	if !created.OK {
		t.Fatalf("create: %+v", created)
	}
	var made struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(created.Data, &made); err != nil || made.Name == "" {
		t.Fatalf("create data=%s err=%v", created.Data, err)
	}
	return made.Name, filepath.Join(root, made.Name)
}

func editWelcome(text string) func(string) {
	return func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "pages", "welcome.md"), []byte("# Welcome\n\n"+text+"\n"), 0o644); err != nil {
			panic(err)
		}
	}
}

func TestNotebookResultCallsRunThroughTheFolder(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	name, dir := createRuntimeNotebook(t, root)
	short := "1a2b3c4d"
	publishRuntimeResult(t, dir, short, func(dir string) {
		editWelcome("from the agent")(dir)
		if err := os.WriteFile(filepath.Join(dir, "pages", "new.md"), []byte("# New\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	args := map[string]string{"short_id": short, "request": "Draft the plan"}

	review := roundTrip(t, deliverNow(ctx, root, notebookCallFor(t, "r1", "review", name, map[string]string{"short_id": short})))
	var reviewed projectsfolder.ReviewResult
	if !review.OK || json.Unmarshal(review.Data, &reviewed) != nil || len(reviewed.Pages) != 2 || reviewed.Kept {
		t.Fatalf("review: %+v", review)
	}

	page := roundTrip(t, deliverNow(ctx, root, notebookCallFor(t, "p1", "result_page", name, map[string]string{"short_id": short, "path": "pages/welcome.md"})))
	var pageText projectsfolder.ResultPageText
	if !page.OK || json.Unmarshal(page.Data, &pageText) != nil || pageText.After != "# Welcome\n\nfrom the agent\n" || !pageText.Changed || !pageText.OtherPages || pageText.Base == pageText.After {
		t.Fatalf("result_page: %+v", page)
	}

	keep := deliverNow(ctx, root, notebookCallFor(t, "k1", "keep", name, args))
	if !keep.OK {
		t.Fatalf("keep: %+v", keep)
	}
	if again := deliverNow(ctx, root, notebookCallFor(t, "k2", "keep", name, args)); again.OK || again.Code != "result_kept" {
		t.Fatalf("second keep: %+v", again)
	}
	if discard := deliverNow(ctx, root, notebookCallFor(t, "d1", "discard", name, args)); discard.OK || discard.Code != "result_kept" {
		t.Fatalf("discard after keep: %+v", discard)
	}

	restore := deliverNow(ctx, root, notebookCallFor(t, "b1", "restore_before", name, args))
	if !restore.OK {
		t.Fatalf("restore_before: %+v", restore)
	}
	read := deliverNow(ctx, root, notebookCallFor(t, "r2", "read_page", name, map[string]string{"path": "pages/welcome.md"}))
	if !read.OK || strings.Contains(string(read.Data), "from the agent") {
		t.Fatalf("welcome after restore: %+v", read)
	}
	if after := deliverNow(ctx, root, notebookCallFor(t, "k3", "keep", name, args)); after.OK || after.Code != "result_restored" || after.Message != projectsfolder.ErrResultRestored.Error() {
		t.Fatalf("keep after restore: %+v", after)
	}
}

func TestNotebookKeepReviewedPaths(t *testing.T) {
	root := t.TempDir()
	name, dir := createRuntimeNotebook(t, root)
	publishRuntimeResult(t, dir, "1a2b3c4d", func(dir string) {
		for _, file := range []string{"Beans.md", "Peas.md"} {
			if err := os.WriteFile(filepath.Join(dir, "pages", file), []byte("Theirs"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})
	// Only a name taken after the run can become available again.
	beans := filepath.Join(dir, "pages", "beans.md")
	if err := os.WriteFile(beans, []byte("Mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	runtimeGit(t, dir, "add", "pages/beans.md")
	runtimeGit(t, dir, "commit", "-qm", "Mine")
	if _, err := os.Stat(filepath.Join(dir, "pages", "Beans.md")); err == nil {
		t.Skip("case-insensitive file system")
	}
	call := func(kind string, paths []string) notebookResult {
		args := map[string]any{"short_id": "1a2b3c4d", "request": "Plant", "expected_paths": paths}
		return deliverNow(t.Context(), root, notebookCallFor(t, "plant", kind, name, args))
	}
	var review projectsfolder.ReviewResult
	if got := call("review", nil); !got.OK || json.Unmarshal(got.Data, &review) != nil || len(review.Pages) != 2 || review.Pages[0].Problem == "" || review.Pages[1].Problem != "" {
		t.Fatalf("review = %s", got.Data)
	}
	runtimeGit(t, dir, "rm", "pages/beans.md")
	runtimeGit(t, dir, "commit", "-qm", "Name now available")
	head := runtimeGit(t, dir, "rev-parse", "HEAD")
	for _, paths := range [][]string{{"pages/Peas.md"}, {}, {"pages/Peas.md", "pages/Pods.md"}, {"pages/Peas.md", "pages/Peas.md"}} {
		if got := call("keep_reviewed", paths); got.OK || got.Code != "result_paths_changed" {
			t.Fatalf("keep %v = %+v", paths, got)
		}
		if runtimeGit(t, dir, "rev-parse", "HEAD") != head || runtimeGit(t, dir, "status", "--porcelain") != "" {
			t.Fatal("refused Keep changed the notebook")
		}
	}
	if got := call("keep_reviewed", []string{"pages/Peas.md", "pages/Beans.md"}); !got.OK {
		t.Fatalf("fresh Keep = %+v", got)
	}
}

func TestNotebookDiscardCallRemovesAnUnkeptResult(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	name, dir := createRuntimeNotebook(t, root)
	short := "2b3c4d5e"
	publishRuntimeResult(t, dir, short, editWelcome("to discard"))
	args := map[string]string{"short_id": short}
	if discard := deliverNow(ctx, root, notebookCallFor(t, "d1", "discard", name, args)); !discard.OK {
		t.Fatalf("discard: %+v", discard)
	}
	if missing := deliverNow(ctx, root, notebookCallFor(t, "d2", "discard", name, args)); missing.OK || missing.Code != "not_found" {
		t.Fatalf("discard again: %+v", missing)
	}
}

func TestNotebookClashCarriesItsCommitsThroughTheResult(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	name, dir := createRuntimeNotebook(t, root)
	publishRuntimeResult(t, dir, "3c4d5e6f", editWelcome("first agent"))
	publishRuntimeResult(t, dir, "4d5e6f70", editWelcome("second agent"))
	if keep := deliverNow(ctx, root, notebookCallFor(t, "k1", "keep", name, map[string]string{"short_id": "3c4d5e6f", "request": "First"})); !keep.OK {
		t.Fatalf("keep first: %+v", keep)
	}
	base := runtimeGit(t, dir, "rev-parse", "HEAD~1")
	mine := runtimeGit(t, dir, "rev-parse", "HEAD")
	theirs := runtimeGit(t, dir, "rev-parse", "factory/4d5e6f70")

	clash := roundTrip(t, deliverNow(ctx, root, notebookCallFor(t, "k2", "keep", name, map[string]string{"short_id": "4d5e6f70", "request": "Second"})))
	if clash.OK || clash.Code != "changes_clash" {
		t.Fatalf("clash: %+v", clash)
	}
	var details projectsfolder.ClashError
	if err := json.Unmarshal(clash.Data, &details); err != nil {
		t.Fatalf("clash data=%s err=%v", clash.Data, err)
	}
	if !slices.Equal(details.Pages, []string{"pages/welcome.md"}) || details.Base != base || details.Mine != mine || details.Theirs != theirs {
		t.Fatalf("clash details = %+v, want base %s mine %s theirs %s", details, base, mine, theirs)
	}
}

func TestNotebookChangedSinceKeepCarriesItsPages(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	name, dir := createRuntimeNotebook(t, root)
	publishRuntimeResult(t, dir, "5e6f7081", editWelcome("kept agent"))
	args := map[string]string{"short_id": "5e6f7081", "request": "Kept"}
	if keep := deliverNow(ctx, root, notebookCallFor(t, "k1", "keep", name, args)); !keep.OK {
		t.Fatalf("keep: %+v", keep)
	}
	read := deliverNow(ctx, root, notebookCallFor(t, "r1", "read_page", name, map[string]string{"path": "pages/welcome.md"}))
	var page struct {
		Page notebookPageDTO `json:"page"`
	}
	if !read.OK || json.Unmarshal(read.Data, &page) != nil {
		t.Fatalf("read: %+v", read)
	}
	if save := deliverNow(ctx, root, notebookCallFor(t, "s1", "save_page", name, map[string]string{"path": "pages/welcome.md", "content": "# Later\n", "base_hash": page.Page.Hash})); !save.OK {
		t.Fatalf("later save: %+v", save)
	}

	refused := roundTrip(t, deliverNow(ctx, root, notebookCallFor(t, "b1", "restore_before", name, args)))
	if refused.OK || refused.Code != "pages_changed" {
		t.Fatalf("restore after a later save: %+v", refused)
	}
	var details projectsfolder.ChangedSinceKeepError
	if err := json.Unmarshal(refused.Data, &details); err != nil || !slices.Equal(details.Pages, []string{"pages/welcome.md"}) {
		t.Fatalf("changed pages data=%s err=%v", refused.Data, err)
	}
}

func TestNotebookFailureDataIsOnlyForRefusalsWithDetails(t *testing.T) {
	if data := notebookFailureData(errors.New("boom")); data != nil {
		t.Fatalf("plain failure data = %s", data)
	}
	clash := &projectsfolder.ClashError{Pages: []string{"pages/a.md"}, Base: "b", Mine: "m", Theirs: "t"}
	if data := notebookFailureData(fmt.Errorf("wrapped: %w", clash)); !strings.Contains(string(data), `"theirs":"t"`) {
		t.Fatalf("clash data = %s", data)
	}
}

func TestNotebookResultCodesUsePlainWordsAndTheWireNames(t *testing.T) {
	want := map[error]string{
		projectsfolder.ErrResultUnsupported: "result_unsupported",
		projectsfolder.ErrResultRestored:    "result_restored",
		projectsfolder.ErrResultKept:        "result_kept",
		projectsfolder.ErrResultHandled:     "result_handled",
		projectsfolder.ErrResultSuperseded:  "result_superseded",
		projectsfolder.ErrSettledElsewhere:  "result_settled_elsewhere",
		projectsfolder.ErrChangesClash:      "changes_clash",
		projectsfolder.ErrPagesChangedSince: "pages_changed",
	}
	for err, code := range want {
		if got, _ := notebookMessage(err); got != code {
			t.Fatalf("%v maps to %q, want %q", err, got, code)
		}
	}
}

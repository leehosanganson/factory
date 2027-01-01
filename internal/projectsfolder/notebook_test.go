package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// notebookWordings are the words a notebook message must never show a person.
var notebookWordings = regexp.MustCompile(`(?i)\b(chat|chatbot|assistant|repository|repo|branch|commit|merge|conflict|revert|diff|git|version control|pull request|ask (factory|the agent|an agent))\b`)

// newNotebookForTest creates a notebook from a template and fails the test on error.
func newNotebookForTest(t *testing.T, folder *Folder, title, template string) string {
	t.Helper()
	name, err := folder.NewNotebook(context.Background(), title, template)
	if err != nil {
		t.Fatalf("NewNotebook(%q, %q): %v", title, template, err)
	}
	return name
}

func notebookDirFor(root, name string) string { return filepath.Join(root, name) }

func TestNewNotebookCreatesEachTemplate(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	wantIDs := []string{"blank", "compare-options", "diary", "house-renovation", "product-research", "property-purchase"}
	if got := NotebookTemplateIDs(); !slices.Equal(got, wantIDs) {
		t.Fatalf("template IDs = %v, want %v", got, wantIDs)
	}
	for _, id := range wantIDs {
		name := newNotebookForTest(t, folder, "Notes for "+id, id)
		meta, ok, err := folder.ReadNotebookMeta(name)
		if err != nil || !ok {
			t.Fatalf("%s: meta ok=%v err=%v", id, ok, err)
		}
		if meta.Kind != NotebookKind || meta.Title != "Notes for "+id || meta.Template != id || meta.Version != 1 {
			t.Fatalf("%s: meta = %+v", id, meta)
		}
		list, err := folder.ListPages(context.Background(), name)
		pages, truncated := list.Pages, list.Truncated
		if err != nil || truncated || len(pages) == 0 || len(pages) > 4 {
			t.Fatalf("%s: pages=%d truncated=%v err=%v", id, len(pages), truncated, err)
		}
		for _, page := range pages {
			if !ValidPagePath(page.Path) || page.Size > 2048 || page.Title == "" {
				t.Fatalf("%s: bad template page %+v", id, page)
			}
		}
		project := stateOf(t, folder, name)
		if project.State != StateReady || project.Kind != NotebookKind || project.Title != "Notes for "+id {
			t.Fatalf("%s: scan state = %+v", id, project)
		}
		dir := notebookDirFor(root, name)
		if got := testGit(t, dir, "log", "-1", "--format=%an <%ae>|%s"); got != "Factory <factory@localhost>|Notebook created" {
			t.Fatalf("%s: first commit = %q", id, got)
		}
	}
	blank := newNotebookForTest(t, folder, "Blank one", "blank")
	list, _ := folder.ListPages(context.Background(), blank)
	pages := list.Pages
	if len(pages) != 1 || pages[0].Path != "pages/welcome.md" || pages[0].Title != "Welcome" {
		t.Fatalf("blank pages = %+v", pages)
	}
}

func TestNewNotebookSlugsAndCollisions(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	first := newNotebookForTest(t, folder, "Home renovation", "blank")
	second := newNotebookForTest(t, folder, "Home renovation", "blank")
	third := newNotebookForTest(t, folder, "Home renovation", "blank")
	if first != "home-renovation" || second != "home-renovation-2" || third != "home-renovation-3" {
		t.Fatalf("names = %s, %s, %s", first, second, third)
	}
	if got := newNotebookForTest(t, folder, "!!!", "blank"); got != "notebook" {
		t.Fatalf("symbol-only title named %q, want notebook", got)
	}
	long := newNotebookForTest(t, folder, strings.Repeat("a", 80), "blank")
	if !ValidName(long) || len(long) > 39 {
		t.Fatalf("long title named %q", long)
	}
	meta, _, _ := folder.ReadNotebookMeta(first)
	if meta.Title != "Home renovation" {
		t.Fatalf("title kept as %q, want the typed title", meta.Title)
	}
}

// The caller chooses the name when a numbered one would tell which folders exist.
func TestNewNotebookNamedTakesOnlyTheChosenName(t *testing.T) {
	folder, ctx := openFolder(t, t.TempDir(), plentyLimits()), context.Background()
	names := map[string]bool{}
	for _, title := range []string{"Home renovation", "Home renovation", "!!!", strings.Repeat("a", 80), strings.Repeat("ab ", 26)} {
		name := RandomNotebookName(title)
		if names[name] || !ValidName(name) {
			t.Fatalf("%q is called %q", title, name)
		}
		names[name] = true
		if err := folder.NewNotebookNamed(ctx, name, " "+title+" ", "blank"); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if meta, ok, err := folder.ReadNotebookMeta(name); !ok || err != nil || meta.Title != strings.TrimSpace(title) {
			t.Fatalf("%q: %+v %v", name, meta, err)
		}
		if err := folder.NewNotebookNamed(ctx, name, "Another", "blank"); !errors.Is(err, ErrAlreadyExists) {
			t.Fatalf("a taken name = %v", err)
		}
	}
	for _, name := range []string{"../out", ""} {
		if err := folder.NewNotebookNamed(ctx, name, "Trip", "blank"); !errors.Is(err, ErrBadName) {
			t.Fatalf("name %q = %v", name, err)
		}
	}
}

func TestNewNotebookRefusesBadTitleAndTemplate(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	for _, title := range []string{"", "   ", strings.Repeat("x", 81), "bad\x01title"} {
		if _, err := folder.NewNotebook(ctx, title, "blank"); !errors.Is(err, ErrBadTitle) {
			t.Fatalf("title %q: err = %v, want ErrBadTitle", title, err)
		}
	}
	if _, err := folder.NewNotebook(ctx, "Trip", "not-a-template"); !errors.Is(err, ErrUnknownTemplate) {
		t.Fatalf("unknown template: err = %v", err)
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatalf("refused creates left %d folders", len(entries))
	}
}

func TestReadNotebookMetaRefusesBrokenFiles(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Broken", "blank")
	meta := filepath.Join(root, name, notebookMetaPath)
	cases := map[string]string{
		"malformed":   "{not json",
		"wrong kind":  `{"kind":"project","title":"Broken","template":"blank","version":1}`,
		"wrong ver":   `{"kind":"notebook","title":"Broken","template":"blank","version":2}`,
		"empty title": `{"kind":"notebook","title":"","template":"blank","version":1}`,
		"oversize":    `{"kind":"notebook","title":"Broken","template":"blank","version":1,"pad":"` + strings.Repeat("x", 5000) + `"}`,
	}
	for label, content := range cases {
		writeFile(t, meta, content)
		_, ok, err := folder.ReadNotebookMeta(name)
		if err != nil || ok {
			t.Fatalf("%s: ok=%v err=%v, want not a notebook", label, ok, err)
		}
		if project := stateOf(t, folder, name); project.Kind != "" || project.Title != "" {
			t.Fatalf("%s: scan still reports a notebook: %+v", label, project)
		}
	}
	if _, err := folder.SavePage(context.Background(), name, "pages/x.md", "# X\n", "", ActorYou, ""); !errors.Is(err, ErrNotNotebook) {
		t.Fatalf("save into a broken notebook: err = %v, want ErrNotNotebook", err)
	}
}

func TestSavePageCreatesThenSavesWithBaseHash(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Saves", "blank")
	created, err := folder.SavePage(ctx, name, "pages/ideas.md", "# Ideas\n\nOne.\n", "", ActorYou, "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.Title != "Ideas" || created.Path != "pages/ideas.md" {
		t.Fatalf("created page = %+v", created)
	}
	page, content, err := folder.ReadPage(ctx, name, "pages/ideas.md")
	if err != nil || content != "# Ideas\n\nOne.\n" || page.Hash != created.Hash {
		t.Fatalf("read back: page=%+v content=%q err=%v", page, content, err)
	}
	updated, err := folder.SavePage(ctx, name, "pages/ideas.md", "# Ideas\n\nTwo.\n", created.Hash, ActorYou, "")
	if err != nil || updated.Hash == created.Hash {
		t.Fatalf("update: page=%+v err=%v", updated, err)
	}
	dir := notebookDirFor(root, name)
	if got := testGit(t, dir, "log", "-1", "--format=%an <%ae>|%s"); got != "You <you@localhost>|Edited Ideas" {
		t.Fatalf("save commit = %q", got)
	}
	body := testGit(t, dir, "log", "-1", "--format=%B")
	if !strings.Contains(body, "Factory-Actor: you") || !strings.Contains(body, "Factory-Kind: save") {
		t.Fatalf("save trailers missing: %q", body)
	}
	if created := testGit(t, dir, "log", "-2", "--format=%B"); !strings.Contains(created, "Factory-Kind: create") {
		t.Fatalf("create trailers missing: %q", created)
	}
}

func TestSavePageFactoryActorAndUnchangedContent(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Actors", "blank")
	dir := notebookDirFor(root, name)
	page, err := folder.SavePage(ctx, name, "pages/plan.md", "# Plan\n", "", ActorFactory, "Factory tidied the plan")
	if err != nil {
		t.Fatalf("factory save: %v", err)
	}
	if got := testGit(t, dir, "log", "-1", "--format=%an <%ae>|%s"); got != "Factory <factory@localhost>|Factory tidied the plan" {
		t.Fatalf("factory commit = %q", got)
	}
	before := testGit(t, dir, "rev-parse", "HEAD")
	same, err := folder.SavePage(ctx, name, "pages/plan.md", "# Plan\n", page.Hash, ActorYou, "")
	if err != nil || same.Hash != page.Hash {
		t.Fatalf("same content: page=%+v err=%v", same, err)
	}
	if after := testGit(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatal("saving identical content made a commit")
	}
}

func TestSavePageRefusesStaleHashAndExistingCreate(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Stale", "blank")
	page, err := folder.SavePage(ctx, name, "pages/plan.md", "# Plan\n", "", ActorYou, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/plan.md", "# Changed\n", strings.Repeat("0", 64), ActorYou, ""); !errors.Is(err, ErrPageChanged) {
		t.Fatalf("stale hash: err = %v, want ErrPageChanged", err)
	}
	if _, content, _ := folder.ReadPage(ctx, name, "pages/plan.md"); content != "# Plan\n" {
		t.Fatalf("refused save changed the page to %q", content)
	}
	if _, err := folder.SavePage(ctx, name, "pages/plan.md", "# Again\n", "", ActorYou, ""); !errors.Is(err, ErrPageExists) {
		t.Fatalf("create over existing: err = %v, want ErrPageExists", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/missing.md", "# Missing\n", page.Hash, ActorYou, ""); !errors.Is(err, ErrPageNotFound) {
		t.Fatalf("update of a missing page: err = %v, want ErrPageNotFound", err)
	}
}

func TestPagePathRefusals(t *testing.T) {
	bad := []string{"pages/../x.md", "../x.md", "notes.md", "pages/sub/x.md", "pages/.hidden.md", "pages/id_rsa.md", "pages/x.env.md", "pages/x.pem.md", "pages/x.npmrc.md", "pages/x.txt", "/abs/pages/x.md", "pages/" + strings.Repeat("a", 121) + ".md"}
	for _, p := range bad {
		if ValidPagePath(p) {
			t.Fatalf("ValidPagePath(%q) = true", p)
		}
	}
	if !ValidPagePath("pages/plan-2026.md") {
		t.Fatal("a plain page name was refused")
	}
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Paths", "blank")
	for _, p := range bad {
		if _, err := folder.SavePage(ctx, name, p, "x", "", ActorYou, ""); !errors.Is(err, ErrBadPageName) {
			t.Fatalf("save %q: err = %v, want ErrBadPageName", p, err)
		}
		if _, _, err := folder.ReadPage(ctx, name, p); !errors.Is(err, ErrBadPageName) {
			t.Fatalf("read %q: err = %v, want ErrBadPageName", p, err)
		}
	}
}

func TestSavePageRefusesOversizeAndNonTextContent(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Content", "blank")
	if _, err := folder.SavePage(ctx, name, "pages/big.md", strings.Repeat("a", MaxPageBytes+1), "", ActorYou, ""); !errors.Is(err, ErrPageTooLarge) {
		t.Fatalf("oversize: err = %v", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/nul.md", "a\x00b", "", ActorYou, ""); !errors.Is(err, ErrPageUnsupported) {
		t.Fatalf("NUL byte: err = %v", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/bad.md", "\xff\xfe", "", ActorYou, ""); !errors.Is(err, ErrPageUnsupported) {
		t.Fatalf("bad UTF-8: err = %v", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/exact.md", strings.Repeat("a", MaxPageBytes), "", ActorYou, ""); err != nil {
		t.Fatalf("a page of exactly the limit: %v", err)
	}
}

func TestPageLinksAndNonTextFilesAreRefused(t *testing.T) {
	ctx := context.Background()
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeFile(t, outside, "# Outside\n")

	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := newNotebookForTest(t, folder, "Links", "blank")
	dir := notebookDirFor(root, name)
	if err := os.Symlink(outside, filepath.Join(dir, "pages", "link.md")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := folder.ReadPage(ctx, name, "pages/link.md"); !errors.Is(err, ErrPageUnsupported) {
		t.Fatalf("read symlink: err = %v, want ErrPageUnsupported", err)
	}
	list, err := folder.ListPages(ctx, name)
	if err != nil || len(list.Skipped) != 1 || list.Skipped[0].File != "link.md" || list.Skipped[0].Problem != problemLink {
		t.Fatalf("list with a symlink: list=%+v err=%v, want the link skipped", list, err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/link.md", "# Ideas\n", "", ActorYou, ""); !errors.Is(err, ErrPageUnsupported) {
		t.Fatalf("save to a symlink target: err = %v, want ErrPageUnsupported", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the link target was touched: %v", err)
	}

	other := newNotebookForTest(t, folder, "Binary", "blank")
	writeFile(t, filepath.Join(root, other, "pages", "bin.md"), "text\x00binary")
	if _, _, err := folder.ReadPage(ctx, other, "pages/bin.md"); !errors.Is(err, ErrPageUnsupported) {
		t.Fatalf("read a page with NUL: err = %v", err)
	}
}

func TestNotebookPageLimit(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Full", "blank")
	dir := notebookDirFor(root, name)
	for i := range MaxNotebookPages {
		writeFile(t, filepath.Join(dir, "pages", "p"+pad3(i)+".md"), "# P\n")
	}
	list, err := folder.ListPages(ctx, name)
	if err != nil || !list.Truncated || len(list.Pages) != MaxNotebookPages {
		t.Fatalf("list of 201 pages: len=%d truncated=%v err=%v", len(list.Pages), list.Truncated, err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/extra.md", "# Extra\n", "", ActorYou, ""); !errors.Is(err, ErrNotebookFull) {
		t.Fatalf("create on a full notebook: err = %v, want ErrNotebookFull", err)
	}
}

func pad3(i int) string {
	return string([]byte{byte('0' + i/100), byte('0' + i/10%10), byte('0' + i%10)})
}

func TestOutsideEditsAreCommittedAsYou(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Outside", "blank")
	dir := notebookDirFor(root, name)
	writeFile(t, filepath.Join(dir, "pages", "outside.md"), "# Outside\n")
	if _, err := folder.SavePage(ctx, name, "pages/ideas.md", "# Ideas\n", "", ActorFactory, ""); err != nil {
		t.Fatalf("save after an outside edit: %v", err)
	}
	if got := testGit(t, dir, "log", "-2", "--format=%an <%ae>|%s"); !strings.Contains(got, "You <you@localhost>|Edited outside Factory") {
		t.Fatalf("outside edit commit = %q", got)
	}
	if status := testGit(t, dir, "status", "--porcelain"); status != "" {
		t.Fatalf("tree not clean after save: %q", status)
	}
}

func TestSavePageRefusesChangesElsewhereInTheFolder(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Elsewhere", "blank")
	dir := notebookDirFor(root, name)
	before := testGit(t, dir, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(dir, "scratch.txt"), "loose\n")
	if _, err := folder.SavePage(ctx, name, "pages/ideas.md", "# Ideas\n", "", ActorYou, ""); !errors.Is(err, ErrDirty) {
		t.Fatalf("save with a loose file: err = %v, want ErrDirty", err)
	}
	if after := testGit(t, dir, "rev-parse", "HEAD"); after != before {
		t.Fatal("a refused save still made a commit")
	}
}

func TestNotebookPagesAreNotTrackedSecrets(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Secrets", "house-renovation")
	if _, err := folder.SavePage(ctx, name, "pages/notes-about-keys.md", "# Keys\n", "", ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	secrets, err := folder.TrackedSecrets(ctx, name)
	if err != nil || len(secrets) != 0 {
		t.Fatalf("tracked secrets = %v, err = %v", secrets, err)
	}
}

func TestSavePageRacingApplyNeverRefusesAsDirty(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	ctx := context.Background()
	name := newNotebookForTest(t, folder, "Race", "blank")
	dir := notebookDirFor(root, name)
	job, commit := jobRepo(t, dir, "result.txt")
	if err := folder.Publish(ctx, name, job, commit, "ab12cd34"); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	open := testGit(t, dir, "branch", "--show-current")
	errs := make(chan error, 64)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 20 {
			_, err := folder.SavePage(ctx, name, "pages/race-"+pad3(i)+".md", "# Race\n", "", ActorYou, "")
			errs <- err
		}
	}()
	go func() {
		defer wg.Done()
		errs <- folder.ApplyHere(ctx, name, "ab12cd34", open)
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if errors.Is(err, ErrDirty) || err != nil {
			t.Fatalf("racing operation failed: %v", err)
		}
	}
}

func TestNotebookErrorsAndTemplatesUsePlainWords(t *testing.T) {
	for _, err := range NotebookErrors {
		if notebookWordings.MatchString(err.Error()) {
			t.Fatalf("notebook message %q uses a banned word", err.Error())
		}
	}
	for _, text := range []string{problemOutsidePages, problemPageLink, problemPageNotText, problemPageTooLarge, problemPageUnread, problemLarge, problemText, problemLink, problemFolder, problemPageName, keepSubject("Draft the plan"), keepSubject("")} {
		if notebookWordings.MatchString(text) {
			t.Fatalf("notebook message %q uses a banned word", text)
		}
	}
	for _, id := range NotebookTemplateIDs() {
		pages, err := NotebookTemplatePages(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, page := range pages {
			if notebookWordings.MatchString(page.Content) {
				t.Fatalf("template %s page %s uses a banned word", id, page.Path)
			}
		}
	}
}

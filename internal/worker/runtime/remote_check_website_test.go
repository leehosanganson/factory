package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func writeSiteFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func runSiteCheck(t *testing.T, root string) restjobs.VerificationCheck {
	t.Helper()
	plan := websiteCheckPlan(root)
	if len(plan.checks) != 1 {
		t.Fatalf("website plan = %+v, want one check", plan)
	}
	evidence, err := runRemoteCheckPlan(context.Background(), root, plan, "")
	if err != nil {
		t.Fatalf("run website check: %v", err)
	}
	if len(evidence.Checks) != 1 {
		t.Fatalf("checks = %+v, want one", evidence.Checks)
	}
	return evidence.Checks[0]
}

func TestWebsiteCheckPassesWhenLocalLinksExist(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		"index.html":            `<!doctype html><html><head><link href="style.css"><script src="app.js"></script></head><body><div><img src="images/team%20photo.jpg"><a href="about.html?from=home#top">About</a></div></body></html>`,
		"about.html":            `<html><body><section><a href="/index.html">Home</a><a href="#contact">Contact</a></section></body></html>`,
		"style.css":             "body{}",
		"app.js":                "",
		"images/team photo.jpg": "",
	})
	got := runSiteCheck(t, root)
	if got.Name != restjobs.VerificationCheckWebsite || got.Outcome != restjobs.VerificationPassed || got.Detail != "" {
		t.Fatalf("check = %+v, want passed website check with no detail", got)
	}
}

func TestWebsiteCheckReportsMissingLinkInPlainWords(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		"index.html": `<html><body><a href="about.html">About</a></body></html>`,
		"about.html": `<html><body><img src="images/team.jpg"></body></html>`,
	})
	got := runSiteCheck(t, root)
	if got.Outcome != restjobs.VerificationFailed {
		t.Fatalf("outcome = %q, want failed", got.Outcome)
	}
	if want := "about.html links to images/team.jpg, which is missing."; got.Detail != want {
		t.Fatalf("detail = %q, want %q", got.Detail, want)
	}
}

func TestWebsiteCheckIgnoresExternalAndNonFileLinks(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		"index.html": `<html><body>
<a href="https://example.com/page.html">x</a>
<a href="http://example.com/">x</a>
<a href="mailto:hello@example.com">x</a>
<a href="tel:+100">x</a>
<a href="#section">x</a>
<img src="data:image/png;base64,AAAA">
<script src="//cdn.example.com/lib.js"></script>
<a href="javascript:void(0)">x</a>
</body></html>`,
	})
	if got := runSiteCheck(t, root); got.Outcome != restjobs.VerificationPassed {
		t.Fatalf("outcome = %q, want passed when only external links exist (detail %q)", got.Outcome, got.Detail)
	}
}

func TestWebsiteCheckFailsOnLinkOutsideProjectAndMissingFolderIndex(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		"index.html": `<html><body><a href="../secret.html">x</a></body></html>`,
	})
	if got := runSiteCheck(t, root); got.Outcome != restjobs.VerificationFailed || got.Detail != "index.html links to ../secret.html, which is outside the project." {
		t.Fatalf("outside link check = %+v", got)
	}
	writeSiteFiles(t, root, map[string]string{"index.html": `<html><body><a href="docs/">x</a></body></html>`})
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := runSiteCheck(t, root); got.Outcome != restjobs.VerificationFailed || got.Detail != "index.html links to docs/, which is missing." {
		t.Fatalf("folder without index check = %+v", got)
	}
}

func TestWebsiteCheckReportsUnclosedContainer(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		"index.html": `<html><body><div><section></div></body></html>`,
	})
	got := runSiteCheck(t, root)
	if got.Outcome != restjobs.VerificationFailed || !strings.HasPrefix(got.Detail, "index.html closes a </div>") {
		t.Fatalf("unbalanced check = %+v", got)
	}
}

func TestWebsiteCheckIgnoresCommentsAndScripts(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		"index.html": `<html><body><!-- <img src="gone.png"> --><script>var s = '<img src="also-gone.png">';</script></body></html>`,
	})
	if got := runSiteCheck(t, root); got.Outcome != restjobs.VerificationPassed {
		t.Fatalf("outcome = %q, want passed (detail %q)", got.Outcome, got.Detail)
	}
}

func TestWebsitePageListIsCappedAndNotCompletedWhenNoProblems(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{}
	for i := 0; i < maxWebsitePages+3; i++ {
		files[fmt.Sprintf("page-%03d.html", i)] = `<html><body></body></html>`
	}
	writeSiteFiles(t, root, files)
	plan := listWebsitePages(root)
	if len(plan.pages) != maxWebsitePages || !plan.capped {
		t.Fatalf("pages = %d capped = %v, want %d capped", len(plan.pages), plan.capped, maxWebsitePages)
	}
	if got := runSiteCheck(t, root); got.Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("outcome = %q, want not_completed when pages were capped", got.Outcome)
	}
}

func TestWebsiteCheckSkipsGitAndNodeModules(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		".git/hooks/x.html":       `<img src="missing.png">`,
		"node_modules/pkg/y.html": `<img src="missing.png">`,
		"notes/readme.txt":        "not html",
	})
	if plan := websiteCheckPlan(root); len(plan.checks) != 0 || plan.limitation != restjobs.LimitationNoWebPagesFound {
		t.Fatalf("plan = %+v, want no web pages", plan)
	}
}

func TestWebsiteCheckFailureDetailIsBounded(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("ä", 300)
	writeSiteFiles(t, root, map[string]string{
		"index.html": fmt.Sprintf(`<html><body><img src="%s.png"></body></html>`, long),
	})
	got := runSiteCheck(t, root)
	if got.Outcome != restjobs.VerificationFailed {
		t.Fatalf("outcome = %q, want failed", got.Outcome)
	}
	if len(got.Detail) > restjobs.MaxVerificationDetailBytes {
		t.Fatalf("detail is %d bytes, want at most %d", len(got.Detail), restjobs.MaxVerificationDetailBytes)
	}
	if !restjobs.ValidVerificationChecks([]restjobs.VerificationCheck{got}) {
		t.Fatalf("bounded website check is not valid evidence: %+v", got)
	}
}

func TestPlanRemoteChecksByPreset(t *testing.T) {
	siteDir := t.TempDir()
	writeSiteFiles(t, siteDir, map[string]string{"index.html": `<html></html>`})
	emptyDir := t.TempDir()
	configured := [][]string{{"go", "test", "./..."}}
	tests := []struct {
		name       string
		config     restserver.RemoteWorkerConfig
		dir        string
		preset     string
		wantChecks []string
		wantLimit  string
	}{
		{name: "operator checks win over website", config: configRemoteWithChecks(configured, nil), dir: siteDir, preset: restjobs.ProjectChecksWebsite, wantChecks: []string{"check-01"}},
		{name: "operator checks win over none", config: configRemoteWithChecks(configured, nil), dir: siteDir, preset: restjobs.ProjectChecksNone, wantChecks: []string{"check-01"}},
		{name: "website runs the built-in check", config: configRemoteWithChecks(nil, nil), dir: siteDir, preset: restjobs.ProjectChecksWebsite, wantChecks: []string{restjobs.VerificationCheckWebsite}},
		{name: "website without pages", config: configRemoteWithChecks(nil, nil), dir: emptyDir, preset: restjobs.ProjectChecksWebsite, wantLimit: restjobs.LimitationNoWebPagesFound},
		{name: "none records a deliberate choice", config: configRemoteWithChecks(nil, nil), dir: siteDir, preset: restjobs.ProjectChecksNone, wantLimit: restjobs.LimitationChecksChosenNone},
		{name: "automatic with no project checks", config: configRemoteWithChecks(nil, nil), dir: emptyDir, preset: restjobs.ProjectChecksAutomatic, wantLimit: restjobs.LimitationNoProjectChecksFound},
		{name: "missing preset is automatic", config: configRemoteWithChecks(nil, nil), dir: emptyDir, preset: "", wantLimit: restjobs.LimitationNoProjectChecksFound},
		{name: "unknown preset is automatic", config: configRemoteWithChecks(nil, nil), dir: emptyDir, preset: "free text", wantLimit: restjobs.LimitationNoProjectChecksFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan := planRemoteChecks(tt.config, tt.dir, tt.preset)
			var names []string
			for _, check := range plan.checks {
				names = append(names, check.Name)
			}
			if strings.Join(names, ",") != strings.Join(tt.wantChecks, ",") {
				t.Fatalf("checks = %v, want %v", names, tt.wantChecks)
			}
			if plan.limitation != tt.wantLimit {
				t.Fatalf("limitation = %q, want %q", plan.limitation, tt.wantLimit)
			}
		})
	}
}

// A symbolic link that points outside the project must neither pass nor reveal
// whether the outside file exists. The check does not follow the link.
func TestWebsiteCheckDoesNotFollowASymlinkOutsideTheProject(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "evil")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	writeSiteFiles(t, root, map[string]string{
		"index.html": `<html><body><a href="evil/secret.txt">a</a><a href="evil/missing.txt">b</a></body></html>`,
	})
	got := runSiteCheck(t, root)
	if got.Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("outcome = %q, want not_completed for a link through a symbolic link", got.Outcome)
	}
	if strings.Contains(got.Detail, "missing") || strings.Contains(got.Detail, outside) {
		t.Fatalf("detail reveals host paths: %q", got.Detail)
	}
}

// A symbolic link inside the project is not followed either. The check reports
// not_completed rather than guessing about the target.
func TestWebsiteCheckTreatsASymlinkInsideTheProjectAsNotChecked(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{"assets/logo.png": "png", "index.html": `<html><body><img src="brand/logo.png"></body></html>`})
	if err := os.Symlink(filepath.Join(root, "assets"), filepath.Join(root, "brand")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	if got := runSiteCheck(t, root); got.Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("outcome = %q, want not_completed for a link through a symbolic link inside the project", got.Outcome)
	}
}

// Link lookups are bounded per run. Past the budget the check is not completed.
func TestWebsiteCheckCapsLinkLookupsAndReportsNotCompleted(t *testing.T) {
	root := t.TempDir()
	var links strings.Builder
	for i := 0; i <= maxWebsiteLinkChecks; i++ {
		links.WriteString(`<img src="ok.png">`)
	}
	writeSiteFiles(t, root, map[string]string{"ok.png": "png", "index.html": "<html><body>" + links.String() + "</body></html>"})
	if got := runSiteCheck(t, root); got.Outcome != restjobs.VerificationNotCompleted {
		t.Fatalf("outcome = %q, want not_completed after the lookup budget", got.Outcome)
	}
}

// A hostile file name or link with a tab, a control byte, or invalid UTF-8
// must still produce valid, bounded evidence the job can store.
func TestWebsiteCheckDetailIsSanitisedForEvidence(t *testing.T) {
	root := t.TempDir()
	// "a\xff.html" sorts before "plain.html", so the hostile page is the first problem reported.
	writeSiteFiles(t, root, map[string]string{
		"a\xff.html": "<html><body><img src=\"gone\tfile\x01\u202e\u2028\u2029.png\"></body></html>",
		"plain.html": `<html><body><img src="also-gone.png"></body></html>`,
	})
	got := runSiteCheck(t, root)
	if got.Outcome != restjobs.VerificationFailed {
		t.Fatalf("outcome = %q, want failed", got.Outcome)
	}
	if want := "a .html links to gone file    .png, which is missing (and 1 more problem)."; got.Detail != want {
		t.Fatalf("detail = %q, want %q", got.Detail, want)
	}
	if !restjobs.ValidVerificationChecks([]restjobs.VerificationCheck{got}) {
		t.Fatalf("sanitised detail %q is refused as evidence", got.Detail)
	}
}

func TestWebsiteCheckDetailStaysWithinEvidenceBoundOnARuneBoundary(t *testing.T) {
	root := t.TempDir()
	// "p.html links to dir/" is 20 bytes, so the 239-byte cut falls inside a two-byte rune.
	longName := "dir/" + strings.Repeat("é", 100) + ".png"
	writeSiteFiles(t, root, map[string]string{
		"p.html": `<html><body><img src="` + longName + `"></body></html>`,
	})
	got := runSiteCheck(t, root)
	if got.Outcome != restjobs.VerificationFailed {
		t.Fatalf("outcome = %q, want failed", got.Outcome)
	}
	if len(got.Detail) > restjobs.MaxVerificationDetailBytes {
		t.Fatalf("detail is %d bytes, want at most %d", len(got.Detail), restjobs.MaxVerificationDetailBytes)
	}
	if !utf8.ValidString(got.Detail) {
		t.Fatalf("detail is not valid UTF-8 after the cut: %q", got.Detail)
	}
	if !strings.HasSuffix(got.Detail, ".") {
		t.Fatalf("cut detail %q does not end as a sentence", got.Detail)
	}
	if !restjobs.ValidVerificationChecks([]restjobs.VerificationCheck{got}) {
		t.Fatalf("cut detail %q is refused as evidence", got.Detail)
	}
}

func TestWebsiteCheckDetailPluralisesTheCountOfOtherProblems(t *testing.T) {
	root := t.TempDir()
	writeSiteFiles(t, root, map[string]string{
		"a.html": `<html><body><img src="gone-a.png"></body></html>`,
		"b.html": `<html><body><img src="gone-b.png"></body></html>`,
		"c.html": `<html><body><img src="gone-c.png"></body></html>`,
	})
	got := runSiteCheck(t, root)
	if want := "a.html links to gone-a.png, which is missing (and 2 more problems)."; got.Detail != want {
		t.Fatalf("detail = %q, want %q", got.Detail, want)
	}
}

package projectsfolder

import (
	"path"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func FuzzValidName(f *testing.F) {
	for _, name := range []string{"house", "plan-2", "", "..", "../house", "/house", `a\b`, "a\x00b", "a\nb"} {
		f.Add(name)
	}
	if !ValidName("house") {
		f.Fatal("no seed name is valid, so the fuzz check would pass without checking anything")
	}
	f.Fuzz(func(t *testing.T, name string) {
		if ValidName(name) {
			checkSafeRelativePath(t, name)
		}
	})
}

func FuzzValidPagePath(f *testing.F) {
	for _, page := range []string{
		"pages/plan.md", "pages/a..b.md", "pages/../plan.md", "/pages/plan.md",
		`pages/a\b.md`, "pages/a\x00.md", "pages/a\n.md", "pages//plan.md",
	} {
		f.Add(page)
	}
	if !ValidPagePath("pages/plan.md") {
		f.Fatal("no seed page path is valid, so the fuzz check would pass without checking anything")
	}
	f.Fuzz(func(t *testing.T, page string) {
		if ValidPagePath(page) {
			checkSafeRelativePath(t, page)
		}
	})
}

func checkSafeRelativePath(t *testing.T, value string) {
	t.Helper()
	if path.IsAbs(value) || slices.Contains(strings.Split(value, "/"), "..") ||
		strings.Contains(value, `\`) || strings.ContainsFunc(value, unicode.IsControl) || path.Clean(value) != value {
		t.Fatalf("accepted unsafe path %q", value)
	}
	const folder = "/projects"
	if joined := path.Join(folder, value); !strings.HasPrefix(joined, folder+"/") {
		t.Fatalf("accepted path %q resolves outside %s: %q", value, folder, joined)
	}
}

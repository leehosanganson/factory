package projectsfolder

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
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
		"pages/con.md", "pages/plan..md", "pages/..md", "pages/-rf.md", "pages/a/b.md", "pages/a.md ", "pages/id_a.md", "pages/A.Env.md",
		"pages/" + norm.NFD.String("Café.md"), "pages/a" + string(rune(0x202e)) + "b.md", "pages/a" + string(rune(0x200d)) + "b.md",
	} {
		f.Add(page)
	}
	for _, file := range humanNames {
		f.Add("pages/" + file)
	}
	if !ValidPagePath("pages/plan.md") || !ValidPagePath("pages/Opening hours.md") {
		f.Fatal("no seed page path is valid, so the fuzz check would pass without checking anything")
	}
	earlier := regexp.MustCompile(`^pages/[a-z0-9][a-z0-9._-]{0,79}\.md$`)
	f.Fuzz(func(t *testing.T, page string) {
		if !ValidPagePath(page) {
			if earlier.MatchString(page) && !strings.HasPrefix(page, "pages/id_") && !strings.Contains(page, ".env") && !strings.Contains(page, ".pem") && !strings.Contains(page, ".npmrc") {
				t.Fatalf("refused %q, which was a page name before", page)
			}
			if ValidNewPagePath(page) {
				t.Fatalf("a new page may be called %q, but could not be read", page)
			}
			return
		}
		checkSafeRelativePath(t, page)
		file, ok := strings.CutPrefix(page, "pages/")
		name := strings.TrimSuffix(file, ".md")
		if !ok || strings.Contains(file, "/") || name == file || name == "" || len(name) > 200 || utf8.RuneCountInString(name) > 120 {
			t.Fatalf("accepted %q", page)
		}
		if !norm.NFC.IsNormalString(page) || !utf8.ValidString(page) || strings.ContainsAny(file, `/\:*?"<>|`) || strings.HasPrefix(file, "-") || strings.HasPrefix(file, ".") {
			t.Fatalf("accepted %q", page)
		}
		// A link that Factory writes to the page leads back to it.
		if got := linkedFile("", strings.NewReplacer("(", "%28", ")", "%29").Replace(url.PathEscape(file))); got != file {
			t.Fatalf("a link to %q leads to %q", file, got)
		}
	})
}

func FuzzPictureName(f *testing.F) {
	for _, file := range []string{"plan.png", "Kitchen plan.JPEG", "../plan.png", "a/b.png", ".png", "plan.svg", "con.png", "a.png\x00", strings.Repeat("日", 66) + ".webp"} {
		f.Add(file, 1)
		f.Add(file, 12)
	}
	f.Fuzz(func(t *testing.T, file string, attempt int) {
		if !ValidPictureName(file) || attempt < 1 || attempt > 700 {
			return
		}
		checkSafeRelativePath(t, "pages/"+file)
		if ValidPagePath("pages/" + file) {
			t.Fatalf("%q is a page and a picture", file)
		}
		if name := pictureFileName(file, attempt); !ValidPictureName(name) || path.Ext(name) != strings.ToLower(path.Ext(file)) {
			t.Fatalf("attempt %d of %q makes the name %q", attempt, file, name)
		}
	})
}

func FuzzPageFileName(f *testing.F) {
	for _, title := range append([]string{"", "con", "id_card", "my.env", "...", "a/b", "a\x00b", strings.Repeat("日", 200), norm.NFD.String("Café")}, humanNames...) {
		f.Add(title, 1)
		f.Add(title, 12)
	}
	f.Fuzz(func(t *testing.T, title string, attempt int) {
		if attempt < 1 || attempt > 200 {
			return
		}
		if file := PageFileName(title, attempt); !ValidNewPagePath("pages/" + file) {
			t.Fatalf("the title %q makes the page name %q, which is refused", title, file)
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

package sandbox

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProofReferences(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	secret := "ghp_" + "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"
	for _, prefix := range []string{"", strings.Repeat("safe ", 120)} {
		report := "| A | ![first](evidence/file) | ![" + prefix + secret + "](evidence/file) |"
		got := ProofReport(t.Context(), root, "hand-in", report)
		if len(got) != 1 || got[0].Reason != UnsafeProof {
			t.Error("unchecked duplicate caption")
		}
	}
}

func TestProofMetadata(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	long := "a\tb " + strings.Repeat("界", 200)
	got := ProofReport(t.Context(), root, "hand-in", "| "+long+" | !["+long+"](evidence/a) |\n| Good | ![Good](evidence/b) |")
	if len(got) != 2 || got[1].Name != "b" {
		t.Fatal("lost other row")
	}
	for _, s := range []string{got[0].Requirement, got[0].Caption} {
		if !strings.HasPrefix(s, "a b 界") || len(s) > 512 || !utf8.ValidString(s) {
			t.Fatal("bad metadata")
		}
	}
}

func TestProofReport(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("hand-in/evidence/folder", 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name, data string) {
		if err := root.WriteFile("hand-in/evidence/"+name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	png := "\x89PNG\r\n\x1a\n"
	put("phone.html", png)
	put("unlisted", png)
	put("fake.png", "<svg/>")
	put("big", strings.Repeat("a", 4<<20+1))
	if err := root.Symlink("phone.html", "hand-in/evidence/link"); err != nil {
		t.Fatal(err)
	}
	if err := root.Link("hand-in/evidence/unlisted", "hand-in/evidence/hard"); err != nil {
		t.Fatal(err)
	}
	read := func(report string) int { return len(ProofReport(t.Context(), root, "hand-in", report)) }
	secret := "ghp_" + "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"
	for _, line := range []string{"| Choice | ![" + secret + "](evidence/phone.html) |", "| Choice | ![Phone](evidence/" + secret + ") |"} {
		files := ProofReport(t.Context(), root, "hand-in", line)
		if len(files) != 1 || files[0].Name != "Proof" || len(files[0].Data) > 0 {
			t.Fatal("unsafe metadata")
		}
	}
	if read("No picture: no screen") != 0 || read("![not a row](evidence/phone.html)") != 0 {
		t.Fatal("unnamed file")
	}
	row := func(name string) string { return "| Phone | Open | ![Choice](evidence/" + name + ") | test |\n" }
	report := row("phone.html") + row("phone.html")
	for _, name := range []string{"link", "hard", "folder", "../phone.html", "missing", "fake.png", "big", strings.Repeat("a", 300)} {
		report += row(name)
	}
	files := ProofReport(t.Context(), root, "hand-in", report)
	if len(files) != 9 || files[0].MediaType != "image/png" || files[0].Caption != "Choice" || files[0].Requirement != "Phone" {
		t.Fatalf("%+v", files)
	}
	for _, f := range files[1:] {
		if f.Reason == "" || len(f.Data) > 0 {
			t.Fatal(f.Name)
		}
	}
	report = ""
	for i := range 13 {
		name := fmt.Sprint(i)
		put(name, png)
		report += row(name)
	}
	if got := ProofReport(t.Context(), root, "hand-in", report); len(got) != 13 || got[12].Reason == "" {
		t.Fatal("file count")
	}
	for i := range 5 {
		put(fmt.Sprint(i), png+strings.Repeat("a", (4<<20)-len(png)))
	}
	if got := ProofReport(t.Context(), root, "hand-in", report); got[3].Reason != "" || got[4].Reason == "" {
		t.Fatal("total size")
	}
}

func TestWithheldProofKeepsAReason(t *testing.T) {
	report := "| Need | Proof |\n|---|---|\n| Open | ![x](evidence/phone.png) |\n\nEnd"
	got := PublicationProof(report, true)
	if strings.Contains(got, "evidence/") || !strings.Contains(got, "Proof withheld") || !strings.Contains(got, "\nNo picture: the proof was withheld") {
		t.Fatal(got)
	}
}

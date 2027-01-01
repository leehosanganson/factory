package projectsfolder

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wordDocumentOf wraps body in a Word document's main part.
func wordDocumentOf(body string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"><w:body>` + body + `</w:body></w:document>`
}

// docxOf builds a .docx in memory holding the given parts, as Word writes them: a zip archive.
func docxOf(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for name, content := range parts {
		w, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// budgetDocx is a Word file with two paragraphs, a tab and a line break, and a two-row table.
func budgetDocx(t *testing.T) []byte {
	t.Helper()
	body := `<w:p><w:r><w:t>Budget 2026</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t xml:space="preserve">Rent:</w:t><w:tab/><w:t>1200</w:t><w:br/><w:t>Food &amp; drink</w:t></w:r></w:p>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Item</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Cost</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>Bus</w:t></w:r></w:p><w:p><w:r><w:t>pass</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>80</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
		`<w:p><w:r><w:delText>removed</w:delText><w:t>Total</w:t></w:r></w:p>` +
		`<w:p><mc:AlternateContent><mc:Choice><w:r><w:t>Box</w:t></w:r></mc:Choice><mc:Fallback><w:r><w:t>Box</w:t></w:r></mc:Fallback></mc:AlternateContent></w:p>`
	return docxOf(t, map[string]string{"[Content_Types].xml": "<Types/>", "word/document.xml": wordDocumentOf(body)})
}

const budgetText = "Budget 2026\nRent:\t1200\nFood & drink\nItem | Cost\nBus pass | 80\nTotal\nBox\n"

func TestWordSourceTextKeepsParagraphsBreaksAndTables(t *testing.T) {
	data := budgetDocx(t)
	text, err := wordSourceText(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if text != budgetText {
		t.Fatalf("text = %q, want %q", text, budgetText)
	}
}

// oversizedDocx is a Word file whose main part is larger than Factory reads, though it packs small.
func oversizedDocx(t *testing.T, xmlBytes int) []byte {
	t.Helper()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	w, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	head := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>`
	tail := `</w:t></w:r></w:p></w:body></w:document>`
	io.WriteString(w, head)
	chunk := bytes.Repeat([]byte("a"), 1<<20)
	for written := len(head) + len(tail); written < xmlBytes; written += len(chunk) {
		w.Write(chunk[:min(len(chunk), xmlBytes-written)])
	}
	io.WriteString(w, tail)
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// lyingDocx is a Word file whose main part says it unpacks to 100 bytes but unpacks to over the cap.
func lyingDocx(t *testing.T) []byte {
	t.Helper()
	content := []byte(wordDocumentOf(`<w:p><w:r><w:t>` + strings.Repeat("a", maxWordXMLBytes+1) + `</w:t></w:r></w:p>`))
	var packed bytes.Buffer
	deflate, err := flate.NewWriter(&packed, flate.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	deflate.Write(content)
	deflate.Close()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	w, err := archive.CreateRaw(&zip.FileHeader{Name: "word/document.xml", Method: zip.Deflate, CRC32: crc32.ChecksumIEEE(content), CompressedSize64: uint64(packed.Len()), UncompressedSize64: 100})
	if err != nil {
		t.Fatal(err)
	}
	w.Write(packed.Bytes())
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestWordSourceTextRefusesFilesItCannotUseSafely(t *testing.T) {
	encrypted := func() []byte {
		var out bytes.Buffer
		archive := zip.NewWriter(&out)
		w, _ := archive.CreateHeader(&zip.FileHeader{Name: "word/document.xml", Method: zip.Store, Flags: 0x1})
		io.WriteString(w, wordDocumentOf(""))
		archive.Close()
		return out.Bytes()
	}()
	cases := map[string]struct {
		data []byte
		want error
	}{
		"not a zip":           {[]byte("plain text named .docx"), ErrSourceWordUnreadable},
		"no document part":    {docxOf(t, map[string]string{"word/styles.xml": "<w:styles/>"}), ErrSourceWordUnreadable},
		"broken xml":          {docxOf(t, map[string]string{"word/document.xml": "<w:document><w:body><w:p>"}), ErrSourceWordUnreadable},
		"password protected":  {append([]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, make([]byte, 600)...), ErrSourceWordLocked},
		"encrypted entry":     {encrypted, ErrSourceWordLocked},
		"part over the cap":   {oversizedDocx(t, maxWordXMLBytes+1), ErrSourceWordTooLarge},
		"text over the cap":   {oversizedDocx(t, MaxSourceBytes+(1<<20)), ErrSourceWordTooLarge},
		"nested too deep":     {docxOf(t, map[string]string{"word/document.xml": strings.Repeat("<a>", maxWordXMLDepth+1) + strings.Repeat("</a>", maxWordXMLDepth+1)}), ErrSourceWordUnreadable},
		"entity in a doctype": {docxOf(t, map[string]string{"word/document.xml": `<!DOCTYPE w:document [<!ENTITY boom "boom">]>` + wordDocumentOf(`<w:p><w:r><w:t>&boom;</w:t></w:r></w:p>`)}), ErrSourceWordUnreadable},
		"size that lies":      {lyingDocx(t), ErrSourceWordUnreadable},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := wordSourceText(bytes.NewReader(tc.data), int64(len(tc.data))); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestListSourcesListsAWordFileAndSkipsOnesItCannotRead(t *testing.T) {
	folder, name, _ := sourcesFixture(t, map[string]string{
		"Budget.docx":  string(budgetDocx(t)),
		"renamed.docx": "just text",
		"empty.docx":   string(docxOf(t, map[string]string{"word/styles.xml": "<w:styles/>"})),
		"locked.docx":  string(append([]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, make([]byte, 600)...)),
	})
	list, err := folder.ListSources(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Sources) != 1 || list.Sources[0].File != "Budget.docx" {
		t.Fatalf("sources = %+v, want Budget.docx alone", list.Sources)
	}
	problems := map[string]string{}
	for _, skipped := range list.Skipped {
		problems[skipped.File] = skipped.Problem
	}
	want := map[string]string{"renamed.docx": problemSourceType, "empty.docx": ErrSourceWordUnreadable.Error(), "locked.docx": ErrSourceWordLocked.Error()}
	for file, problem := range want {
		if problems[file] != problem {
			t.Errorf("skipped %s = %q, want %q", file, problems[file], problem)
		}
	}
}

func TestPrepareSourcesGivesTheAgentTheTextOfAWordFile(t *testing.T) {
	folder, name, _ := sourcesFixture(t, map[string]string{"Budget.docx": string(budgetDocx(t)), "notes.txt": "hi"})
	dest := t.TempDir()
	if err := folder.PrepareSources(context.Background(), name, dest, []string{"Budget.docx", "notes.txt"}); err != nil {
		t.Fatal(err)
	}
	if got := SourceCopyName("Budget.docx"); got != "Budget.docx.text" || ValidSourceName(got) {
		t.Fatalf("copy name = %q, want a name no source can have", got)
	}
	entries, err := os.ReadDir(filepath.Join(dest, SourcesWorkDirName))
	if err != nil || len(entries) != 2 || entries[0].Name() != "Budget.docx.text" || entries[1].Name() != "notes.txt" {
		t.Fatalf("copied = %v, %v", entries, err)
	}
	data, err := os.ReadFile(filepath.Join(dest, SourcesWorkDirName, "Budget.docx.text"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "Text taken from Budget.docx. Cite it as Budget.docx.\n\n" + budgetText; string(data) != want {
		t.Fatalf("copy = %q, want %q", data, want)
	}
}

func TestPrepareSourcesRefusesAWordFileItCannotRead(t *testing.T) {
	folder, name, _ := sourcesFixture(t, map[string]string{"notes.txt": "hi", "broken.docx": string(docxOf(t, map[string]string{"word/document.xml": "<w:document>"}))})
	dest := t.TempDir()
	if err := folder.PrepareSources(context.Background(), name, dest, []string{"notes.txt", "broken.docx"}); !errors.Is(err, ErrSourceWordUnreadable) {
		t.Fatalf("err = %v, want ErrSourceWordUnreadable", err)
	}
	if _, err := os.Stat(filepath.Join(dest, SourcesWorkDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused Word file left copies behind")
	}
}

func TestAddSourceAcceptsAWordFileAndRefusesOneItCannotRead(t *testing.T) {
	folder, name, dir := sourcesFixture(t, nil)
	data := budgetDocx(t)
	if source, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadOne, File: "Budget.docx", Data: data, Done: true}); err != nil || source.File != "Budget.docx" {
		t.Fatalf("add = %+v, %v", source, err)
	}
	cases := []struct {
		file    string
		content []byte
		want    error
	}{
		{"renamed.docx", []byte("just text"), ErrSourceKindMismatch},
		{"locked.docx", append([]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, make([]byte, 600)...), ErrSourceWordLocked},
		{"broken.docx", docxOf(t, map[string]string{"word/document.xml": "<w:document>"}), ErrSourceWordUnreadable},
	}
	for _, tc := range cases {
		if _, err := folder.AddSource(context.Background(), name, SourceChunk{Upload: uploadTwo, File: tc.file, Data: tc.content, Done: true}); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.file, err, tc.want)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "Budget.docx" {
		t.Fatalf("sources folder = %v, %v; want only Budget.docx", entries, err)
	}
	if SourceNameProblem("Budget.DOCX") != "" {
		t.Fatalf("Budget.DOCX refused: %q", SourceNameProblem("Budget.DOCX"))
	}
}

func TestSourceCopy(t *testing.T) {
	word := budgetDocx(t)
	for _, test := range []struct {
		name, file string
		data       []byte
		err        error
	}{
		{"text", "a.txt", []byte("words"), nil},
		{"empty", "a.txt", nil, nil},
		{"Word", "Budget.docx", word, nil},
		{"broken Word", "a.docx", []byte("PK\x03\x04broken"), ErrSourceWordUnreadable},
		{"not what its name says", "a.pdf", []byte("words"), ErrSourceUnsupported},
		{"bad name", "../a.txt", []byte("words"), ErrBadSourceName},
		{"too large", "a.txt", make([]byte, MaxSourceBytes+1), ErrSourceTooLarge},
	} {
		got, err := SourceCopy(test.file, test.data)
		if err != test.err {
			t.Errorf("%s: %v, want %v", test.name, err, test.err)
		} else if err == nil && test.file == "Budget.docx" {
			if !strings.HasPrefix(string(got), wordCopyHeader(test.file)) || bytes.Contains(got, []byte("PK")) {
				t.Errorf("%s: %.80q", test.name, got)
			}
		} else if err == nil && !bytes.Equal(got, test.data) {
			t.Errorf("%s: %.80q", test.name, got)
		}
	}
}

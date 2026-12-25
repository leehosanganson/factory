package restapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// docxParts opens a Word file and returns each part's content by name.
func docxParts(t *testing.T, document []byte) map[string]string {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(document), int64(len(document)))
	if err != nil {
		t.Fatalf("the Word file is not a zip: %v", err)
	}
	parts := map[string]string{}
	for _, file := range reader.File {
		entry, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(entry)
		entry.Close()
		if err != nil {
			t.Fatal(err)
		}
		parts[file.Name] = string(data)
	}
	return parts
}

// docxParagraphText is one paragraph of document.xml: its style, list level and number, and its text.
type docxParagraphText struct {
	style, text  string
	numID, level string
	inTable      bool
}

// readDocx checks that every XML part is well formed and returns the document's paragraphs.
func readDocx(t *testing.T, document []byte) (map[string]string, []docxParagraphText) {
	t.Helper()
	parts := docxParts(t, document)
	for name, content := range parts {
		if strings.HasPrefix(name, "word/media/") {
			continue
		}
		decoder := xml.NewDecoder(strings.NewReader(content))
		for {
			if _, err := decoder.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s is not well-formed XML: %v", name, err)
			}
		}
	}
	decoder := xml.NewDecoder(strings.NewReader(parts["word/document.xml"]))
	var paragraphs []docxParagraphText
	var current *docxParagraphText
	tables := 0
	inText := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			attr := func(name string) string {
				for _, a := range token.Attr {
					if a.Name.Local == name {
						return a.Value
					}
				}
				return ""
			}
			switch token.Name.Local {
			case "tbl":
				tables++
			case "p":
				paragraphs = append(paragraphs, docxParagraphText{inTable: tables > 0})
				current = &paragraphs[len(paragraphs)-1]
			case "pStyle":
				current.style = attr("val")
			case "ilvl":
				current.level = attr("val")
			case "numId":
				current.numID = attr("val")
			case "t":
				inText = true
			case "tab":
				current.text += "\t"
			}
		case xml.EndElement:
			switch token.Name.Local {
			case "tbl":
				tables--
			case "t":
				inText = false
			}
		case xml.CharData:
			if inText {
				current.text += string(token)
			}
		}
	}
	return parts, paragraphs
}

func findParagraph(paragraphs []docxParagraphText, text string) (docxParagraphText, bool) {
	for _, paragraph := range paragraphs {
		if paragraph.text == text {
			return paragraph, true
		}
	}
	return docxParagraphText{}, false
}

const docxSamplePage = "# Renovation plan\n\n" +
	"The kitchen needs **new cabinets** and *paint*.\n" +
	"This line joins the one above.\n\n" +
	"## Costs\n\n" +
	"| Item | Contractor | Cost |\n| --- | :---: | ---: |\n| Cabinets | Lee & Sons <Joinery> | $8,400 |\n| Paint | \"Best\" Painters | $900 |\n\n" +
	"### Tasks\n\n" +
	"- [ ] Call the builder\n- [x] Pick tiles\n- Buy `screws`\n  - Small ones\n\n" +
	"1. Remove old units\n2. Fit new units\n\n" +
	"5. Start at five\n\n" +
	"#### Notes\n\n" +
	"See [the quote](https://example.com/quote?a=1&b=2) for details.\n\n" +
	"> Ask about the 'warranty' & <terms>.\n\n" +
	"```\nfunc main() {\n\tfmt.Println(\"<hi>\")\n}\n```\n\n" +
	"~~struck~~ <div>raw html</div> ![photo](x.png) my_file_name **unclosed\n"

func TestNotebookPageDocxHoldsTheFormattedPage(t *testing.T) {
	document, err := notebookPageDocx("Renovation plan", docxSamplePage, nil)
	if err != nil {
		t.Fatal(err)
	}
	parts, paragraphs := readDocx(t, document)
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/_rels/document.xml.rels", "word/styles.xml", "word/numbering.xml", "docProps/core.xml"} {
		if _, ok := parts[name]; !ok {
			t.Fatalf("the Word file has no %s; parts: %v", name, len(parts))
		}
	}
	types := parts["[Content_Types].xml"]
	for _, want := range []string{
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>`,
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`,
	} {
		if !strings.Contains(types, want) {
			t.Fatalf("[Content_Types].xml lacks %s:\n%s", want, types)
		}
	}
	for name, content := range parts {
		if strings.Contains(content, `TargetMode="External"`) || strings.Contains(strings.ToLower(content), "vba") || strings.Contains(content, "<w:instrText") || strings.Contains(content, "<w:fldSimple") {
			t.Fatalf("%s refers to something outside the file or holds code: %s", name, content)
		}
	}

	titles := 0
	for _, paragraph := range paragraphs {
		if paragraph.text == "Renovation plan" {
			titles++
			if paragraph.style != "Title" {
				t.Fatalf("the title has style %q", paragraph.style)
			}
		}
	}
	if titles != 1 {
		t.Fatalf("the title shows %d times, want once", titles)
	}
	wantStyles := map[string]string{
		"Costs": "Heading2",
		"Tasks": "Heading3",
		"Notes": "Heading3",
		"The kitchen needs new cabinets and paint. This line joins the one above.": "",
		"☐ Call the builder": "ListParagraph",
		"☑ Pick tiles":       "ListParagraph",
		"See the quote (https://example.com/quote?a=1&b=2) for details.": "",
		"Ask about the 'warranty' & <terms>.":                            "Quote",
		"\tfmt.Println(\"<hi>\")":                                        "Code",
		"Item":                                                           "TableText",
		"Lee & Sons <Joinery>":                                           "TableText",
		"\"Best\" Painters":                                              "TableText",
		"$8,400":                                                         "TableText",
		"~~struck~~ <div>raw html</div> photo my_file_name **unclosed": "",
	}
	for text, style := range wantStyles {
		paragraph, ok := findParagraph(paragraphs, text)
		if !ok {
			t.Fatalf("no paragraph reads %q; paragraphs: %+v", text, paragraphs)
		}
		if paragraph.style != style {
			t.Fatalf("%q has style %q, want %q", text, paragraph.style, style)
		}
		if strings.HasPrefix(paragraph.style, "Table") != paragraph.inTable {
			t.Fatalf("%q in a table = %v", text, paragraph.inTable)
		}
	}
	bullet, _ := findParagraph(paragraphs, "Buy screws")
	nested, _ := findParagraph(paragraphs, "Small ones")
	if bullet.numID != "1" || bullet.level != "0" || nested.numID != "1" || nested.level != "1" {
		t.Fatalf("bullet items = %+v and %+v, want bullets at levels 0 and 1", bullet, nested)
	}
	first, _ := findParagraph(paragraphs, "Remove old units")
	second, _ := findParagraph(paragraphs, "Fit new units")
	five, _ := findParagraph(paragraphs, "Start at five")
	if first.numID == "" || first.numID == "1" || second.numID != first.numID || five.numID == first.numID {
		t.Fatalf("numbered items = %+v %+v %+v, want one numbered list and a second list of its own", first, second, five)
	}
	if !strings.Contains(parts["word/numbering.xml"], fmt.Sprintf(`<w:num w:numId="%s"><w:abstractNumId w:val="2"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="5"/>`, five.numID)) {
		t.Fatalf("the second numbered list does not start at 5:\n%s", parts["word/numbering.xml"])
	}

	body := parts["word/document.xml"]
	for _, want := range []string{"Lee &amp; Sons &lt;Joinery&gt;", "&#34;Best&#34; Painters", "&#39;warranty&#39; &amp; &lt;terms&gt;", `<w:rStyle w:val="InlineCode"/>`, "<w:b/>", "<w:i/>", `<w:jc w:val="right"/>`, `<w:jc w:val="center"/>`, "<w:tblHeader/>"} {
		if !strings.Contains(body, want) {
			t.Fatalf("document.xml lacks %s", want)
		}
	}
	if strings.Contains(body, "<Joinery>") || strings.Contains(body, "<terms>") || strings.Contains(body, "<div>") {
		t.Fatal("page text reached document.xml as markup")
	}
	if !strings.Contains(parts["docProps/core.xml"], "<dc:title>Renovation plan</dc:title>") {
		t.Fatalf("core.xml = %s", parts["docProps/core.xml"])
	}

	// No word of the page is left out: every run of letters and numbers in the page is in the document's text. A
	// list's numbers are Word's own numbering, so they are not page text. A picture that is not there shows only its words.
	var all strings.Builder
	for _, paragraph := range paragraphs {
		all.WriteString(paragraph.text + "\n")
	}
	text := regexp.MustCompile(`(?m)^\s*\d+[.)]\s`).ReplaceAllString(strings.ReplaceAll(docxSamplePage, "(x.png)", ""), "")
	for _, word := range regexp.MustCompile(`[A-Za-z0-9]+`).FindAllString(text, -1) {
		if !strings.Contains(all.String(), word) {
			t.Fatalf("the word %q is missing from the document", word)
		}
	}
}

func TestNotebookPageDocxAddsTheTitleWhenThePageHasNone(t *testing.T) {
	document, err := notebookPageDocx("Diary", "Just text & more.\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, paragraphs := readDocx(t, document)
	if len(paragraphs) != 2 || paragraphs[0].style != "Title" || paragraphs[0].text != "Diary" || paragraphs[1].text != "Just text & more." {
		t.Fatalf("paragraphs = %+v", paragraphs)
	}
}

// A page's head, which says its type, is not part of its text.
func TestNotebookPageDocxLeavesOutThePagesHead(t *testing.T) {
	document, err := notebookPageDocx("Paint", "---\ntype: decision\n---\n# Paint\n\nBlue it is.\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	parts, paragraphs := readDocx(t, document)
	if len(paragraphs) != 2 || paragraphs[0].text != "Paint" || paragraphs[1].text != "Blue it is." || strings.Contains(parts["word/document.xml"], "decision") {
		t.Fatalf("paragraphs = %+v", paragraphs)
	}
}

// Characters XML can't hold become U+FFFD instead of breaking the file or going missing.
func TestNotebookPageDocxKeepsCharactersXMLCannotHold(t *testing.T) {
	document, err := notebookPageDocx("Odd", "a\x01b\x0bc \uFFFE end\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, paragraphs := readDocx(t, document)
	if got := paragraphs[len(paragraphs)-1].text; got != "a\uFFFDb\uFFFDc \uFFFD end" {
		t.Fatalf("text = %q", got)
	}
}

func TestNotebookPageDocxStaysWithinLimitsOnHostilePages(t *testing.T) {
	var table strings.Builder
	table.WriteString("|" + strings.Repeat(" h |", docxMaxTableColumns) + "\n|" + strings.Repeat(" --- |", docxMaxTableColumns) + "\n")
	for row := range 1000 {
		table.WriteString("|")
		for column := range docxMaxTableColumns {
			fmt.Fprintf(&table, " r%dc%d |", row, column)
		}
		table.WriteString("\n")
	}
	var nested strings.Builder
	for depth := range 2000 {
		fmt.Fprintf(&nested, "%s- level %d\n", strings.Repeat(" ", depth*2), depth)
	}
	var numbered strings.Builder
	for depth := range 2000 {
		fmt.Fprintf(&numbered, "%s1. step %d\n", strings.Repeat(" ", depth), depth)
	}
	cases := []struct {
		name, page string
		check      func(t *testing.T, parts map[string]string, paragraphs []docxParagraphText)
	}{
		{"a very long line", strings.Repeat("word & <word> ", 18000), func(t *testing.T, _ map[string]string, paragraphs []docxParagraphText) {
			if got := len(paragraphs[len(paragraphs)-1].text); got != len(strings.TrimSpace(strings.Repeat("word & <word> ", 18000))) {
				t.Fatalf("the long line has %d bytes of text", got)
			}
		}},
		{"a 1,000-row table", table.String(), func(t *testing.T, parts map[string]string, paragraphs []docxParagraphText) {
			if rows := strings.Count(parts["word/document.xml"], "<w:tr>"); rows != 1001 {
				t.Fatalf("the table has %d rows, want 1001", rows)
			}
			if _, ok := findParagraph(paragraphs, "r999c19"); !ok {
				t.Fatal("the last cell is missing")
			}
		}},
		{"deeply nested bullets", nested.String(), func(t *testing.T, _ map[string]string, paragraphs []docxParagraphText) {
			last, ok := findParagraph(paragraphs, "level 1999")
			if !ok || last.level != "8" {
				t.Fatalf("the deepest item = %+v, want level 8", last)
			}
		}},
		{"deeply nested numbers", numbered.String(), func(t *testing.T, parts map[string]string, paragraphs []docxParagraphText) {
			last, ok := findParagraph(paragraphs, "step 1999")
			if !ok || last.level != "8" {
				t.Fatalf("the deepest item = %+v, want level 8", last)
			}
		}},
		{"deeply nested quotes", strings.Repeat(">", 5000) + " deep\n", func(t *testing.T, _ map[string]string, paragraphs []docxParagraphText) {
			if _, ok := findParagraph(paragraphs, strings.Repeat(">", 5000-docxMaxQuoteDepth)+" deep"); !ok {
				t.Fatalf("the deep quote's text is missing: %+v", paragraphs)
			}
		}},
		{"many unclosed markers", strings.Repeat("**[`_*", 40000), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			started := time.Now()
			document, err := notebookPageDocx("Hostile", tc.page, nil)
			if err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(started); elapsed > 5*time.Second {
				t.Fatalf("making the file took %v", elapsed)
			}
			parts, paragraphs := readDocx(t, document)
			if size := len(parts["word/document.xml"]) + len(parts["word/numbering.xml"]); size > maxDocxXMLBytes+len(docxNumberingStart)+len(docxDocumentStart)+len(docxDocumentEnd)+64 {
				t.Fatalf("the document is %d bytes", size)
			}
			for _, level := range regexp.MustCompile(`<w:ilvl w:val="(\d+)"/>`).FindAllStringSubmatch(parts["word/document.xml"], -1) {
				if level[1] > "8" || len(level[1]) > 1 {
					t.Fatalf("a list level is %s", level[1])
				}
			}
			if tc.check != nil {
				tc.check(t, parts, paragraphs)
			}
		})
	}
}

// A page that would make too large a file is refused instead of being cut short.
func TestNotebookPageDocxRefusesAPageThatGrowsTooLarge(t *testing.T) {
	page := "|" + strings.Repeat(" h |", docxMaxTableColumns) + "\n|" + strings.Repeat(" --- |", docxMaxTableColumns) + "\n" + strings.Repeat("|\n", 120000)
	if len(page) > 256<<10 {
		t.Fatalf("the test page is %d bytes, over the page limit", len(page))
	}
	if _, err := notebookPageDocx("Huge", page, nil); !errors.Is(err, errDocxTooLarge) {
		t.Fatalf("err = %v, want errDocxTooLarge", err)
	}
}

func TestDocxLinkReadsAddressesOfHumanPageNames(t *testing.T) {
	long := strings.Repeat("%E6%97%A5", 66) + ".md"
	for text, want := range map[string]string{
		"[Hours](Opening%20hours.md) x": "Opening%20hours.md", "[Hours](<Opening hours.md>) x": "Opening hours.md", "[P](<Plan (2027).md>)": "Plan (2027).md",
		"[P](Plan-(2027).md)": "Plan-(2027).md", "[D](" + long + ")": long, "[H](Opening hours.md)": "", "[H](<>)": "<>", "[H](<a.md)": "<a.md", "[H](<a": "",
	} {
		_, address, next, ok := docxLink(text, 0)
		if address != want || ok != (want != "") || ok && text[next-1] != ')' {
			t.Errorf("docxLink(%q) = %q, %d, %t; want %q", text, address, next, ok, want)
		}
	}
}

func TestDocxDispositionNamesTheFileSafely(t *testing.T) {
	cases := []struct{ title, file, want string }{
		{"Renovation plan", "plan.md", `attachment; filename="Renovation plan.docx"; filename*=UTF-8''Renovation%20plan.docx`},
		{"Küche \"new\" / bath", "kitchen.md", `attachment; filename="K-che -new- - bath.docx"; filename*=UTF-8''K%C3%BCche%20-new-%20-%20bath.docx`},
		{"日記", "diary.md", `attachment; filename="diary.docx"; filename*=UTF-8''%E6%97%A5%E8%A8%98.docx`},
		{"日本語", "日本語.md", `attachment; filename="page.docx"; filename*=UTF-8''%E6%97%A5%E6%9C%AC%E8%AA%9E.docx`},
		{"100% [draft] #1", "100% [draft] #1.md", `attachment; filename="100- -draft- -1.docx"; filename*=UTF-8''100%25%20%5Bdraft%5D%20%231.docx`},
		{"", "notes.md", `attachment; filename="notes.docx"; filename*=UTF-8''notes.docx`},
		{"..", "notes.md", `attachment; filename="notes.docx"; filename*=UTF-8''notes.docx`},
	}
	for _, tc := range cases {
		if got := docxDisposition(tc.title, tc.file); got != tc.want {
			t.Errorf("docxDisposition(%q) = %s, want %s", tc.title, got, tc.want)
		}
	}
}

// answerPageDocx sends a Word download request, lets the Worker answer its read call with result, and returns the
// browser's response.
func answerPageDocx(t *testing.T, handler *Handler, result notebookResultDTO) *httptest.ResponseRecorder {
	t.Helper()
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/house/download/plan.docx", "")
	}()
	call := awaitNotebookCall(t, handler)
	var args map[string]string
	if err := json.Unmarshal(call.Args, &args); err != nil || call.Kind != "read_page" || call.Notebook != "house" || args["path"] != "pages/plan.md" {
		t.Fatalf("delivered call = %+v, want a read of pages/plan.md in house", call)
	}
	result.ID = call.ID
	notebookWorkerSync(handler, result)
	return <-answered
}

func TestNotebookPageDocxDownloadSendsTheSavedPage(t *testing.T) {
	clock := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	data, _ := json.Marshal(map[string]any{"page": map[string]string{"file": "plan.md", "title": "Renovation plan"}, "content": docxSamplePage})
	response := answerPageDocx(t, handler, notebookResultDTO{OK: true, Message: "Read.", Data: data})
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	headers := map[string]string{
		"Content-Type":           "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"Content-Disposition":    `attachment; filename="Renovation plan.docx"; filename*=UTF-8''Renovation%20plan.docx`,
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	}
	for name, want := range headers {
		if got := response.Header().Get(name); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	_, paragraphs := readDocx(t, response.Body.Bytes())
	if _, ok := findParagraph(paragraphs, "Lee & Sons <Joinery>"); !ok {
		t.Fatalf("the download does not hold the page: %+v", paragraphs)
	}
}

func TestNotebookPageDocxDownloadRefusals(t *testing.T) {
	clock := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	huge := "|" + strings.Repeat(" h |", docxMaxTableColumns) + "\n|" + strings.Repeat(" --- |", docxMaxTableColumns) + "\n" + strings.Repeat("|\n", 120000)
	hugeData, _ := json.Marshal(map[string]any{"page": map[string]string{"file": "plan.md", "title": "Plan"}, "content": huge})
	cases := []struct {
		name   string
		result notebookResultDTO
		status int
		code   string
	}{
		{"missing page", notebookResultDTO{OK: false, Code: "not_found", Message: "This page no longer exists. Reload the notebook."}, http.StatusNotFound, "not_found"},
		{"page over the read limit", notebookResultDTO{OK: false, Code: "page_too_large", Message: "This page is too large to open."}, http.StatusRequestEntityTooLarge, "page_too_large"},
		{"page that makes too large a file", notebookResultDTO{OK: true, Data: hugeData}, http.StatusRequestEntityTooLarge, "page_too_large"},
		{"another page from the Worker", notebookResultDTO{OK: true, Data: json.RawMessage(`{"page":{"file":"other.md","title":"Other"},"content":"x"}`)}, http.StatusInternalServerError, "notebook_failed"},
		{"an answer that is not a page", notebookResultDTO{OK: true, Data: json.RawMessage(`[]`)}, http.StatusInternalServerError, "notebook_failed"},
	}
	for _, tc := range cases {
		response := answerPageDocx(t, handler, tc.result)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.code) {
			t.Fatalf("%s: status=%d body=%s, want %d %s", tc.name, response.Code, response.Body.String(), tc.status, tc.code)
		}
		if strings.Contains(response.Header().Get("Content-Type"), "word") || response.Header().Get("Content-Disposition") != "" {
			t.Fatalf("%s: a Word file was sent with the error", tc.name)
		}
	}
}

func TestNotebookPageDocxRejectsBadRoutesBeforeAnyCall(t *testing.T) {
	clock := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	cases := []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/v1/folder/notebooks/Bad_Name/download/plan.docx", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/house/download/.docx", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/house/download/plan.md", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/house/download/plan.docx/extra", http.StatusNotFound},
		{http.MethodGet, "/v1/folder/notebooks/house/download/-plan.docx", http.StatusBadRequest},
		{http.MethodGet, "/v1/folder/notebooks/house/download/id_rsa.docx", http.StatusBadRequest},
		{http.MethodGet, "/v1/folder/notebooks/house/download/plan.docx?x=1", http.StatusBadRequest},
		{http.MethodPost, "/v1/folder/notebooks/house/download/plan.docx", http.StatusNotFound},
		{http.MethodPut, "/v1/folder/notebooks/house/download/plan.docx", http.StatusNotFound},
	}
	for _, tc := range cases {
		response := operatorRequest(handler, tc.method, tc.path, "")
		if response.Code != tc.status {
			t.Fatalf("%s %s: status=%d body=%s, want %d", tc.method, tc.path, response.Code, response.Body.String(), tc.status)
		}
	}
	if pending := len(handler.notebooks.ops); pending != 0 {
		t.Fatalf("refused requests queued %d calls", pending)
	}
}

// The Word download has the same access rules as the notebook's zip: a dashboard session is required.
func TestNotebookPageDocxHasTheZipsAccessRules(t *testing.T) {
	clock := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)

	for _, path := range []string{"/v1/folder/notebooks/house/download", "/v1/folder/notebooks/house/download/plan.docx"} {

		anonymous := httptest.NewRecorder()
		handler.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, path, nil))
		if anonymous.Code != http.StatusUnauthorized {
			t.Errorf("signed-out GET %s = %d, want 401", path, anonymous.Code)
		}
	}
	if pending := len(handler.notebooks.ops); pending != 0 {
		t.Fatalf("refused requests queued %d calls", pending)
	}
}

func TestDocxDispositionBoundsALongTitle(t *testing.T) {
	got := docxDisposition(strings.Repeat("é", 200_000)+" plan", "plan.md")
	if len(got) > 1200 {
		t.Fatalf("Content-Disposition is %d bytes, want at most 1200", len(got))
	}
	want := "filename*=UTF-8''" + strings.Repeat("%C3%A9", docxMaxNameRunes) + ".docx"
	if !strings.HasSuffix(got, want) {
		t.Fatalf("Content-Disposition = %.120s…, want the first %d characters of the title", got, docxMaxNameRunes)
	}
	if got := docxDisposition(strings.Repeat("a", 5000), "plan.md"); !strings.Contains(got, `filename="`+strings.Repeat("a", docxMaxNameRunes)+`.docx"`) {
		t.Fatalf("plain name not bounded: %.200s", got)
	}
}

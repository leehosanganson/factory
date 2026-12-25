package restapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// A page's Word download turns the saved Markdown into a small .docx built from its text and its pictures: no links to
// other files, fields or macros. It reads the same subset the page view renders: headings, paragraphs, bullet and numbered
// lists, task lines, block quotes, fenced code, pipe tables, strong, emphasis, inline code and links. Syntax it does not
// know stays as plain text, so no text is left out.
const (
	docxContentType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	// maxDocxXMLBytes bounds the document and numbering parts Factory writes for one page. A page is at most 256 KB, and
	// ordinary text grows a few times when it becomes XML; a page that would pass this is refused, not cut short.
	maxDocxXMLBytes = 16 << 20
	// docxMaxListLevel is the deepest list level Word shows (levels 0 to 8). A deeper item stays at level 8.
	docxMaxListLevel = 8
	// docxMaxTableColumns and docxMaxQuoteDepth match the page view: a wider table and a deeper quote stay text.
	docxMaxTableColumns = 20
	docxMaxQuoteDepth   = 8
	// docxMaxInlineSpan bounds how far an inline marker such as ** looks for its closing marker, as the page view does.
	docxMaxInlineSpan = 300
	docxMaxLinkLabel  = 200
	// docxMaxLinkAddress fits the encoded name of any page, such as Opening%20hours.md.
	docxMaxLinkAddress = 700
	// docxIndentStep is one quote or task level of indent, in twentieths of a point.
	docxIndentStep = 360
)

var errDocxTooLarge = errors.New("This page is too large to download as a Word file. Download it as Markdown (.md) instead.")

// docxModified is fixed, so the same page always gives the same file.
var docxModified = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// downloadPageDocx sends one saved page as a Word file. The Worker reads the page as it does for the page view, so the
// file holds the saved text, never a draft.
func (h *Handler) downloadPageDocx(w http.ResponseWriter, r *http.Request, name, file string) {
	data, err := h.pages.Read(r.Context(), name, "pages/"+file)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	var read struct {
		Page struct {
			File  string `json:"file"`
			Title string `json:"title"`
		} `json:"page"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(data, &read); err != nil || read.Page.File != file || len(read.Content) > projectsfolder.MaxPageBytes {
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
		return
	}
	document, err := notebookPageDocx(read.Page.Title, read.Content, func(files []string) map[string][]byte {
		return h.docxPictureData(r.Context(), name, files)
	})
	if errors.Is(err, errDocxTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "page_too_large", errDocxTooLarge.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
		return
	}
	w.Header().Set("Content-Type", docxContentType)
	w.Header().Set("Content-Disposition", docxDisposition(read.Page.Title, file))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	allowSlowReader(w)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(document)
}

// docxMaxNameRunes bounds the title part of the downloaded file name.
const docxMaxNameRunes = 100

// docxDisposition names the download after the page title. The plain name keeps ASCII letters, numbers, spaces, dots,
// dashes, underscores and parentheses, and the UTF-8 name keeps the title's first 100 characters without characters a
// file name can't hold. A title with nothing left uses the page's file name.
func docxDisposition(title, file string) string {
	stem := strings.TrimSuffix(file, ".md")
	// A page title has no length limit of its own, so the name keeps its first runes; a header this long would otherwise
	// be refused by browsers and proxies.
	if runes := []rune(title); len(runes) > docxMaxNameRunes {
		title = string(runes[:docxMaxNameRunes])
	}
	var plain, full strings.Builder
	for _, r := range title {
		switch {
		case r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r):
			plain.WriteByte('-')
			full.WriteByte('-')
		case r < utf8.RuneSelf && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" ._-()", r)):
			plain.WriteRune(r)
			full.WriteRune(r)
		default:
			plain.WriteByte('-')
			full.WriteRune(r)
		}
	}
	trim := func(s string) string {
		for strings.Contains(s, "--") {
			s = strings.ReplaceAll(s, "--", "-")
		}
		return strings.Trim(s, " .-")
	}
	plainName, fullName := trim(plain.String()), trim(full.String())
	if plainName == "" {
		plainName = "page"
		if !strings.ContainsFunc(stem, func(r rune) bool { return r >= utf8.RuneSelf }) {
			plainName = stem
		}
	}
	if fullName == "" {
		fullName = stem
	}
	return fmt.Sprintf(`attachment; filename="%s.docx"; filename*=UTF-8''%s.docx`, plainName, percentEncode(fullName))
}

// percentEncode writes a value for filename* (RFC 5987): letters, numbers and -._~ stay, and every other byte is %XX.
func percentEncode(value string) string {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			out.WriteByte(c)
			continue
		}
		fmt.Fprintf(&out, "%%%02X", c)
	}
	return out.String()
}

// notebookPageDocx makes the .docx file for a page with this title and Markdown text. load reads the pictures the page
// shows, by file name; one it leaves out shows its words.
func notebookPageDocx(title, markdown string, load func(files []string) map[string][]byte) ([]byte, error) {
	title, markdown = strings.TrimSpace(title), projectsfolder.PageBody(markdown)
	d := &docxBuilder{}
	if err := d.page(title, markdown); err != nil {
		return nil, err
	}
	if len(d.missing) > 0 && load != nil {
		if pictures := docxPictures(d.missing, load(d.missing)); len(pictures) > 0 {
			d = &docxBuilder{pictures: pictures}
			if err := d.page(title, markdown); err != nil {
				return nil, err
			}
		}
	}
	return d.archive(title)
}

func (d *docxBuilder) page(title, markdown string) error {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	if title != "" {
		d.paragraph(docxParagraph{style: "Title", runs: []docxRun{{text: title}}})
		// A first level-1 heading that repeats the title is not written twice, as on the page view.
		for i, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if level, text, ok := docxHeading(line); ok && level == 1 && text == title {
				lines = lines[i+1:]
			}
			break
		}
	}
	if err := d.blocks(lines, 0); err != nil {
		return err
	}
	if d.size() > maxDocxXMLBytes {
		return errDocxTooLarge
	}
	return nil
}

type docxRun struct {
	text               string
	bold, italic, code bool
	// picture is the file of a picture beside the page. text is then its words.
	picture string
}

type docxParagraph struct {
	style  string
	numID  int
	level  int
	indent int
	align  string
	runs   []docxRun
}

// docxBuilder writes the document body and the numbered lists it uses. Each numbered list has its own numbering
// instance, so it starts at its own first number.
type docxBuilder struct {
	body      bytes.Buffer
	numbering bytes.Buffer
	nextNum   int
	// pictures are the pictures the file holds, by file name. missing are the others the page shows, once each.
	pictures map[string]docxPicture
	missing  []string
	drawings int
	// columns is set inside a table.
	columns int
}

func (d *docxBuilder) size() int { return d.body.Len() + d.numbering.Len() }

// numberedList adds a numbering instance for a list that starts at start on this level, and returns its id.
func (d *docxBuilder) numberedList(level, start int) int {
	if d.nextNum == 0 {
		d.nextNum = 2
	}
	id := d.nextNum
	d.nextNum++
	fmt.Fprintf(&d.numbering, `<w:num w:numId="%d"><w:abstractNumId w:val="2"/><w:lvlOverride w:ilvl="%d"><w:startOverride w:val="%d"/></w:lvlOverride></w:num>`, id, level, start)
	return id
}

func (d *docxBuilder) paragraph(p docxParagraph) {
	b := &d.body
	b.WriteString("<w:p>")
	if p.style != "" || p.numID != 0 || p.indent != 0 || p.align != "" {
		b.WriteString("<w:pPr>")
		if p.style != "" {
			fmt.Fprintf(b, `<w:pStyle w:val="%s"/>`, p.style)
		}
		if p.numID != 0 {
			fmt.Fprintf(b, `<w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr>`, p.level, p.numID)
		}
		if p.indent != 0 {
			fmt.Fprintf(b, `<w:ind w:left="%d"/>`, p.indent)
		}
		if p.align != "" {
			fmt.Fprintf(b, `<w:jc w:val="%s"/>`, p.align)
		}
		b.WriteString("</w:pPr>")
	}
	for _, run := range p.runs {
		d.run(run)
	}
	b.WriteString("</w:p>")
}

// run writes text with its formatting. A tab becomes a Word tab, and every other character is escaped for XML; a
// character XML can't hold becomes U+FFFD, so it is still visible.
func (d *docxBuilder) run(run docxRun) {
	if run.picture != "" {
		if picture, held := d.pictures[run.picture]; held {
			d.picture(picture, run.text)
			return
		}
		if !slices.Contains(d.missing, run.picture) && len(d.missing) < maxDocxPictures {
			d.missing = append(d.missing, run.picture)
		}
	}
	if run.text == "" {
		return
	}
	b := &d.body
	b.WriteString("<w:r>")
	if run.bold || run.italic || run.code {
		b.WriteString("<w:rPr>")
		if run.code {
			b.WriteString(`<w:rStyle w:val="InlineCode"/>`)
		}
		if run.bold {
			b.WriteString("<w:b/>")
		}
		if run.italic {
			b.WriteString("<w:i/>")
		}
		b.WriteString("</w:rPr>")
	}
	for i, part := range strings.Split(run.text, "\t") {
		if i > 0 {
			b.WriteString("<w:tab/>")
		}
		if part == "" {
			continue
		}
		b.WriteString(`<w:t xml:space="preserve">`)
		_ = xml.EscapeText(b, []byte(part))
		b.WriteString("</w:t>")
	}
	b.WriteString("</w:r>")
}

// docxHeading reads a heading line: up to three spaces, one to six #, then a space or tab.
func docxHeading(line string) (int, string, bool) {
	rest := strings.TrimLeft(line, " \t")
	if len(line)-len(rest) > 3 {
		return 0, "", false
	}
	level := 0
	for level < len(rest) && rest[level] == '#' {
		level++
	}
	if level < 1 || level > 6 || level >= len(rest) || rest[level] != ' ' && rest[level] != '\t' {
		return 0, "", false
	}
	return level, strings.TrimSpace(rest[level:]), true
}

// docxIndent returns a line's leading spaces and tabs as a width, a tab counting as four, and the rest of the line.
func docxIndent(line string) (int, string) {
	width := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			width++
		case '\t':
			width += 4
		default:
			return width, line[i:]
		}
	}
	return width, ""
}

// docxFence returns a code fence's marker, such as ``` or ~~~~.
func docxFence(line string) (string, bool) {
	width, rest := docxIndent(line)
	if width > 3 || rest == "" || rest[0] != '`' && rest[0] != '~' {
		return "", false
	}
	n := 0
	for n < len(rest) && rest[n] == rest[0] {
		n++
	}
	return rest[:n], n >= 3
}

func docxQuote(line string) bool {
	width, rest := docxIndent(line)
	return width <= 3 && strings.HasPrefix(rest, ">")
}

type docxItem struct {
	indent  int
	ordered bool
	start   int
	text    string
}

// docxListItem reads a list item: a -, * or + marker, or a number of up to nine digits with . or ), then a space or tab.
// The page view starts a list only at three spaces or fewer; deeper items inside a list are nested.
func docxListItem(line string) (docxItem, bool) {
	width, rest := docxIndent(line)
	if rest == "" {
		return docxItem{}, false
	}
	marker := 0
	ordered := false
	if rest[0] == '-' || rest[0] == '*' || rest[0] == '+' {
		marker = 1
	} else {
		for marker < len(rest) && marker < 9 && rest[marker] >= '0' && rest[marker] <= '9' {
			marker++
		}
		if marker == 0 || marker >= len(rest) || rest[marker] != '.' && rest[marker] != ')' {
			return docxItem{}, false
		}
		ordered = true
		marker++
	}
	if marker >= len(rest) || rest[marker] != ' ' && rest[marker] != '\t' {
		return docxItem{}, false
	}
	item := docxItem{indent: width, ordered: ordered, text: strings.TrimSpace(rest[marker:])}
	if ordered {
		item.start, _ = strconv.Atoi(rest[:marker-1])
	}
	return item, true
}

func docxStartsBlock(line string, quotes bool) bool {
	if _, _, ok := docxHeading(line); ok {
		return true
	}
	if _, ok := docxFence(line); ok {
		return true
	}
	if quotes && docxQuote(line) {
		return true
	}
	item, ok := docxListItem(line)
	return ok && item.indent <= 3
}

// docxTableCells splits a table row on | that is not escaped as \|.
func docxTableCells(line string) []string {
	text := strings.TrimSpace(line)
	text = strings.TrimPrefix(text, "|")
	if strings.HasSuffix(text, "|") && !strings.HasSuffix(text, `\|`) {
		text = text[:len(text)-1]
	}
	var cells []string
	var cell strings.Builder
	for k := 0; k < len(text); k++ {
		switch {
		case text[k] == '\\' && k+1 < len(text) && text[k+1] == '|':
			cell.WriteByte('|')
			k++
		case text[k] == '|':
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
		default:
			cell.WriteByte(text[k])
		}
	}
	return append(cells, strings.TrimSpace(cell.String()))
}

// docxTableAlign returns each column's alignment when lines[i] starts a pipe table: a header row, then a delimiter row
// of the same width such as | --- | :---: |. A list item stays a list item even when it holds a pipe.
func docxTableAlign(lines []string, i int) ([]string, bool) {
	if i+1 >= len(lines) || !strings.Contains(lines[i], "|") || !strings.Contains(lines[i+1], "|") || !strings.Contains(lines[i+1], "-") {
		return nil, false
	}
	if item, ok := docxListItem(lines[i]); ok && item.indent <= 3 {
		return nil, false
	}
	cells := docxTableCells(lines[i+1])
	if len(cells) > docxMaxTableColumns || len(docxTableCells(lines[i])) != len(cells) {
		return nil, false
	}
	align := make([]string, len(cells))
	for column, cell := range cells {
		left, right := strings.HasPrefix(cell, ":"), strings.HasSuffix(cell, ":")
		dashes := strings.TrimSuffix(strings.TrimPrefix(cell, ":"), ":")
		if dashes == "" || strings.Trim(dashes, "-") != "" {
			return nil, false
		}
		switch {
		case left && right:
			align[column] = "center"
		case right:
			align[column] = "right"
		case left:
			align[column] = "left"
		}
	}
	return align, true
}

// blocks writes the blocks of these lines. depth is how many block quotes hold them; quotes nest at most
// docxMaxQuoteDepth levels, and a deeper > stays text.
func (d *docxBuilder) blocks(lines []string, depth int) error {
	quotes := depth < docxMaxQuoteDepth
	indent := depth * docxIndentStep
	quoteStyle := ""
	if depth > 0 {
		quoteStyle = "Quote"
	}
	for i := 0; i < len(lines); {
		if d.size() > maxDocxXMLBytes {
			return errDocxTooLarge
		}
		raw := lines[i]
		if strings.TrimSpace(raw) == "" {
			i++
			continue
		}
		if marker, ok := docxFence(raw); ok {
			j := i + 1
			for j < len(lines) && strings.TrimSpace(lines[j]) != marker {
				j++
			}
			for _, code := range lines[i+1 : j] {
				d.paragraph(docxParagraph{style: "Code", indent: indent, runs: []docxRun{{text: code}}})
			}
			i = j + 1
			continue
		}
		if level, text, ok := docxHeading(raw); ok {
			d.paragraph(docxParagraph{style: "Heading" + strconv.Itoa(min(level, 3)), indent: indent, runs: docxInline(text, docxRun{})})
			i++
			continue
		}
		if quotes && docxQuote(raw) {
			var inner []string
			j := i
			for j < len(lines) && docxQuote(lines[j]) {
				_, rest := docxIndent(lines[j])
				rest = strings.TrimPrefix(rest, ">")
				rest = strings.TrimPrefix(rest, " ")
				inner = append(inner, rest)
				j++
			}
			if err := d.blocks(inner, depth+1); err != nil {
				return err
			}
			i = j
			continue
		}
		if align, ok := docxTableAlign(lines, i); ok {
			j := i + 2
			for j < len(lines) && strings.TrimSpace(lines[j]) != "" && strings.Contains(lines[j], "|") && !docxStartsBlock(lines[j], quotes) {
				j++
			}
			if err := d.table(align, docxTableCells(raw), lines[i+2:j], indent); err != nil {
				return err
			}
			i = j
			continue
		}
		if item, ok := docxListItem(raw); ok && item.indent <= 3 {
			next, err := d.list(lines, i, indent, quoteStyle)
			if err != nil {
				return err
			}
			i = next
			continue
		}
		parts := []string{strings.TrimSpace(raw)}
		j := i + 1
		for j < len(lines) && strings.TrimSpace(lines[j]) != "" && !docxStartsBlock(lines[j], quotes) {
			if _, ok := docxTableAlign(lines, j); ok {
				break
			}
			parts = append(parts, strings.TrimSpace(lines[j]))
			j++
		}
		d.paragraph(docxParagraph{style: quoteStyle, indent: indent, runs: docxInline(strings.Join(parts, " "), docxRun{})})
		i = j
	}
	return nil
}

// list writes the list that starts at lines[i] and returns the line after it. An item indented more than the one
// before it is nested one level deeper, up to docxMaxListLevel. An indented line that is not an item continues the
// item. A task line such as "- [ ] Call the builder" shows as "☐ Call the builder", or ☑ when it is done.
func (d *docxBuilder) list(lines []string, i, indent int, style string) (int, error) {
	var stack []int
	var kinds [docxMaxListLevel + 1]int
	var nums [docxMaxListLevel + 1]int
	const bullet, ordered = 1, 2
	for i < len(lines) {
		if d.size() > maxDocxXMLBytes {
			return 0, errDocxTooLarge
		}
		item, ok := docxListItem(lines[i])
		if !ok {
			break
		}
		for len(stack) > 0 && stack[len(stack)-1] > item.indent {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 || stack[len(stack)-1] < item.indent && len(stack) <= docxMaxListLevel {
			stack = append(stack, item.indent)
		}
		level := min(len(stack)-1, docxMaxListLevel)
		for deeper := level + 1; deeper <= docxMaxListLevel; deeper++ {
			kinds[deeper] = 0
		}
		text := item.text
		i++
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			width, rest := docxIndent(lines[i])
			if _, nested := docxListItem(lines[i]); nested || width < 2 {
				break
			}
			text += " " + strings.TrimSpace(rest)
			i++
		}
		task := ""
		switch {
		case strings.HasPrefix(text, "[ ] ") || text == "[ ]":
			task, text = "☐ ", strings.TrimSpace(text[3:])
		case strings.HasPrefix(text, "[x] ") || strings.HasPrefix(text, "[X] ") || text == "[x]" || text == "[X]":
			task, text = "☑ ", strings.TrimSpace(text[3:])
		}
		paragraph := docxParagraph{style: style, level: level, indent: indent}
		switch {
		case item.ordered:
			if kinds[level] != ordered {
				nums[level] = d.numberedList(level, item.start)
			}
			kinds[level] = ordered
			paragraph.numID = nums[level]
		case task != "":
			// A task line has no bullet; its box sits where the bullet would be.
			kinds[level] = bullet
			paragraph.indent = indent + (2*level+1)*docxIndentStep
		default:
			kinds[level] = bullet
			paragraph.numID = 1
		}
		if paragraph.numID != 0 {
			// The numbering sets a numbered or bulleted item's indent.
			paragraph.indent = 0
		}
		if paragraph.style == "" {
			paragraph.style = "ListParagraph"
		}
		runs := docxInline(text, docxRun{})
		if task != "" {
			runs = append([]docxRun{{text: task}}, runs...)
		}
		paragraph.runs = runs
		d.paragraph(paragraph)
	}
	return i, nil
}

// table writes a pipe table as a Word table with a bold header row. Each row has the header's number of cells: a short
// row gets empty cells, and the text of extra cells is kept in the last cell, separated by |.
func (d *docxBuilder) table(align, header []string, rows []string, indent int) error {
	b := &d.body
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="Table"/><w:tblW w:w="5000" w:type="pct"/>`)
	if indent != 0 {
		fmt.Fprintf(b, `<w:tblInd w:w="%d" w:type="dxa"/>`, indent)
	}
	b.WriteString(`</w:tblPr><w:tblGrid>`)
	width := 9000 / len(align)
	for range align {
		fmt.Fprintf(b, `<w:gridCol w:w="%d"/>`, width)
	}
	b.WriteString("</w:tblGrid>")
	d.columns = len(align)
	defer func() { d.columns = 0 }()
	d.tableRow(align, header, true)
	for _, row := range rows {
		if d.size() > maxDocxXMLBytes {
			return errDocxTooLarge
		}
		d.tableRow(align, docxTableCells(row), false)
	}
	b.WriteString("</w:tbl>")
	// Word needs a paragraph between two tables, and after a table at the end of the document.
	d.paragraph(docxParagraph{})
	return nil
}

func (d *docxBuilder) tableRow(align, cells []string, header bool) {
	if len(cells) > len(align) {
		cells = append(cells[:len(align)-1:len(align)-1], strings.Join(cells[len(align)-1:], " | "))
	}
	d.body.WriteString("<w:tr>")
	if header {
		d.body.WriteString("<w:trPr><w:tblHeader/></w:trPr>")
	}
	for column := range align {
		text := ""
		if column < len(cells) {
			text = cells[column]
		}
		d.body.WriteString("<w:tc>")
		d.paragraph(docxParagraph{style: "TableText", align: align[column], runs: docxInline(text, docxRun{bold: header})})
		d.body.WriteString("</w:tc>")
	}
	d.body.WriteString("</w:tr>")
}

// docxInline reads inline code, links, strong and emphasis, as the page view does. A link is written as its label
// and then its address in brackets, since the file holds no links.
// A picture beside the page is a run of its own. A marker without its closing marker stays text.
func docxInline(text string, style docxRun) []docxRun {
	var runs []docxRun
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			run := style
			run.text = plain.String()
			runs = append(runs, run)
			plain.Reset()
		}
	}
	for i := 0; i < len(text); {
		if inner, next, ok := docxSpan(text, i, "`", false); ok && !style.code {
			flush()
			run := style
			run.text, run.code = inner, true
			runs = append(runs, run)
			i = next
			continue
		}
		if text[i] == '!' && i+1 < len(text) {
			if label, address, next, ok := docxLink(text, i+1); ok {
				if file, beside := pagePicture(address); beside {
					flush()
					run := style
					run.text, run.picture = label, file
					runs = append(runs, run)
					i = next
				} else {
					i++ // It is a link without the mark, as on the page view.
				}
				continue
			}
		}
		if label, address, next, ok := docxLink(text, i); ok {
			flush()
			runs = append(runs, docxInline(label, style)...)
			run := style
			run.text = " (" + address + ")"
			runs = append(runs, run)
			i = next
			continue
		}
		matched := false
		for _, marker := range []string{"**", "__", "*", "_"} {
			inner, next, ok := docxSpan(text, i, marker, marker[0] == '_')
			if !ok {
				continue
			}
			flush()
			inside := style
			if len(marker) == 2 {
				inside.bold = true
			} else {
				inside.italic = true
			}
			runs = append(runs, docxInline(inner, inside)...)
			i = next
			matched = true
			break
		}
		if matched {
			continue
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		plain.WriteString(text[i : i+size])
		i += size
	}
	flush()
	return runs
}

func docxWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// docxSpan matches marker, 1 to docxMaxInlineSpan bytes without the marker's character, and the marker again, at
// text[i:]. An underscore span must not touch a word character, so names such as my_file stay as they are.
func docxSpan(text string, i int, marker string, word bool) (string, int, bool) {
	if !strings.HasPrefix(text[i:], marker) {
		return "", 0, false
	}
	if word && i > 0 && docxWordByte(text[i-1]) {
		return "", 0, false
	}
	start := i + len(marker)
	limit := min(len(text), start+docxMaxInlineSpan+len(marker))
	end := strings.IndexByte(text[start:limit], marker[0])
	if end < 1 {
		return "", 0, false
	}
	end += start
	if !strings.HasPrefix(text[end:], marker) {
		return "", 0, false
	}
	next := end + len(marker)
	if word && next < len(text) && docxWordByte(text[next]) {
		return "", 0, false
	}
	return text[start:end], next, true
}

// docxLink matches [label](address) at text[i:]. The label holds no brackets, and the address holds no spaces and at
// most one level of brackets, or it is in angle brackets, as on the page view.
func docxLink(text string, i int) (string, string, int, bool) {
	if text[i] != '[' {
		return "", "", 0, false
	}
	limit := min(len(text), i+1+docxMaxLinkLabel+1)
	end := strings.IndexAny(text[i+1:limit], "[]")
	if end < 1 || text[i+1+end] != ']' {
		return "", "", 0, false
	}
	label := text[i+1 : i+1+end]
	at := i + 1 + end + 1
	if at >= len(text) || text[at] != '(' {
		return "", "", 0, false
	}
	if inAngles, found := strings.CutPrefix(text[at+1:], "<"); found {
		address, _, _ := strings.Cut(inAngles[:min(len(inAngles), docxMaxLinkAddress+2)], ">")
		if next := at + 2 + len(address); address != "" && !strings.Contains(address, "<") && strings.HasPrefix(text[next:], ">)") {
			return label, address, next + 2, true
		}
	}
	depth := 0
	for k := at + 1; k < len(text) && k <= at+docxMaxLinkAddress+1; k++ {
		switch c := text[k]; {
		case c == ' ' || c == '\t':
			return "", "", 0, false
		case c == '(':
			if depth == 1 {
				return "", "", 0, false
			}
			depth++
		case c == ')' && depth == 1:
			depth--
		case c == ')':
			if k == at+1 {
				return "", "", 0, false
			}
			return label, text[at+1 : k], k + 1, true
		}
	}
	return "", "", 0, false
}

// archive packs the parts of the Word file. It holds no relationships to anything outside the file.
func (d *docxBuilder) archive(title string) ([]byte, error) {
	var titleXML bytes.Buffer
	_ = xml.EscapeText(&titleXML, []byte(title))
	pictures := slices.SortedFunc(maps.Values(d.pictures), func(a, b docxPicture) int { return a.id - b.id })
	var pictureRels strings.Builder
	for _, picture := range pictures {
		fmt.Fprintf(&pictureRels, `<Relationship Id="picture%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="%s"/>`, picture.id, picture.part)
	}
	parts := []struct{ name, content string }{
		{"[Content_Types].xml", docxContentTypes},
		{"_rels/.rels", docxPackageRels},
		{"docProps/core.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>` + titleXML.String() + `</dc:title><dc:creator>Factory</dc:creator></cp:coreProperties>`},
		{"word/_rels/document.xml.rels", docxDocumentRels + pictureRels.String() + "</Relationships>"},
		{"word/styles.xml", docxStyles},
		{"word/numbering.xml", docxNumberingStart + d.numbering.String() + "</w:numbering>"},
		{"word/document.xml", docxDocumentStart + d.body.String() + docxDocumentEnd},
	}
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for _, part := range parts {
		if err := writeZipEntry(archive, part.name, zip.Deflate, docxModified, []byte(part.content)); err != nil {
			return nil, err
		}
	}
	for _, picture := range pictures {
		if err := writeZipEntry(archive, "word/"+picture.part, zip.Store, docxModified, picture.data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

const docxContentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/><Default Extension="jpg" ContentType="image/jpeg"/><Default Extension="jpeg" ContentType="image/jpeg"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/><Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/><Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`

const docxPackageRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`

const docxDocumentRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>`

const docxDocumentStart = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` + docxPictureNamespaces + `><w:body>`

// The section is A4 with 2.54 cm margins.
const docxDocumentEnd = `<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="708" w:footer="708" w:gutter="0"/></w:sectPr></w:body></w:document>`

const docxStyles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:eastAsia="Calibri" w:cs="Calibri"/><w:sz w:val="22"/><w:szCs w:val="22"/></w:rPr></w:rPrDefault><w:pPrDefault><w:pPr><w:spacing w:after="160" w:line="264" w:lineRule="auto"/></w:pPr></w:pPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Title"><w:name w:val="Title"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:spacing w:after="240"/></w:pPr><w:rPr><w:b/><w:sz w:val="48"/><w:szCs w:val="48"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:spacing w:before="360" w:after="120"/><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/><w:sz w:val="36"/><w:szCs w:val="36"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:spacing w:before="280" w:after="100"/><w:outlineLvl w:val="1"/></w:pPr><w:rPr><w:b/><w:sz w:val="30"/><w:szCs w:val="30"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:spacing w:before="240" w:after="80"/><w:outlineLvl w:val="2"/></w:pPr><w:rPr><w:b/><w:sz w:val="26"/><w:szCs w:val="26"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="ListParagraph"><w:name w:val="List Paragraph"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:spacing w:after="60"/><w:contextualSpacing/></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:pBdr><w:left w:val="single" w:sz="12" w:space="8" w:color="999999"/></w:pBdr><w:ind w:left="360"/></w:pPr><w:rPr><w:color w:val="404040"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Code"><w:name w:val="Code"/><w:basedOn w:val="Normal"/><w:pPr><w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/><w:spacing w:after="0" w:line="240" w:lineRule="auto"/></w:pPr><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:eastAsia="Consolas" w:cs="Courier New"/><w:sz w:val="20"/><w:szCs w:val="20"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="TableText"><w:name w:val="Table Text"/><w:basedOn w:val="Normal"/><w:pPr><w:spacing w:before="40" w:after="40"/></w:pPr></w:style>` +
	`<w:style w:type="character" w:styleId="InlineCode"><w:name w:val="Inline Code"/><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:eastAsia="Consolas" w:cs="Courier New"/><w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/></w:rPr></w:style>` +
	`<w:style w:type="table" w:default="1" w:styleId="TableNormal"><w:name w:val="Normal Table"/><w:tblPr><w:tblInd w:w="0" w:type="dxa"/><w:tblCellMar><w:top w:w="0" w:type="dxa"/><w:left w:w="108" w:type="dxa"/><w:bottom w:w="0" w:type="dxa"/><w:right w:w="108" w:type="dxa"/></w:tblCellMar></w:tblPr></w:style>` +
	`<w:style w:type="table" w:styleId="Table"><w:name w:val="Table Grid"/><w:basedOn w:val="TableNormal"/><w:tblPr><w:tblBorders><w:top w:val="single" w:sz="4" w:space="0" w:color="808080"/><w:left w:val="single" w:sz="4" w:space="0" w:color="808080"/><w:bottom w:val="single" w:sz="4" w:space="0" w:color="808080"/><w:right w:val="single" w:sz="4" w:space="0" w:color="808080"/><w:insideH w:val="single" w:sz="4" w:space="0" w:color="808080"/><w:insideV w:val="single" w:sz="4" w:space="0" w:color="808080"/></w:tblBorders></w:tblPr></w:style>` +
	`</w:styles>`

// The numbering has a bullet list (abstract 1, instance 1) and a decimal list (abstract 2); each numbered list in the
// page is its own instance of abstract 2, added after this start.
var docxNumberingStart = func() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
	bullets := []string{"•", "◦", "▪"}
	b.WriteString(`<w:abstractNum w:abstractNumId="1"><w:multiLevelType w:val="hybridMultilevel"/>`)
	for level := 0; level <= docxMaxListLevel; level++ {
		fmt.Fprintf(&b, `<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="%s"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="%d" w:hanging="360"/></w:pPr></w:lvl>`, level, bullets[level%len(bullets)], (level+1)*docxIndentStep*2)
	}
	b.WriteString(`</w:abstractNum><w:abstractNum w:abstractNumId="2"><w:multiLevelType w:val="hybridMultilevel"/>`)
	formats := []string{"decimal", "lowerLetter", "lowerRoman"}
	for level := 0; level <= docxMaxListLevel; level++ {
		fmt.Fprintf(&b, `<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="%s"/><w:lvlText w:val="%%%d."/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="%d" w:hanging="360"/></w:pPr></w:lvl>`, level, formats[level%len(formats)], level+1, (level+1)*docxIndentStep*2)
	}
	b.WriteString(`</w:abstractNum><w:num w:numId="1"><w:abstractNumId w:val="1"/></w:num>`)
	return b.String()
}()

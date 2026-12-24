package agentmcp

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	maxPageText  = 30000
	maxPageNames = 20
)

func (f Factory) pageLink(notebook, page string) string { return f.link("notebook", notebook, page) }

func pagesPath(notebook string) (string, error) {
	notebook, err := segment("a notebook", notebook)
	return "/v1/folder/notebooks/" + notebook + "/pages", err
}

func pagePath(notebook, page string) (path, file string, err error) {
	path, err = pagesPath(notebook)
	if err != nil {
		return "", "", err
	}
	file, err = segment("a page", strings.TrimPrefix(page, "pages/"))
	return path + "/" + file, file, err
}

func runListNotebooks(ctx context.Context, factory Factory, _ nothing) (any, error) {
	var list struct {
		Notebooks []struct {
			Name  string `json:"name"`
			Title string `json:"title"`
		} `json:"notebooks"`
	}
	return &list, get(ctx, factory, "/v1/folder/notebooks", nil, &list)
}

type createNotebook struct {
	Title   string `json:"title" desc:"The notebook's title, at most 80 characters."`
	Project string `json:"project_id,omitempty" desc:"The project it goes in, by its id from list_projects. For a new project, make the notebook first and give it to create_project as the main folder."`
}

func runCreateNotebook(ctx context.Context, factory Factory, arguments createNotebook) (any, error) {
	body := map[string]any{"title": arguments.Title}
	if arguments.Project != "" {
		body["project"] = arguments.Project
	}
	var made struct {
		Name   string `json:"name"`
		Title  string `json:"title"`
		Placed bool   `json:"placed"`
	}
	if err := send(ctx, factory, http.MethodPost, "/v1/folder/notebooks", body, &made); err != nil {
		return nil, err
	}
	answer := map[string]any{"notebook": made.Name, "title": made.Title, "link": factory.link("notebook", made.Name)}
	if arguments.Project != "" && !made.Placed {
		answer["problem"] = "The notebook was made but is not in the project. Use move_folder."
	}
	return answer, nil
}

type searchNotebooks struct {
	Query string `json:"query" desc:"The words to look for, at most 200 characters. A page has to hold all of them."`
}

func runSearchNotebooks(ctx context.Context, factory Factory, arguments searchNotebooks) (any, error) {
	var found struct {
		Results []struct {
			Notebook      string `json:"notebook"`
			NotebookTitle string `json:"notebook_title"`
			Page          string `json:"file"`
			Title         string `json:"title"`
			Snippet       string `json:"snippet"`
		} `json:"results"`
		Truncated bool `json:"truncated,omitempty"`
	}
	return &found, get(ctx, factory, "/v1/folder/notebooks/search", url.Values{"q": {arguments.Query}}, &found)
}

type listPages struct {
	Notebook string `json:"notebook" desc:"The notebook's name from list_notebooks."`
}

func runListPages(ctx context.Context, factory Factory, arguments listPages) (any, error) {
	path, err := pagesPath(arguments.Notebook)
	if err != nil {
		return nil, err
	}
	var list struct {
		Pages []struct {
			File      string `json:"file"`
			Title     string `json:"title"`
			UpdatedAt string `json:"updated_at"`
		} `json:"pages"`
	}
	if err := get(ctx, factory, path, nil, &list); err != nil {
		return nil, err
	}
	type page struct {
		Page      string `json:"page"`
		Title     string `json:"title"`
		UpdatedAt string `json:"updated_at"`
	}
	pages := []page{}
	for _, listed := range list.Pages {
		pages = append(pages, page{listed.File, listed.Title, listed.UpdatedAt})
	}
	return map[string]any{"pages": pages}, nil
}

type readPage struct {
	Notebook string `json:"notebook" desc:"The notebook's name from list_notebooks."`
	Page     string `json:"page" desc:"The page from list_pages, such as plan.md."`
	From     int    `json:"from_character,omitempty" desc:"Where to go on reading a long page: the read_on_from of the last answer."`
}

// page reads a whole page and the hash that a change to it has to name.
func (f Factory) page(ctx context.Context, path string) (text, hash string, err error) {
	var read struct {
		Page struct {
			Hash string `json:"hash"`
		} `json:"page"`
		Content string `json:"content"`
	}
	err = get(ctx, f, path, nil, &read)
	return read.Content, read.Page.Hash, err
}

func runReadPage(ctx context.Context, factory Factory, arguments readPage) (any, error) {
	path, file, err := pagePath(arguments.Notebook, arguments.Page)
	if err != nil {
		return nil, err
	}
	text, _, err := factory.page(ctx, path)
	if err != nil {
		return nil, err
	}
	characters := []rune(text)
	if arguments.From < 0 || arguments.From > len(characters) {
		return nil, refuse("The page has %d characters.", len(characters))
	}
	end := min(arguments.From+maxPageText, len(characters))
	answer := map[string]any{"text": string(characters[arguments.From:end]), "link": factory.pageLink(arguments.Notebook, file)}
	if end < len(characters) {
		answer["read_on_from"] = end
	}
	return answer, nil
}

type createPage struct {
	Notebook string `json:"notebook" desc:"The notebook's name from list_notebooks."`
	Title    string `json:"title" desc:"The page's title. Factory writes it as the first heading."`
	Text     string `json:"text,omitempty" desc:"The page in Markdown, without the title."`
}

func runCreatePage(ctx context.Context, factory Factory, arguments createPage) (any, error) {
	base, err := pagesPath(arguments.Notebook)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(arguments.Title)
	if title == "" || strings.ContainsAny(title, "\r\n") {
		return nil, refuse("The title is one line of text.")
	}
	content := "# " + title + "\n"
	if text := strings.TrimSpace(arguments.Text); text != "" && text != "# "+title {
		content += "\n" + strings.TrimSpace(strings.TrimPrefix(text, "# "+title+"\n")) + "\n"
	}
	name := pageName(title)
	for count := 1; count <= maxPageNames; count++ {
		file := name + ".md"
		if count > 1 {
			file = name + "-" + strconv.Itoa(count) + ".md"
		}
		err = send(ctx, factory, http.MethodPut, base+"/"+file, map[string]any{"content": content, "base_hash": ""}, nil)
		if err == nil {
			return map[string]string{"page": file, "link": factory.pageLink(arguments.Notebook, file)}, nil
		}
		if !hasCode(err, "page_exists") {
			return nil, err
		}
	}
	return nil, refuse("There are many pages with this title. Choose another one.")
}

// pageName turns a title into the page's file name, without the ending. Factory shows the title, not this name.
func pageName(title string) string {
	var name strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case name.Len() >= 60:
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			name.WriteRune(r)
		case name.Len() > 0 && !strings.HasSuffix(name.String(), "-"):
			name.WriteByte('-')
		}
	}
	made := strings.Trim(name.String(), "-")
	if !projectsfolder.ValidPagePath("pages/" + made + ".md") {
		return "page"
	}
	return made
}

type editPage struct {
	Notebook string  `json:"notebook" desc:"The notebook's name from list_notebooks."`
	Page     string  `json:"page" desc:"The page from list_pages, such as plan.md."`
	Old      string  `json:"old_text" desc:"The exact text to change, as read_page gives it. It has to stand on the page once, so take enough around it."`
	New      *string `json:"new_text" desc:"The text that should stand there. Empty to take the old text out."`
}

func runEditPage(ctx context.Context, factory Factory, arguments editPage) (any, error) {
	path, file, err := pagePath(arguments.Notebook, arguments.Page)
	if err != nil {
		return nil, err
	}
	if arguments.Old == *arguments.New {
		return nil, refuse("The new text is the same as the old text.")
	}
	var saved struct {
		Suggested int `json:"suggested"`
	}
	// Someone may be typing on the page. Then it is read again once, and the old text has to be there still.
	for attempt := range 2 {
		text, hash, readErr := factory.page(ctx, path)
		if readErr != nil {
			return nil, readErr
		}
		switch strings.Count(text, arguments.Old) {
		case 0:
			return nil, refuse("The old text is not on the page. Read the page again and copy it exactly.")
		case 1:
		default:
			return nil, refuse("The old text stands on the page more than once. Take more of the text around it.")
		}
		changed := strings.Replace(text, arguments.Old, *arguments.New, 1)
		if !utf8.ValidString(changed) {
			return nil, refuse("The new text is not valid.")
		}
		err = send(ctx, factory, http.MethodPut, path, map[string]any{"content": changed, "base_hash": hash}, &saved)
		if err == nil || !hasCode(err, "page_changed") || attempt > 0 {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"suggested_changes": saved.Suggested, "link": factory.pageLink(arguments.Notebook, file),
		"note": "The page is not changed yet. A person keeps or drops the suggestion in Factory.",
	}, nil
}

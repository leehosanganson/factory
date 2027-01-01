package projectsfolder

import (
	"embed"
	"io/fs"
	"path"
	"slices"
	"strings"
)

//go:embed templates
var notebookTemplateFiles embed.FS

// NotebookTemplatePage is one page a template starts a notebook with.
type NotebookTemplatePage struct {
	Path    string
	Content string
}

// NotebookTemplateIDs lists the templates a new notebook can start from, in name order.
func NotebookTemplateIDs() []string {
	entries, err := fs.ReadDir(notebookTemplateFiles, "templates")
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			ids = append(ids, entry.Name())
		}
	}
	return ids
}

// NotebookTemplatePages returns a template's pages. The template ID must be one of the
// embedded templates, so the ID never names a path outside them.
func NotebookTemplatePages(id string) ([]NotebookTemplatePage, error) {
	if !slices.Contains(NotebookTemplateIDs(), id) {
		return nil, ErrUnknownTemplate
	}
	dir := path.Join("templates", id, notebookPagesDir)
	entries, err := fs.ReadDir(notebookTemplateFiles, dir)
	if err != nil {
		return nil, ErrUnknownTemplate
	}
	var pages []NotebookTemplatePage
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		content, err := notebookTemplateFiles.ReadFile(path.Join(dir, entry.Name()))
		if err != nil {
			return nil, ErrUnknownTemplate
		}
		pages = append(pages, NotebookTemplatePage{Path: notebookPagesDir + "/" + entry.Name(), Content: string(content)})
	}
	if len(pages) == 0 {
		return nil, ErrUnknownTemplate
	}
	return pages, nil
}

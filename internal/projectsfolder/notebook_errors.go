package projectsfolder

import "errors"

// Plain-words errors for notebooks. Each message is shown to the person through the
// Worker's notebook mapping, so it must avoid developer terms.
var (
	ErrNotNotebook     = errors.New("this folder is not a notebook")
	ErrPageChanged     = errors.New("This page changed while you were editing. Reload it to see the new version.")
	ErrPageExists      = errors.New("A page with this name already exists.")
	ErrPageNotFound    = errors.New("This page no longer exists. Reload the notebook.")
	ErrPageTooLarge    = errors.New("This page is too large. Pages can be up to 256 KB.")
	ErrPageUnsupported = errors.New("This page is not plain text, or it is not a regular file, so Factory cannot open it.")
	ErrNotebookFull    = errors.New("This notebook is full (200 pages).")
	ErrBadPageName     = errors.New("That page name cannot be used. Use lowercase letters, numbers, dashes and dots, ending in .md.")
	ErrBadTitle        = errors.New("Give the notebook a name of 1 to 80 characters.")
	ErrUnknownTemplate = errors.New("That template is not available.")
	ErrVersionNotFound = errors.New("That version of this page was not found. Open History and choose another one.")
)

// NotebookErrors lists every notebook error, so tests can check the wording of each one.
var NotebookErrors = []error{
	ErrNotNotebook, ErrPageChanged, ErrPageExists, ErrPageNotFound, ErrPageTooLarge,
	ErrPageUnsupported, ErrNotebookFull, ErrBadPageName, ErrBadTitle, ErrUnknownTemplate,
	ErrVersionNotFound,
}

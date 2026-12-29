package projectsfolder

import "errors"

// Plain-words errors for notebooks. Each message is shown to the person through the
// Worker's notebook mapping, so it must avoid developer terms.
var (
	ErrNotNotebook       = errors.New("this folder is not a notebook")
	ErrPageChanged       = errors.New("This page changed while you were editing. Reload it to see the new version.")
	ErrPageExists        = errors.New("A page with this name already exists.")
	ErrPageNotFound      = errors.New("This page no longer exists. Reload the notebook.")
	ErrPageTooLarge      = errors.New("This page is too large. Pages can be up to 256 KB.")
	ErrPageUnsupported   = errors.New("Factory can't open this page. It is not plain text or a regular file. Check it in your notebook folder.")
	ErrNotebookFull      = errors.New("This notebook is full (200 pages).")
	ErrNotebookTooLarge  = errors.New("This notebook is too large to download as one file. You can still download each page on its own.")
	ErrBadPageName       = errors.New("That page name cannot be used. Use plain words, without \\ / : * ? \" < > |, and end it in .md.")
	ErrBadTitle          = errors.New("Give the notebook a name of 1 to 80 characters.")
	ErrUnknownTemplate   = errors.New("That template is not available.")
	ErrVersionNotFound   = errors.New("That version of this page was not found. Open History and choose another one.")
	ErrResultKept        = errors.New("This result is already kept. Use Restore instead.")
	ErrResultRestored    = errors.New("This result was kept and then restored. Hand the work to an agent again to redo it.")
	ErrResultNotKept     = errors.New("This result is not kept yet, so there is no earlier version to restore.")
	ErrResultMissing     = errors.New("This result is no longer saved. It may have been discarded.")
	ErrKeepPathsChanged  = errors.New("The changes are different now. Review them again.")
	ErrResultUnsupported = errors.New("Factory can't keep this result. It changes files outside the notebook's pages, or a page Factory cannot read. Discard it instead.")
	ErrChangesClash      = errors.New("Some pages changed both in this notebook and in Factory's result, so the changes clash. Nothing was kept.")
	ErrPagesChangedSince = errors.New("These pages changed after this result was kept, so nothing was restored. Open History on each page to choose a version.")
	ErrResultSuperseded  = errors.New("A combined version of this result is already kept, so this result is done.")
	ErrNoClash           = errors.New("These changes no longer clash. Keep them instead.")
	ErrResultReleased    = errors.New("A combined version of this result was restored, so its changes are not in the notebook. Discard this result to remove it.")
	ErrResultHandled     = errors.New("You kept your own pages, so this result is done.")
	ErrSettledElsewhere  = errors.New("You already settled these changes another way.")
	ErrKeepBothTooLong   = errors.New("Keeping both versions would make a page too long. Choose one version instead.")
	ErrBadSourceName     = errors.New("That source file name cannot be used. Use a PDF, Word (.docx), text, Markdown or CSV file whose name starts with a letter or number.")
	ErrSourceMissing     = errors.New("A source file is no longer in the notebook's sources folder. Open the hand-off again and choose your sources.")
	ErrSourceTooLarge    = errors.New("A source file is larger than 20 MB.")
	ErrSourceUnsupported = errors.New("Factory can't use this source file. It must be a PDF, Word (.docx), text, Markdown or CSV file, and not a link or a folder.")
)

// Plain-words reasons a Word (.docx) source can't be used.
var (
	ErrSourceWordLocked     = errors.New("This Word file is protected with a password, so Factory can't read it. Save a copy without a password and use that.")
	ErrSourceWordUnreadable = errors.New("Factory can't read the text in this Word file. Open it in Word and save it again as a .docx file.")
	ErrSourceWordTooLarge   = errors.New("This Word file holds too much text for Factory to use. Split it into smaller files.")
)

// Plain-words errors for adding a file to a notebook's sources folder from the dashboard.
var (
	ErrSourceExists         = errors.New("You already have a file with this name. Rename your copy and add it again.")
	ErrSourceKindMismatch   = errors.New("This file is not the kind its name says, such as a PDF that is not a PDF, or text that is not plain text. Check the file, then add it again.")
	ErrSourceUploadTooLarge = errors.New("This file is larger than 20 MB. Choose a smaller file, or split it into parts.")
	ErrSourceUploadLost     = errors.New("Adding this file stopped partway. Add it again.")
	ErrSourceUploadsBusy    = errors.New("Factory is already adding 3 files to this notebook. Wait for one to finish, then try again.")
)

// Plain-words errors for the pictures of a notebook.
var (
	ErrBadPictureName     = errors.New("That picture name cannot be used. Use plain words, without \\ / : * ? \" < > |, and end it in .png, .jpg, .jpeg, .gif or .webp.")
	ErrPictureKind        = errors.New("This file is not the kind of picture its name says. Factory shows PNG, JPEG, GIF and WebP pictures.")
	ErrPictureTooLarge    = errors.New("This picture is too large. Pictures can be up to 10 MB.")
	ErrPictureMissing     = errors.New("This picture is not in the notebook.")
	ErrPictureUnsupported = errors.New("Factory can't show this picture. It must be a regular file, and not a link or a folder.")
	ErrPicturesFull       = errors.New("This notebook is full (500 pictures).")
	ErrPicturesNoRoom     = errors.New("This notebook has no room for more pictures. Everything in it can be up to 200 MB together.")
	ErrPictureUploadsBusy = errors.New("Factory is already adding 8 pictures to this notebook. Wait for one to finish, then try again.")
)

// BothTooLongError is ErrKeepBothTooLong for a named page, so the person can see which one is too long.
type BothTooLongError struct {
	Page string
}

func (e *BothTooLongError) Error() string {
	return "Keeping both versions would make " + e.Page + " too long. Choose one version instead."
}

// Is makes the named error match ErrKeepBothTooLong, which is the code the API reports.
func (e *BothTooLongError) Is(target error) bool {
	return target == ErrKeepBothTooLong
}

// SourceExistsError is ErrSourceExists for a named file, so the person can see which name is taken.
type SourceExistsError struct {
	File string
}

func (e *SourceExistsError) Error() string {
	return "You already have a file called " + e.File + ". Rename your copy and add it again."
}

// Is makes the named error match ErrSourceExists, which is the code the API reports.
func (e *SourceExistsError) Is(target error) bool {
	return target == ErrSourceExists
}

// NotebookErrors lists every notebook error, so tests can check the wording of each one.
var NotebookErrors = []error{
	ErrNotNotebook, ErrPageChanged, ErrPageExists, ErrPageNotFound, ErrPageTooLarge,
	ErrPageUnsupported, ErrNotebookFull, ErrBadPageName, ErrBadTitle, ErrUnknownTemplate,
	ErrVersionNotFound, ErrResultKept, ErrResultRestored, ErrResultNotKept, ErrResultMissing, ErrResultUnsupported, ErrKeepPathsChanged,
	ErrChangesClash, ErrPagesChangedSince, ErrResultSuperseded, ErrNoClash, ErrResultReleased,
	ErrResultHandled, ErrSettledElsewhere, ErrKeepBothTooLong, ErrBadSourceName, ErrSourceMissing,
	ErrSourceTooLarge, ErrSourceUnsupported, ErrSourceWordLocked, ErrSourceWordUnreadable, ErrSourceWordTooLarge, ErrSourceExists, ErrSourceKindMismatch, ErrSourceUploadTooLarge,
	ErrSourceUploadLost, ErrSourceUploadsBusy,
	ErrBadPictureName, ErrPictureKind, ErrPictureTooLarge, ErrPictureMissing, ErrPictureUnsupported,
	ErrPicturesFull, ErrPicturesNoRoom, ErrPictureUploadsBusy,
}

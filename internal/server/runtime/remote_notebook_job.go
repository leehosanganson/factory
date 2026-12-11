package runtime

import (
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// notebookFolderProject reports whether the projects folder holds alias as a
// ready notebook. The Worker reads the notebook's own metadata file, so a flag
// in the request can never make a project a notebook. Any error means it is not one.
func notebookFolderProject(root, alias string) bool {
	folder, err := openProjectsFolder(root)
	if err != nil {
		return false
	}
	_, ok, err := folder.ReadNotebookMeta(alias)
	return err == nil && ok
}

// notebookTaskPrompt puts the notebook preamble before the person's request.
// The page name matches projectsfolder's page pattern: the job's 8-character
// short ID is lowercase hex, and the short name uses only lowercase letters, digits and dashes.
func notebookTaskPrompt(jobID, task string) string {
	shortID := jobID[:8]
	var preamble strings.Builder
	preamble.WriteString("You are a colleague working in this person's notebook. A notebook is a folder of Markdown pages, and the pages are under pages/. You may read any page in the notebook.\n\n")
	preamble.WriteString("When you add new material, put it in a new page named pages/" + shortID + "-<short-name>.md. The short name is at most 60 characters, uses only lowercase letters, digits and dashes, and starts with a letter or digit. When you are asked to change existing text, edit that text in place in its page instead of adding a copy.\n\n")
	preamble.WriteString("Cite a source for each fact you add, such as a title and link. Write in plain language. Keep your work to Markdown pages under pages/, and do not create any other files.\n\n")
	preamble.WriteString("The person's request follows.\n\n")
	return preamble.String() + task
}

// notebookCheckPlan runs no checks for a notebook job, and records why, so the
// evidence neither reports a missing test run nor reads as a failure.
func notebookCheckPlan() remoteCheckPlan {
	return remoteCheckPlan{limitation: restjobs.LimitationNotebookChecksSkipped}
}

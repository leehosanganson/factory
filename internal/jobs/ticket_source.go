package restjobs

type TicketSource int

const (
	WaitForFiles TicketSource = iota
	ProjectFiles
	KeptFiles
	PublishedFiles
	BuilderFiles
	NotebookFollowupFiles
	NotebookResultFiles
)

type TicketProject int

const (
	ConfiguredProject TicketProject = iota
	NotesProject
	FolderProject
	GitLinkProject
	GitHubProject
)

// TicketStart describes the files a Worker can use, not the number of
// messages on a ticket. Position 1 means no earlier run kept a folder.
type TicketStart struct {
	Project   TicketProject
	Position  int
	Review    *StepReview
	Published bool
	Away      bool
	Fresh     bool
}

// Source is shared by the Controller and Worker. A fresh start can leave
// ordinary work behind, but cannot manufacture a change for a Check.
func (s TicketStart) Source() TicketSource {
	if s.Project == NotesProject {
		// Each note job has its own copy. Only Check opens the result itself.
		if s.Away || s.Fresh || s.Published {
			return WaitForFiles
		}
		if r := s.Review; r != nil {
			if r.Commit != "" || r.PendingBuild != "" || r.Branch != "" || r.Files && s.Position <= 1 {
				return WaitForFiles
			}
			if r.Files {
				return NotebookResultFiles
			}
			return ProjectFiles
		}
		if s.Position > 1 {
			return NotebookFollowupFiles
		}
		return ProjectFiles
	}
	if r := s.Review; r != nil {
		if r.Commit != "" || r.PendingBuild != "" || r.Branch != "" {
			return PublishedFiles
		}
		if s.Position <= 1 && !r.Files {
			return ProjectFiles
		}
		if s.Position <= 1 || s.Away || s.Fresh {
			return WaitForFiles
		}
		return BuilderFiles
	}
	if s.Published {
		return PublishedFiles
	}
	if s.Position <= 1 || s.Fresh {
		return ProjectFiles
	}
	if s.Away {
		return WaitForFiles
	}
	return KeptFiles
}

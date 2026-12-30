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
// messages on a ticket. Only non-disposable attempts can leave work.
type TicketStart struct {
	Project   TicketProject
	PriorWork bool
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
			if r.Commit != "" || r.PendingBuild != "" || r.Branch != "" || r.Files && !s.PriorWork {
				return WaitForFiles
			}
			if r.Files {
				return NotebookResultFiles
			}
			return ProjectFiles
		}
		if s.PriorWork {
			return NotebookFollowupFiles
		}
		return ProjectFiles
	}
	if r := s.Review; r != nil {
		if r.Commit != "" || r.PendingBuild != "" || r.Branch != "" {
			return PublishedFiles
		}
		if !s.PriorWork && !r.Files {
			return ProjectFiles
		}
		if !s.PriorWork || s.Away || s.Fresh {
			return WaitForFiles
		}
		return BuilderFiles
	}
	if s.Published {
		return PublishedFiles
	}
	if !s.PriorWork || s.Fresh {
		return ProjectFiles
	}
	if s.Away {
		return WaitForFiles
	}
	return KeptFiles
}

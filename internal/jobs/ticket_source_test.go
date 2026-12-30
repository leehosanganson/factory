package restjobs

import "testing"

func TestTicketSource(t *testing.T) {
	for _, project := range []struct {
		name                              string
		kind                              TicketProject
		work, check, unchanged, confirmed TicketSource
	}{
		{"notes", NotesProject, NotebookFollowupFiles, NotebookResultFiles, ProjectFiles, WaitForFiles},
		{"folder", FolderProject, KeptFiles, BuilderFiles, BuilderFiles, ProjectFiles},
		{"public Git", GitLinkProject, KeptFiles, BuilderFiles, BuilderFiles, ProjectFiles},
		{"GitHub", GitHubProject, KeptFiles, BuilderFiles, BuilderFiles, ProjectFiles},
	} {
		for _, job := range []struct {
			name  string
			check bool
		}{
			{"Build", false}, {"Check", true}, {"Check again", true},
			{"ordinary work", false}, {"correction", false}, {"answer", false},
			{"answer to Check", true}, {"Stop and send during Build", false},
			{"Stop and send during Check", true}, {"after skip", false},
		} {
			t.Run(project.name+"/"+job.name, func(t *testing.T) {
				here, quiet, confirmed := project.work, project.work, project.confirmed
				if job.check {
					here, quiet, confirmed = project.check, project.unchanged, WaitForFiles
				}
				published := PublishedFiles
				if project.kind == NotesProject {
					published = WaitForFiles
				}
				for _, place := range []struct {
					name    string
					start   TicketStart
					changed bool
					want    TicketSource
				}{
					{"none", TicketStart{}, false, ProjectFiles},
					{"saved answer only", TicketStart{PriorWork: true}, false, quiet},
					{"no changes", TicketStart{PriorWork: true}, false, quiet},
					{"edited", TicketStart{PriorWork: true}, true, here},
					{"deleted", TicketStart{PriorWork: true}, true, here},
					{"image", TicketStart{PriorWork: true}, true, here},
					{"unsent elsewhere", TicketStart{PriorWork: true, Away: true}, true, WaitForFiles},
					{"published", TicketStart{PriorWork: true, Away: true, Published: true}, true, published},
					{"confirmed", TicketStart{PriorWork: true, Away: true, Fresh: true}, true, confirmed},
				} {
					start := place.start
					start.Project = project.kind
					if job.check {
						start.Review = &StepReview{Files: place.changed}
						if start.Published {
							start.Review.Commit = "pinned"
							start.Published = false
						}
					}
					if got := start.Source(); got != place.want {
						t.Errorf("%s: got %d, want %d", place.name, got, place.want)
					}
				}
			})
		}
	}
}

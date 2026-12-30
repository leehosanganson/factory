package restjobs

import "testing"

func TestTicketSource(t *testing.T) {
	const project, kept, published, builder, wait = ProjectFiles, KeptFiles, PublishedFiles, BuilderFiles, WaitForFiles
	for _, row := range []struct {
		name                                string
		check                               bool
		none, here, away, review, confirmed TicketSource
	}{
		{"Build", false, project, kept, wait, published, project},
		{"Check", true, project, builder, wait, published, wait},
		{"Check again", true, project, builder, wait, published, wait},
		{"ordinary work", false, project, kept, wait, published, project},
		{"correction", false, project, kept, wait, published, project},
		{"answer", false, project, kept, wait, published, project},
		{"answer to Check", true, project, builder, wait, published, wait},
		{"Stop and send during Build", false, project, kept, wait, published, project},
		{"Stop and send during Check", true, project, builder, wait, published, wait},
		{"after skip", false, project, kept, wait, published, project},
	} {
		t.Run(row.name, func(t *testing.T) {
			for _, place := range []struct {
				name  string
				start TicketStart
				want  TicketSource
			}{
				{"none", TicketStart{Position: 1}, row.none},
				{"here", TicketStart{Position: 3}, row.here},
				{"unsent elsewhere", TicketStart{Position: 3, Away: true}, row.away},
				{"published", TicketStart{Position: 3, Away: true, Published: true}, row.review},
				{"confirmed", TicketStart{Position: 3, Away: true, Fresh: true}, row.confirmed},
			} {
				start := place.start
				if row.check {
					start.Review = &StepReview{Files: start.Position > 1}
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

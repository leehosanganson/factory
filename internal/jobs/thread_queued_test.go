package restjobs

import "testing"

func TestThreadQueuedOnlyWhenLatestJobWaits(t *testing.T) {
	tests := []struct {
		name string
		jobs []Snapshot
		want bool
	}{
		{name: "no jobs", want: false},
		{name: "only job queued", jobs: []Snapshot{{Status: StatusQueued}}, want: true},
		{name: "follow-up queued behind finished job", jobs: []Snapshot{{Status: StatusSucceeded}, {Status: StatusQueued}}, want: true},
		{name: "latest job running", jobs: []Snapshot{{Status: StatusQueued}, {Status: StatusRunning}}, want: false},
		{name: "latest job finished", jobs: []Snapshot{{Status: StatusQueued}, {Status: StatusSucceeded}}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ThreadQueued(tt.jobs); got != tt.want {
				t.Fatalf("ThreadQueued() = %v; want %v", got, tt.want)
			}
		})
	}
}

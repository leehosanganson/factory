package runtime

import (
	"testing"
	"time"
)

// The Worker drops a delivered folder action that waited more than two minutes, and
// runs one that waited less.
func TestFolderActionOlderThanTwoMinutesIsDroppedUnrun(t *testing.T) {
	for _, tc := range []struct {
		queuedMS int64
		expired  bool
	}{
		{queuedMS: 0, expired: false},
		{queuedMS: (2 * time.Minute).Milliseconds(), expired: false},
		{queuedMS: (2*time.Minute + time.Millisecond).Milliseconds(), expired: true},
		{queuedMS: (10 * time.Minute).Milliseconds(), expired: true},
	} {
		action := folderActionDelivery{ID: "a", Kind: "apply", Name: "site", QueuedMS: tc.queuedMS}
		if got := folderActionExpiredForWorker(action); got != tc.expired {
			t.Errorf("queued %dms: expired = %v, want %v", tc.queuedMS, got, tc.expired)
		}
	}
}

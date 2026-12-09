package restapi

import (
	"testing"
	"time"
)

// intakeNextDelay adds jitter below intakePollJitter to a base that doubles per
// failure and stops at intakeMaxBackoff, so repeated failures never spin or overflow.
func TestIntakeNextDelayBacksOffWithBoundedJitter(t *testing.T) {
	cases := []struct {
		failures int
		base     time.Duration
	}{
		{0, time.Minute},
		{1, time.Minute},
		{2, 2 * time.Minute},
		{3, 4 * time.Minute},
		{4, 8 * time.Minute},
		{5, intakeMaxBackoff},
		{6, intakeMaxBackoff},
		{1000, intakeMaxBackoff},
	}
	for _, tc := range cases {
		seen := map[time.Duration]bool{}
		for range 200 {
			delay := intakeNextDelay(tc.failures)
			if delay < tc.base || delay >= tc.base+intakePollJitter {
				t.Fatalf("failures=%d delay=%s; want in [%s, %s)", tc.failures, delay, tc.base, tc.base+intakePollJitter)
			}
			seen[delay] = true
		}
		if len(seen) < 2 {
			t.Fatalf("failures=%d produced no jitter across 200 samples", tc.failures)
		}
	}
}

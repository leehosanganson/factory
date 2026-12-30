package runtime

import (
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
)

type heartbeatStep struct {
	Conflict string `json:"conflict,omitempty"`
	Code     string `json:"code"`
	AgeMS    int64  `json:"age_ms"`
}

// One slot per negotiated attempt. Never wait for the network on the output reader.
type attemptSteps struct {
	mu       sync.Mutex
	changed  chan struct{}
	code     string
	conflict string
	at       time.Time
	thinking time.Time
}

func (s *attemptSteps) review(code, file string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code, s.conflict, s.at, s.thinking = code, file, time.Now(), time.Time{}
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *attemptSteps) record(code string) {
	if s == nil || !harness.ValidStep(code) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == "updating" || s.code == "checking" {
		return
	}
	if code == harness.StepThinking && s.code != "" && s.code != code {
		s.thinking = time.Now()
		return
	}
	s.thinking = time.Time{}
	if s.code != code {
		select {
		case s.changed <- struct{}{}:
		default:
		}
	}
	s.code, s.at = code, time.Now()
}

func (s *attemptSteps) take() *heartbeatStep {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.changed:
	default:
	}
	if !s.thinking.IsZero() && time.Since(s.thinking) >= 5*time.Second {
		s.code, s.at, s.thinking = harness.StepThinking, s.thinking, time.Time{}
	}
	if s.at.IsZero() {
		return nil
	}
	step := &heartbeatStep{Conflict: s.conflict, Code: s.code, AgeMS: time.Since(s.at).Milliseconds()}
	s.at = time.Time{}
	return step
}

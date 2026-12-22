package restapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// Server-sent event frame helpers. They hold no stream state: each stream passes its own lifetime
// deadline and keeps its own concurrency cap, so a second stream can reuse them. Each write still
// waits at most eventStreamWriteTimeout.

func writeStreamHeartbeat(w http.ResponseWriter, controller *http.ResponseController, streamDeadline time.Time) error {
	return writeStreamFrame(w, controller, streamDeadline, ": heartbeat\n\n")
}

func writeStreamControl(w http.ResponseWriter, controller *http.ResponseController, streamDeadline time.Time, event, data string) error {
	return writeStreamFrame(w, controller, streamDeadline, fmt.Sprintf("event: %s\ndata: %s\n\n", event, data))
}

func setStreamWriteDeadline(controller *http.ResponseController, streamDeadline time.Time) error {
	writeDeadline := time.Now().Add(eventStreamWriteTimeout)
	if streamDeadline.Before(writeDeadline) {
		writeDeadline = streamDeadline
	}
	if !time.Now().Before(writeDeadline) {
		return context.DeadlineExceeded
	}
	if err := controller.SetWriteDeadline(writeDeadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

func writeStreamFrame(w http.ResponseWriter, controller *http.ResponseController, streamDeadline time.Time, frame string) error {
	if err := setStreamWriteDeadline(controller, streamDeadline); err != nil {
		return err
	}
	_, writeErr := io.WriteString(w, frame)
	if writeErr == nil {
		writeErr = controller.Flush()
	}
	return errors.Join(writeErr, clearStreamWriteDeadline(controller))
}

func clearStreamWriteDeadline(controller *http.ResponseController) error {
	if err := controller.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// streamSlots caps the open streams of one kind, for the process and for each person.
type streamSlots struct {
	open chan struct{}

	mu     sync.Mutex
	people map[string]int
}

func newStreamSlots() *streamSlots {
	return &streamSlots{open: make(chan struct{}, liveStreamConcurrency), people: map[string]int{}}
}

// acquire takes a slot for principal, or reports false when the process or the person is at the cap.
func (s *streamSlots) acquire(principal string) (release func(), ok bool) {
	open := s.open
	select {
	case open <- struct{}{}:
	default:
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.people[principal] >= liveStreamsPerPerson {
		<-open
		return nil, false
	}
	s.people[principal]++
	return func() {
		s.mu.Lock()
		if s.people[principal]--; s.people[principal] <= 0 {
			delete(s.people, principal)
		}
		s.mu.Unlock()
		<-open
	}, true
}

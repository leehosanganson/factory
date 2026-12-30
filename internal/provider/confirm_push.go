package restprovider

import (
	"context"
	"errors"
	"time"
)

const confirmWindow = 20 * time.Second

var errPreviousHead = errors.New("review still shows the previous commit")

// Only reads can be repeated. Share one deadline across snapshots, without
// shortening the caller's timeout for a description edit between them.
func confirmPush(ctx context.Context, deadline time.Time, read func(context.Context) error) error {
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for delay := 250 * time.Millisecond; ; delay = min(delay*2, 4*time.Second) {
		if ctx.Err() != nil {
			return ErrUncertain
		}
		if err := read(ctx); err != errPreviousHead {
			return err
		}
		select {
		case <-ctx.Done():
			return ErrUncertain
		case <-time.After(delay):
		}
	}
}

func (g *GitHubPublisher) confirmedContinuation(ctx context.Context, r PublishRequest, deadline time.Time) (PullRequest, error) {
	var pr PullRequest
	err := confirmPush(ctx, deadline, func(ctx context.Context) error {
		var err error
		pr, err = g.readContinuation(ctx, r)
		switch {
		case err != nil:
			return ErrUncertain
		case pr.Head.SHA == r.Commit:
			return nil
		case pr.Head.SHA == r.PreviousCommit:
			return errPreviousHead
		default:
			return ErrUncertain
		}
	})
	return pr, err
}

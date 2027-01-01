package runtime

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	"github.com/leehosanganson/factory/internal/jobs"
)

func cleanFiles(ctx context.Context, done chan<- struct{}, files restjobs.FileRegistry, objects filestore.Store, logger *log.Logger, days int) {
	defer close(done)
	if objects == nil || files == nil {
		return
	}
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		now := time.Now()
		if registry, ok := files.(interface {
			ExpireCopies(context.Context, time.Time) error
		}); ok && days > 0 {
			if err := registry.ExpireCopies(ctx, now.Add(-time.Duration(days)*24*time.Hour)); err != nil && ctx.Err() == nil {
				logger.Print("warning: work copy cleanup failed; will retry tomorrow")
			}
		}
		if err := removeExpiredFiles(ctx, files, objects, now); err != nil && ctx.Err() == nil {
			logger.Print("warning: file store cleanup failed; will retry tomorrow")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type endedNotes interface{ DropEndedNotes(context.Context) error }

// dropEndedNotes runs at the start and then every so often: a server that stopped cannot remove what its agents left.
func dropEndedNotes(ctx context.Context, done chan<- struct{}, store restjobs.Store, logger *log.Logger, every time.Duration) {
	defer close(done)
	notes, ok := store.(endedNotes)
	if !ok {
		return
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if err := notes.DropEndedNotes(ctx); err != nil && ctx.Err() == nil {
			logger.Print("warning: cleanup of agents' note copies failed; will retry")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func removeExpiredFiles(ctx context.Context, files restjobs.FileRegistry, objects filestore.Store, now time.Time) error {
	keys, err := files.ExpiredFiles(ctx, now.Add(-7*24*time.Hour))
	if err == nil {
		err = removeFileBytes(ctx, objects, keys, files.ForgetFile)
	}
	if notes, ok := files.(restjobs.NoteStore); ok {
		keys, problem := notes.ExpiredNoteFiles(ctx, now)
		if problem == nil {
			problem = removeFileBytes(ctx, objects, keys, notes.ForgetNoteFile)
		}
		return errors.Join(err, problem)
	}
	return err
}

func removeFileBytes(ctx context.Context, objects filestore.Store, keys []string, forget func(context.Context, string) error) error {
	// A file that cannot be removed must not keep the others.
	var failed error
	for _, key := range keys {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := objects.Delete(ctx, key)
		if err == nil {
			err = forget(ctx, key)
		}
		if err != nil && failed == nil {
			failed = err
		}
	}
	return failed
}

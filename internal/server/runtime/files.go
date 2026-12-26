package runtime

import (
	"context"
	"log"
	"time"

	"github.com/leehosanganson/factory/internal/filestore"
	"github.com/leehosanganson/factory/internal/jobs"
)

func cleanFiles(ctx context.Context, done chan<- struct{}, files restjobs.FileRegistry, objects filestore.Store, logger *log.Logger) {
	defer close(done)
	if objects == nil || files == nil {
		return
	}
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		if err := removeExpiredFiles(ctx, files, objects, time.Now()); err != nil && ctx.Err() == nil {
			logger.Print("warning: file store cleanup failed; will retry tomorrow")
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
	if err != nil {
		return err
	}
	// A file that cannot be removed must not keep the others.
	var failed error
	for _, key := range keys {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := objects.Delete(ctx, key)
		if err == nil {
			err = files.ForgetFile(ctx, key)
		}
		if err != nil && failed == nil {
			failed = err
		}
	}
	return failed
}

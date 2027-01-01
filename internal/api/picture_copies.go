package restapi

import (
	"context"
	"sync"
	"time"
	"weak"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	// pictureCopyBytes bounds the pictures kept between the pieces of the copies being made, for the whole server.
	pictureCopyBytes = 32 << 20
	// pictureCopyKeep is how long a picture waits for the request for its next piece.
	pictureCopyKeep = 30 * time.Second
)

// pictureCopies reads a large picture from the file store once for all the pieces a Worker asks for, and for everyone who
// asks meanwhile. It knows nothing of who may have a picture: each request is checked, and names a stored file, before
// it gets here.
type pictureCopies struct {
	mu    sync.Mutex
	kept  map[string]*pictureCopy // by the key of the stored file
	bytes int64                   // of all in kept, also those still being read
}

type pictureCopy struct {
	file restjobs.NoteFile
	done chan struct{}
	data []byte
	err  error
	used time.Time
}

// read returns the picture's bytes, which the caller must not change.
func (c *pictureCopies) read(ctx context.Context, file restjobs.NoteFile, read func(context.Context, restjobs.NoteFile) ([]byte, error)) ([]byte, error) {
	if file.Size <= projectsfolder.MaxPictureReadBytes {
		return read(ctx, file)
	}
	c.mu.Lock()
	kept := c.kept[file.Key]
	switch {
	case kept == nil && !c.makeRoom(file.Size), kept != nil && (kept.file.SHA256 != file.SHA256 || kept.file.Size != file.Size):
		c.mu.Unlock()
		return read(ctx, file)
	case kept == nil:
		kept = &pictureCopy{file: file, done: make(chan struct{})}
		if c.kept == nil {
			c.kept = map[string]*pictureCopy{}
		}
		c.kept[file.Key] = kept
		c.bytes += file.Size
		// The others who wait need the picture also when the first one gives up.
		go c.fill(context.WithoutCancel(ctx), kept, read)
	}
	kept.used = time.Now()
	c.mu.Unlock()
	select {
	case <-kept.done:
		return kept.data, kept.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *pictureCopies) fill(ctx context.Context, kept *pictureCopy, read func(context.Context, restjobs.NoteFile) ([]byte, error)) {
	ctx, cancel := context.WithTimeout(ctx, pictureReadTimeout)
	defer cancel()
	kept.data, kept.err = read(ctx, kept.file)
	close(kept.done)
	if kept.err != nil {
		c.mu.Lock()
		c.drop(kept)
		c.mu.Unlock()
		return
	}
	c.expireAfter(pictureCopyKeep, kept)
}

// expireAfter looks at a picture again later. Its timer does not hold the bytes: they must go when the picture is dropped.
func (c *pictureCopies) expireAfter(wait time.Duration, kept *pictureCopy) {
	ref := weak.Make(kept)
	time.AfterFunc(wait, func() {
		if kept := ref.Value(); kept != nil {
			c.expire(kept)
		}
	})
}

func (c *pictureCopies) expire(kept *pictureCopy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if left := pictureCopyKeep - time.Since(kept.used); left > 0 && c.kept[kept.file.Key] == kept {
		c.expireAfter(left, kept)
		return
	}
	c.drop(kept)
}

// makeRoom drops the pictures unused for longest until size fits. One still being read stays. The caller holds c.mu.
func (c *pictureCopies) makeRoom(size int64) bool {
	for c.bytes+size > pictureCopyBytes {
		var oldest *pictureCopy
		for _, kept := range c.kept {
			select {
			case <-kept.done:
				if oldest == nil || kept.used.Before(oldest.used) {
					oldest = kept
				}
			default:
			}
		}
		if oldest == nil {
			return false
		}
		c.drop(oldest)
	}
	return true
}

// drop forgets a picture once. The caller holds c.mu.
func (c *pictureCopies) drop(kept *pictureCopy) {
	if c.kept[kept.file.Key] == kept {
		delete(c.kept, kept.file.Key)
		c.bytes -= kept.file.Size
	}
}

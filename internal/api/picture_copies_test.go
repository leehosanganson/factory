package restapi

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestPictureCopiesReadOnce(t *testing.T) {
	var c pictureCopies
	var reads atomic.Int32
	hold := make(chan struct{})
	read := func(_ context.Context, file restjobs.NoteFile) ([]byte, error) {
		reads.Add(1)
		<-hold
		return make([]byte, file.Size), nil
	}
	file := restjobs.NoteFile{Key: "a", SHA256: "sum", Size: 1 << 20}
	// The first one gives up; the others who wait still get the picture.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.read(gone, file, read); !errors.Is(err, context.Canceled) {
		t.Fatalf("a request that ended: %v", err)
	}
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			if data, err := c.read(t.Context(), file, read); err != nil || len(data) != 1<<20 {
				t.Errorf("%d bytes, %v", len(data), err)
			}
		})
	}
	close(hold)
	wait.Wait()
	if reads.Load() != 1 {
		t.Errorf("read %d times", reads.Load())
	}
	// A file with the same key and other bytes is not answered from memory.
	other := file
	other.SHA256 = "another"
	if _, err := c.read(t.Context(), other, read); err != nil || reads.Load() != 2 {
		t.Errorf("%d reads, %v", reads.Load(), err)
	}
}

// A picture that made room for another must not stay in memory until its time is over.
func TestPictureCopiesLetGoOfBytes(t *testing.T) {
	var c pictureCopies
	var mu sync.Mutex
	var made []weak.Pointer[byte]
	read := func(_ context.Context, file restjobs.NoteFile) ([]byte, error) {
		data := make([]byte, file.Size)
		mu.Lock()
		defer mu.Unlock()
		made = append(made, weak.Make(&data[0]))
		return data, nil
	}
	for i := range 12 {
		if _, err := c.read(t.Context(), restjobs.NoteFile{Key: fmt.Sprint(i), Size: 10 << 20}, read); err != nil {
			t.Fatal(err)
		}
	}
	var held int
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		runtime.GC()
		held = 0
		for _, data := range made {
			if data.Value() != nil {
				held++
			}
		}
		if held <= 3 || time.Now().After(deadline) {
			break
		}
	}
	if held > 3 {
		t.Fatalf("%d pictures are in memory", held)
	}
	runtime.KeepAlive(&c)
}

func TestPictureCopiesBoundMemory(t *testing.T) {
	var c pictureCopies
	read := func(_ context.Context, file restjobs.NoteFile) ([]byte, error) { return make([]byte, file.Size), nil }
	for i := range 12 {
		if _, err := c.read(t.Context(), restjobs.NoteFile{Key: fmt.Sprint(i), Size: 10 << 20}, read); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.kept) != 3 || c.bytes != 30<<20 || c.kept["11"] == nil {
		t.Fatalf("%d pictures with %d bytes are kept", len(c.kept), c.bytes)
	}
	// Unused pictures go, and one that was just used stays.
	c.kept["10"].used = time.Now().Add(-2 * pictureCopyKeep)
	c.expire(c.kept["10"])
	c.expire(c.kept["11"])
	if c.kept["10"] != nil || c.kept["11"] == nil || c.bytes != 20<<20 {
		t.Fatalf("%d pictures with %d bytes are kept", len(c.kept), c.bytes)
	}
	// With no room left, a picture is read for its own request only.
	hold := make(chan struct{})
	defer close(hold)
	slow := func(context.Context, restjobs.NoteFile) ([]byte, error) { <-hold; return nil, errors.New("stopped") }
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for i := range 3 {
		_, _ = c.read(gone, restjobs.NoteFile{Key: fmt.Sprint("slow", i), Size: 10 << 20}, slow)
	}
	if data, err := c.read(t.Context(), restjobs.NoteFile{Key: "last", Size: 10 << 20}, read); err != nil || len(data) != 10<<20 || c.kept["last"] != nil || c.bytes > pictureCopyBytes {
		t.Fatalf("%d bytes, %v; %d are kept", len(data), err, c.bytes)
	}
}

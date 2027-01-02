package runtime

import (
	"errors"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// lockNativeWorker keeps two native-harness Workers from sharing one state directory.
func lockNativeWorker() (*os.File, error) {
	base, err := ServerResultsBase()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(base, "native-worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("Worker state is already in use")
	}
	// All note runs require this native Worker lock. Never sweep before taking it.
	if err := removeWorkingTree(filepath.Join(base, workingNotesRoot)); err != nil {
		file.Close()
		return nil, errors.New("could not remove earlier working notes")
	}
	if removeReplyCopies(base) != nil {
		log.Print("some copies of earlier replies and checks could not be removed from the Worker's results folder")
	}
	return file, nil
}

// removeReplyCopies removes the project copies of replies and checks that a crash left. They belong to no later run.
func removeReplyCopies(base string) error {
	copies, err := filepath.Glob(filepath.Join(base, "reply-*"))
	if err != nil {
		return err
	}
	more, err := filepath.Glob(filepath.Join(base, "*", "replies", "*"))
	for _, copy := range append(copies, more...) {
		err = errors.Join(err, removeReplyCopy(copy))
	}
	return err
}

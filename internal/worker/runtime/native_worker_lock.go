package runtime

import (
	"errors"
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
	return file, nil
}

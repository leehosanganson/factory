package harness

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// ReadAgentFile reads at most limit bytes of a regular file in a folder an agent can write: a worktree or a Thread's
// state. A link that leads out of the folder, and a pipe that would block the Worker, are refused.
func ReadAgentFile(dir, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return io.ReadAll(io.LimitReader(file, limit))
}

// WriteStateFile writes a file in a Thread's state folder without following a link already there. An agent that ran
// in the host sandbox can leave a link at the same name, so the old entry is removed first and the file is created
// exclusively.
func WriteStateFile(path string, data []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

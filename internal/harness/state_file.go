package harness

import (
	"errors"
	"os"
)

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

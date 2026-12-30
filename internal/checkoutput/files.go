package checkoutput

import (
	"os"
	"path/filepath"
)

// Environment gives each command its own copy of the original snapshot. An
// empty variable means the list is unavailable, not that nothing changed.
func Environment(env []string, root string, paths []byte, readErr error) ([]string, string, func()) {
	list, marker := "", ""
	dir, err := os.MkdirTemp(root, "check-")
	if err == nil {
		marker = filepath.Join(dir, "skipped")
		name := filepath.Join(dir, "changed-files")
		if readErr == nil && os.WriteFile(name, paths, 0600) == nil {
			list = name
		}
	}
	return append(env, "FACTORY_CHANGED_FILES="+list, "FACTORY_CHECK_SKIPPED="+marker), marker, func() { os.RemoveAll(dir) }
}

// Skipped reports whether a check that ended well says it had nothing to do, by
// making the folder named in FACTORY_CHECK_SKIPPED. An exit code cannot say it:
// other programs use every code for their own failures.
func Skipped(code int, marker string) bool {
	if code != 0 || marker == "" {
		return false
	}
	info, err := os.Lstat(marker)
	return err == nil && info.IsDir()
}

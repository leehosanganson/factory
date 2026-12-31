package projectsfolder

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// MergeNoteText runs Git's normal text merge, as for a folder Keep, without creating a repository.
// A nil result without an error means the reviewer must choose. Never return conflict markers.
func MergeNoteText(ctx context.Context, original, current, proposed string) (*string, error) {
	switch {
	case current == original || current == proposed:
		return &proposed, nil
	case proposed == original:
		return &current, nil
	}
	dir, err := os.MkdirTemp("", "note-merge-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	for name, body := range map[string]string{"current": current, "original": original, "proposed": proposed} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			return nil, err
		}
	}
	text, err := gitRunRaw(ctx, dir, "merge-file", "-p", "current", "original", "proposed")
	if err != nil {
		// merge-file exits with the number of conflicts, capped at 127, or a negative value on error.
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() <= 127 && text != "" {
			return nil, nil
		}
		return nil, err
	}
	if len(text) > MaxPageBytes {
		return nil, nil
	}
	return &text, nil
}

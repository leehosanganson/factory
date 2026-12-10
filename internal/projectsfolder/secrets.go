package projectsfolder

import (
	"context"
	"path"
	"strings"
)

// secretNames are file-name patterns that look like secrets. They match the
// same files the .gitignore written by SetUp leaves out.
var secretNames = []string{".env", ".env.*", "*.pem", "id_*", ".npmrc"}

// secretDirs are directory names whose contents are treated as secrets.
var secretDirs = []string{".aws"}

// isSecretPath reports whether a tracked path (slash-separated, relative to the
// project) looks like a secret.
func isSecretPath(name string) bool {
	parts := strings.Split(name, "/")
	base := parts[len(parts)-1]
	for _, pattern := range secretNames {
		if ok, _ := path.Match(pattern, base); ok {
			return true
		}
	}
	for _, dir := range parts[:len(parts)-1] {
		for _, secretDir := range secretDirs {
			if dir == secretDir {
				return true
			}
		}
	}
	return false
}

// TrackedSecrets lists the files in HEAD's tree that look like secrets. Factory
// never removes them or rewrites history; a project with any is not offered for
// requests until they are removed from version control.
func (f *Folder) TrackedSecrets(ctx context.Context, name string) ([]string, error) {
	dir, err := f.versionedProject(name)
	if err != nil {
		return nil, err
	}
	out, err := git(ctx, dir, "ls-tree", "-r", "-z", "--name-only", "HEAD", "--")
	if err != nil {
		return nil, ErrUnsupportedLayout
	}
	var found []string
	for _, entry := range strings.Split(out, "\x00") {
		if entry != "" && isSecretPath(entry) {
			found = append(found, entry)
		}
	}
	return found, nil
}

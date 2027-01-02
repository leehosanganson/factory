package runtime

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"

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

var (
	// replyFolderPattern is a folder of runThreadReply or of restprovider.GitFetchCheck.
	replyFolderPattern = regexp.MustCompile(`^reply-(source-)?[0-9]+$`)
	// aliasDirectoryPattern is a name that AliasDirectory makes. Connected projects are in a folder "projects" beside it.
	aliasDirectoryPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// removeReplyCopies removes the project copies of replies and checks that a crash left. They belong to no later run.
// It removes only real folders with a name that Factory made, and follows no link.
func removeReplyCopies(base string) error {
	remove := func(dir string, name *regexp.Regexp) error {
		found, err := foldersIn(dir, name)
		for _, name := range found {
			err = errors.Join(err, removeReplyCopy(filepath.Join(dir, name)))
		}
		return err
	}
	err := remove(base, replyFolderPattern)
	projects, listErr := foldersIn(base, aliasDirectoryPattern)
	err = errors.Join(err, listErr)
	for _, project := range projects {
		replies := filepath.Join(base, project, "replies")
		if info, statErr := os.Lstat(replies); statErr == nil && info.IsDir() {
			err = errors.Join(err, remove(replies, remoteWorkerJobIDPattern))
		}
	}
	return err
}

// foldersIn lists the real folders in dir whose name matches.
func foldersIn(dir string, name *regexp.Regexp) ([]string, error) {
	entries, err := os.ReadDir(dir)
	var found []string
	for _, entry := range entries {
		if entry.IsDir() && name.MatchString(entry.Name()) {
			found = append(found, entry.Name())
		}
	}
	return found, err
}

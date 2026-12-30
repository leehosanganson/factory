package restworkspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

var ErrFreshSpace = errors.New("not enough free space for a fresh ticket copy")

// Leave room for the agent and for recovery. Kept checkouts are never swept.
var freshStatfs = unix.Statfs

func CheckFreshSpace(root string) error {
	var stat unix.Statfs_t
	if err := freshStatfs(root, &stat); err != nil {
		return err
	}
	const reserve = 1 << 30
	block := uint64(stat.Bsize)
	if stat.Bsize <= 0 || uint64(stat.Bavail) < (reserve+block-1)/block {
		return ErrFreshSpace
	}
	return nil
}

var preparationName = regexp.MustCompile(`^\.preparing-([0-9a-f-]{36})-([0-9a-f-]{36})-[0-9]+$`)

// The ticket lock covers publication. The directory lock also excludes a startup
// sweep while the review clone or the private checkout is in use.
type Preparation struct {
	Root             string
	threads, id, job string
	lock             *os.File
}

func lockPreparation(path string) (*os.File, string, error) {
	if err := verifyProtectedDir(path); err != nil {
		return nil, "", err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, "", err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, "", err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, "", err
	}
	dev, ino, err := identityOf(info)
	if err != nil || !identityMatches(path, dev, ino) {
		f.Close()
		return nil, "", errors.New("preparation directory changed")
	}
	return f, filepath.Join(path, fmt.Sprintf(".factory-%d-%d", dev, ino)), nil
}

// CleanPreparations removes only the marked payload. A stop before the marker
// is created or after it is removed can leave an empty, untrusted envelope.
func CleanPreparations(threads, ticket string) error {
	if err := verifyProtectedDir(threads); err != nil {
		return err
	}
	entries, err := os.ReadDir(threads)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		match := preparationName.FindStringSubmatch(entry.Name())
		if !entry.IsDir() || match == nil || !validJobID(match[1]) || !validJobID(match[2]) || ticket != "" && ticket != match[1] {
			continue
		}
		path := filepath.Join(threads, entry.Name())
		lock, root, e := lockPreparation(path)
		if e != nil {
			continue
		}
		if verifyProtectedDir(root) == nil {
			p := Preparation{Root: root, lock: lock}
			err = errors.Join(err, p.Close())
		} else {
			lock.Close()
		}
	}
	return err
}

func BeginFreshTicket(threads, id, job string) (*Preparation, error) {
	if !validJobID(id) || !validJobID(job) || id == job || !filepath.IsAbs(threads) || filepath.Clean(threads) != threads {
		return nil, errors.New("invalid fresh ticket path or job ID")
	}
	if err := mkdirProtected(threads); err != nil {
		return nil, err
	}
	if err := CleanPreparations(threads, id); err != nil {
		return nil, err
	}
	if err := CheckFreshSpace(threads); err != nil {
		return nil, err
	}
	path, err := os.MkdirTemp(threads, ".preparing-"+id+"-"+job+"-")
	if err != nil {
		return nil, err
	}
	lock, root, err := lockPreparation(path)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	if err := os.Mkdir(root, 0700); err != nil {
		lock.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return &Preparation{Root: root, threads: threads, id: id, job: job, lock: lock}, nil
}

func (p *Preparation) Close() error {
	lock := p.lock
	if lock == nil {
		return nil
	}
	p.lock = nil
	defer lock.Close()
	path := filepath.Dir(p.Root)
	info, err := lock.Stat()
	if err != nil || !samePathIdentity(path, info) || verifyProtectedDir(p.Root) != nil {
		return errors.New("preparation changed")
	}
	if err := verifyNoMounts(path); err != nil {
		return err
	}
	dev, ino, err := directoryIdentity(p.Root)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := deleteTree(root, path, filepath.Base(p.Root), dev, ino); err != nil {
		return err
	}
	return os.Remove(path)
}

// Publish installs the whole copy under the ticket lock. If the Worker dies
// between renames, the old copy is already safe and the next try sees a free name.
func (p *Preparation) Publish(ctx context.Context, ws Workspace, start int) (Workspace, error) {
	staged := filepath.Join(p.Root, p.id)
	if p.lock == nil || ws.JobID != p.id || ws.WorktreePath != filepath.Join(staged, "worktree") || verifyProtectedDir(p.Root) != nil || verifyProtectedDir(staged) != nil {
		return Workspace{}, errors.New("invalid prepared ticket")
	}
	if err := verifyExpectedWorkspace(staged); err != nil {
		return Workspace{}, err
	}
	if err := verifyProtectedFile(filepath.Join(staged, sourceRevisionName)); err != nil {
		return Workspace{}, err
	}
	if start > 0 {
		f, err := os.OpenFile(filepath.Join(staged, ticketStartName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return Workspace{}, err
		}
		_, err = f.WriteString(strconv.Itoa(start))
		if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
			return Workspace{}, err
		}
	}
	if err := syncDirectory(staged); err != nil {
		return Workspace{}, err
	}
	if err := syncDirectory(p.Root); err != nil {
		return Workspace{}, err
	}
	if err := CheckFreshSpace(p.threads); err != nil {
		return Workspace{}, err
	}
	dir := filepath.Join(p.threads, p.id)
	kept := filepath.Join(p.threads, ".kept-"+p.id+"-"+p.job)
	_, err := os.Lstat(dir)
	exists := !errors.Is(err, os.ErrNotExist)
	if exists {
		if err := checkOldTicket(dir, p.id); err != nil {
			return Workspace{}, err
		}
		if _, err := os.Lstat(kept); !errors.Is(err, os.ErrNotExist) {
			return Workspace{}, errors.New("kept ticket name is unavailable")
		}
	}
	if err := ctx.Err(); err != nil {
		return Workspace{}, err
	}
	if exists {
		if err := os.Rename(dir, kept); err != nil {
			return Workspace{}, err
		}
	}
	if err := os.Rename(staged, dir); err != nil {
		if _, missing := os.Lstat(dir); exists && errors.Is(missing, os.ErrNotExist) {
			err = errors.Join(err, os.Rename(kept, dir))
		}
		return Workspace{}, err
	}
	ws.WorktreePath = filepath.Join(dir, "worktree")
	ws.StatePath = filepath.Join(dir, "state")
	ws.OutputPath = filepath.Join(dir, "output")
	return ws, nil
}

const ticketStartName = ".ticket-start"

var ErrTicketIdentity = errors.New("ticket checkout has no source identity")

// TicketStart returns zero for an unknown start, not evidence of an older copy.
func TicketStart(threads, id string) (int, error) {
	dir := filepath.Join(threads, id)
	if _, err := os.Lstat(dir); err != nil {
		return 0, err
	}
	if err := verifyProtectedDir(dir); err != nil {
		return 0, err
	}
	start := 0
	path := filepath.Join(dir, ticketStartName)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err := verifyProtectedFile(path); err != nil {
			return 0, err
		}
		data, err := readProtectedFile(path)
		if err != nil {
			return 0, err
		}
		start, err = strconv.Atoi(string(data))
		if err != nil || start <= 0 {
			return 0, errors.New("invalid ticket start")
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "worktree")); err != nil {
		return 0, err
	}
	if _, err := os.Lstat(filepath.Join(dir, sourceRevisionName)); errors.Is(err, os.ErrNotExist) {
		if err := checkOldTicket(dir, id); err != nil {
			return 0, err
		}
		return start, ErrTicketIdentity
	}
	return start, nil
}

func checkOldTicket(dir, id string) error {
	if err := verifyProtectedDir(dir); err != nil {
		return err
	}
	// Older Workers may have stopped before writing an identity. Preserve these
	// folders too, but never accept links or an unreadable identity as a retry.
	for _, name := range []string{"state", "output", "worktree", "worktree/.git"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := verifyWorktreeDir(path); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, sourceRevisionName)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	worktree := filepath.Join(dir, "worktree")
	if _, err := os.Lstat(worktree); errors.Is(err, os.ErrNotExist) {
		return verifyProtectedFile(filepath.Join(dir, sourceRevisionName))
	}
	if err := verifyPrivateRepository(worktree); err != nil {
		return err
	}
	_, err := new(Manager).readSourceRevision(dir, id, 0, worktree)
	return err
}

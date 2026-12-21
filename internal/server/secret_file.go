package restserver

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// secretFileRule describes, for error messages, the files OpenSecretFile accepts.
const secretFileRule = "a private, owner-readable regular file owned by the effective user, or a read-only root-owned file such as a Kubernetes Secret"

// ErrUnsafeSecretFile reports an operator secret file that fails the ownership
// and permission rules. It never names the path.
var ErrUnsafeSecretFile = errors.New("unsafe secret file")

// OpenSecretFile opens an operator-configured secret file for reading and
// returns it with the status of the opened descriptor. It accepts a private
// regular file owned by the effective user (mode within 0600, owner-readable),
// or a regular file owned by root that no group or other user can write, such
// as a Kubernetes Secret volume. A symbolic link as the final component is
// followed only to a root-owned file, so a planted link to a user-owned file
// is still refused. Checks use the opened descriptor, never the path, so the
// file cannot change between the check and the read. Errors never include the
// path or the content.
func OpenSecretFile(path string) (*os.File, os.FileInfo, error) {
	file, info, viaSymlink, err := openNoFollowOrLink(path)
	if err != nil {
		return nil, nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !secretFileAllowed(info.Mode(), stat.Uid, uint32(os.Geteuid()), viaSymlink) {
		_ = file.Close()
		return nil, nil, ErrUnsafeSecretFile
	}
	return file, info, nil
}

// openNoFollowOrLink opens path without blocking and reports whether its final
// component was a symbolic link that had to be followed. The returned status
// comes from the opened descriptor. Callers decide what a followed link may
// point to.
func openNoFollowOrLink(path string) (*os.File, os.FileInfo, bool, error) {
	viaSymlink := false
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		viaSymlink = true
		fd, err = unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return nil, nil, false, err
	}
	file := os.NewFile(uintptr(fd), "secret file")
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, false, ErrUnsafeSecretFile
	}
	return file, info, viaSymlink, nil
}

// secretFileAllowed applies the operator secret file rule to the status of an
// opened file. A root-owned regular file without group or other write access
// is accepted, directly or through a symbolic link; it may be world-readable
// because Kubernetes projects Secrets with mode 0644 by default. Otherwise the
// file must be reached without a link, owned by the effective user, readable
// by its owner and inaccessible to group and others.
func secretFileAllowed(mode os.FileMode, uid, euid uint32, viaSymlink bool) bool {
	if !mode.IsRegular() {
		return false
	}
	perm := mode.Perm()
	if uid == 0 && perm&0o022 == 0 {
		return true
	}
	return !viaSymlink && uid == euid && perm&^0o600 == 0 && perm&0o400 != 0
}

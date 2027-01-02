package runtime

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const checkDiskFull = "The computer has too little space to run this check."

var diskFullOutput = regexp.MustCompile(`(?i)\b(no space left on device|ENOSPC)\b`)

func checkCacheLimit(total int64) int64 {
	if limit, err := strconv.ParseInt(os.Getenv("FACTORY_CHECK_CACHE_BYTES"), 10, 64); err == nil && limit > 0 {
		return limit
	}
	return min(total/10, 8<<30)
}

func cacheSpace(dir *os.File) (total, free int64, err error) {
	var stat unix.Statfs_t
	err = unix.Fstatfs(int(dir.Fd()), &stat)
	return int64(stat.Blocks) * int64(stat.Bsize), int64(stat.Bavail) * int64(stat.Bsize), err
}

// Every check holds a shared lock on the common directory, not its project.
// Only an idle cache can be trimmed, even across Worker processes.
type checkCache struct {
	dir    *os.File
	space  func(*os.File) (int64, int64, error)
	warned bool
}

func openCheckCache(path string) (*checkCache, error) {
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	dir, err := os.OpenFile(path, unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	return &checkCache{dir: dir, space: cacheSpace}, nil
}

func (cache *checkCache) warn() {
	if !cache.warned {
		log.Print("check cache cleanup incomplete; will retry on the next run")
		cache.warned = true
	}
}

func (cache *checkCache) before(ctx context.Context) error {
	total, free, err := cache.space(cache.dir)
	if err != nil {
		cache.warn()
	} else if reserve := min(total/20, 2<<30); free < reserve {
		cache.clean(ctx, checkCacheLimit(total), reserve)
		_, free, err = cache.space(cache.dir)
		if err != nil {
			cache.warn()
		} else if free < reserve {
			return unix.ENOSPC
		}
	}
	return unix.Flock(int(cache.dir.Fd()), unix.LOCK_SH)
}

func (cache *checkCache) finish(ctx context.Context) {
	defer cache.dir.Close()
	total, _, err := cache.space(cache.dir)
	if err != nil {
		cache.warn()
		return
	}
	cache.clean(ctx, checkCacheLimit(total), 0)
}

func (cache *checkCache) clean(ctx context.Context, limit, reserve int64) {
	fd := int(cache.dir.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if !errors.Is(err, unix.EWOULDBLOCK) {
			cache.warn()
		}
		return
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	if err := cache.trim(ctx, limit, reserve); err != nil {
		cache.warn()
	}
}

type cacheEntry struct {
	path string
	size int64
	used time.Time
}

// Go treats an extracted module as complete once its directory exists.
// Never leave a partial module behind, or split the download metadata.
func cacheEntryPath(path string) string {
	parts := strings.Split(path, "/")
	start := 0
	if len(parts) > 1 && parts[1] == "go-mod" {
		start = 1
	}
	if parts[start] == "go-mod" {
		for index := start + 1; index < len(parts)-1; index++ {
			if (index == start+1 && parts[index] == "cache") || strings.Contains(parts[index], "@") {
				return strings.Join(parts[:index+1], "/")
			}
		}
	}
	return path
}

func (cache *checkCache) trim(ctx context.Context, limit, reserve int64) error {
	root, err := os.OpenRoot(cache.dir.Name())
	if err != nil {
		return err
	}
	defer root.Close()
	locked, err := cache.dir.Stat()
	if err != nil {
		return err
	}
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(locked, current) {
		return errors.New("check cache directory changed")
	}
	const discarded = ".discarded-module"
	if err := root.RemoveAll(discarded); err != nil {
		return err
	}
	var entries []*cacheEntry
	modules := make(map[string]*cacheEntry)
	var size int64
	err = fs.WalkDir(root.FS(), ".", func(path string, item fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if item.IsDir() {
			return nil
		}
		var stat unix.Stat_t
		if err := unix.Fstatat(int(cache.dir.Fd()), path, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		name := cacheEntryPath(path)
		entry := modules[name]
		if entry == nil {
			entry = &cacheEntry{path: name}
			entries = append(entries, entry)
			if name != path {
				modules[name] = entry
			}
		}
		entry.size += stat.Size
		size += stat.Size
		for _, stamp := range []unix.Timespec{stat.Atim, stat.Mtim} {
			if used := time.Unix(stamp.Unix()); used.After(entry.used) {
				entry.used = used
			}
		}
		return nil
	})
	if err != nil || (size <= limit && reserve == 0) {
		return err
	}
	slices.SortStableFunc(entries, func(left, right *cacheEntry) int { return left.used.Compare(right.used) })
	for _, entry := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if size < limit {
			if reserve == 0 {
				break
			}
			_, free, err := cache.space(cache.dir)
			if err != nil {
				return err
			}
			if free >= reserve {
				break
			}
		}
		if err := root.Chmod(filepath.Dir(entry.path), 0700); err != nil {
			return err
		}
		remove := entry.path
		if modules[entry.path] != nil {
			err = fs.WalkDir(root.FS(), entry.path, func(path string, item fs.DirEntry, err error) error {
				if err != nil || !item.IsDir() {
					return err
				}
				return root.Chmod(path, 0700)
			})
			if err != nil {
				return err
			}
			if err := root.Rename(entry.path, discarded); err != nil {
				return err
			}
			remove = discarded
		}
		if err := root.RemoveAll(remove); err != nil {
			return err
		}
		size -= entry.size
	}
	return nil
}

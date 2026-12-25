package filestore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Store interface {
	Put(context.Context, string, io.Reader, int64, string) error
	Get(context.Context, string) (io.ReadCloser, error)
	Delete(context.Context, string) error
	Check(context.Context) error
}

var (
	ErrNotFound = errors.New("file not found")
	errKey      = errors.New("invalid file key")
	errBody     = errors.New("incorrect file size or checksum")
	errFolder   = errors.New("file folder unavailable")
	validKey    = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func NewKey() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func copyChecked(ctx context.Context, w io.Writer, r io.Reader, size int64, sum string) error {
	if size < 0 {
		return errBody
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, size+1))
	if err != nil || n != size || fmt.Sprintf("%x", h.Sum(nil)) != sum {
		return errBody
	}
	return ctx.Err()
}

type folder string

const tempPrefix = ".factory-upload-"

// A younger partial upload can belong to another server that shares the folder, such as during an update.
const leftoverAge = time.Hour

func NewFolder(dir string) Store { return folder(dir) }

func (f folder) prepare() error {
	dir := string(f)
	if os.MkdirAll(dir, 0700) != nil {
		return errFolder
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || os.Chmod(dir, 0700) != nil {
		return errFolder
	}
	return nil
}

func (f folder) Check(ctx context.Context) error {
	if err := f.prepare(); err != nil {
		return err
	}
	entries, err := os.ReadDir(string(f))
	if err != nil {
		return errFolder
	}
	for _, e := range entries {
		if key, ok := strings.CutPrefix(e.Name(), tempPrefix); ok && validKey.MatchString(key) && e.Type().IsRegular() {
			if info, err := e.Info(); err != nil || time.Since(info.ModTime()) < leftoverAge {
				continue
			}
			if err := os.Remove(filepath.Join(string(f), e.Name())); err != nil && !os.IsNotExist(err) {
				return errFolder
			}
		}
	}
	return ctx.Err()
}
func (f folder) sync() error {
	dir, err := os.Open(string(f))
	if err != nil {
		return errFolder
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return errFolder
	}
	return nil
}
func (f folder) Put(ctx context.Context, key string, body io.Reader, size int64, sum string) error {
	if !validKey.MatchString(key) {
		return errKey
	}
	if err := f.prepare(); err != nil {
		return err
	}
	tmp, err := os.OpenFile(filepath.Join(string(f), tempPrefix+NewKey()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errFolder
	}
	defer os.Remove(tmp.Name())
	err = copyChecked(ctx, tmp, body, size, sum)
	if err == nil && tmp.Sync() != nil {
		err = errFolder
	}
	if tmp.Close() != nil {
		return errFolder
	}
	if err != nil {
		return err
	}
	if os.Rename(tmp.Name(), filepath.Join(string(f), key)) != nil {
		return errFolder
	}
	return f.sync()
}
func (f folder) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if !validKey.MatchString(key) {
		return nil, errKey
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := os.Open(filepath.Join(string(f), key))
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, errFolder
	}
	return file, nil
}
func (f folder) Delete(ctx context.Context, key string) error {
	if !validKey.MatchString(key) {
		return errKey
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err := os.Remove(filepath.Join(string(f), key))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errFolder
	}
	return f.sync()
}

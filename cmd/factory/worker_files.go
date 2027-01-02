package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/leehosanganson/factory/internal/server"
)

// Keep each previous inode until the replacement Worker has connected. Staging
// beside each destination works even when state and config use separate disks.
type workerFile struct {
	path         string
	data         []byte
	temp, backup string
	replaced     bool
}

func (f *workerFile) stage(private bool) error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if private {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			return fmt.Errorf("need a private directory at %s", dir)
		}
	}
	tmp, err := os.CreateTemp(dir, ".install-*")
	if err != nil {
		return err
	}
	f.temp = tmp.Name()
	_, err = tmp.Write(f.data)
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	info, err := os.Lstat(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace %s", f.path)
	}
	if err := os.Link(f.path, f.temp+".old"); err != nil {
		return err
	}
	f.backup = f.temp + ".old"
	return nil
}

func (f *workerFile) finish(rollback bool) error {
	if f.temp != "" {
		_ = os.Remove(f.temp)
	}
	if rollback && f.replaced {
		if f.backup != "" {
			return os.Rename(f.backup, f.path)
		}
		return os.Remove(f.path)
	}
	if f.backup != "" {
		return os.Remove(f.backup)
	}
	return nil
}

func (w workerService) install(cfg restserver.RemoteWorkerConfig, secret []byte, update bool) (err error) {
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	files := []workerFile{{path: w.secret, data: secret}, {path: w.config, data: body}, {path: w.unit, data: w.unitFile()}}
	serviceChanged := false
	defer func() {
		rollback := err != nil
		if rollback && serviceChanged {
			if !update {
				_, _ = w.systemctl("disable", "--now", workerUnit)
			} else {
				_, _ = w.systemctl("stop", workerUnit)
			}
		}
		for i := range files {
			err = errors.Join(err, files[i].finish(rollback))
		}
		if rollback && serviceChanged {
			_, reloadErr := w.systemctl("daemon-reload")
			err = errors.Join(err, reloadErr)
			if update {
				_, restartErr := w.systemctl("restart", workerUnit)
				err = errors.Join(err, restartErr)
			}
		}
	}()
	for i := range files {
		if err := files[i].stage(files[i].path != w.unit); err != nil {
			return err
		}
	}
	if _, err := restserver.LoadRemoteWorkerConfig(files[1].temp); err != nil {
		return err
	}
	for i := range files {
		if err := w.rename(files[i].temp, files[i].path); err != nil {
			return err
		}
		files[i].replaced = true
	}
	serviceChanged = true
	for _, args := range [][]string{{"daemon-reload"}, {"enable", workerUnit}, {"restart", workerUnit}} {
		if _, err := w.systemctl(args...); err != nil {
			return fmt.Errorf("systemctl --user %s failed; see %s", args[0], workerLog)
		}
	}
	if _, connected := w.connection(); !connected {
		return fmt.Errorf("Worker did not connect; see %s", workerLog)
	}
	return nil
}

func (w workerService) uninstall(hasUnit bool) error {
	if hasUnit {
		if _, err := w.systemctl("disable", "--now", workerUnit); err != nil {
			return fmt.Errorf("cannot stop and disable %s", workerUnit)
		}
	}
	secret, _ := restserver.LoadWebhookSecret(w.secret)
	joined := isJoinedKey(secret.Value()) || w.pendingJoin() != joining{}
	paths := []string{w.unit, w.config, w.secret, w.certificate(), w.pending()}
	for _, p := range []string{w.config, w.secret} {
		// Of an install or a join that was killed. They can hold a key.
		left, _ := os.ReadDir(filepath.Dir(p))
		for _, file := range left {
			if strings.HasPrefix(file.Name(), ".install-") {
				paths = append(paths, filepath.Join(filepath.Dir(p), file.Name()))
			}
		}
	}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if hasUnit {
		if _, err := w.systemctl("daemon-reload"); err != nil {
			return err
		}
	}
	for _, p := range []string{w.config, w.secret} {
		_ = os.Remove(filepath.Dir(p))
	}
	if joined {
		fmt.Fprintln(w.out, "Removed this computer's Worker and its key. Ask an admin to remove the computer from Factory too.")
		return nil
	}
	fmt.Fprintln(w.out, "Removed the host Worker. Lingering is unchanged because other services may need it.\nTo start the container Worker, remove COMPOSE_FILE from .env and run docker compose up -d.")
	return nil
}

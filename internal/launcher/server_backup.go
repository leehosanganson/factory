package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/leehosanganson/factory/internal/stackbackup"
)

func BackupServer(ctx context.Context, options stackbackup.BackupOptions) (string, error) {
	home, err := serverHome()
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(home); os.IsNotExist(err) {
		return "", errors.New("no server here; run factory install first")
	}
	options.Dir = home
	options.Installed = serverStack(ctx, home, options.Version, false)
	return stackbackup.Backup(ctx, options)
}

func RestoreServer(ctx context.Context, version string, options stackbackup.RestoreOptions) error {
	home, err := serverHome()
	if err != nil {
		return err
	}
	if _, err := os.Stat(home); options.RecoverOnly && os.IsNotExist(err) {
		return errors.New("there is no server here to recover")
	}
	if err := checkUpgrade(home); err != nil {
		return err
	}
	options.Dir = home
	options.Installed = serverStack(ctx, home, version, !options.RecoverOnly)
	return stackbackup.Restore(ctx, options)
}

func serverStack(ctx context.Context, home, version string, create bool) stackbackup.LoadInstallation {
	return func(saved stackbackup.Manifest) (stackbackup.Installation, error) {
		var target stackbackup.Installation
		if err := checkUpgrade(home); err != nil {
			return target, err
		}
		s, exists, err := loadInstallation(home)
		if err != nil {
			return target, err
		}
		if exists && create {
			if tag, err := s.targetTag(version); err != nil || tag != s.Tag {
				return target, fmt.Errorf("this server uses Factory %s; restore with the factory program of that version, or run factory server upgrade first", s.Tag)
			}
		}
		if !exists {
			if !create {
				return target, errors.New("no server here; run factory install first")
			}
			if strings.ContainsAny(home, "\n\r$\"'#") {
				return target, errors.New("choose a simple path for FACTORY_HOME without quotes, # or $")
			}
			s = newInstallation(home)
			if saved.Harness != "" {
				s.Harness = saved.Harness
			}
			options := Options{Home: home, Project: s.Project, Registry: s.Registry, ImageTag: s.Tag, Version: version, UIPort: os.Getenv("FACTORY_UI_PORT")}
			s.Tag, err = resolveSettings(options)
			if err != nil {
				return target, err
			}
			if err := s.checkDocker(ctx, false); err != nil {
				return target, err
			}
			s.Port, _, err = choosePort(options, "")
			if err != nil {
				return target, err
			}
			if err := os.Chmod(home, 0700); err != nil {
				return target, err
			}
			if err := s.save(); err != nil {
				return target, err
			}
			if err := writeDefinition(home, composeFileName); err != nil {
				return target, err
			}
		}
		return s.stack(), nil
	}
}

func (s installation) stack() stackbackup.Installation {
	session := &session{home: s.Home, dockerEnv: serverEnv()}
	// Until the first install after a restore there is no sandbox network.
	// The overlay requires its addresses even for Compose config and down.
	if readEnv(session.paths().env)["FACTORY_SANDBOX"] != "1" {
		s.Sandbox = "off"
	}
	c := s.runner(session, io.Discard)
	return stackbackup.Installation{Project: s.Project, Runtime: c.paths.runtime, Files: append([]string{composeFileName}, c.overlays...), Environment: c.environment(), Harness: s.Harness}
}

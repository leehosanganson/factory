package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/leehosanganson/factory/internal/localstack"
	"github.com/leehosanganson/factory/internal/stackbackup"
)

// Last remains available if another upgrade fails. Pending is never a
// manual rollback target until the new server can accept writes.
type upgradeRecord struct {
	Phase         string
	Pending, Last *checkpoint
	Files         []string
}

type checkpoint struct {
	Old         installation
	Definitions map[string][]byte
	Running     []string
	Dir, Backup string
	Saved       time.Time
}

func readUpgrade(home string) (upgradeRecord, error) {
	var u upgradeRecord
	data, err := os.ReadFile(filepath.Join(home, "upgrade.json"))
	if os.IsNotExist(err) {
		return u, nil
	}
	if err != nil || json.Unmarshal(data, &u) != nil || (u.Phase != "" && u.Pending == nil) {
		return u, errors.New("cannot read upgrade.json; check the server folder before starting")
	}
	for _, p := range []*checkpoint{u.Pending, u.Last} {
		if p != nil && (p.Old.Home != home || !projectPattern.MatchString(p.Old.Project) || !tagPattern.MatchString(p.Old.Tag) || !registryPattern.MatchString(p.Old.Registry)) {
			return u, errors.New("the upgrade record does not match this server")
		}
	}
	return u, nil
}

func (u *upgradeRecord) save(home, phase string) error {
	next := *u
	next.Phase = phase
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(home, "upgrade.json"), data, 0600); err != nil {
		return err
	}
	u.Phase = phase
	return nil
}

func checkUpgrade(home string) error {
	u, err := readUpgrade(home)
	if err == nil && u.Phase != "" {
		return u.interrupted()
	}
	return err
}

func (u upgradeRecord) interrupted() error {
	if u.Phase == "opening" {
		return errors.New("the new server may already be in use; run factory server upgrade to finish starting it")
	}
	return errors.New("the version change did not finish; run factory server rollback to recover")
}

func (s installation) targetTag(version string) (string, error) {
	tag := ""
	if !releaseVersion.MatchString(version) || strings.Contains(version, "dirty") {
		tag = os.Getenv("FACTORY_IMAGE_TAG")
	}
	return resolveSettings(Options{Home: s.Home, Registry: s.Registry, Project: s.Project, Version: version, ImageTag: tag})
}

func (c compose) definitions() []string { return append([]string{composeFileName}, c.overlays...) }
func (c compose) writeDefinitions() error {
	for _, name := range c.definitions() {
		if err := writeDefinition(c.paths.home, name); err != nil {
			return err
		}
	}
	return nil
}

func (s installation) runSaved(ctx context.Context, out io.Writer) error {
	session, err := serverSession(s.Home)
	if err != nil {
		return err
	}
	defer session.Close()
	if err := protectSecrets(session); err != nil {
		return err
	}
	if err := s.runner(session, io.Discard).run(ctx, upTimeout, "up", "--detach", "--wait", "--no-build"); err != nil {
		return errors.New("the server did not start; check Docker and the server logs")
	}
	fmt.Fprintf(out, "Factory %s is running at %s\n", s.Tag, s.address())
	return nil
}

func (s installation) running(ctx context.Context) ([]string, error) {
	var out bytes.Buffer
	session := &session{home: s.Home, dockerEnv: serverEnv()}
	if readEnv(session.paths().env)["FACTORY_SANDBOX"] != "1" {
		s.Sandbox = "off"
	}
	c := s.runner(session, &out)
	if err := c.run(ctx, downTimeout, "ps", "--services", "--status", "running"); err != nil {
		return nil, errors.New("cannot see whether the server is running; check Docker")
	}
	// Compose can add warnings, so keep only the names of our services.
	return slices.DeleteFunc(strings.Fields(out.String()), func(name string) bool {
		return !slices.Contains([]string{"postgres", "controller", "worker", "ui", "gateway"}, name)
	}), nil
}

func (s installation) changeVersion(ctx context.Context, action, version string, yes bool, out io.Writer) error {
	u, err := readUpgrade(s.Home)
	if err != nil {
		return err
	}
	if action == "rollback" {
		if u.Last == nil {
			return errors.New("there is no upgrade to undo")
		}
		fmt.Fprintf(out, "Going back to %s removes all changes since %s from the server. The newer data will be kept separately.\n", u.Last.Old.Tag, u.Last.Saved.Format(time.RFC3339))
		if !yes {
			return errors.New("to go back, run factory server rollback --yes")
		}
		old := u.Last.Old
		needed := imageRefs(old.Registry, old.Tag)
		if old.Sandbox == "on" {
			needed = append(needed, imageRef(old.Registry, "sandbox-agent", old.Tag))
		}
		for _, ref := range needed {
			if _, err := dockerValue(ctx, "image", "inspect", "--format", "{{.Id}}", ref); err != nil {
				return fmt.Errorf("cannot find the old image %s, so nothing was changed; check Docker, pull or build the image, then try again", ref)
			}
		}
		running, err := s.running(ctx)
		if err != nil {
			return err
		}
		// Go back to how the server is now, not to how it was at the upgrade.
		u.Last.Running = running
		u.Pending, u.Last = u.Last, nil
		if err := u.save(s.Home, "restoring"); err != nil {
			return err
		}
		return u.recover(ctx, s.Home, out)
	}
	next := s
	next.Tag, err = s.targetTag(version)
	if err != nil {
		return err
	}
	if next.Tag == s.Tag {
		fmt.Fprintf(out, "Factory already uses %s.\n", s.Tag)
		return nil
	}
	if releaseVersion.MatchString(s.Tag) && releaseVersion.MatchString(next.Tag) && semver.Compare(next.Tag, s.Tag) < 0 {
		return errors.New("this version is older; use factory server rollback instead")
	}
	if !s.Applied {
		return errors.New("finish setup with the installed version of factory install first")
	}
	if err := next.checkDocker(ctx, true); err != nil {
		return err
	}
	preflight := &session{home: s.Home, dockerEnv: serverEnv()}
	flags, err := next.prepareImages(ctx, preflight, false)
	if err != nil {
		return fmt.Errorf("cannot get the images for %s; check Docker and the registry", next.Tag)
	}
	// Compose also needs the database image. Never refresh a working database
	// image just to upgrade Factory.
	if _, err := dockerValue(ctx, "image", "inspect", "postgres:18"); err != nil {
		if os.Getenv("FACTORY_SKIP_PULL") == "1" || pullImage(ctx, "postgres:18", io.Discard, preflight) != nil {
			return errors.New("the PostgreSQL image is not available")
		}
	}
	session, err := serverSession(s.Home)
	if err != nil {
		return err
	}
	defer session.Close()
	if err := protectSecrets(session); err != nil {
		return err
	}
	old := s.runner(session, io.Discard)
	p := &checkpoint{Old: s, Definitions: map[string][]byte{}}
	for _, name := range old.definitions() {
		data, err := os.ReadFile(filepath.Join(s.Home, name))
		if err != nil {
			return err
		}
		p.Definitions[name] = data
	}
	root := filepath.Join(s.Home, "upgrades")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(root, "backup-")
	if err != nil {
		return err
	}
	defer os.Remove(dir)
	p.Dir = dir
	opts := stackbackup.BackupOptions{Dir: s.Home, Destination: dir, Wait: 10 * time.Minute, Version: s.Tag, Out: out, Installed: s.loadStack}
	file, err := stackbackup.BackupForUpgrade(ctx, opts, func(running []string) error {
		p.Running = running
		u.Pending = p
		return u.save(s.Home, "saving")
	})
	if err != nil {
		if u.Phase == "saving" {
			if e := u.recover(context.WithoutCancel(ctx), s.Home, out); e != nil {
				return e
			}
		}
		return errors.New("could not save the backup; check Docker, running jobs and free space")
	}
	p.Backup, p.Saved = file, time.Now().UTC()
	fmt.Fprintln(out, "Backup:", file)
	u.Files = append(u.Files, file)
	err = u.save(s.Home, "changing")
	if err == nil {
		err = next.checkVersion(ctx, old, flags, len(p.Running) > 0)
	}
	if err == nil {
		// From this record on a Worker or person may write. Never restore automatically.
		err = u.save(s.Home, "opening")
	}
	if err != nil {
		fmt.Fprintf(out, "The upgrade failed: %v. Going back to %s.\n", err, s.Tag)
		if recovery := u.recover(context.WithoutCancel(ctx), s.Home, out); recovery != nil {
			return recovery
		}
		return err
	}
	return u.open(ctx, next, out)
}

func (u *upgradeRecord) open(ctx context.Context, next installation, out io.Writer) error {
	var startErr error
	if len(u.Pending.Running) > 0 {
		startErr = next.runSaved(ctx, out)
	} else {
		fmt.Fprintf(out, "Factory %s checked. The server is stopped.\n", next.Tag)
	}
	u.Last, u.Pending = u.Pending, nil
	if err := u.save(next.Home, ""); err != nil {
		return u.interrupted()
	}
	u.trim(next.Home, out)
	if startErr != nil {
		return fmt.Errorf("%w. New data was kept. To go back, run factory server rollback", startErr)
	}
	return nil
}

func (s installation) loadStack(stackbackup.Manifest) (stackbackup.Installation, error) {
	return s.stack(), nil
}

func (s installation) checkVersion(ctx context.Context, old compose, flags []string, running bool) error {
	if old.run(ctx, downTimeout, "down", "--remove-orphans") != nil {
		return errors.New("could not stop the server")
	}
	c := s.runner(old.session, io.Discard)
	if err := c.writeDefinitions(); err != nil {
		return err
	}
	if initWorker(ctx, c.paths, imageRef(s.Registry, "worker", s.Tag), os.Getuid(), os.Getgid(), io.Discard, c.session, flags...) != nil {
		return errors.New("could not prepare the new settings")
	}
	if c.run(ctx, upTimeout, "up", "--detach", "--wait", "--no-build", "postgres", "controller") != nil {
		c.logFailure(ctx, "controller")
		return errors.New("the new Controller did not become ready; see launcher.log in the server folder")
	}
	if s.Sandbox == "on" && c.run(ctx, upTimeout, "up", "--detach", "--wait", "--no-build", "gateway") != nil {
		c.logFailure(ctx, "gateway")
		return errors.New("the sandbox gateway did not start; see launcher.log in the server folder")
	}
	if c.run(ctx, downTimeout, "run", "--rm", "--no-deps", "-T", "worker", "--check") != nil {
		return errors.New("the new Worker did not pass its startup check; see launcher.log in the server folder")
	}
	if !running && c.run(ctx, downTimeout, "down") != nil {
		return errors.New("could not stop the checked server")
	}
	return s.save()
}

// logFailure keeps the reason: going back removes the failed container.
func (c compose) logFailure(ctx context.Context, service string) {
	_ = c.run(context.WithoutCancel(ctx), downTimeout, "logs", "--no-color", "--tail", "50", service)
}

func (u *upgradeRecord) recover(ctx context.Context, home string, out io.Writer) error {
	p := u.Pending
	s := p.Old
	if u.Phase == "saving" {
		if stackbackup.ResumeBackup(ctx, home, s.loadStack, p.Running) != nil {
			return errors.New("could not end the backup; check Docker and run factory server rollback")
		}
		p.dropBackup(home)
		fmt.Fprintf(out, "Nothing was changed. This server still uses %s.\n", s.Tag)
	} else {
		if err := u.putBack(ctx, home, out); err != nil {
			_ = s.manage(context.WithoutCancel(ctx), "stop", io.Discard)
			return fmt.Errorf("could not go back. Keep the server stopped. Backup: %s. Check Docker and free space, then run factory server rollback", p.Backup)
		}
		fmt.Fprintf(out, "Restored Factory %s and its data.\n", s.Tag)
	}
	u.Pending = nil
	if err := u.save(home, ""); err != nil {
		return errors.New("could not finish recovery; run factory server rollback")
	}
	u.trim(home, out)
	return nil
}

func (u *upgradeRecord) putBack(ctx context.Context, home string, out io.Writer) error {
	p := u.Pending
	s := p.Old
	if u.Phase == "changing" || u.Phase == "restoring" {
		// Restore handles its own journal first, even if .env was moved aside.
		// Only PostgreSQL runs until both the files and database are whole.
		if err := stackbackup.Rollback(ctx, stackbackup.RestoreOptions{Dir: home, Bundle: p.Backup, Installed: s.loadStack, Out: out}); err != nil {
			return err
		}
		if err := u.save(home, "restored"); err != nil {
			return err
		}
	}
	if u.Phase != "restored" {
		return errors.New("unknown upgrade step")
	}
	if err := localstack.CheckNoRestore(filepath.Join(home, envFileName)); err != nil {
		return err
	}
	for _, name := range s.runner(&session{home: home}, io.Discard).definitions() {
		data := p.Definitions[name]
		if len(data) == 0 {
			return errors.New("missing server definition")
		}
		if err := writeFileAtomic(filepath.Join(home, name), data, 0600); err != nil {
			return err
		}
	}
	if err := s.save(); err != nil {
		return err
	}
	if len(p.Running) > 0 {
		return s.runSaved(ctx, out)
	}
	fmt.Fprintln(out, "The server is stopped. To start it, run factory install.")
	return nil
}

// dropBackup removes the unused backup of an upgrade that never began.
func (p *checkpoint) dropBackup(home string) {
	if filepath.Dir(p.Dir) != filepath.Join(home, "upgrades") || !strings.HasPrefix(filepath.Base(p.Dir), "backup-") {
		return
	}
	files, _ := filepath.Glob(filepath.Join(p.Dir, "*factory-backup-*"))
	for _, file := range files {
		_ = os.RemoveAll(file)
	}
	_ = os.Remove(p.Dir)
}

// Only prune named bundles we created. Never walk or empty a backup folder.
func (u *upgradeRecord) trim(home string, out io.Writer) {
	for len(u.Files) > 2 {
		i := 0
		if u.Last != nil && u.Files[0] == u.Last.Backup {
			i++
		}
		file := u.Files[i]
		dir := filepath.Dir(file)
		if filepath.Dir(dir) != filepath.Join(home, "upgrades") || !strings.HasPrefix(filepath.Base(dir), "backup-") || !strings.HasPrefix(filepath.Base(file), "factory-backup-") {
			return
		}
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(out, "Could not remove older backup:", file)
			return
		}
		_ = os.Remove(dir)
		u.Files = append(u.Files[:i], u.Files[i+1:]...)
		if err := u.save(home, ""); err != nil {
			return
		}
	}
}

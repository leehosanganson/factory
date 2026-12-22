package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/leehosanganson/factory/internal/localstack"
	"github.com/leehosanganson/factory/internal/stackbackup"
)

type InstallFlags struct {
	Share, Sandbox, Harness string
	Public, Yes             bool
}

// Record the desired settings before setup so a retry can finish a first run.
type installation struct {
	Home, Project, Registry, Tag string
	Port                         int
	Share, Harness, Sandbox      string
	Public                       bool
	// Applied is false from the start of a change until all of it is running.
	Applied bool
}

func (s installation) save() error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.Home, "installation.json"), data, 0600)
}

func serverHome() (string, error) {
	if home := os.Getenv("FACTORY_HOME"); home != "" {
		return filepath.Abs(home)
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Abs(filepath.Join(base, "factory-server"))
}

func loadInstallation(home string) (installation, bool, error) {
	var s installation
	entries, err := os.ReadDir(home)
	if errors.Is(err, os.ErrNotExist) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() {
		return s, false, errors.New("choose a real directory for FACTORY_HOME")
	}
	if len(entries) == 0 || len(entries) == 1 && entries[0].Name() == "installation.json.tmp" {
		return s, false, nil
	}
	for _, entry := range entries {
		if entry.Name() == ".git" || entry.Type()&os.ModeSymlink != 0 {
			return s, false, errors.New("choose a separate FACTORY_HOME without links or a checkout")
		}
	}
	data, err := os.ReadFile(filepath.Join(home, "installation.json"))
	if err != nil || json.Unmarshal(data, &s) != nil || s.Home != home || !projectPattern.MatchString(s.Project) || !tagPattern.MatchString(s.Tag) || !registryPattern.MatchString(s.Registry) || s.Port < 1 || s.Port > 65535 || s.Sandbox != "on" && s.Sandbox != "off" {
		return s, false, errors.New("this folder is not a Factory server installation; choose an empty FACTORY_HOME")
	}
	if project := os.Getenv("FACTORY_PROJECT"); project != "" && project != s.Project {
		return s, false, errors.New("FACTORY_PROJECT differs from this installation; unset it")
	}
	return s, true, nil
}

func (s installation) runner(session *session, out io.Writer) compose {
	c := compose{paths: session.paths(), project: s.Project, registry: s.Registry, tag: s.Tag, port: s.Port, out: out, session: session}
	if s.Public {
		c.overlays = append(c.overlays, "docker-compose.public.yaml")
	}
	if s.Sandbox == "on" {
		c.overlays = append(c.overlays, "docker-compose.sandbox.yaml")
	}
	return c
}

func (s installation) address() string {
	if s.Public {
		return "https://" + s.Share + "/ui"
	}
	name := s.Share
	if name == "off" {
		name = "localhost"
	}
	return fmt.Sprintf("https://%s:%d/ui", name, s.Port)
}

func newInstallation(home string) installation {
	s := installation{Home: home, Project: "factory-server", Registry: DefaultRegistry, Tag: os.Getenv("FACTORY_IMAGE_TAG"), Share: "off", Harness: "claude", Sandbox: "on"}
	if project := os.Getenv("FACTORY_PROJECT"); project != "" {
		s.Project = project
	}
	if registry := os.Getenv("FACTORY_REGISTRY"); registry != "" {
		s.Registry = registry
	}
	return s
}

// Server handles only installed stacks, never the desktop or a source checkout.
func Server(ctx context.Context, action, version string, flags InstallFlags, out io.Writer) error {
	home, err := serverHome()
	if err != nil {
		return err
	}
	// First installs create the folder only after preflight. Lock existing
	// homes before reading any settings, including for stop and uninstall.
	_, statErr := os.Lstat(home)
	if !os.IsNotExist(statErr) {
		unlock, err := stackbackup.LockServer(home)
		if err != nil {
			return err
		}
		defer unlock()
		record, err := readUpgrade(home)
		if err != nil {
			return err
		}
		if record.Phase != "" {
			if record.Phase == "opening" {
				if action != "upgrade" {
					return record.interrupted()
				}
				if err := localstack.CheckNoRestore(filepath.Join(home, envFileName)); err != nil {
					return err
				}
				next, exists, err := loadInstallation(home)
				if err != nil || !exists {
					return errors.New("check the installation settings before running factory server upgrade")
				}
				return record.open(ctx, next, out)
			}
			if action != "rollback" {
				return record.interrupted()
			}
			return record.recover(ctx, home, out)
		}
		if err := localstack.CheckNoRestore(filepath.Join(home, envFileName)); err != nil {
			return err
		}
	}
	s, exists, err := loadInstallation(home)
	if err != nil {
		return err
	}
	if action != "install" {
		if !exists {
			return errors.New("no server here; run factory install first")
		}
		if action == "upgrade" || action == "rollback" {
			return s.changeVersion(ctx, action, version, flags.Yes, out)
		}
		return s.manage(ctx, action, out)
	}
	if exists {
		if value := os.Getenv("FACTORY_REGISTRY"); value != "" && value != s.Registry {
			return fmt.Errorf("FACTORY_REGISTRY differs from this installation, which uses %s; unset it", s.Registry)
		}
		if target, err := s.targetTag(version); err != nil || target != s.Tag {
			fmt.Fprintf(out, "This server uses %s. To change versions, run factory server upgrade.\n", s.Tag)
			if flags != (InstallFlags{}) || !s.Applied {
				return errors.New("use the installed version to change settings, or run factory server upgrade first")
			}
			return s.runSaved(ctx, out)
		}
	}
	if flags.Public && (flags.Share == "" || flags.Share == "off") {
		return errors.New("use --public with --share and a domain name")
	}
	if flags.Sandbox != "" && flags.Sandbox != "on" && flags.Sandbox != "off" {
		return errors.New("use --sandbox on or --sandbox off")
	}
	if strings.ContainsAny(home, "\n\r$\"'#") {
		return errors.New("choose a simple path for FACTORY_HOME without quotes, # or $")
	}
	old := s
	if !exists {
		s = newInstallation(home)
	}
	options := Options{Home: home, Project: s.Project, Registry: s.Registry, ImageTag: s.Tag, Version: version, UIPort: os.Getenv("FACTORY_UI_PORT")}
	s.Tag, err = resolveSettings(options)
	if err != nil {
		return err
	}
	if flags.Sandbox != "" {
		s.Sandbox = flags.Sandbox
	}
	if flags.Harness != "" {
		s.Harness = flags.Harness
	}
	if flags.Share != "" {
		s.Share = flags.Share
	}
	preflight := &session{home: home, dockerEnv: serverEnv()}
	paths := preflight.paths()
	access, err := localstack.PlanServerAccess(localstack.Options{EnvFile: paths.env, RuntimeDir: paths.runtime, Harness: s.Harness, Share: s.Share}, flags.Public || s.Public && s.Share != "off" && os.Getenv("FACTORY_PUBLIC") == "")
	if err != nil {
		return err
	}
	s.Public = access.Public()
	if err := s.checkDocker(ctx, exists); err != nil {
		return err
	}
	if !exists {
		s.Port, _, err = choosePort(options, "")
		if err != nil {
			return err
		}
	} else if options.UIPort != "" && options.UIPort != fmt.Sprint(s.Port) {
		return fmt.Errorf("this server uses port %d; unset FACTORY_UI_PORT", s.Port)
	}
	setupFlags, err := s.prepareImages(ctx, preflight, exists)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	if os.IsNotExist(statErr) {
		unlock, err := stackbackup.LockServer(home)
		if err != nil {
			return err
		}
		defer unlock()
		if _, created, err := loadInstallation(home); err != nil || created {
			return errors.New("the server folder changed during setup; run factory install again")
		}
	}
	if err := os.Chmod(home, 0700); err != nil {
		return err
	}
	s.Applied = false
	if err := s.save(); err != nil {
		return err
	}
	session, err := serverSession(home)
	if err != nil {
		return err
	}
	defer session.Close()
	if err := s.start(ctx, session, old, access, setupFlags, out); err != nil {
		if exists {
			err = fmt.Errorf("%w; the earlier settings, including sharing, may still be running: fix this and run factory install again, or run factory server stop", err)
		}
		return fmt.Errorf("%w; see %s", err, paths.log)
	}
	return nil
}

func serverSession(home string) (*session, error) {
	session, err := openSession(home)
	if err != nil {
		return nil, err
	}
	session.dockerEnv = serverEnv()
	return session, nil
}

func (s installation) start(ctx context.Context, session *session, old installation, access localstack.ServerAccess, flags []string, out io.Writer) error {
	c := s.runner(session, io.Discard)
	if old.Home != "" {
		if err := protectSecrets(session); err != nil {
			return err
		}
	}
	if err := c.writeDefinitions(); err != nil {
		return err
	}
	env := readEnv(c.paths.env)
	if env["FACTORY_SANDBOX"] == "1" && s.Sandbox == "off" {
		old.Sandbox = "on"
		if err := old.runner(session, io.Discard).run(ctx, downTimeout, "down"); err != nil {
			return errors.New("could not stop the sandbox; check Docker and retry")
		}
	}
	worker := imageRef(s.Registry, "worker", s.Tag)
	if err := initWorker(ctx, c.paths, worker, os.Getuid(), os.Getgid(), io.Discard, session, flags...); err != nil {
		return errors.New("could not prepare the server files; check folder permissions and retry")
	}
	if err := access.Apply(s.Port); err != nil {
		return err
	}
	if err := protectSecrets(session); err != nil {
		return err
	}
	if err := c.run(ctx, upTimeout, "up", "--detach", "--wait", "--no-build"); err != nil {
		return errors.New("the server did not start; check the ports and run factory server logs")
	}
	// Compose cannot see changes inside a bind-mounted Worker configuration.
	if old.Home != "" && (!old.Applied || old.Harness != s.Harness) {
		if err := c.run(ctx, downTimeout, "restart", "worker"); err != nil {
			return errors.New("the Worker did not restart; run factory server logs")
		}
	}
	if s.Public {
		if err := waitPublic(ctx, s.Share); err != nil {
			return err
		}
	} else if s.Share != "off" {
		if err := exportCertificate(ctx, c, out); err != nil {
			return err
		}
	}
	s.Applied = true
	if err := s.save(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Factory is running at %s\nSandbox: %s\nUsername: %s\n", s.address(), s.Sandbox, access.Username())
	password := filepath.Join(c.paths.runtime, "setup", "admin-password")
	if _, err := os.Lstat(password); err == nil {
		fmt.Fprintf(out, "Initial password file: %s\n", password)
	}
	return nil
}

func protectSecrets(session *session) error {
	paths := session.paths()
	session.secrets = readSecrets(paths.env)
	path := filepath.Join(paths.runtime, "setup", "admin-password")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("check setup/admin-password; it must be a regular file")
	}
	password, err := os.ReadFile(path)
	if err != nil {
		return errors.New("cannot read the initial password file; check its permissions")
	}
	if secret := strings.TrimRight(string(password), "\r\n"); secret != "" {
		session.secrets = append(session.secrets, secret)
	}
	return nil
}

func (s installation) manage(ctx context.Context, action string, out io.Writer) error {
	session, err := serverSession(s.Home)
	if err != nil {
		return err
	}
	defer session.Close()
	if err := protectSecrets(session); err != nil {
		return err
	}
	args := map[string][]string{"status": {"ps", "--all"}, "logs": {"logs", "--no-color", "--tail", "100"}, "stop": {"stop"}, "uninstall": {"down"}}[action]
	if len(args) == 0 {
		return errors.New("use factory server status, stop, logs or uninstall")
	}
	if action == "status" && s.Applied {
		fmt.Fprintf(out, "Address: %s\nSandbox: %s\n", s.address(), s.Sandbox)
	} else if action == "status" {
		fmt.Fprintln(out, "The last factory install did not finish, so earlier settings, including sharing, may still be running. Run factory install again, or factory server stop. The PORTS column shows what is open now.")
	}
	session.serverOutput = out
	if readEnv(session.paths().env)["FACTORY_SANDBOX"] != "1" {
		s.Sandbox = "off"
	}
	c := s.runner(session, io.Discard)
	if err := c.run(ctx, downTimeout, args...); err != nil {
		return fmt.Errorf("could not run %s; check Docker and see %s", action, c.paths.log)
	}
	if action == "uninstall" {
		fmt.Fprintf(out, "Data kept in %s and Docker volumes. To permanently delete the data yourself:\ndocker volume rm %s_postgres-data %s_task-board-tls\nrm -rf -- '%s'\n", s.Home, s.Project, s.Project, strings.ReplaceAll(s.Home, "'", "'\\''"))
	}
	return nil
}

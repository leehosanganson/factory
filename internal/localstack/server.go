package localstack

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	restweb "github.com/leehosanganson/factory/internal/web"
)

// ServerAccess is checked before the installer creates or stops anything.
type ServerAccess struct {
	plan     sharePlan
	options  Options
	password []byte
}

func (a ServerAccess) Public() bool     { return a.plan.public == "1" }
func (a ServerAccess) Username() string { return a.plan.username }

func PlanServerAccess(options Options, public bool) (ServerAccess, error) {
	var a ServerAccess
	if _, err := parseHarnessList(options.Harness); err != nil {
		return a, err
	}
	p, err := planAccess(options, public)
	if err != nil {
		return a, err
	}
	env, err := readEnvFile(options.EnvFile)
	if err != nil {
		return a, err
	}
	// Unlike a source stack, even a loopback server needs an owner.
	if options.Share == "off" {
		p, err = p.planOwner(options, env, "")
		if err != nil {
			return a, err
		}
	}
	if err := restweb.ValidateOwnerName(p.username); err != nil {
		return a, err
	}
	if saved := env["FACTORY_ADMIN_USERNAME"]; saved != "" {
		if p.username != saved || p.plain != "" || p.file != adminFile {
			return a, errors.New("unset FACTORY_ADMIN_* to keep the installed owner")
		}
		setup := filepath.Join(options.RuntimeDir, "setup")
		if _, err := os.Lstat(filepath.Join(setup, "admin-password")); errors.Is(err, os.ErrNotExist) {
			// People may delete the initial password once the account exists.
			if _, err := os.Lstat(filepath.Join(setup, "web-passwords.json")); err != nil {
				return a, errors.New("initial password file missing before the account was created; restore it and retry")
			}
			p.createOwner = false
			a.plan, a.options = p, options
			return a, nil
		} else if err != nil {
			return a, errors.New("cannot check the initial password file; check its permissions")
		}
	} else if !p.createOwner {
		password := p.plain
		if p.file != "" {
			info, err := os.Lstat(p.file)
			if !filepath.IsAbs(p.file) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1026 {
				return a, errors.New("set FACTORY_ADMIN_PASSWORD_FILE to the absolute path of a private regular file")
			}
			data, err := os.ReadFile(p.file)
			if err != nil {
				return a, errors.New("cannot read FACTORY_ADMIN_PASSWORD_FILE; check permissions")
			}
			password = strings.TrimRight(string(data), "\r\n")
		}
		if len(password) < 16 || len(password) > 1024 || strings.ContainsAny(password, "\r\n") {
			return a, errors.New("use an owner password of 16 to 1024 bytes on one line")
		}
		a.password = []byte(password)
	}
	p.createOwner = true
	a.plan, a.options = p, options
	return a, nil
}

// Apply stages a password only on first setup. The Controller creates the
// account before its health check lets Compose start the UI.
func (a ServerAccess) Apply(port int) error {
	p := a.plan
	return p.save(a.options, &Report{}, map[string]string{
		"FACTORY_SIGN_IN": "required", "FACTORY_UI_PORT": strconv.Itoa(port),
	}, a.password)
}

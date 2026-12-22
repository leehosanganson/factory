package localstack

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	restweb "github.com/leehosanganson/factory/internal/web"
)

const adminFile = "/var/lib/factory/setup/admin-password"

type sharePlan struct {
	name, bind, public    string
	createOwner           bool
	notice                string
	username, file, plain string
}

// CheckShare lets make validate the request before changing a running stack.
func CheckShare(options Options) error {
	_, err := planShare(options)
	return err
}

func loopback(bind string) bool {
	return bind == "localhost" || net.ParseIP(strings.Trim(bind, "[]")).IsLoopback()
}

func planShare(options Options) (sharePlan, error) {
	return planAccess(options, false)
}

func shareValue(env map[string]string, key string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return env[key]
}

func planAccess(options Options, forcePublic bool) (sharePlan, error) {
	var p sharePlan
	if options.Share == "" {
		return p, nil
	}
	name, bind, public := os.Getenv("FACTORY_UI_HOSTNAME"), os.Getenv("FACTORY_UI_BIND"), os.Getenv("FACTORY_PUBLIC")
	if options.Share == "off" {
		if name != "" && name != "localhost" || bind != "" && !loopback(bind) || public != "" && public != "0" {
			return p, errors.New("unset FACTORY_UI_HOSTNAME, FACTORY_UI_BIND and FACTORY_PUBLIC in your shell before turning sharing off")
		}
		p.notice = "Sharing is off. Factory is available only on this computer."
		return p, nil
	}
	if options.Share == "localhost" || restweb.ValidateUIHostname(options.Share) != nil {
		return p, errors.New("use a lowercase DNS name, such as factory.home.arpa, without a scheme, port or path")
	}
	if _, set := os.LookupEnv("FACTORY_UI_HOSTNAME"); set && name != options.Share {
		return p, errors.New("unset FACTORY_UI_HOSTNAME in your shell because it differs from the sharing name")
	}
	env, err := readEnvFile(options.EnvFile)
	if err != nil {
		return p, err
	}
	for key, v := range env {
		if strings.HasPrefix(key, "export ") {
			env[strings.TrimSpace(strings.TrimPrefix(key, "export "))] = v
		}
	}
	if forcePublic {
		if public != "" && public != "1" {
			return p, errors.New("unset FACTORY_PUBLIC before using --public")
		}
		public = "1"
	}
	// A server that is already public stays public until FACTORY_PUBLIC=0 or SHARE=off.
	if public == "" {
		public = env["FACTORY_PUBLIC"]
	}
	if public != "" && public != "0" && public != "1" {
		return p, errors.New("set FACTORY_PUBLIC to 0 or 1")
	}
	if runtime := shareValue(env, "FACTORY_RUNTIME_DIR"); runtime != "" {
		if path, err := filepath.Abs(runtime); err != nil || path != options.RuntimeDir {
			return p, errors.New("use the same runtime directory for compose init and FACTORY_RUNTIME_DIR before sharing")
		}
	}
	p.name, p.bind = options.Share, env["FACTORY_UI_BIND"]
	if p.bind == "" || loopback(p.bind) {
		p.bind = "0.0.0.0"
	}
	if _, set := os.LookupEnv("FACTORY_UI_BIND"); set && bind != p.bind {
		return p, errors.New("unset FACTORY_UI_BIND in your shell because it differs from the sharing address")
	}
	address := "https://" + p.name
	if public == "1" {
		p.public = "1"
	} else {
		port := shareValue(env, "FACTORY_UI_PORT")
		if port == "" {
			port = "8443"
		}
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return p, errors.New("set FACTORY_UI_PORT to a port number from 1 to 65535")
		}
		address += ":" + port
	}
	return p.planOwner(options, env, address)
}

func (p sharePlan) planOwner(options Options, env map[string]string, address string) (sharePlan, error) {
	setup := filepath.Join(options.RuntimeDir, "setup")
	_, err := os.Lstat(filepath.Join(setup, "web-passwords.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return p, errors.New("cannot check for an existing Factory account")
	}
	existing := err == nil
	user, file, plain := shareValue(env, "FACTORY_ADMIN_USERNAME"), shareValue(env, "FACTORY_ADMIN_PASSWORD_FILE"), shareValue(env, "FACTORY_ADMIN_PASSWORD")
	p.createOwner = !existing && user == "" && file == "" && plain == ""
	if p.createOwner {
		for _, key := range []string{"FACTORY_ADMIN_USERNAME", "FACTORY_ADMIN_PASSWORD_FILE"} {
			if _, set := os.LookupEnv(key); set || env[key] != "" {
				return p, fmt.Errorf("unset the empty %s in your shell so Factory can use the settings in .env", key)
			}
		}
		if env["FACTORY_ADMIN_PASSWORD"] != "" {
			return p, errors.New("unset the empty FACTORY_ADMIN_PASSWORD in your shell before sharing")
		}
		user, file = "admin", adminFile
	}
	p.username, p.file, p.plain = user, file, plain
	if p.public == "1" && (user == "" || file == "" || plain != "") {
		return p, errors.New("public mode needs FACTORY_ADMIN_USERNAME and FACTORY_ADMIN_PASSWORD_FILE, not FACTORY_ADMIN_PASSWORD, even for an existing account")
	}
	if !existing && (user == "" || file == "" && plain == "" || file != "" && plain != "") {
		return p, errors.New("set FACTORY_ADMIN_USERNAME and exactly one of FACTORY_ADMIN_PASSWORD_FILE or FACTORY_ADMIN_PASSWORD before sharing")
	}
	login := "Sign in with your existing account."
	if !existing {
		login = "Sign in with the admin account you configured."
		if strings.HasPrefix(file, "/var/lib/factory/setup/") {
			login = "Username: " + user + "\nPassword file: " + filepath.Join(setup, strings.TrimPrefix(file, "/var/lib/factory/setup/"))
		}
	}
	p.notice = fmt.Sprintf("Factory is running at %s/ui\n%s\nAt the shared address, make invite links in Settings > Teammate accounts.", address, login)
	return p, nil
}

func (p sharePlan) apply(options Options, report *Report) error {
	// The Controller creates the account before it becomes healthy. Compose
	// waits for that health check before starting the UI.
	return p.save(options, report, map[string]string{}, nil)
}

func (p sharePlan) save(options Options, report *Report, values map[string]string, password []byte) error {
	values["FACTORY_UI_HOSTNAME"] = p.name
	values["FACTORY_UI_BIND"] = p.bind
	values["FACTORY_PUBLIC"] = p.public
	if p.createOwner {
		path := filepath.Join(options.RuntimeDir, "setup", "admin-password")
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if password == nil {
				password, err = newToken()
				if err != nil {
					return err
				}
			}
			if err := writeNew(path, password, report); err != nil {
				return err
			}
		case err != nil || !info.Mode().IsRegular():
			return errors.New("setup/admin-password must be a regular file")
		default:
			if err := os.Chmod(path, 0o600); err != nil {
				return err
			}
		}
		values["FACTORY_ADMIN_USERNAME"] = p.username
		values["FACTORY_ADMIN_PASSWORD_FILE"] = adminFile
	}
	report.ShareNotice = p.notice
	return setEnvValues(options.EnvFile, values, report)
}

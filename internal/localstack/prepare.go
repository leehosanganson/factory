package localstack

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	restweb "github.com/leehosanganson/factory/internal/web"
	"golang.org/x/sys/unix"
)

// SuppliedSecret is a secret a person may give as a file. Setting is the name
// they set, used in messages, and Given says whether they set it. Path is where
// Compose shows the file to this container.
type SuppliedSecret struct {
	Setting string
	Given   bool
	Path    string
}

// PrepareOptions are the settings of the image-only Compose stack in
// deploy/compose, which has no host command to prepare its files.
type PrepareOptions struct {
	// DataDir holds everything the stack keeps, and is the runtime directory.
	DataDir     string
	ProjectsDir string
	Hostname    string
	// ProxyAddresses are the addresses a reverse proxy connects from, separated
	// by spaces. Empty means the stack serves HTTPS itself.
	ProxyAddresses   string
	Harness          string
	AdminUsername    string
	AdminPassword    string
	AdminPasswordIn  SuppliedSecret
	DatabasePassword SuppliedSecret
	ModelKeySecret   SuppliedSecret
	SandboxImage     string
	DockerGID        int
	GatewayContainer string
	SandboxSubnet    string
	GatewayIP        string
	UID, GID         int
}

// showPassword works for every FACTORY_UID and FACTORY_DATA_DIR, because the
// prepare service reads the data folder as root. The guide has the same command.
const showPassword = "docker compose run --rm --no-deps --entrypoint cat prepare /data/setup/admin-password"

const (
	preparedEnvFile    = "settings.env"
	databaseFolder     = "postgres"
	databaseSecretFile = "postgres-secret/password"
	gatewaySecretCopy  = "gateway-secret/gateway-admin-secret"
)

// Prepare makes the files the image-only Compose stack needs, and returns the
// lines to log. It runs before every start, never replaces a secret or an
// account, and refuses to go on when a file that cannot be made again is gone.
// It starts as root to read what only root may read and to own the folders, and
// becomes the given user before it writes files.
func Prepare(o PrepareOptions) ([]string, error) {
	if err := checkPrepare(o); err != nil {
		return nil, err
	}
	folder, err := os.Open(o.DataDir)
	if err != nil {
		return nil, fmt.Errorf("open the data folder: %w", err)
	}
	defer folder.Close()
	// Two starts at once take turns. The lock ends with this process.
	if err := unix.Flock(int(folder.Fd()), unix.LOCK_EX); err != nil {
		return nil, fmt.Errorf("lock the data folder: %w", err)
	}
	data := func(name string) string { return filepath.Join(o.DataDir, name) }

	// Read and check everything before the first change, which also needs root.
	adminPassword, err := o.AdminPasswordIn.read()
	if err != nil {
		return nil, err
	}
	if o.AdminPassword != "" {
		if o.AdminPasswordIn.Given {
			return nil, errors.New("set FACTORY_ADMIN_PASSWORD_FILE or FACTORY_ADMIN_PASSWORD, not both")
		}
		adminPassword = o.AdminPassword
	}
	if adminPassword != "" && (len(adminPassword) < 16 || len(adminPassword) > 1024) {
		return nil, errors.New("the admin password must have 16 to 1024 characters")
	}
	databasePassword, err := o.DatabasePassword.read()
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(databasePassword, " \t$\"'") {
		return nil, fmt.Errorf("the password in %s must have no spaces, quotes or $", o.DatabasePassword.Setting)
	}
	modelKeySecret, err := o.ModelKeySecret.read()
	if err != nil {
		return nil, err
	}
	if modelKeySecret != "" && (len(modelKeySecret) < 32 || strings.ContainsAny(modelKeySecret, " \t")) {
		return nil, fmt.Errorf("the secret in %s must have at least 32 characters and no spaces", o.ModelKeySecret.Setting)
	}
	entries, err := os.ReadDir(data(databaseFolder))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the database folder: %w", err)
	}
	databaseMade := len(entries) > 0

	envFile := data(preparedEnvFile)
	env, err := readEnvFile(envFile)
	if err != nil {
		return nil, err
	}
	accounts := exists(data("setup/web-passwords.json"))
	password := env["POSTGRES_PASSWORD"]
	switch {
	case password == "" && (databaseMade || exists(data("controller/server.json"))):
		return nil, fmt.Errorf("the data folder has a database but no %s, which holds its password. Put that file back from your backup. Nothing was changed", preparedEnvFile)
	case password != "" && databasePassword != "" && password != databasePassword:
		return nil, fmt.Errorf("the database was made with a different password than the one in %s. Give the first one, or unset it. Nothing was changed", o.DatabasePassword.Setting)
	case accounts && !databaseMade:
		return nil, fmt.Errorf("the data folder has accounts but its %s folder is empty. Put that folder back from your backup. Nothing was changed", databaseFolder)
	}
	secret := data("controller/model-key-secret")
	if stored, err := os.ReadFile(secret); errors.Is(err, fs.ErrNotExist) {
		if modelKeySecret == "" && (databaseMade || exists(data("setup/model-keys.json"))) {
			return nil, errors.New("the data folder has no controller/model-key-secret, which unlocks the saved AI keys. Put that file back from your backup. Nothing was changed")
		}
	} else if err != nil {
		return nil, fmt.Errorf("read the secret for saved AI keys: %w", err)
	} else if modelKeySecret != "" && modelKeySecret != strings.TrimRight(string(stored), "\r\n") {
		return nil, fmt.Errorf("the saved AI keys use a different secret than the one in %s. Give the first one, or unset it. Nothing was changed", o.ModelKeySecret.Setting)
	}

	if err := takeFolders(o); err != nil {
		return nil, err
	}
	if os.Getuid() == 0 && o.UID != 0 {
		if err := BecomeUser(o.UID, o.GID, nil); err != nil {
			return nil, err
		}
	}

	var report Report
	if password == "" {
		if password = databasePassword; password == "" {
			if password, err = randomToken(); err != nil {
				return nil, err
			}
		}
		contents := fmt.Sprintf("# Made by Factory. Keep private.\nPOSTGRES_PASSWORD=%s\nFACTORY_RUNTIME_DIR=%s\nFACTORY_UID=%d\nFACTORY_GID=%d\n", password, o.DataDir, o.UID, o.GID)
		if err := replaceFile(envFile, []byte(contents)); err != nil {
			return nil, err
		}
	}
	if modelKeySecret != "" && !exists(secret) {
		if err := writeNew(secret, []byte(modelKeySecret), &report); err != nil {
			return nil, err
		}
	}
	made, err := Init(Options{
		RuntimeDir: o.DataDir, EnvFile: envFile, Harness: o.Harness, UID: o.UID, GID: o.GID,
		SandboxImage: o.SandboxImage, DockerGID: o.DockerGID, GatewayContainer: o.GatewayContainer, SandboxSubnet: o.SandboxSubnet,
	})
	if err != nil {
		return nil, err
	}
	// PostgreSQL and the gateway each see only their own secret, as a copy in a
	// folder of its own: Compose cannot mount a file that does not exist yet.
	gatewaySecret, err := os.ReadFile(data("shared/gateway-admin-secret"))
	if err != nil {
		return nil, err
	}
	for path, contents := range map[string][]byte{databaseSecretFile: []byte(password), gatewaySecretCopy: gatewaySecret} {
		if current, err := os.ReadFile(data(path)); err == nil && string(current) == string(contents) {
			continue
		}
		if err := replaceFile(data(path), contents); err != nil {
			return nil, err
		}
	}

	var log []string
	if databaseMade {
		for _, path := range made.Created {
			if path != data("checkout") {
				log = append(log, fmt.Sprintf("Made %s, which was not there. Run docker compose restart so every part uses it.", strings.TrimPrefix(path, o.DataDir+"/")))
			}
		}
	}
	admin := data("setup/admin-password")
	switch {
	case accounts:
		if adminPassword != "" {
			log = append(log, "The admin account exists already, so the password you set is not used. Change it in Factory.")
		}
	case adminPassword != "":
		if err := replaceFile(admin, []byte(adminPassword)); err != nil {
			return nil, err
		}
		log = append(log, fmt.Sprintf("Sign in as %s with the password you set.", o.AdminUsername))
	default:
		if !exists(admin) {
			token, err := newToken()
			if err != nil {
				return nil, err
			}
			if err := replaceFile(admin, token); err != nil {
				return nil, err
			}
		}
		log = append(log, fmt.Sprintf("Sign in as %s. To see the password: %s", o.AdminUsername, showPassword))
	}
	return append(log, "Factory's files are ready."), nil
}

func checkPrepare(o PrepareOptions) error {
	if o.UID < 0 || o.GID < 0 {
		return errors.New("set FACTORY_UID and FACTORY_GID to numbers")
	}
	if o.Hostname != "localhost" && restweb.ValidateUIHostname(o.Hostname) != nil {
		return fmt.Errorf("FACTORY_UI_HOSTNAME is %q. Use a lowercase name such as factory.home.arpa, without https://, a port or a path. An IP address does not work", o.Hostname)
	}
	if err := restweb.ValidateOwnerName(o.AdminUsername); err != nil {
		return fmt.Errorf("FACTORY_ADMIN_USERNAME: %w", err)
	}
	if ip, _, err := controlAddresses(o.SandboxSubnet); err != nil || ip != o.GatewayIP {
		return errors.New("set FACTORY_NETWORK to the first three numbers of a private network, such as 10.213.0")
	}
	if o.ProxyAddresses == "" {
		return nil
	}
	if o.Hostname == "localhost" {
		return errors.New("behind a reverse proxy, set FACTORY_UI_HOSTNAME to the name people open")
	}
	if o.AdminPassword != "" {
		return errors.New("behind a reverse proxy, give the admin password as a file with FACTORY_ADMIN_PASSWORD_FILE, not in FACTORY_ADMIN_PASSWORD")
	}
	for _, address := range strings.Fields(o.ProxyAddresses) {
		prefix, err := netip.ParsePrefix(address)
		if err != nil {
			var ip netip.Addr
			if ip, err = netip.ParseAddr(address); err == nil {
				prefix = netip.PrefixFrom(ip, ip.BitLen())
			}
		}
		if err != nil {
			return fmt.Errorf("FACTORY_PROXY_ADDRESS has %q. Use the address your reverse proxy connects from, such as 192.168.1.5 or 172.20.0.0/16", address)
		}
		if tooPublic(prefix) {
			return fmt.Errorf("FACTORY_PROXY_ADDRESS has %q, which covers so much of the internet that a stranger could pose as your proxy. Use the address your reverse proxy connects from. A public range may be /24 at most, or /64 for IPv6", address)
		}
	}
	return nil
}

// privateNetworks are for home and office use, so a range in one is never the internet.
var privateNetworks = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
}

// tooPublic reports whether a proxy range reaches further into the internet
// than one provider's proxies need.
func tooPublic(prefix netip.Prefix) bool {
	if address := prefix.Addr(); address.Is4In6() {
		if prefix.Bits() < 96 {
			return true
		}
		prefix = netip.PrefixFrom(address.Unmap(), prefix.Bits()-96)
	}
	for _, private := range privateNetworks {
		if private.Bits() <= prefix.Bits() && private.Contains(prefix.Addr()) {
			return false
		}
	}
	if prefix.Addr().Is4() {
		return prefix.Bits() < 24
	}
	return prefix.Bits() < 64
}

func (s SuppliedSecret) read() (string, error) {
	if !s.Given {
		return "", nil
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return "", fmt.Errorf("cannot read the file in %s", s.Setting)
	}
	secret := strings.TrimRight(string(data), "\r\n")
	if secret == "" || strings.ContainsAny(secret, "\r\n\x00") {
		return "", fmt.Errorf("the file in %s must hold one line with the secret", s.Setting)
	}
	return secret, nil
}

// takeFolders makes the folders Compose mounts and gives them to the user the
// services run as. Compose makes missing ones as root before this runs.
func takeFolders(o PrepareOptions) error {
	if err := os.Chmod(o.DataDir, 0o700); err != nil {
		return fmt.Errorf("make the data folder private: %w", err)
	}
	if err := os.Lchown(o.DataDir, o.UID, o.GID); err != nil {
		return fmt.Errorf("own the data folder: %w", err)
	}
	for _, name := range []string{"controller", "worker", "shared", "setup", "gateway", "checkout", "state", "pi", "claude", "postgres-secret", "gateway-secret"} {
		dir := filepath.Join(o.DataDir, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
		if owner(dir) == o.UID {
			continue
		}
		if err := giveFolder(dir, func(path string) error { return os.Lchown(path, o.UID, o.GID) }); err != nil {
			return fmt.Errorf("own %s: %w", name, err)
		}
	}
	// The projects are the person's own. Only an empty folder, such as one
	// Compose has just made, is given away.
	entries, err := os.ReadDir(o.ProjectsDir)
	if err != nil {
		return fmt.Errorf("read the projects folder: %w", err)
	}
	if len(entries) == 0 && owner(o.ProjectsDir) != o.UID {
		return os.Lchown(o.ProjectsDir, o.UID, o.GID)
	}
	return nil
}

// giveFolder gives away all that is in dir, and dir itself last: its owner tells
// the next start whether this one finished.
func giveFolder(dir string, give func(path string) error) error {
	if err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		return give(path)
	}); err != nil {
		return err
	}
	return give(dir)
}

func owner(path string) int {
	info, err := os.Lstat(path)
	if err != nil {
		return -1
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1
	}
	return int(stat.Uid)
}

// BecomeUser gives up root for good. extra are more groups to be in.
func BecomeUser(uid, gid int, extra []int) error {
	if err := syscall.Setgroups(append([]int{gid}, extra...)); err != nil {
		return fmt.Errorf("set groups: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("become group %s: %w", strconv.Itoa(gid), err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("become user %s: %w", strconv.Itoa(uid), err)
	}
	return nil
}

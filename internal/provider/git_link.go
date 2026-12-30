package restprovider

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/netguard"
)

// Git link projects are public repositories a person pastes as an https link.
// The Worker clones only their default branch with the hardened settings below and never
// pushes or sends a credential, so the result is always a download.
const (
	gitLinkMaxURLBytes  = 512
	gitLinkPollInterval = 500 * time.Millisecond
)

// Limits for one clone. Tests lower them to exercise the caps quickly.
var (
	gitLinkCloneTimeout = 2 * time.Minute
	gitLinkMaxBytes     = int64(500 << 20)
)

// ErrGitLinkRefused is returned for every refusal and clone failure. Its text is
// fixed, so no link, host detail, or git output reaches the browser or logs.
var ErrGitLinkRefused = errors.New("That link could not be copied. Check that it is a public https link to a repository, then try again.")

var (
	gitLinkHostPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	gitLinkPathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~-]+(/[A-Za-z0-9._~-]+){0,20}$`)
	gitLinkPrintable   = regexp.MustCompile(`^[\x21-\x7e]+$`)
)

// gitLinkResolver looks up a host's addresses for the address check. Tests replace it.
var gitLinkResolver = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// NormalizeGitLinkURL accepts an https link to a public host and returns it in
// canonical form: lowercase host, no port, no trailing slash. It refuses
// userinfo, queries, fragments, IP literals, single-label hosts, and any path
// outside plain segments.
func NormalizeGitLinkURL(input string) (string, bool) {
	value := strings.TrimSpace(input)
	if len(value) == 0 || len(value) > gitLinkMaxURLBytes || !gitLinkPrintable.MatchString(value) || strings.Contains(value, "%") || strings.Contains(value, "\\") {
		return "", false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.Host == "" {
		return "", false
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || !gitLinkHostPattern.MatchString(host) {
		return "", false
	}
	urlPath := strings.TrimSuffix(parsed.Path, "/")
	if !gitLinkPathPattern.MatchString(urlPath) {
		return "", false
	}
	for _, segment := range strings.Split(urlPath[1:], "/") {
		if segment == "." || segment == ".." || strings.HasPrefix(segment, "-") {
			return "", false
		}
	}
	return "https://" + host + urlPath, true
}

// GitLinkName returns the last path segment without .git, used to name the project.
func GitLinkName(normalized string) string {
	parsed, err := url.Parse(normalized)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(path.Base(parsed.Path), ".git")
}

// gitLinkAddressAllowed reports whether a resolved address is public. See
// netguard.PublicAddress for the ranges it refuses.
func gitLinkAddressAllowed(addr netip.Addr) bool {
	return netguard.PublicAddress(addr)
}

// checkGitLinkHost resolves the link's host and refuses it when any address is not public.
func checkGitLinkHost(ctx context.Context, normalized string) error {
	parsed, err := url.Parse(normalized)
	if err != nil {
		return ErrGitLinkRefused
	}
	addrs, err := gitLinkResolver(ctx, parsed.Hostname())
	if err != nil || len(addrs) == 0 {
		return ErrGitLinkRefused
	}
	for _, addr := range addrs {
		if !gitLinkAddressAllowed(addr) {
			return ErrGitLinkRefused
		}
	}
	return nil
}

// GitLinkCloneArgs returns the git arguments and extra environment for a filtered,
// hook-free, credential-free, HTTPS-only clone. Redirects are off, submodules
// are not fetched, and no tags are read. The URL follows "--" so it cannot be
// read as an option.
func GitLinkCloneArgs(normalized, dest string) ([]string, []string) {
	return gitLinkArgs("clone", "--quiet", "--no-checkout", "--depth=1", "--filter=blob:none", "--single-branch", "--no-tags", "--no-recurse-submodules", "--", normalized, dest)
}

func gitLinkArgs(command ...string) ([]string, []string) {
	args := []string{
		"-c", "protocol.allow=never",
		"-c", "protocol.https.allow=always",
		"-c", "http.followRedirects=false",
		"-c", "http.lowSpeedLimit=1024",
		"-c", "http.lowSpeedTime=60",
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "credential.helper=",
		"-c", "submodule.recurse=false",
	}
	env := []string{
		"GIT_ALLOW_PROTOCOL=https",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=true",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	return append(args, command...), env
}

// With --no-object-names, only a missing object has a '?' in the listing.
type missingGitLinkObjects bool

func (missing *missingGitLinkObjects) Write(data []byte) (int, error) {
	if bytes.IndexByte(data, '?') >= 0 {
		*missing = true
	}
	return len(data), nil
}

func gitLinkCommand(ctx context.Context, dir string, args, env []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitProviderEnvironment(os.Environ()), env...)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// CloneGitLink copies a public https repository into dest, which must not
// exist yet. It refuses non-public hosts, stops after gitLinkCloneTimeout, and
// removes the copy when it grows past gitLinkMaxBytes.
func CloneGitLink(ctx context.Context, link, dest string) error {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(dest) {
		return ErrGitLinkRefused
	}
	normalized, ok := NormalizeGitLinkURL(link)
	if !ok {
		return ErrGitLinkRefused
	}
	if err := checkGitLinkHost(ctx, normalized); err != nil {
		return err
	}
	cloneCtx, cancel := context.WithTimeout(ctx, gitLinkCloneTimeout)
	defer cancel()
	args, env := GitLinkCloneArgs(normalized, dest)
	cmd := gitLinkCommand(cloneCtx, filepath.Dir(dest), args, env)
	if err := cmd.Start(); err != nil {
		return ErrGitLinkRefused
	}
	tooLarge := make(chan struct{})
	stop := make(chan struct{})
	go watchGitLinkSize(dest, cancel, tooLarge, stop)
	defer close(stop)
	waitErr := cmd.Wait()
	// Before checkout, missing blobs prove the server honored the filter.
	// Otherwise keep the shallow copy rather than fetching every file version.
	var missing missingGitLinkObjects
	if waitErr == nil {
		args, env := gitLinkArgs("rev-list", "--objects", "--no-object-names", "--missing=print", "HEAD")
		inspect := gitLinkCommand(cloneCtx, dest, args, env)
		inspect.Stdout = &missing
		waitErr = inspect.Run()
	}
	if waitErr == nil && missing {
		args, env := gitLinkArgs("fetch", "--quiet", "--unshallow", "--filter=blob:none", "--no-tags", "--no-recurse-submodules", "--", "origin")
		waitErr = gitLinkCommand(cloneCtx, dest, args, env).Run()
	}
	if waitErr == nil {
		args, env := gitLinkArgs("checkout", "--quiet", "--force", "--no-recurse-submodules")
		waitErr = gitLinkCommand(cloneCtx, dest, args, env).Run()
	}
	select {
	case <-tooLarge:
		_ = os.RemoveAll(dest)
		return ErrGitLinkRefused
	default:
	}
	if waitErr != nil {
		_ = os.RemoveAll(dest)
		return ErrGitLinkRefused
	}
	if size, err := directorySize(dest); err != nil || size > gitLinkMaxBytes {
		_ = os.RemoveAll(dest)
		return ErrGitLinkRefused
	}
	return nil
}

// watchGitLinkSize cancels the clone and signals tooLarge when the destination
// grows past the byte cap.
func watchGitLinkSize(dest string, cancel context.CancelFunc, tooLarge chan<- struct{}, stop <-chan struct{}) {
	ticker := time.NewTicker(gitLinkPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if size, err := directorySize(dest); err == nil && size > gitLinkMaxBytes {
				close(tooLarge)
				cancel()
				return
			}
		}
	}
}

// directorySize sums regular file sizes under root. A missing root counts as zero.
func directorySize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

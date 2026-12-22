package launcher

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Keep Docker connectivity and credential helpers, not Compose overrides or
// host credentials that could end up in a container.
func serverEnv() []string {
	env := []string{}
	for _, key := range []string{"PATH", "HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "SSH_AUTH_SOCK"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}

func dockerValue(parent context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, dockerCheckTimeout)
	defer cancel()
	cmd := dockerCommand(ctx, serverEnv(), args...)
	cmd.WaitDelay = 2 * time.Second
	data, err := cmd.Output()
	return strings.TrimSpace(string(data)), err
}

func (s installation) checkDocker(ctx context.Context, exists bool) error {
	version, err := dockerValue(ctx, "compose", "version", "--short")
	if err != nil {
		return errors.New("install Docker with the Compose plugin and try again")
	}
	if s.Public {
		var major, minor, patch int
		n, _ := fmt.Sscanf(strings.TrimPrefix(version, "v"), "%d.%d.%d", &major, &minor, &patch)
		if n != 3 || major < 2 || major == 2 && (minor < 24 || minor == 24 && patch < 4) {
			return errors.New("public mode needs Docker Compose 2.24.4 or later; update Compose")
		}
	}
	platform, err := dockerValue(ctx, "info", "--format", "{{.OSType}}")
	if err != nil {
		return errors.New("cannot reach Docker; start it, check that you may use it, and try again")
	}
	if s.Sandbox == "on" && platform != "linux" {
		return errors.New("use a Linux Docker daemon or --sandbox off")
	}
	if !exists {
		for _, args := range [][]string{{"ps", "--all", "--quiet"}, {"volume", "ls", "--quiet"}} {
			found, err := dockerValue(ctx, append(args, "--filter", "label=com.docker.compose.project="+s.Project)...)
			if err != nil {
				return errors.New("cannot check the project; start Docker and try again")
			}
			if found != "" {
				return fmt.Errorf("Docker project %s already has containers or volumes; use its original FACTORY_HOME or choose another FACTORY_PROJECT", s.Project)
			}
		}
	}
	return nil
}

func (s installation) prepareImages(ctx context.Context, session *session, exists bool) ([]string, error) {
	refs := imageRefs(s.Registry, s.Tag)
	agent := imageRef(s.Registry, "sandbox-agent", s.Tag)
	if s.Sandbox == "on" {
		refs = append(refs, agent)
	}
	skip := os.Getenv("FACTORY_SKIP_PULL") == "1"
	for _, ref := range refs {
		var err error
		// A restart must work without the registry, so it uses local images.
		if skip || exists || s.Tag == devTag {
			_, err = dockerValue(ctx, "image", "inspect", "--format", "{{.Id}}", ref)
			if err == nil {
				continue
			}
		}
		if !skip {
			err = pullImage(ctx, ref, io.Discard, session)
		}
		if err != nil {
			if ref == agent {
				return nil, fmt.Errorf("build or pull %s or use --sandbox off (%w)", ref, err)
			}
			return nil, fmt.Errorf("image %s is unavailable; build or pull it and retry (%w)", ref, err)
		}
	}
	flags := []string{"--harness", s.Harness}
	if s.Sandbox == "off" {
		return flags, nil
	}
	id, err := dockerValue(ctx, "image", "inspect", "--format", "{{.Id}}", agent)
	if err != nil || !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(id) {
		return nil, fmt.Errorf("cannot find %s; build it or use --sandbox off", agent)
	}
	pin := strings.TrimSuffix(agent, ":"+s.Tag) + ":pin-" + id[7:19]
	if _, err := dockerValue(ctx, "tag", id, pin); err != nil {
		return nil, errors.New("cannot pin the sandbox agent image; check Docker or use --sandbox off")
	}
	gid, err := dockerValue(ctx, "run", "--rm", "--mount", "type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock", "--entrypoint", "stat", imageRef(s.Registry, "worker", s.Tag), "-c", "%g", "/var/run/docker.sock")
	if _, parseErr := strconv.ParseUint(gid, 10, 32); err != nil || parseErr != nil {
		return nil, errors.New("make the Docker socket available at /var/run/docker.sock or use --sandbox off")
	}
	return append(flags, "--sandbox-image", id, "--docker-gid", gid), nil
}

func exportCertificate(ctx context.Context, c compose, out io.Writer) error {
	path := filepath.Join(c.paths.runtime, "factory-root-ca.crt")
	tmp, err := os.CreateTemp(c.paths.runtime, ".root-*")
	if err != nil {
		return err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if err := c.run(ctx, dockerCheckTimeout, "cp", "ui:/data/caddy/pki/authorities/local/root.crt", tmp.Name()); err != nil {
		return errors.New("could not export the root certificate; check the UI logs and retry")
	}
	data, err := os.ReadFile(tmp.Name())
	block, _ := pem.Decode(data)
	if err != nil || block == nil || block.Type != "CERTIFICATE" {
		return errors.New("invalid root certificate; check the UI logs and retry")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !cert.IsCA {
		return errors.New("invalid certificate authority; check the UI logs and retry")
	}
	if err := writeFileAtomic(path, pem.EncodeToMemory(block), 0600); err != nil {
		return err
	}
	fmt.Fprintf(out, "Root certificate: %s\nSHA-256: %X\n", path, sha256.Sum256(block.Bytes))
	return nil
}

// Check this server's own Caddy listener, not a different host DNS points to.
var waitPublic = func(parent context.Context, name string) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	d := tls.Dialer{Config: &tls.Config{ServerName: name}}
	for {
		conn, err := d.DialContext(ctx, "tcp", "127.0.0.1:443")
		if err == nil {
			conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("no trusted certificate yet; check DNS and ports 80 and 443, then retry")
		case <-time.After(2 * time.Second):
		}
	}
}

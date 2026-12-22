package launcher

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leehosanganson/factory"
)

const (
	pullTimeout = 20 * time.Minute
	upTimeout   = 15 * time.Minute
	downTimeout = 5 * time.Minute
)

// compose runs `docker compose` inside the state directory with the .env file
// and no shell. Output goes to the terminal and, redacted, to the log.
type compose struct {
	paths    statePaths
	project  string
	registry string
	tag      string
	port     int
	out      io.Writer
	session  *session
	overlays []string
}

func (c compose) run(parent context.Context, timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	full := []string{"compose", "--project-name", c.project, "--env-file", envFileName, "-f", composeFileName}
	for _, file := range c.overlays {
		full = append(full, "-f", file)
	}
	full = append(full, args...)
	command := dockerCommand(ctx, c.environment(), full...)
	command.Dir = c.paths.home
	command.WaitDelay = 5 * time.Second
	output := io.MultiWriter(c.session.terminal(c.out), c.session)
	command.Stdout = output
	command.Stderr = output
	c.session.logf("running docker compose %v", args)
	err := command.Run()
	c.session.flush()
	if err != nil {
		c.session.logf("docker compose %v failed: %v", args, err)
	}
	return err
}

// environment drops POSTGRES_PASSWORD from the inherited environment: an
// exported value would override the generated one and lock the Controller out.
func (c compose) environment() []string {
	env := c.session.dockerEnv
	if env == nil {
		for _, entry := range os.Environ() {
			if !strings.HasPrefix(entry, "POSTGRES_PASSWORD=") {
				env = append(env, entry)
			}
		}
	}
	// Later entries win, so these override anything the shell exported.
	return append(env,
		"FACTORY_CONTROLLER_IMAGE="+imageRef(c.registry, "controller", c.tag),
		"FACTORY_WORKER_IMAGE="+imageRef(c.registry, "worker", c.tag),
		"FACTORY_UI_IMAGE="+imageRef(c.registry, "ui", c.tag),
		fmt.Sprintf("FACTORY_UI_PORT=%d", c.port),
	)
}

// writeComposeFile installs the embedded Compose file in the state directory.
func writeComposeFile(paths statePaths) error {
	return writeDefinition(paths.home, composeFileName)
}

func writeDefinition(home, name string) error {
	data, err := composefiles.Files.ReadFile(name)
	if err != nil {
		return fmt.Errorf("read embedded Compose file: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(home, name), data, 0o600); err != nil {
		return fmt.Errorf("write Compose file: %w", err)
	}
	return nil
}

// imageRef returns the name of one Factory image, such as the worker.
func imageRef(registry, role, tag string) string {
	return fmt.Sprintf("%s/factory-%s:%s", registry, role, tag)
}

// imageRefs returns the three images the embedded Compose file pulls.
func imageRefs(registry, tag string) []string {
	var refs []string
	for _, role := range []string{"controller", "worker", "ui"} {
		refs = append(refs, imageRef(registry, role, tag))
	}
	return refs
}

// imagesPresent reports whether every image is already available locally.
func imagesPresent(parent context.Context, refs []string) bool {
	for _, ref := range refs {
		ctx, cancel := context.WithTimeout(parent, dockerCheckTimeout)
		command := dockerCommand(ctx, nil, "image", "inspect", ref)
		command.WaitDelay = 2 * time.Second
		err := command.Run()
		cancel()
		if err != nil {
			return false
		}
	}
	return true
}

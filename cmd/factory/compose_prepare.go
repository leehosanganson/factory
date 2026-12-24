package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/leehosanganson/factory/internal/localstack"
)

// These two commands run only inside the stack in deploy/compose, which has no
// Factory binary on the host. Its compose.yaml sets everything they read.

const dockerSocket = "/var/run/docker.sock"

// runComposePrepare makes the files the other services need, before they start.
func runComposePrepare(out io.Writer) error {
	uid, gid, err := composeUser()
	if err != nil {
		return err
	}
	socketGID, err := groupOf(dockerSocket)
	if err != nil {
		return err
	}
	image := os.Getenv("FACTORY_SANDBOX_IMAGE")
	id, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", image).Output()
	if err != nil {
		return fmt.Errorf("Docker did not answer at %s, or has no image %s", dockerSocket, image)
	}
	supplied := func(setting, name string) localstack.SuppliedSecret {
		return localstack.SuppliedSecret{Setting: setting, Given: os.Getenv(setting) != "", Path: "/run/secrets/" + name}
	}
	lines, err := localstack.Prepare(localstack.PrepareOptions{
		DataDir:          "/data",
		ProjectsDir:      "/projects",
		Hostname:         os.Getenv("FACTORY_UI_HOSTNAME"),
		ProxyAddresses:   os.Getenv("FACTORY_PROXY_ADDRESS"),
		Harness:          os.Getenv("FACTORY_HARNESS"),
		AdminUsername:    os.Getenv("FACTORY_ADMIN_USERNAME"),
		AdminPassword:    os.Getenv("FACTORY_ADMIN_PASSWORD"),
		AdminPasswordIn:  supplied("FACTORY_ADMIN_PASSWORD_FILE", "admin-password"),
		DatabasePassword: supplied("FACTORY_DATABASE_PASSWORD_FILE", "database-password"),
		ModelKeySecret:   supplied("FACTORY_MODEL_KEY_SECRET_FILE", "model-key-secret"),
		SandboxImage:     strings.TrimSpace(string(id)),
		DockerGID:        socketGID,
		GatewayContainer: os.Getenv("FACTORY_GATEWAY_CONTAINER"),
		SandboxSubnet:    os.Getenv("FACTORY_SANDBOX_SUBNET"),
		GatewayIP:        os.Getenv("FACTORY_GATEWAY_IP"),
		UID:              uid,
		GID:              gid,
	})
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
	return err
}

// runComposeWorker starts the Worker as FACTORY_UID in the group that owns the
// Docker socket. Compose cannot look that group up, so a person would have to.
func runComposeWorker() error {
	uid, gid, err := composeUser()
	if err != nil {
		return err
	}
	socketGID, err := groupOf(dockerSocket)
	if err != nil {
		return err
	}
	if err := localstack.BecomeUser(uid, gid, []int{socketGID}); err != nil {
		return err
	}
	return syscall.Exec("/factory", []string{"/factory", "worker", "remote", "--config", "/etc/factory/remote-worker.json"}, os.Environ())
}

func composeUser() (uid, gid int, err error) {
	uid, uidErr := strconv.Atoi(os.Getenv("FACTORY_UID"))
	gid, gidErr := strconv.Atoi(os.Getenv("FACTORY_GID"))
	if uidErr != nil || gidErr != nil || uid < 0 || gid < 0 {
		return 0, 0, errors.New("set FACTORY_UID and FACTORY_GID to the numbers that id -u and id -g print")
	}
	return uid, gid, nil
}

func groupOf(path string) (int, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("cannot use the Docker socket: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("cannot read the group of %s", path)
	}
	return int(stat.Gid), nil
}

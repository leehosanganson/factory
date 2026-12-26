package localstack

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

var generatedWorkerID = regexp.MustCompile(`^` + defaultWorkerID + `-[0-9a-f]{8}$`)

// RestoreJournal is the file beside the env file that exists while a restore
// changes the stack, and after one was killed doing so.
func RestoreJournal(envFile string) string {
	return filepath.Join(filepath.Dir(envFile), ".factory-restore.json")
}

// CheckNoRestore refuses to go on with a stack that is only partly restored.
func CheckNoRestore(envFile string) error {
	if _, err := os.Lstat(RestoreJournal(envFile)); !os.IsNotExist(err) {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(envFile), "installation.json")); !os.IsNotExist(err) {
			return errors.New("the server restore was interrupted; run factory server restore --recover before using the server")
		}
		return errors.New("a restore of this Factory is still running or was interrupted part way, so nothing was started. If none is running, undo or finish it with: make restore RECOVER=1 (or ./bin/factory compose restore --recover)")
	}
	return nil
}

// Restored describes where a backup's runtime files are going.
type Restored struct {
	// EnvFile and RuntimeDir are the unpacked copies to change.
	EnvFile    string
	RuntimeDir string
	// FinalRuntimeDir is where RuntimeDir will be moved to. It holds the
	// projects folder, which is also Compose's default place for it.
	FinalRuntimeDir string
	// ServerEnv is the target installation environment, nil for checkouts.
	ServerEnv map[string]string
	// Project is recorded as COMPOSE_PROJECT_NAME unless it is empty.
	Project  string
	UID, GID int
}

// AdoptRestored fits a backup's settings to this computer: its paths and user,
// and new names for what stacks sharing a Docker host must not share. The next
// Init fills in the rest, such as the sandbox's network and the agent login.
func AdoptRestored(restored Restored) error {
	env, err := readEnvFile(restored.EnvFile)
	if err != nil {
		return err
	}
	values := map[string]string{
		"FACTORY_RUNTIME_DIR":      restored.FinalRuntimeDir,
		"FACTORY_PROJECTS_DIR":     "",
		"FACTORY_PROJECTS_DISPLAY": "",
		"FACTORY_UID":              strconv.Itoa(restored.UID),
		"FACTORY_GID":              strconv.Itoa(restored.GID),
		"COMPOSE_PROJECT_NAME":     restored.Project,
		"CLAUDE_CREDENTIALS_FILE":  "",
		envSandboxSubnet:           "",
		envGatewayIP:               "",
		envWorkerIP:                "",
		envSandboxImage:            "",
	}
	workerPath := filepath.Join(restored.RuntimeDir, "worker", "remote-worker.json")
	config, err := readConfigObject(workerPath)
	if err != nil {
		return err
	}
	var block, gateway map[string]json.RawMessage
	var container string
	_ = json.Unmarshal(config["sandbox"], &block)
	_ = json.Unmarshal(block["gateway"], &gateway)
	_ = json.Unmarshal(gateway["container"], &container)
	if target := restored.ServerEnv; target != nil {
		// Only carry the database login and account identity across machines.
		// Install rebuilds the sandbox from its own images and Docker socket.
		setup := filepath.Join(restored.RuntimeDir, "setup")
		if info, err := os.Lstat(filepath.Join(setup, "web-passwords.json")); err != nil || !info.Mode().IsRegular() || env["FACTORY_ADMIN_USERNAME"] == "" {
			return errors.New("the backup has no installed owner account")
		}
		if err := os.Remove(filepath.Join(setup, "admin-password")); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := replaceFile(restored.EnvFile, nil); err != nil {
			return err
		}
		for _, key := range []string{"POSTGRES_PASSWORD", "POSTGRES_USER", "POSTGRES_DB", "FACTORY_ADMIN_USERNAME"} {
			values[key] = env[key]
		}
		values["FACTORY_ADMIN_PASSWORD_FILE"] = adminFile
		values["FACTORY_SIGN_IN"] = "required"
		for _, key := range []string{"FACTORY_UI_BIND", "FACTORY_UI_HOSTNAME", "FACTORY_PUBLIC", "FACTORY_UI_PORT", "FACTORY_ACME_EMAIL"} {
			values[key] = target[key]
		}
		if config["sandbox"] != nil {
			delete(config, "sandbox")
			setPiAdapter(config, "a2a-pi")
		}
	} else if old := env[envGatewayContainer]; old != "" {
		name, err := randomName("factory-gateway-")
		if err != nil {
			return err
		}
		values[envGatewayContainer] = name
		// Both copies may run on one computer, and Docker refuses a network that is in use.
		if values[envSandboxSubnet], err = randomSandboxSubnet(env[envSandboxSubnet]); err != nil {
			return err
		}
		// Init recognizes its own sandbox block by this name.
		if container == old {
			gateway["container"] = mustJSON(name)
			block["gateway"] = mustJSON(gateway)
			config["sandbox"] = mustJSON(block)
		}
	}
	var workerID string
	_ = json.Unmarshal(config["worker_id"], &workerID)
	if generatedWorkerID.MatchString(workerID) {
		// The files of its tickets come with the backup.
		addFormerWorkerID(config, workerID)
		if workerID, err = randomName(defaultWorkerID + "-"); err != nil {
			return err
		}
		config["worker_id"] = mustJSON(workerID)
	}
	var report Report
	if err := writeConfigObject(workerPath, config, &report); err != nil {
		return err
	}
	return setEnvValues(restored.EnvFile, values, &report)
}

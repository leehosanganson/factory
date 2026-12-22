package localstack

import (
	"encoding/json"
	"errors"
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
	if exists(RestoreJournal(envFile)) {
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
	if old := env[envGatewayContainer]; old != "" {
		name, err := randomName("factory-gateway-")
		if err != nil {
			return err
		}
		values[envGatewayContainer] = name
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
		if workerID, err = randomName(defaultWorkerID + "-"); err != nil {
			return err
		}
		config["worker_id"] = mustJSON(workerID)
	}
	var report Report
	if err := writeConfigObject(workerPath, config, &report); err != nil {
		return err
	}
	for key, value := range values {
		if err := setEnvValue(restored.EnvFile, key, value, &report); err != nil {
			return err
		}
	}
	return nil
}

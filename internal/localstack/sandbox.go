package localstack

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// The sandbox overlay (docker-compose.sandbox.yaml) reads these from the
// Compose env file. FACTORY_SANDBOX_SUBNET may be edited; the two addresses
// follow it on the next init.
const (
	envSandbox          = "FACTORY_SANDBOX"
	envGatewayContainer = "FACTORY_GATEWAY_CONTAINER"
	envSandboxSubnet    = "FACTORY_SANDBOX_SUBNET"
	envGatewayIP        = "FACTORY_GATEWAY_IP"
	envWorkerIP         = "FACTORY_WORKER_IP"
	envDockerGID        = "FACTORY_DOCKER_GID"
	envSandboxImage     = "FACTORY_SANDBOX_IMAGE"
)

const (
	gatewaySecretFile = "/run/factory-secrets/gateway-admin-secret"
	gatewayPort       = "8080"
	gatewayAdminPort  = "9090"
	defaultWorkerID   = "local-worker"
)

var pinnedImagePattern = regexp.MustCompile(`^([a-z0-9][a-z0-9._/:-]*@)?sha256:[0-9a-f]{64}$`)

// configureSandbox turns the Worker's Docker sandbox on or off. It manages
// only a sandbox block it wrote, recognized by the gateway container named in
// the env file, and refuses to replace one an operator wrote.
func configureSandbox(options Options, report *Report) error {
	root := options.RuntimeDir
	workerPath := filepath.Join(root, "worker", "remote-worker.json")
	if options.SandboxImage == "" && options.GatewayUpstream != "" {
		return errors.New("a gateway upstream needs the sandbox; pass --sandbox-image too")
	}
	env, err := readEnvFile(options.EnvFile)
	if err != nil {
		return err
	}
	config, err := readConfigObject(workerPath)
	if err != nil {
		return err
	}
	var existing struct {
		Gateway struct {
			Container string `json:"container"`
		} `json:"gateway"`
	}
	_ = json.Unmarshal(config["sandbox"], &existing)
	ours := config["sandbox"] == nil || env[envGatewayContainer] != "" && existing.Gateway.Container == env[envGatewayContainer]

	if options.SandboxImage == "" {
		if config["sandbox"] != nil && ours {
			delete(config, "sandbox")
			setPiAdapter(config, "a2a-pi")
			if err := writeConfigObject(workerPath, config, report); err != nil {
				return err
			}
		}
		// make up treats an env file without FACTORY_SANDBOX as a stack made
		// before the sandbox was its default, so off is recorded as 0.
		if err := setEnvValue(options.EnvFile, envSandboxImage, "", report); err != nil {
			return err
		}
		return setEnvValue(options.EnvFile, envSandbox, "0", report)
	}

	if !ours {
		return fmt.Errorf("%s has a sandbox block this command did not create; edit it by hand or remove it", workerPath)
	}
	if !pinnedImagePattern.MatchString(options.SandboxImage) {
		return fmt.Errorf("sandbox image %q must be pinned as name@sha256:<digest> or by its image ID, sha256:<id>", options.SandboxImage)
	}
	if options.DockerGID < 0 {
		return errors.New("the sandbox needs the group ID that owns the Docker socket")
	}
	if options.GatewayUpstream != "" {
		if u, err := url.Parse(options.GatewayUpstream); err != nil || !u.IsAbs() || u.Host == "" {
			return fmt.Errorf("gateway upstream %q must be an absolute URL", options.GatewayUpstream)
		}
	}

	container := options.GatewayContainer
	if container == "" {
		container = env[envGatewayContainer]
	}
	if container == "" {
		if container, err = randomName("factory-gateway-"); err != nil {
			return err
		}
	}
	subnet := options.SandboxSubnet
	if subnet == "" {
		subnet = env[envSandboxSubnet]
	}
	if subnet == "" {
		if subnet, err = randomSandboxSubnet(""); err != nil {
			return err
		}
	}
	gatewayIP, workerIP, err := controlAddresses(subnet)
	if err != nil {
		return err
	}
	for _, value := range [][2]string{
		{envGatewayContainer, container},
		{envSandboxSubnet, subnet},
		{envGatewayIP, gatewayIP},
		{envWorkerIP, workerIP},
		{envDockerGID, strconv.Itoa(options.DockerGID)},
		{envSandboxImage, options.SandboxImage},
		{envSandbox, "1"},
	} {
		if err := setEnvValue(options.EnvFile, value[0], value[1], report); err != nil {
			return err
		}
	}

	if err := os.MkdirAll(filepath.Join(root, "gateway"), 0o700); err != nil {
		return fmt.Errorf("create runtime directory: %w", err)
	}
	if err := os.Chmod(filepath.Join(root, "gateway"), 0o700); err != nil {
		return fmt.Errorf("make runtime directory private: %w", err)
	}
	secret := filepath.Join(root, "shared", "gateway-admin-secret")
	if exists(secret) {
		report.Kept = append(report.Kept, secret)
	} else if contents, err := newHexSecret(); err != nil {
		return err
	} else if err := writeNew(secret, contents, report); err != nil {
		return err
	}
	if err := updateGatewayConfig(filepath.Join(root, "gateway", "gateway.json"), gatewayIP, options.GatewayUpstream, report); err != nil {
		return err
	}

	block := map[string]json.RawMessage{}
	if config["sandbox"] != nil {
		if err := json.Unmarshal(config["sandbox"], &block); err != nil {
			return fmt.Errorf("%s has an invalid sandbox block: %w", workerPath, err)
		}
	}
	gateway := map[string]json.RawMessage{}
	_ = json.Unmarshal(block["gateway"], &gateway)
	for key, value := range map[string]any{
		"admin_url":         "http://" + gatewayIP + ":" + gatewayAdminPort,
		"admin_secret_file": gatewaySecretFile,
		"url":               "http://" + container + ":" + gatewayPort,
		"container":         container,
	} {
		gateway[key] = mustJSON(value)
	}
	block["enabled"] = mustJSON(true)
	block["image"] = mustJSON(options.SandboxImage)
	block["gateway"] = mustJSON(gateway)
	config["sandbox"] = mustJSON(block)
	// Each Worker sweeps the sandboxes labelled with its ID, so stacks that
	// share a Docker host need their own.
	var workerID string
	_ = json.Unmarshal(config["worker_id"], &workerID)
	if workerID == defaultWorkerID {
		if workerID, err = randomName(defaultWorkerID + "-"); err != nil {
			return err
		}
		config["worker_id"] = mustJSON(workerID)
	}
	if generatedWorkerID.MatchString(workerID) {
		// An older Factory renamed the Worker without a note of the name it had.
		addFormerWorkerID(config, defaultWorkerID)
	}
	setPiAdapter(config, "pi")
	return writeConfigObject(workerPath, config, report)
}

// updateGatewayConfig sets the generated gateway config's admin address and,
// when given, every provider's upstream, keeping anything else an operator
// added, such as a static key file.
func updateGatewayConfig(path, gatewayIP, upstream string, report *Report) error {
	config := map[string]json.RawMessage{}
	if exists(path) {
		var err error
		if config, err = readConfigObject(path); err != nil {
			return err
		}
	}
	upstreams := map[string]map[string]json.RawMessage{}
	_ = json.Unmarshal(config["upstreams"], &upstreams)
	for _, provider := range []string{"anthropic", "openai", "google"} {
		if upstreams[provider] == nil {
			upstreams[provider] = map[string]json.RawMessage{}
		}
		if upstream != "" {
			upstreams[provider]["base_url"] = mustJSON(upstream)
		}
	}
	config["listen"] = mustJSON(":" + gatewayPort)
	config["admin_listen"] = mustJSON(gatewayIP + ":" + gatewayAdminPort)
	config["admin_secret_file"] = mustJSON(gatewaySecretFile)
	config["upstreams"] = mustJSON(upstreams)
	return writeConfigObject(path, config, report)
}

// addFormerWorkerID notes that the Worker had this ID, so that it still gets the next runs of the tickets whose files it
// has. The oldest IDs make room for new ones.
func addFormerWorkerID(config map[string]json.RawMessage, id string) {
	var former []string
	if json.Unmarshal(config["former_worker_ids"], &former) != nil && config["former_worker_ids"] != nil || slices.Contains(former, id) {
		return
	}
	former = append(former, id)
	config["former_worker_ids"] = mustJSON(former[max(0, len(former)-restserver.MaxFormerWorkerIDs):])
}

// setPiAdapter picks the Pi adapter for the generated "pi" profile: the
// sandbox runs Pi with the pi adapter and refuses a2a-pi.
func setPiAdapter(config map[string]json.RawMessage, adapter string) {
	var profiles map[string]map[string]json.RawMessage
	if json.Unmarshal(config["harness_profiles"], &profiles) != nil || profiles["pi"] == nil {
		return
	}
	var current string
	_ = json.Unmarshal(profiles["pi"]["adapter"], &current)
	if harnessAdapterFamily(current) != "pi" {
		return
	}
	profiles["pi"]["adapter"] = mustJSON(adapter)
	config["harness_profiles"] = mustJSON(profiles)
}

// controlAddresses are the fixed addresses of the gateway and the Worker on the
// control network: the second and third host addresses, since Docker gives the
// first to the bridge. A Worker without one may take the gateway's while both
// restart.
func controlAddresses(subnet string) (gateway, worker string, err error) {
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() > 29 || prefix.Masked() != prefix {
		return "", "", fmt.Errorf("%s=%q must be an IPv4 network such as 10.213.0.16/28", envSandboxSubnet, subnet)
	}
	address := prefix.Addr().Next().Next()
	return address.String(), address.Next().String(), nil
}

// randomSandboxSubnet picks one of 4,096 /28 networks in 10.213.0.0/16,
// outside Docker's default address pools, but never the one that is taken.
func randomSandboxSubnet(taken string) (string, error) {
	buffer := make([]byte, 2)
	for {
		if _, err := rand.Read(buffer); err != nil {
			return "", fmt.Errorf("choose sandbox subnet: %w", err)
		}
		index := binary.BigEndian.Uint16(buffer) % 4096
		if subnet := fmt.Sprintf("10.213.%d.%d/28", index/16, index%16*16); subnet != taken {
			return subnet, nil
		}
	}
}

func randomName(prefix string) (string, error) {
	buffer := make([]byte, 4)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate name: %w", err)
	}
	return prefix + hex.EncodeToString(buffer), nil
}

// newHexSecret is the gateway admin secret: 64 hex characters, no newline.
func newHexSecret() ([]byte, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return nil, fmt.Errorf("generate secret: %w", err)
	}
	return []byte(hex.EncodeToString(buffer)), nil
}

func readConfigObject(path string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(data, &config); err != nil || config == nil {
		return nil, fmt.Errorf("%s is not a JSON object", path)
	}
	return config, nil
}

// writeConfigObject replaces path only when its contents change, so a repeated
// init reports nothing updated.
func writeConfigObject(path string, config map[string]json.RawMessage, report *Report) error {
	updated, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	updated = append(updated, '\n')
	if current, err := os.ReadFile(path); err == nil && string(current) == string(updated) {
		return nil
	}
	if err := replaceFile(path, updated); err != nil {
		return err
	}
	report.Updated = append(report.Updated, path)
	return nil
}

func mustJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

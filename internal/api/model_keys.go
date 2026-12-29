package restapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// SavedModelKey is all the browser learns about a stored API key.
type SavedModelKey struct {
	Provider string    `json:"provider"`
	SavedAt  time.Time `json:"saved_at"`
}

// WorkerHarnessReply is the Controller's answer to a Worker harness report. It
// adds the API key for the selected provider, when the operator saved one, to
// the settings the browser also sees. Only the Worker receives it.
type WorkerHarnessReply struct {
	HarnessSettings
	APIKey string `json:"api_key,omitempty"`
	// Agent names the agent a claim runs on. It is sent only to Workers that
	// claim with ready_agents.
	Agent string `json:"agent,omitempty"`
	// Harness names the setup to run when the claim's agent is one an admin made.
	Harness         string `json:"harness,omitempty"`
	SessionRevision uint64 `json:"session_revision,omitempty"`
	// Brief is what the claim's agent is told about itself. It is sent only to Workers that claim with agent_briefs.
	Brief restjobs.AgentBrief `json:"brief,omitzero"`
	// Agents carries each reported agent's settings to a Worker that sends named agents.
	Agents map[string]WorkerAgentReply `json:"agents,omitempty"`
}

// WorkerAgentReply is one agent's settings in a reply to a named-agent report.
type WorkerAgentReply struct {
	HarnessSettings
	APIKey string `json:"api_key,omitempty"`
	// Harness is set for an agent an admin made: the name of the Worker's setup it runs.
	Harness string `json:"harness,omitempty"`
}

type modelKey struct {
	value   string
	savedAt time.Time
}

type sealedModelKey struct {
	Nonce   []byte    `json:"nonce"`
	Sealed  []byte    `json:"sealed"`
	SavedAt time.Time `json:"saved_at"`
}

type modelKeysFile struct {
	Version int                       `json:"version"`
	Keys    map[string]sealedModelKey `json:"keys"`
}

const (
	maxModelKeysFileBytes = 64 << 10
	minModelKeyBytes      = 8
	maxModelKeyBytes      = 512
)

// modelKeyStore seals API keys with AES-256-GCM. The provider name is the
// additional data, so a sealed key cannot be moved to another provider.
type modelKeyStore struct {
	path string
	aead cipher.AEAD
}

func newModelKeyStore(path string, secret [32]byte) (*modelKeyStore, error) {
	block, err := aes.NewCipher(secret[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &modelKeyStore{path: path, aead: aead}, nil
}

// validModelKey accepts one printable ASCII token, as API keys are.
func validModelKey(key string) bool {
	if len(key) < minModelKeyBytes || len(key) > maxModelKeyBytes {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] <= ' ' || key[i] > '~' {
			return false
		}
	}
	return true
}

func (s *modelKeyStore) load() (map[string]modelKey, error) {
	keys := map[string]modelKey{}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return keys, nil
	}
	if err != nil {
		return nil, errors.New("model keys unavailable")
	}
	var file modelKeysFile
	if len(data) > maxModelKeysFileBytes || json.Unmarshal(data, &file) != nil || file.Version != 1 {
		return nil, errors.New("invalid model keys file")
	}
	for provider, sealed := range file.Keys {
		if !ValidHarnessChoice(provider) || len(sealed.Nonce) != s.aead.NonceSize() {
			return nil, errors.New("invalid model keys file")
		}
		plain, err := s.aead.Open(nil, sealed.Nonce, sealed.Sealed, []byte(provider))
		if err != nil || !validModelKey(string(plain)) {
			return nil, errors.New("model keys cannot be opened with this model key secret")
		}
		keys[provider] = modelKey{value: string(plain), savedAt: sealed.SavedAt}
	}
	return keys, nil
}

func (s *modelKeyStore) save(keys map[string]modelKey) error {
	file := modelKeysFile{Version: 1, Keys: map[string]sealedModelKey{}}
	for provider, key := range keys {
		nonce := make([]byte, s.aead.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		file.Keys[provider] = sealedModelKey{Nonce: nonce, Sealed: s.aead.Seal(nil, nonce, []byte(key.value), []byte(provider)), SavedAt: key.savedAt}
	}
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(s.path), ".model-keys-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), s.path)
}

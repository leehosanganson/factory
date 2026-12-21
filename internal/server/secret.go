package restserver

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const apiKeyFileLimit = 4096
const workerClientKeyFileLimit = 1 << 20

// APIKey is an immutable in-memory shared API key. Its value is never
// included in formatting or JSON output. Load a new value to apply rotation.
type APIKey struct {
	digest   [sha256.Size]byte
	set      bool
	resolver *PrincipalResolver
}

type principalCredential struct {
	id     string
	role   string
	digest [sha256.Size]byte
}

// PrincipalResolver immutably maps bearer tokens to configured identities and roles.
// It retains only SHA-256 digests, never raw bearer tokens.
type PrincipalResolver struct {
	entries []principalCredential
}

// Principal is the identity and role resolved from a bearer token.
type Principal struct {
	ID   string
	Role string
}

type principalTokenVerifier struct {
	Version    *int                     `json:"version"`
	Principals *[]*principalTokenRecord `json:"principals"`
}

type principalTokenRecord struct {
	ID          *string `json:"id"`
	TokenSHA256 *string `json:"token_sha256"`
}

// LoadAPIKey reads a single shared API key from a protected regular file.
// File updates do not affect an already loaded value; reload or restart to rotate.
func LoadAPIKey(path string) (APIKey, error) {
	if path == "" {
		return APIKey{}, fmt.Errorf("API key file path must not be empty")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return APIKey{}, fmt.Errorf("open API key file: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return APIKey{}, fmt.Errorf("stat API key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return APIKey{}, fmt.Errorf("API key file must be a regular file")
	}
	if info.Mode().Perm()&^0o600 != 0 || info.Mode().Perm()&0o400 == 0 {
		return APIKey{}, fmt.Errorf("API key file must be owner-readable and inaccessible to group and others")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return APIKey{}, fmt.Errorf("API key file must be owned by the effective user")
	}
	if info.Size() > apiKeyFileLimit {
		return APIKey{}, fmt.Errorf("API key file exceeds %d bytes", apiKeyFileLimit)
	}
	data, err := io.ReadAll(io.LimitReader(file, apiKeyFileLimit+1))
	if err != nil {
		return APIKey{}, fmt.Errorf("read API key file: %w", err)
	}
	if len(data) > apiKeyFileLimit {
		return APIKey{}, fmt.Errorf("API key file exceeds %d bytes", apiKeyFileLimit)
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
		if len(data) > 0 && data[len(data)-1] == '\r' {
			data = data[:len(data)-1]
		}
	}
	if !validAPIKey(data) {
		return APIKey{}, fmt.Errorf("API key file must contain one nonempty token without whitespace or line breaks")
	}
	return APIKey{digest: sha256.Sum256(data), set: true}, nil
}

type ProviderToken struct{ value string }

func (token ProviderToken) Value() string { return token.value }

func LoadProviderToken(path string) (ProviderToken, error) {
	if path == "" {
		return ProviderToken{}, fmt.Errorf("provider token file path must not be empty")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ProviderToken{}, fmt.Errorf("open provider token file: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ProviderToken{}, fmt.Errorf("stat provider token file: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&^0o600 != 0 || info.Mode().Perm()&0o400 == 0 || !ok || stat.Uid != uint32(os.Geteuid()) {
		return ProviderToken{}, errors.New("provider token file must be a private, owner-readable regular file owned by the effective user")
	}
	if info.Size() > apiKeyFileLimit {
		return ProviderToken{}, errors.New("provider token file is too large")
	}
	data, err := io.ReadAll(io.LimitReader(file, apiKeyFileLimit+1))
	if err != nil || len(data) > apiKeyFileLimit {
		return ProviderToken{}, errors.New("read provider token file")
	}
	if info.Size() > int64(apiKeyFileLimit) {
		return ProviderToken{}, errors.New("provider token file is too large")
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
		if len(data) > 0 && data[len(data)-1] == '\r' {
			data = data[:len(data)-1]
		}
	}
	if !validAPIKey(data) {
		return ProviderToken{}, errors.New("provider token file must contain one nonempty token without whitespace")
	}
	return ProviderToken{value: string(data)}, nil
}

// WebhookSecret holds an operator-configured GitHub webhook signing key without
// including its value in ordinary formatting or JSON output.
type WebhookSecret struct{ value []byte }

func LoadWebhookSecret(path string) (WebhookSecret, error) {
	if path == "" {
		return WebhookSecret{}, errors.New("webhook secret file path must not be empty")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return WebhookSecret{}, errors.New("webhook secret file is unavailable or invalid")
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return WebhookSecret{}, errors.New("webhook secret file is unavailable or invalid")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&^0o600 != 0 || info.Mode().Perm()&0o400 == 0 || !ok || stat.Uid != uint32(os.Geteuid()) || info.Size() < 32 || info.Size() > apiKeyFileLimit {
		return WebhookSecret{}, errors.New("webhook secret file must be a private, owner-readable regular file with at least 32 bytes")
	}
	value, err := io.ReadAll(io.LimitReader(file, apiKeyFileLimit+1))
	if err != nil || len(value) < 32 || len(value) > apiKeyFileLimit || !utf8.Valid(value) || bytes.ContainsAny(value, "\x00\r\n") {
		return WebhookSecret{}, errors.New("webhook secret file must contain one nonempty secret of at most 4096 bytes")
	}
	return WebhookSecret{value: bytes.Clone(value)}, nil
}

func (secret WebhookSecret) Value() []byte { return bytes.Clone(secret.value) }
func (WebhookSecret) String() string       { return "[REDACTED]" }
func (WebhookSecret) GoString() string     { return "[REDACTED]" }

// RemoteWorkerSecret stores a remote Worker API shared secret without exposing it through formatting.
type RemoteWorkerSecret struct{ value []byte }

func LoadRemoteWorkerSecret(path string) (RemoteWorkerSecret, error) {
	if value, exists := os.LookupEnv("FACTORY_WORKER_API_TOKEN"); exists {
		if len(value) < 32 || len(value) > apiKeyFileLimit || strings.IndexFunc(value, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
			return RemoteWorkerSecret{}, errors.New("remote Worker API token must contain 32 or more non-whitespace characters")
		}
		return RemoteWorkerSecret{value: []byte(value)}, nil
	}
	secret, err := LoadWebhookSecret(path)
	if err != nil {
		return RemoteWorkerSecret{}, errors.New("remote Worker API secret is unavailable")
	}
	return RemoteWorkerSecret{value: secret.Value()}, nil
}

func (secret RemoteWorkerSecret) Value() []byte { return bytes.Clone(secret.value) }
func (secret RemoteWorkerSecret) Authenticate(candidate string) bool {
	if len(secret.value) == 0 || len(candidate) > apiKeyFileLimit {
		return false
	}
	provided := sha256.Sum256([]byte(candidate))
	configured := sha256.Sum256(secret.value)
	return subtle.ConstantTimeCompare(provided[:], configured[:]) == 1
}
func (RemoteWorkerSecret) String() string   { return "[REDACTED]" }
func (RemoteWorkerSecret) GoString() string { return "[REDACTED]" }

// LoadWorkerClientCertificate loads the public client certificate and its
// protected private key for the worker's controller connection.
func LoadWorkerClientCertificate(certificatePath, keyPath string) (tls.Certificate, error) {
	certificatePEM, err := os.ReadFile(certificatePath)
	if err != nil {
		return tls.Certificate{}, errors.New("load worker client certificate")
	}
	keyPEM, err := readWorkerClientPrivateKey(keyPath)
	if err != nil {
		return tls.Certificate{}, errors.New("load worker client certificate")
	}
	certificate, err := tls.X509KeyPair(certificatePEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, errors.New("load worker client certificate")
	}
	return certificate, nil
}

func readWorkerClientPrivateKey(path string) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == string(filepath.Separator) {
		return nil, errors.New("invalid worker client key file")
	}
	parts := strings.Split(strings.TrimPrefix(path, string(filepath.Separator)), string(filepath.Separator))
	directoryFD, err := unix.Open(string(filepath.Separator), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("worker client key file unavailable")
	}
	defer func() { _ = unix.Close(directoryFD) }()
	for _, part := range parts[:len(parts)-1] {
		nextFD, openErr := unix.Openat(directoryFD, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if openErr != nil {
			return nil, errors.New("worker client key file unavailable")
		}
		if err := unix.Close(directoryFD); err != nil {
			_ = unix.Close(nextFD)
			return nil, errors.New("worker client key file unavailable")
		}
		directoryFD = nextFD
	}
	fd, err := unix.Openat(directoryFD, parts[len(parts)-1], unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("worker client key file unavailable")
	}
	file := os.NewFile(uintptr(fd), "worker client key")
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.New("worker client key file unavailable")
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&^0o600 != 0 || info.Mode().Perm()&0o400 == 0 || stat.Uid != uint32(os.Geteuid()) || info.Size() > workerClientKeyFileLimit {
		return nil, errors.New("worker client key file is not private, regular, owned, and bounded")
	}
	key, err := io.ReadAll(io.LimitReader(file, workerClientKeyFileLimit+1))
	if err != nil || len(key) == 0 || len(key) > workerClientKeyFileLimit {
		return nil, errors.New("worker client key file is unavailable or too large")
	}
	return key, nil
}

func (token ProviderToken) Authenticate(value string) bool {
	if token.value == "" || value == "" {
		return false
	}
	want, got := sha256.Sum256([]byte(token.value)), sha256.Sum256([]byte(value))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}

func (ProviderToken) String() string   { return "[REDACTED]" }
func (ProviderToken) GoString() string { return "[REDACTED]" }

// LoadPrincipalResolver loads named credentials and the legacy shared key into an immutable resolver.
func LoadPrincipalResolver(config Config) (*PrincipalResolver, error) {
	entries := make([]principalCredential, 0, len(config.Principals)+1)
	seenDigests := make(map[[sha256.Size]byte]struct{})
	if config.APIKeyFile != "" {
		key, err := LoadAPIKey(config.APIKeyFile)
		if err != nil {
			return nil, err
		}
		entries = append(entries, principalCredential{id: "legacy-shared", role: "operator", digest: key.digest})
		seenDigests[key.digest] = struct{}{}
	}
	for _, principal := range config.Principals {
		if !principal.Enabled {
			continue
		}
		digest, err := loadPrincipalTokenDigest(principal.TokenFile, principal.ID)
		if err != nil {
			return nil, fmt.Errorf("principal %q token file is unavailable or invalid", principal.ID)
		}
		if _, exists := seenDigests[digest]; exists {
			return nil, errors.New("principal token verifiers must be unique")
		}
		seenDigests[digest] = struct{}{}
		entries = append(entries, principalCredential{id: principal.ID, role: principal.Role, digest: digest})
	}
	return &PrincipalResolver{entries: entries}, nil
}

func loadPrincipalTokenDigest(path, principalID string) ([sha256.Size]byte, error) {
	var empty [sha256.Size]byte
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return empty, err
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return empty, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&^0o600 != 0 || info.Mode().Perm()&0o400 == 0 || !ok || stat.Uid != uint32(os.Geteuid()) {
		return empty, errors.New("unsafe verifier file")
	}
	const verifierLimit = 1 << 20
	if info.Size() > verifierLimit {
		return empty, errors.New("verifier file too large")
	}
	data, err := io.ReadAll(io.LimitReader(file, verifierLimit+1))
	if err != nil || len(data) > verifierLimit {
		return empty, errors.New("verifier file read failed")
	}
	if err := validatePrincipalVerifierJSON(data); err != nil {
		return empty, errors.New("invalid verifier schema")
	}
	var verifier principalTokenVerifier
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&verifier); err != nil || verifier.Version == nil || *verifier.Version != 1 || verifier.Principals == nil || len(*verifier.Principals) == 0 {
		return empty, errors.New("invalid verifier schema")
	}
	ids, digests := map[string]bool{}, map[string]bool{}
	var selected [sha256.Size]byte
	found := false
	for _, record := range *verifier.Principals {
		if record == nil || record.ID == nil || !principalIDPattern.MatchString(*record.ID) || record.TokenSHA256 == nil || !principalBearerDigestPattern.MatchString(*record.TokenSHA256) || ids[*record.ID] || digests[*record.TokenSHA256] {
			return empty, errors.New("invalid verifier principal")
		}
		ids[*record.ID], digests[*record.TokenSHA256] = true, true
		if *record.ID == principalID {
			decoded, _ := hex.DecodeString(*record.TokenSHA256)
			copy(selected[:], decoded)
			found = true
		}
	}
	if !found {
		return empty, errors.New("verifier identity mismatch")
	}
	return selected, nil
}

var principalBearerDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validatePrincipalVerifierJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var consume func(string) error
	consume = func(parent string) error {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok || seen[key] {
					return errors.New("duplicate or invalid field")
				}
				allowed := parent == "" && (key == "version" || key == "principals") || parent == "principal" && (key == "id" || key == "token_sha256")
				if !allowed {
					return errors.New("unknown verifier field")
				}
				seen[key] = true
				child := ""
				if key == "principals" {
					child = "principals"
				}
				if err := consume(child); err != nil {
					return err
				}
			}
			_, err = decoder.Token()
			return err
		case '[':
			child := ""
			if parent == "principals" {
				child = "principal"
			}
			for decoder.More() {
				if err := consume(child); err != nil {
					return err
				}
			}
			_, err := decoder.Token()
			return err
		default:
			return errors.New("invalid JSON delimiter")
		}
	}
	if err := consume(""); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON value")
	}
	return nil
}

// Resolve returns the configured principal matching token; disabled credentials never resolve.
func (resolver *PrincipalResolver) Resolve(token string) (Principal, bool) {
	if resolver == nil || token == "" {
		return Principal{}, false
	}
	got := sha256.Sum256([]byte(token))
	matchedIndex, matched := 0, 0
	for index, entry := range resolver.entries {
		equal := subtle.ConstantTimeCompare(got[:], entry.digest[:])
		if equal == 1 {
			matchedIndex = index
		}
		matched |= equal
	}
	if matched != 1 {
		return Principal{}, false
	}
	entry := resolver.entries[matchedIndex]
	return Principal{ID: entry.id, Role: entry.role}, true
}

func (resolver *PrincipalResolver) APIKey() APIKey {
	return APIKey{resolver: resolver}
}

// Resolve returns the configured principal matching token. Direct legacy APIKey
// values resolve as the shared operator principal.
func (key APIKey) Resolve(token string) (Principal, bool) {
	if key.resolver != nil {
		return key.resolver.Resolve(token)
	}
	if !key.set || token == "" {
		return Principal{}, false
	}
	got := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare(key.digest[:], got[:]) != 1 {
		return Principal{}, false
	}
	return Principal{ID: "legacy-shared", Role: "operator"}, true
}

// Authenticate reports whether token matches the shared key or a configured principal.
func (key APIKey) Authenticate(token string) bool {
	_, ok := key.Resolve(token)
	return ok
}

// String prevents accidental disclosure through ordinary formatting.
func (APIKey) String() string { return "[REDACTED]" }

// GoString prevents accidental disclosure through Go-syntax formatting.
func (APIKey) GoString() string { return "[REDACTED]" }

func validAPIKey(data []byte) bool {
	if len(data) == 0 || !utf8.Valid(data) {
		return false
	}
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == 0 || unicode.IsSpace(r) {
			return false
		}
		data = data[size:]
	}
	return true
}

// ModelKeySecret is the Controller's key for sealing model API keys at rest.
// It is derived from a protected file that is kept apart from the sealed keys.
type ModelKeySecret struct {
	key [32]byte
	set bool
}

func (ModelKeySecret) String() string   { return "[redacted]" }
func (ModelKeySecret) GoString() string { return "server.ModelKeySecret{[redacted]}" }

// Key returns the 32-byte encryption key, or false when none was loaded.
func (s ModelKeySecret) Key() ([32]byte, bool) { return s.key, s.set }

// LoadModelKeySecret reads a random token of at least 32 characters from a
// protected regular file, with the same ownership checks as LoadAPIKey.
func LoadModelKeySecret(path string) (ModelKeySecret, error) {
	if path == "" {
		return ModelKeySecret{}, fmt.Errorf("model key secret file path must not be empty")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ModelKeySecret{}, fmt.Errorf("open model key secret file: %w", err)
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ModelKeySecret{}, fmt.Errorf("stat model key secret file: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&^0o600 != 0 || info.Mode().Perm()&0o400 == 0 || !ok || stat.Uid != uint32(os.Geteuid()) {
		return ModelKeySecret{}, fmt.Errorf("model key secret file must be a regular file owned by the effective user and inaccessible to group and others")
	}
	data, err := io.ReadAll(io.LimitReader(file, apiKeyFileLimit+1))
	if err != nil {
		return ModelKeySecret{}, fmt.Errorf("read model key secret file: %w", err)
	}
	data = []byte(strings.TrimRight(string(data), "\r\n"))
	if len(data) > apiKeyFileLimit || len(data) < 32 || !validAPIKey(data) {
		return ModelKeySecret{}, fmt.Errorf("model key secret file must contain one token of 32 to %d characters without whitespace", apiKeyFileLimit)
	}
	return ModelKeySecret{key: sha256.Sum256(data), set: true}, nil
}

// ErrDSNFile marks a persistence.dsn_file that could not be read or does not
// hold a valid PostgreSQL URL.
var ErrDSNFile = errors.New("persistence.dsn_file")

// LoadPostgresDSN reads the PostgreSQL connection string named by
// persistence.dsn_file with the same rules as the provider token file:
// private, owned by the effective user, one value with an optional trailing
// newline. Errors name only the field, never the path or the content.
func LoadPostgresDSN(path string) (string, error) {
	token, err := LoadProviderToken(path)
	if err != nil {
		return "", fmt.Errorf("%w must be a private, owner-readable regular file owned by the effective user, holding one PostgreSQL URL", ErrDSNFile)
	}
	if err := validatePostgresDSN(token.Value()); err != nil {
		return "", fmt.Errorf("%w %w", ErrDSNFile, err)
	}
	return token.Value(), nil
}

// SignInClientSecret is a sign-in provider's OAuth client secret. Formatting
// it never shows the value.
type SignInClientSecret struct{ value string }

// LoadSignInClientSecret reads a client secret file with the same rules as the
// provider token file: private, owned by the effective user, one value.
func LoadSignInClientSecret(path string) (SignInClientSecret, error) {
	token, err := LoadProviderToken(path)
	if err != nil {
		return SignInClientSecret{}, errors.New("sign-in client secret file must be a private, owner-readable regular file owned by the effective user, holding one secret without whitespace")
	}
	return SignInClientSecret(token), nil
}

func (secret SignInClientSecret) Value() string { return secret.value }
func (SignInClientSecret) String() string       { return "[REDACTED]" }
func (SignInClientSecret) GoString() string     { return "[REDACTED]" }

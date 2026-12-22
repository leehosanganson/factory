package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// AdminClient calls a gateway's admin API.
type AdminClient struct {
	base   *url.URL
	secret string
	http   *http.Client
}

// NewAdminClient returns a client for the admin API at baseURL, an http or
// https origin.
func NewAdminClient(baseURL, secret string) (*AdminClient, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("gateway admin URL must be an http or https origin")
	}
	if len(secret) < 32 || !keyPattern.MatchString(secret) {
		return nil, errors.New("gateway admin secret must be at least 32 printable characters without spaces")
	}
	u.Path = ""
	// No proxy from the environment: the secret and keys go only to the gateway.
	transport := &http.Transport{Proxy: nil, ResponseHeaderTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second}
	return &AdminClient{base: u, secret: secret, http: &http.Client{Transport: transport, Timeout: time.Minute}}, nil
}

// Health checks that the gateway answers and accepts the secret.
func (c *AdminClient) Health(ctx context.Context) (Health, error) {
	var health Health
	err := c.call(ctx, http.MethodGet, "/v1/health", nil, &health)
	return health, err
}

// Issue asks the gateway for a token for one attempt. A tunnel request with
// keys is refused here, so those keys never leave the caller.
func (c *AdminClient) Issue(ctx context.Context, req GrantRequest) (IssuedGrant, error) {
	if req.Tunnel && len(req.Keys) > 0 {
		return IssuedGrant{}, errors.New("gateway admin: a tunnel grant must not carry provider keys")
	}
	var issued IssuedGrant
	if err := c.call(ctx, http.MethodPost, "/v1/grants", req, &issued); err != nil {
		return IssuedGrant{}, err
	}
	if issued.Token == "" {
		return IssuedGrant{}, errors.New("gateway admin: issue returned no token")
	}
	return issued, nil
}

// Revoke ends a token and returns what was left of its budget. Revoking an
// unknown or already revoked token succeeds. The budget is nil for such a token,
// and from an older gateway, which does not say.
func (c *AdminClient) Revoke(ctx context.Context, token string) (*Budget, error) {
	var reply revokeReply
	if err := c.call(ctx, http.MethodPost, "/v1/grants/revoke", map[string]string{"token": token}, &reply); err != nil {
		return nil, err
	}
	if reply.RequestsLeft == nil || reply.BytesLeft == nil {
		return nil, nil
	}
	return &Budget{Requests: *reply.RequestsLeft, Bytes: *reply.BytesLeft}, nil
}

func (c *AdminClient) call(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// The URL error names only the gateway, never the secret or a key.
		return fmt.Errorf("gateway admin %s: %w", path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, adminBodyLimit))
	if err != nil {
		return fmt.Errorf("gateway admin %s: %w", path, err)
	}
	if resp.StatusCode/100 != 2 {
		var failure struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &failure)
		return fmt.Errorf("gateway admin %s: status %d: %s", path, resp.StatusCode, cmp.Or(failure.Error.Message, "no message"))
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("gateway admin %s: invalid reply", path)
	}
	return nil
}

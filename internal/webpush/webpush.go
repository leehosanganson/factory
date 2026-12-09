// Package webpush sends one encrypted Web Push message: RFC 8291 payload
// encryption with the RFC 8188 aes128gcm content coding, authenticated with
// VAPID (RFC 8292) using an ES256 JWT.
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MaxPayload is the largest plaintext Encrypt accepts. The encrypted body is
// the 86-octet header, the plaintext, the 0x02 padding delimiter and the
// 16-octet tag, which keeps the body within the 4096 octets push services take.
const MaxPayload = 3993

const (
	recordSize = 4096
	headerSize = 86
	vapidTTL   = 12 * time.Hour
)

// ErrGone reports that the push service no longer knows the subscription
// (HTTP 404 or 410). The caller should delete the subscription.
var ErrGone = errors.New("push subscription is gone")

var (
	errNoKeys          = errors.New("VAPID keys are missing")
	errPayloadTooLarge = errors.New("push payload is too large")
	errBadP256dh       = errors.New("push subscription p256dh key is invalid")
	errBadAuth         = errors.New("push subscription auth secret is invalid")
	errBadEndpoint     = errors.New("push endpoint must be an https URL on a known push service")
	errRequest         = errors.New("push request failed")
)

// Keys is a VAPID ECDSA P-256 private key. The zero value is not usable;
// create one with GenerateKeys or ParseKeys.
type Keys struct {
	priv *ecdh.PrivateKey
}

// GenerateKeys creates a new VAPID key pair.
func GenerateKeys() (Keys, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return Keys{}, errors.New("could not generate VAPID keys")
	}
	return Keys{priv: priv}, nil
}

// ParseKeys restores keys from the 32-byte scalar returned by MarshalBinary.
func ParseKeys(b []byte) (Keys, error) {
	priv, err := ecdh.P256().NewPrivateKey(b)
	if err != nil {
		return Keys{}, errors.New("VAPID private key is invalid")
	}
	return Keys{priv: priv}, nil
}

// MarshalBinary returns the private scalar, which the caller should seal at rest.
func (k Keys) MarshalBinary() ([]byte, error) {
	if k.priv == nil {
		return nil, errNoKeys
	}
	return k.priv.Bytes(), nil
}

// PublicKey returns the uncompressed public point, base64url without padding.
// It is the browser's applicationServerKey.
func (k Keys) PublicKey() string {
	if k.priv == nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(k.priv.PublicKey().Bytes())
}

// Subscription is a browser PushSubscription. Its JSON form matches
// PushSubscription.toJSON(): {"endpoint": ..., "keys": {"p256dh": ..., "auth": ...}}.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

type wireSubscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// MarshalJSON encodes the subscription in the browser's toJSON shape.
func (s Subscription) MarshalJSON() ([]byte, error) {
	var w wireSubscription
	w.Endpoint = s.Endpoint
	w.Keys.P256dh = s.P256dh
	w.Keys.Auth = s.Auth
	return json.Marshal(w)
}

// UnmarshalJSON decodes the browser's toJSON shape.
func (s *Subscription) UnmarshalJSON(data []byte) error {
	var w wireSubscription
	if err := json.Unmarshal(data, &w); err != nil {
		return errors.New("push subscription JSON is invalid")
	}
	s.Endpoint = w.Endpoint
	s.P256dh = w.Keys.P256dh
	s.Auth = w.Keys.Auth
	return nil
}

// pushSuffixes are the push-service domains accepted as subdomains; the
// exact host fcm.googleapis.com is also accepted.
var pushSuffixes = []string{".push.services.mozilla.com", ".push.apple.com", ".notify.windows.com"}

// Validate reports whether the endpoint is an https URL on a known push
// service and whether the keys decode. Its errors never echo the endpoint.
func (s Subscription) Validate() error {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !knownPushHost(u.Hostname()) {
		return errBadEndpoint
	}
	_, _, err = decodeKeys(s)
	return err
}

func knownPushHost(host string) bool {
	host = strings.ToLower(host)
	if host == "fcm.googleapis.com" {
		return true
	}
	for _, suffix := range pushSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func decodeKeys(s Subscription) (*ecdh.PublicKey, []byte, error) {
	p, err := base64.RawURLEncoding.DecodeString(s.P256dh)
	if err != nil {
		return nil, nil, errBadP256dh
	}
	ua, err := ecdh.P256().NewPublicKey(p)
	if err != nil {
		return nil, nil, errBadP256dh
	}
	auth, err := base64.RawURLEncoding.DecodeString(s.Auth)
	if err != nil || len(auth) != 16 {
		return nil, nil, errBadAuth
	}
	return ua, auth, nil
}

// Encrypt encrypts plaintext for the subscription (RFC 8291 over RFC 8188
// aes128gcm, one record) using a fresh ephemeral key and salt.
func Encrypt(sub Subscription, plaintext []byte) ([]byte, error) {
	if len(plaintext) > MaxPayload {
		return nil, errPayloadTooLarge
	}
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, errors.New("could not generate push ephemeral key")
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, errors.New("could not generate push salt")
	}
	return encrypt(sub, plaintext, as, salt)
}

// encrypt takes the sender ephemeral key and salt as inputs so tests can
// reproduce RFC 8291 Appendix A.
func encrypt(sub Subscription, plaintext []byte, as *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(plaintext) > MaxPayload {
		return nil, errPayloadTooLarge
	}
	ua, authSecret, err := decodeKeys(sub)
	if err != nil {
		return nil, err
	}
	asPub := as.PublicKey().Bytes()
	secret, err := as.ECDH(ua)
	if err != nil {
		return nil, errors.New("push key agreement failed")
	}

	// RFC 8291 section 3.3: key_info binds both public keys.
	keyInfo := "WebPush: info\x00" + string(ua.Bytes()) + string(asPub)
	ikm, err := hkdf.Key(sha256.New, secret, authSecret, keyInfo, 32)
	if err != nil {
		return nil, errors.New("push key derivation failed")
	}
	// RFC 8188 section 2.2 derives the content key and nonce from the salt.
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, errors.New("push key derivation failed")
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, errors.New("push key derivation failed")
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, errors.New("push cipher setup failed")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("push cipher setup failed")
	}

	// RFC 8188 section 2: the final record ends with the 0x02 delimiter.
	record := append(bytes.Clone(plaintext), 0x02)
	ct := gcm.Seal(nil, nonce, record, nil)

	body := make([]byte, 0, headerSize+len(ct))
	body = append(body, salt...)
	body = binary.BigEndian.AppendUint32(body, recordSize)
	body = append(body, byte(len(asPub)))
	body = append(body, asPub...)
	return append(body, ct...), nil
}

// Send encrypts payload for sub and POSTs it to the subscription endpoint
// with a VAPID Authorization header. It returns the HTTP status. A 404 or 410
// status returns ErrGone; other non-2xx statuses return a plain error.
//
// The subscription must already have passed Validate. Redirects are never
// followed: the supplied client is copied and its CheckRedirect is replaced.
// A nil client uses the default transport. Errors never include the endpoint.
func Send(ctx context.Context, client *http.Client, keys Keys, sub Subscription, payload []byte, subject string, ttl time.Duration) (int, error) {
	if keys.priv == nil {
		return 0, errNoKeys
	}
	if subject == "" {
		return 0, errors.New("VAPID subject is required")
	}
	if ttl < 0 {
		return 0, errors.New("push TTL must not be negative")
	}
	endpoint, err := url.Parse(sub.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" {
		return 0, errBadEndpoint
	}
	body, err := Encrypt(sub, payload)
	if err != nil {
		return 0, err
	}
	token, err := signVAPID(keys, endpoint.Scheme+"://"+endpoint.Host, subject, time.Now())
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, errRequest
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.FormatInt(int64(ttl/time.Second), 10))
	req.Header.Set("Urgency", "normal")
	req.Header.Set("Authorization", "vapid t="+token+", k="+keys.PublicKey())

	c := http.Client{}
	if client != nil {
		c = *client
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return 0, errRequest
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))

	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return resp.StatusCode, ErrGone
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return resp.StatusCode, nil
	default:
		return resp.StatusCode, fmt.Errorf("push service returned status %d", resp.StatusCode)
	}
}

// signVAPID builds the ES256 JWT from RFC 8292 section 2. The signature is
// the raw 64-octet r||s form, not ASN.1 DER.
func signVAPID(keys Keys, aud, subject string, now time.Time) (string, error) {
	header, err := json.Marshal(map[string]string{"typ": "JWT", "alg": "ES256"})
	if err != nil {
		return "", errors.New("could not encode VAPID header")
	}
	claims, err := json.Marshal(map[string]any{
		"aud": aud,
		"exp": now.Add(vapidTTL).Unix(),
		"sub": subject,
	})
	if err != nil {
		return "", errors.New("could not encode VAPID claims")
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)

	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), keys.priv.Bytes())
	if err != nil {
		return "", errors.New("VAPID private key is invalid")
	}
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		return "", errors.New("could not sign VAPID token")
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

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
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// RFC 8291 Appendix A intermediate values, with the line breaks removed.
const (
	rfcPlaintext  = "When I grow up, I want to be a watermelon"
	rfcAsPrivate  = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcAsPublic   = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcUaPrivate  = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcUaPublic   = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcSalt       = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcAuth       = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcHeader     = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcCiphertext = "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrdirN6GcG7sFz1y1sqLgVi1VhjVkHsUoEsbI_0LpXMuGvnzQ"
)

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return b
}

// receiver is the browser side: its key pair and auth secret.
type receiver struct {
	priv *ecdh.PrivateKey
	auth []byte
}

func newReceiver(t *testing.T) receiver {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, auth); err != nil {
		t.Fatal(err)
	}
	return receiver{priv: priv, auth: auth}
}

func (r receiver) subscription(endpoint string) Subscription {
	return Subscription{
		Endpoint: endpoint,
		P256dh:   base64.RawURLEncoding.EncodeToString(r.priv.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(r.auth),
	}
}

// decryptForTest is the receiver side of RFC 8291 and RFC 8188 for one record.
func decryptForTest(t *testing.T, r receiver, body []byte) []byte {
	t.Helper()
	if len(body) < headerSize {
		t.Fatalf("body is %d octets, shorter than the header", len(body))
	}
	salt := body[:16]
	if rs := binary.BigEndian.Uint32(body[16:20]); rs != recordSize {
		t.Fatalf("record size = %d, want %d", rs, recordSize)
	}
	idlen := int(body[20])
	keyid := body[21 : 21+idlen]
	ct := body[21+idlen:]

	asPub, err := ecdh.P256().NewPublicKey(keyid)
	if err != nil {
		t.Fatalf("sender key: %v", err)
	}
	secret, err := r.priv.ECDH(asPub)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	keyInfo := "WebPush: info\x00" + string(r.priv.PublicKey().Bytes()) + string(keyid)
	ikm, err := hkdf.Key(sha256.New, secret, r.auth, keyInfo, 32)
	if err != nil {
		t.Fatal(err)
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		t.Fatal(err)
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	record, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	// Strip trailing zero padding, then the 0x02 final-record delimiter.
	i := len(record) - 1
	for i >= 0 && record[i] == 0 {
		i--
	}
	if i < 0 || record[i] != 0x02 {
		t.Fatal("missing padding delimiter")
	}
	return record[:i]
}

func TestEncryptMatchesRFC8291AppendixA(t *testing.T) {
	as, err := ecdh.P256().NewPrivateKey(mustB64(t, rfcAsPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(as.PublicKey().Bytes()); got != rfcAsPublic {
		t.Fatalf("sender public key = %s, want %s", got, rfcAsPublic)
	}
	sub := Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/x",
		P256dh:   rfcUaPublic,
		Auth:     rfcAuth,
	}
	got, err := encrypt(sub, []byte(rfcPlaintext), as, mustB64(t, rfcSalt))
	if err != nil {
		t.Fatal(err)
	}
	want := append(mustB64(t, rfcHeader), mustB64(t, rfcCiphertext)...)
	if !bytes.Equal(got, want) {
		t.Fatalf("encrypted body mismatch\n got %x\nwant %x", got, want)
	}
}

func TestEncryptRejectsOversizePayload(t *testing.T) {
	r := newReceiver(t)
	sub := r.subscription("https://fcm.googleapis.com/x")
	if _, err := Encrypt(sub, make([]byte, MaxPayload)); err != nil {
		t.Fatalf("payload at the limit: %v", err)
	}
	if _, err := Encrypt(sub, make([]byte, MaxPayload+1)); err == nil {
		t.Fatal("payload over the limit was accepted")
	}
}

type captured struct {
	method string
	path   string
	header http.Header
	body   []byte
}

func TestSendRoundTrip(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	r := newReceiver(t)
	got := make(chan captured, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		got <- captured{method: req.Method, path: req.URL.Path, header: req.Header.Clone(), body: b}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	payload := []byte(`{"title":"hello"}`)
	sub := r.subscription(srv.URL + "/push/token-1")
	status, err := Send(context.Background(), srv.Client(), keys, sub, payload, "mailto:ops@example.com", 60*time.Second)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if status != http.StatusCreated {
		t.Fatalf("status = %d, want 201", status)
	}

	c := <-got
	if c.method != http.MethodPost || c.path != "/push/token-1" {
		t.Fatalf("request = %s %s", c.method, c.path)
	}
	if ce := c.header.Get("Content-Encoding"); ce != "aes128gcm" {
		t.Errorf("Content-Encoding = %q", ce)
	}
	if ct := c.header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q", ct)
	}
	if ttl := c.header.Get("TTL"); ttl != "60" {
		t.Errorf("TTL = %q, want 60", ttl)
	}
	if u := c.header.Get("Urgency"); u != "normal" {
		t.Errorf("Urgency = %q", u)
	}
	if pt := decryptForTest(t, r, c.body); !bytes.Equal(pt, payload) {
		t.Fatalf("decrypted payload = %q, want %q", pt, payload)
	}
	checkVAPID(t, c.header.Get("Authorization"), keys, srv.URL)
}

// checkVAPID verifies the Authorization header per RFC 8292: the ES256
// signature, the public key in k, and the aud/exp/sub claims.
func checkVAPID(t *testing.T, auth string, keys Keys, wantAud string) {
	t.Helper()
	rest, ok := strings.CutPrefix(auth, "vapid ")
	if !ok {
		t.Fatalf("Authorization = %q, want vapid scheme", auth)
	}
	var token, k string
	for _, part := range strings.Split(rest, ", ") {
		if v, ok := strings.CutPrefix(part, "t="); ok {
			token = v
		}
		if v, ok := strings.CutPrefix(part, "k="); ok {
			k = v
		}
	}
	if k != keys.PublicKey() {
		t.Fatalf("k = %q, want the VAPID public key", k)
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(k)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pubBytes)
	if err != nil {
		t.Fatal(err)
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d parts", len(parts))
	}
	sig := mustB64(t, parts[2])
	if len(sig) != 64 {
		t.Fatalf("ES256 signature is %d octets, want 64 raw r||s", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Fatal("VAPID signature does not verify")
	}

	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	mustJSON(t, parts[0], &header)
	if header.Alg != "ES256" || header.Typ != "JWT" {
		t.Errorf("header = %+v", header)
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	mustJSON(t, parts[1], &claims)
	if claims.Aud != wantAud {
		t.Errorf("aud = %q, want %q", claims.Aud, wantAud)
	}
	if claims.Sub != "mailto:ops@example.com" {
		t.Errorf("sub = %q", claims.Sub)
	}
	now := time.Now()
	exp := time.Unix(claims.Exp, 0)
	if exp.Before(now.Add(12*time.Hour-time.Minute)) || exp.After(now.Add(12*time.Hour+time.Minute)) {
		t.Errorf("exp = %v, want about now+12h", exp)
	}
}

func mustJSON(t *testing.T, part string, v any) {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestSendStatusMapping(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	r := newReceiver(t)
	cases := []struct {
		name     string
		status   int
		wantCode int
		wantGone bool
		wantErr  bool
	}{
		{name: "created", status: http.StatusCreated},
		{name: "accepted", status: http.StatusAccepted},
		{name: "gone", status: http.StatusGone, wantCode: http.StatusGone, wantGone: true, wantErr: true},
		{name: "not found", status: http.StatusNotFound, wantCode: http.StatusNotFound, wantGone: true, wantErr: true},
		{name: "server error", status: http.StatusInternalServerError, wantCode: http.StatusInternalServerError, wantErr: true},
		{name: "too large", status: http.StatusRequestEntityTooLarge, wantCode: http.StatusRequestEntityTooLarge, wantErr: true},
		{name: "redirect not followed", status: http.StatusFound, wantCode: http.StatusFound, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if tc.status == http.StatusFound {
					http.Redirect(w, req, "/elsewhere", http.StatusFound)
					return
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			status, err := Send(context.Background(), srv.Client(), keys, r.subscription(srv.URL+"/p"), []byte("hi"), "mailto:ops@example.com", time.Minute)
			wantStatus := tc.wantCode
			if wantStatus == 0 {
				wantStatus = tc.status
			}
			if status != wantStatus {
				t.Errorf("status = %d, want %d", status, wantStatus)
			}
			if got := errors.Is(err, ErrGone); got != tc.wantGone {
				t.Errorf("ErrGone = %v, want %v (err %v)", got, tc.wantGone, err)
			}
			if (err != nil) != tc.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), srv.URL) {
				t.Errorf("error echoes the endpoint: %v", err)
			}
		})
	}
}

func TestKeysSurviveMarshal(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := keys.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseKeys(raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.PublicKey() != keys.PublicKey() {
		t.Fatalf("public key changed across marshal: %s vs %s", parsed.PublicKey(), keys.PublicKey())
	}
	if pub := mustB64(t, keys.PublicKey()); len(pub) != 65 || pub[0] != 0x04 {
		t.Fatalf("public key is not an uncompressed P-256 point (%d octets)", len(pub))
	}
	if _, err := ParseKeys([]byte{1, 2, 3}); err == nil {
		t.Fatal("ParseKeys accepted a short scalar")
	}
}

func TestSubscriptionJSONShape(t *testing.T) {
	var sub Subscription
	in := `{"endpoint":"https://fcm.googleapis.com/fcm/send/abc","expirationTime":null,"keys":{"p256dh":"P","auth":"A"}}`
	if err := json.Unmarshal([]byte(in), &sub); err != nil {
		t.Fatal(err)
	}
	if sub.Endpoint != "https://fcm.googleapis.com/fcm/send/abc" || sub.P256dh != "P" || sub.Auth != "A" {
		t.Fatalf("decoded = %+v", sub)
	}
	out, err := json.Marshal(sub)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"endpoint":"https://fcm.googleapis.com/fcm/send/abc","keys":{"p256dh":"P","auth":"A"}}`
	if string(out) != want {
		t.Fatalf("encoded = %s, want %s", out, want)
	}
}

func TestValidate(t *testing.T) {
	r := newReceiver(t)
	allowed := []string{
		"https://fcm.googleapis.com/fcm/send/abc",
		"https://updates.push.services.mozilla.com/wpush/v2/abc",
		"https://sub.push.services.mozilla.com/wpush/v2/abc",
		"https://web.push.apple.com/abc",
		"https://other.push.apple.com/abc",
		"https://wns2-pn1p.notify.windows.com/w/?token=abc",
	}
	for _, endpoint := range allowed {
		if err := r.subscription(endpoint).Validate(); err != nil {
			t.Errorf("Validate(%s) = %v, want nil", endpoint, err)
		}
	}
	refused := []string{
		"http://fcm.googleapis.com/fcm/send/abc",
		"https://example.com/abc",
		"https://push.apple.com.evil.example/abc",
		"https://evilpush.apple.com/abc",
		"https://fcm.googleapis.com.evil.example/abc",
		"https://fcm.googleapis.com@evil.example/abc",
		"https://fcm.googleapis.com:8443/abc",
		"not a url",
	}
	for _, endpoint := range refused {
		if err := r.subscription(endpoint).Validate(); err == nil {
			t.Errorf("Validate(%s) = nil, want error", endpoint)
		}
	}

	const secretEndpoint = "https://example.com/secret-token-123"
	err := r.subscription(secretEndpoint).Validate()
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("Validate error %v must refuse without echoing the endpoint", err)
	}

	badP256dh := r.subscription("https://fcm.googleapis.com/abc")
	badP256dh.P256dh = base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	if err := badP256dh.Validate(); err == nil {
		t.Error("Validate accepted an off-curve p256dh key")
	}
	badAuth := r.subscription("https://fcm.googleapis.com/abc")
	badAuth.Auth = base64.RawURLEncoding.EncodeToString(make([]byte, 8))
	if err := badAuth.Validate(); err == nil {
		t.Error("Validate accepted an 8-octet auth secret")
	}
}

package restserver

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"net/url"
	"time"
)

// Two-step sign-in uses time-based one-time codes (RFC 6238) as authenticator
// apps make them by default: HMAC-SHA1, a 30-second step and 6 digits.
const (
	totpPeriod      = 30
	totpDigits      = 6
	totpSecretBytes = 20
)

var totpBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// totpStepAt is the RFC 6238 time step that t falls in.
func totpStepAt(t time.Time) uint64 {
	return uint64(t.Unix()) / totpPeriod
}

// hotp is the RFC 4226 code for counter, with digits decimal digits.
func hotp(secret []byte, counter uint64, digits int) string {
	mac := hmac.New(sha1.New, secret)
	var message [8]byte
	binary.BigEndian.PutUint64(message[:], counter)
	mac.Write(message[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	out := make([]byte, digits)
	for i := digits - 1; i >= 0; i-- {
		out[i] = byte('0' + value%10)
		value /= 10
	}
	return string(out)
}

// matchTOTP checks code against the steps one before, at and one after now,
// which allows for clock drift and a code typed as it changes. A step at or
// before lastUsed is refused, so each code works once. It returns the step
// that matched.
func matchTOTP(secret []byte, code string, now time.Time, lastUsed uint64) (uint64, bool) {
	if !isSixDigits(code) {
		return 0, false
	}
	current := totpStepAt(now)
	for step := current - 1; step <= current+1; step++ {
		if step > lastUsed && subtle.ConstantTimeCompare([]byte(hotp(secret, step, totpDigits)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// totpSecretText is the secret as authenticator apps take it for manual entry.
func totpSecretText(secret []byte) string {
	return totpBase32.EncodeToString(secret)
}

// totpURI is the otpauth:// link that adds the account to an authenticator app.
func totpURI(issuer, username string, secret []byte) string {
	query := url.Values{"secret": {totpSecretText(secret)}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+username) + "?" + query.Encode()
}

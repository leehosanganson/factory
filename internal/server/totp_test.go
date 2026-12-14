package restserver

import (
	"strings"
	"testing"
	"time"
)

// The SHA-1 vectors of RFC 6238, Appendix B: an 8-digit code for each time, with
// the 20-byte ASCII secret "12345678901234567890".
func TestTOTPMatchesRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	vectors := []struct {
		unix int64
		code string
	}{
		{59, "94287082"},
		{1111111109, "07081804"},
		{1111111111, "14050471"},
		{1234567890, "89005924"},
		{2000000000, "69279037"},
		{20000000000, "65353130"},
	}
	for _, v := range vectors {
		step := totpStepAt(time.Unix(v.unix, 0))
		if got := hotp(secret, step, 8); got != v.code {
			t.Errorf("time %d: got %s, want %s", v.unix, got, v.code)
		}
		// The 6-digit code Factory asks for is the same value with fewer digits.
		if got := hotp(secret, step, totpDigits); got != v.code[2:] {
			t.Errorf("time %d: 6-digit code %s, want %s", v.unix, got, v.code[2:])
		}
	}
}

func TestTOTPAcceptsOneStepEitherSideAndNoFurther(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1234567890, 0)
	current := totpStepAt(now)
	for offset, want := range map[int]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		code := hotp(secret, uint64(int64(current)+int64(offset)), totpDigits)
		step, ok := matchTOTP(secret, code, now, 0)
		if ok != want {
			t.Errorf("offset %d: accepted %v, want %v", offset, ok, want)
		}
		if ok && step != uint64(int64(current)+int64(offset)) {
			t.Errorf("offset %d: matched step %d", offset, step)
		}
	}
}

func TestTOTPRefusesACodeAtOrBeforeTheLastUsedStep(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1234567890, 0)
	current := totpStepAt(now)
	code := hotp(secret, current, totpDigits)
	if _, ok := matchTOTP(secret, code, now, current); ok {
		t.Fatal("a code was accepted twice in its step")
	}
	earlier := hotp(secret, current-1, totpDigits)
	if _, ok := matchTOTP(secret, earlier, now, current); ok {
		t.Fatal("a code older than the last used one was accepted")
	}
	later := hotp(secret, current+1, totpDigits)
	if step, ok := matchTOTP(secret, later, now, current); !ok || step != current+1 {
		t.Fatalf("the next step's code was refused: %v %d", ok, step)
	}
}

func TestTOTPRefusesMalformedCodes(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1234567890, 0)
	code := hotp(secret, totpStepAt(now), totpDigits)
	for _, bad := range []string{"", code[:5], code + "0", " " + code, "abcdef", strings.Repeat("9", 100)} {
		if _, ok := matchTOTP(secret, bad, now, 0); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestTOTPURIAndSecretEncoding(t *testing.T) {
	secret := []byte("12345678901234567890")
	if got := totpSecretText(secret); got != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Fatalf("base32 secret %q", got)
	}
	uri := totpURI("Factory", "dana-lee", secret)
	if uri != "otpauth://totp/Factory:dana-lee?algorithm=SHA1&digits=6&issuer=Factory&period=30&secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Fatalf("otpauth URI %q", uri)
	}
}

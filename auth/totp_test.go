package auth

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// The test vectors of RFC 6238 appendix B for SHA-1. The RFC prints eight
// digits; an authenticator app shows the last six.
func TestTOTPMatchesRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	for _, v := range []struct {
		unix  int64
		eight string
	}{
		{59, "94287082"},
		{1111111109, "07081804"},
		{1111111111, "14050471"},
		{1234567890, "89005924"},
		{2000000000, "69279037"},
		{20000000000, "65353130"},
	} {
		step := totpStep(time.Unix(v.unix, 0))
		if got := hotp(secret, step, 8); got != v.eight {
			t.Errorf("at %d: %s, want %s", v.unix, got, v.eight)
		}
		if got := hotp(secret, step, totpDigits); got != v.eight[2:] {
			t.Errorf("at %d: six digits %s, want %s", v.unix, got, v.eight[2:])
		}
	}
}

// The test vectors of RFC 4226 appendix D, which RFC 6238 builds on.
func TestHOTPMatchesRFC4226(t *testing.T) {
	secret := []byte("12345678901234567890")
	want := []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"}
	for counter, w := range want {
		if got := hotp(secret, int64(counter), 6); got != w {
			t.Errorf("counter %d: %s, want %s", counter, got, w)
		}
	}
}

func TestTOTPStepIsThirtySeconds(t *testing.T) {
	if totpStep(time.Unix(59, 0)) != 1 || totpStep(time.Unix(60, 0)) != 2 || totpStep(time.Unix(89, 0)) != 2 {
		t.Fatal("steps are not 30 seconds long")
	}
}

func TestMatchStepAcceptsOneStepEitherSideAndNothingElse(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1_700_000_010, 0)
	step := totpStep(now)
	for offset := int64(-3); offset <= 3; offset++ {
		got, ok := matchStep(secret, hotp(secret, step+offset, totpDigits), now)
		want := offset >= -1 && offset <= 1
		if ok != want {
			t.Errorf("a code from %d steps away: accepted = %v", offset, ok)
		}
		if ok && got != step+offset {
			t.Errorf("a code from %d steps away matched step %d", offset, got-step)
		}
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12 345", "１２３４５６"} {
		if _, ok := matchStep(secret, bad, now); ok {
			t.Errorf("%q was accepted as a code", bad)
		}
	}
}

func TestCleanCode(t *testing.T) {
	if got := cleanCode(" 123 456\t"); got != "123456" {
		t.Fatalf("cleanCode = %q", got)
	}
}

func TestSecretTextAndLink(t *testing.T) {
	secret := []byte("12345678901234567890")
	text := secretText(secret)
	if text != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Fatalf("secret as text = %s", text)
	}
	link := otpauthURL("Example Site: Beta", "Person+tag@Example.com", secret)
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("link = %s", link)
	}
	// The label is "issuer:account"; a colon inside the issuer would split
	// it in the wrong place, so it is dropped.
	if u.Path != "/Example Site Beta:Person+tag@Example.com" {
		t.Fatalf("label = %q", u.Path)
	}
	if q.Get("secret") != text || q.Get("issuer") != "Example Site Beta" || q.Get("algorithm") != "SHA1" || q.Get("digits") != "6" || q.Get("period") != "30" {
		t.Fatalf("parameters = %v", q)
	}
	if strings.Contains(link, " ") || strings.Contains(link, "+tag") && !strings.Contains(link, "%2Btag") {
		t.Fatalf("the link is not escaped: %s", link)
	}
}

func TestSecretIsEncryptedPerAccount(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	box, err := newSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("12345678901234567890")
	sealed := box.seal(secret, 42)
	if bytes.Contains(sealed, secret) {
		t.Fatal("the stored form contains the secret")
	}
	if again := box.seal(secret, 42); bytes.Equal(again, sealed) {
		t.Fatal("sealing twice gave the same bytes: the nonce is not random")
	}
	got, err := box.open(sealed, 42)
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("open = %q, %v", got, err)
	}
	// A secret copied onto another account's row does not open.
	if _, err := box.open(sealed, 43); err == nil {
		t.Fatal("a secret sealed for one account opened for another")
	}
	// Neither does one that was altered, or one under another key.
	tampered := append([]byte{}, sealed...)
	tampered[len(tampered)-1] ^= 1
	if _, err := box.open(tampered, 42); err == nil {
		t.Fatal("an altered secret opened")
	}
	other, _ := newSecretBox(bytes.Repeat([]byte{8}, 32))
	if _, err := other.open(sealed, 42); err == nil {
		t.Fatal("a secret opened under a different key")
	}
	for _, short := range [][]byte{nil, {1}, sealed[:10]} {
		if _, err := box.open(short, 42); err == nil {
			t.Fatalf("%d bytes opened", len(short))
		}
	}
	if _, err := newSecretBox(make([]byte, 16)); err == nil {
		t.Fatal("a 16-byte key was accepted")
	}
}

func TestSecretKeyNeverPrints(t *testing.T) {
	key := SecretKey(bytes.Repeat([]byte{0x41}, 32))
	for _, text := range []string{fmt.Sprint(key), fmt.Sprintf("%v %+v %#v %s %x %q", key, key, key, key, key, key), fmt.Sprintf("%v", Options{SecretKey: key})} {
		if strings.Contains(text, "AAAA") || strings.Contains(text, "4141") || strings.Contains(text, "65 65") {
			t.Fatalf("the key was printed: %s", text)
		}
	}
}

func TestLoadSecretKey(t *testing.T) {
	raw := bytes.Repeat([]byte{0xfb, 0xff}, 16)
	load := func(value string, set bool) (SecretKey, error) {
		l := config.NewLoaderFrom(func(k string) (string, bool) {
			if k == "AUTH_SECRET_KEY" && set {
				return value, true
			}
			return "", false
		})
		key := LoadSecretKey(l)
		return key, l.Err()
	}
	if key, err := load("", false); err != nil || key != nil {
		t.Fatalf("unset: %v, %v", key, err)
	}
	for name, enc := range map[string]*base64.Encoding{"standard": base64.StdEncoding, "url-safe": base64.URLEncoding, "unpadded": base64.RawStdEncoding, "unpadded url-safe": base64.RawURLEncoding} {
		key, err := load(enc.EncodeToString(raw), true)
		if err != nil || !bytes.Equal(key, raw) {
			t.Errorf("%s base64: %v", name, err)
		}
	}
	for name, value := range map[string]string{
		"too short":  base64.StdEncoding.EncodeToString(raw[:16]),
		"too long":   base64.StdEncoding.EncodeToString(append(raw, 1)),
		"not base64": "this is not a key!",
	} {
		key, err := load(value, true)
		if err == nil || key != nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), value) {
			t.Errorf("%s: the problem report repeats the value: %v", name, err)
		}
	}
}

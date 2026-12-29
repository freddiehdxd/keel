package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// The settings of the codes, which are the ones every authenticator app
// supports: RFC 6238 with HMAC-SHA-1, six digits, a new code every 30
// seconds.
const (
	totpDigits = 6
	totpPeriod = 30 * time.Second
	// totpSkew is how many steps before and after the current one are
	// accepted, to allow for a phone clock that is a little off.
	totpSkew = 1
	// totpSecretBytes is the length of a shared secret: the 160 bits RFC
	// 4226 recommends.
	totpSecretBytes = 20
)

// totpStep returns the number of the 30-second step that contains t.
func totpStep(t time.Time) int64 { return t.Unix() / int64(totpPeriod/time.Second) }

// hotp returns the code for one counter value, per RFC 4226: an HMAC-SHA-1
// of the counter, cut down to the wanted number of decimal digits. SHA-1 is
// what the standard and the apps use; the weaknesses known in SHA-1 do not
// affect its use inside an HMAC.
func hotp(secret []byte, counter int64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter))
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, value%mod)
}

// cleanCode removes the spaces people type inside or around a code.
func cleanCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\u00a0' {
			return -1
		}
		return r
	}, s)
}

// isTOTPCode reports whether s has the shape of an authenticator code.
func isTOTPCode(s string) bool {
	if len(s) != totpDigits {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// matchStep reports which step a code belongs to, looking at the current
// step and one either side. Every candidate is compared, in constant time,
// whether or not an earlier one matched.
func matchStep(secret []byte, code string, now time.Time) (step int64, ok bool) {
	if !isTOTPCode(code) {
		return 0, false
	}
	current := totpStep(now)
	for offset := int64(-totpSkew); offset <= totpSkew; offset++ {
		if subtle.ConstantTimeCompare([]byte(hotp(secret, current+offset, totpDigits)), []byte(code)) == 1 {
			step, ok = current+offset, true
		}
	}
	return step, ok
}

// newTOTPSecret returns a new random shared secret.
func newTOTPSecret() []byte {
	b := make([]byte, totpSecretBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return b
}

// secretEncoding is how a shared secret is written as text: base32 without
// padding, which is what authenticator apps take when it is typed by hand.
var secretEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// secretText returns a shared secret as text.
func secretText(secret []byte) string { return secretEncoding.EncodeToString(secret) }

// otpauthURL returns the link a QR code carries to an authenticator app, in
// the "Key URI" format the apps share. issuer is the site's name and account
// the email address; the app shows both.
func otpauthURL(issuer, account string, secret []byte) string {
	// The label is "issuer:account", so neither part may hold a colon.
	issuer = strings.TrimSpace(strings.ReplaceAll(issuer, ":", ""))
	account = strings.ReplaceAll(account, ":", "")
	label := account
	if issuer != "" {
		label = issuer + ":" + account
	}
	q := url.Values{}
	q.Set("secret", secretText(secret))
	if issuer != "" {
		q.Set("issuer", issuer)
	}
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	// Apps disagree on whether "+" means a space. Nothing is left to chance:
	// a space is written as %20 and a real plus sign as %2B, everywhere.
	return "otpauth://totp/" + strings.ReplaceAll(url.PathEscape(label), "+", "%2B") + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
}

// SecretKey is the key that two-factor secrets are encrypted with before
// they are stored: 32 random bytes. It never prints: every way of
// formatting or logging it yields "[redacted]".
type SecretKey []byte

// redactedKey is what a SecretKey prints as.
const redactedKey = "[redacted]"

// mask returns what the key prints as: nothing when unset, so a missing key
// is still visible when debugging.
func (k SecretKey) mask() string {
	if len(k) == 0 {
		return ""
	}
	return redactedKey
}

// String implements fmt.Stringer.
func (k SecretKey) String() string { return k.mask() }

// GoString implements fmt.GoStringer.
func (k SecretKey) GoString() string { return k.mask() }

// Format implements fmt.Formatter, so no verb can print the bytes.
func (k SecretKey) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.mask()) }

// LogValue implements slog.LogValuer.
func (k SecretKey) LogValue() slog.Value { return slog.StringValue(k.mask()) }

// MarshalText implements encoding.TextMarshaler, which JSON encoding uses.
func (k SecretKey) MarshalText() ([]byte, error) { return []byte(k.mask()), nil }

// LoadSecretKey reads AUTH_SECRET_KEY: 32 random bytes in base64, the key
// two-factor secrets are encrypted with. It returns nil when the setting is
// not there, which leaves two-factor login unavailable. A value that is not
// base64, or not exactly 32 bytes, is reported as a problem.
//
// Make a key with: openssl rand -base64 32
//
// Keep the key for as long as any account uses two-factor. Without it the
// stored secrets cannot be read, and those accounts can only get in with a
// recovery code.
func LoadSecretKey(l *config.Loader) SecretKey {
	text := l.Secret("AUTH_SECRET_KEY", config.Optional()).Reveal()
	if text == "" {
		return nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(text); err == nil {
			if len(key) != 32 {
				break
			}
			return SecretKey(key)
		}
	}
	l.Problem("AUTH_SECRET_KEY must be 32 random bytes in base64 (make one with: openssl rand -base64 32)")
	return nil
}

// secretBox encrypts two-factor secrets for storage with AES-256-GCM.
type secretBox struct {
	aead cipher.AEAD
}

// sealedVersion is the first byte of every stored secret. It leaves room to
// change the format later.
const sealedVersion = 1

// newSecretBox returns a secretBox for a 32-byte key.
func newSecretBox(key []byte) (*secretBox, error) {
	if len(key) != 32 {
		return nil, errors.New("auth: Options.SecretKey must be exactly 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &secretBox{aead: aead}, nil
}

// bound returns the data a sealed secret is tied to: the account it belongs
// to. A stored secret copied onto another account's row does not open.
func bound(userID int64) []byte {
	b := make([]byte, 0, 32)
	b = append(b, "keel/auth/two-factor/"...)
	return binary.BigEndian.AppendUint64(b, uint64(userID))
}

// seal encrypts a secret for one account. The result is a version byte, a
// random nonce, and the ciphertext with its authentication tag.
func (b *secretBox) seal(secret []byte, userID int64) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	out := append([]byte{sealedVersion}, nonce...)
	return b.aead.Seal(out, nonce, secret, bound(userID))
}

// open decrypts a stored secret. It fails if the bytes were altered, belong
// to another account or were sealed under another key.
func (b *secretBox) open(sealed []byte, userID int64) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < 1+n+b.aead.Overhead() || sealed[0] != sealedVersion {
		return nil, errors.New("auth: a stored two-factor secret is malformed")
	}
	secret, err := b.aead.Open(nil, sealed[1:1+n], sealed[1+n:], bound(userID))
	if err != nil {
		return nil, errors.New("auth: a stored two-factor secret could not be decrypted")
	}
	return secret, nil
}

// Recovery codes look like "k7m2p-9xq4d": ten characters from an alphabet
// of 32 that leaves out the letters easily mistaken for digits. That is 50
// random bits, far more than the attempt limits let anyone search.
const (
	recoveryAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"
	recoveryCodeLen  = 10
	// recoveryCodeCount is how many codes an account gets.
	recoveryCodeCount = 10
)

// newRecoveryCode returns one random recovery code, as shown to its owner.
func newRecoveryCode() string {
	var raw [recoveryCodeLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	out := make([]byte, 0, recoveryCodeLen+1)
	for i, b := range raw {
		if i == recoveryCodeLen/2 {
			out = append(out, '-')
		}
		// The alphabet has 32 entries, so five bits of each byte pick one
		// with no bias.
		out = append(out, recoveryAlphabet[b&31])
	}
	return string(out)
}

// cleanRecoveryCode turns what someone typed into the form that is hashed:
// lower case, without spaces or dashes, with the letters that are not in the
// alphabet read as the digits they look like. It returns "" for anything
// that cannot be a recovery code.
func cleanRecoveryCode(s string) string {
	out := make([]byte, 0, recoveryCodeLen)
	for _, r := range strings.ToLower(cleanCode(s)) {
		switch r {
		case '-', '\u2010', '\u2011', '\u2012', '\u2013', '\u2014':
			continue
		case 'o':
			r = '0'
		case 'i', 'l':
			r = '1'
		}
		if r > 0x7f || !strings.ContainsRune(recoveryAlphabet, r) || len(out) == recoveryCodeLen {
			return ""
		}
		out = append(out, byte(r))
	}
	if len(out) != recoveryCodeLen {
		return ""
	}
	return string(out)
}

// recoveryHash returns the SHA-256 of a cleaned recovery code. Only hashes
// are stored.
func recoveryHash(clean string) []byte {
	sum := sha256.Sum256([]byte("keel/auth/recovery-code/" + clean))
	return sum[:]
}

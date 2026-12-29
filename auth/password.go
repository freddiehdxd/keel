package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// PasswordParams are the argon2id settings for new password hashes. Raise
// them over the years as servers get faster; existing hashes are replaced
// with stronger ones the next time their owner logs in.
type PasswordParams struct {
	// Memory is the memory per hash, in KiB. Default 65536 (64 MiB).
	Memory uint32
	// Time is the number of passes. Default 2.
	Time uint32
	// Threads is the number of threads per hash. Default 2.
	Threads uint8
	// Concurrent is how many hashes may run at once in this process, which
	// bounds memory use: Concurrent × Memory. Default 2. The limit is per
	// site; size it against the server's memory when many sites share it.
	Concurrent int
}

// withDefaults fills in unset fields.
func (p PasswordParams) withDefaults() PasswordParams {
	if p.Memory == 0 {
		p.Memory = 64 * 1024
	}
	if p.Time == 0 {
		p.Time = 2
	}
	if p.Threads == 0 {
		p.Threads = 2
	}
	if p.Concurrent <= 0 {
		p.Concurrent = 2
	}
	return p
}

const (
	saltLen = 16
	keyLen  = 32
	// maxStoredMemory is the most memory a stored hash may ask for (1 GiB).
	// A hash in the database must not be able to make the server allocate an
	// absurd amount.
	maxStoredMemory = 1024 * 1024
	maxStoredTime   = 64
)

// hasher hashes and verifies passwords, a few at a time.
type hasher struct {
	params PasswordParams
	slots  chan struct{}
	// onStart and onDone are test hooks around the argon2 call.
	onStart, onDone func()
}

// newHasher returns a hasher with the given settings.
func newHasher(p PasswordParams) *hasher {
	p = p.withDefaults()
	return &hasher{params: p, slots: make(chan struct{}, p.Concurrent)}
}

// derive runs argon2id while holding one of the limited slots.
func (h *hasher) derive(ctx context.Context, password string, salt []byte, time, memory uint32, threads uint8, length uint32) ([]byte, error) {
	select {
	case h.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-h.slots }()
	if h.onStart != nil {
		h.onStart()
	}
	if h.onDone != nil {
		defer h.onDone()
	}
	return argon2.IDKey([]byte(password), salt, time, memory, threads, length), nil
}

// hash returns the encoded argon2id hash of password, in the standard form
// $argon2id$v=19$m=…,t=…,p=…$salt$hash.
func (h *hasher) hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := h.derive(ctx, password, salt, h.params.Time, h.params.Memory, h.params.Threads, keyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, h.params.Memory, h.params.Time, h.params.Threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// errBadHash means a stored hash is not a valid argon2id hash.
var errBadHash = errors.New("the stored password hash is not valid")

// parsed is a decoded stored hash.
type parsed struct {
	memory, time uint32
	threads      uint8
	salt, key    []byte
}

// parseHash decodes an encoded argon2id hash and checks its parameters are
// sane.
func parseHash(encoded string) (parsed, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return parsed{}, errBadHash
	}
	var p parsed
	for _, kv := range strings.Split(parts[3], ",") {
		name, value, ok := strings.Cut(kv, "=")
		n, err := strconv.ParseUint(value, 10, 32)
		if !ok || err != nil {
			return parsed{}, errBadHash
		}
		switch name {
		case "m":
			p.memory = uint32(n)
		case "t":
			p.time = uint32(n)
		case "p":
			if n > 255 {
				return parsed{}, errBadHash
			}
			p.threads = uint8(n)
		default:
			return parsed{}, errBadHash
		}
	}
	if p.memory < 8 || p.memory > maxStoredMemory || p.time < 1 || p.time > maxStoredTime || p.threads < 1 {
		return parsed{}, errBadHash
	}
	var err error
	if p.salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil || len(p.salt) < 8 {
		return parsed{}, errBadHash
	}
	if p.key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil || len(p.key) < 16 {
		return parsed{}, errBadHash
	}
	return p, nil
}

// verify reports whether password matches the stored hash. rehash is true
// when the password is right and the hash was made with weaker settings than
// the current ones, in which case the caller stores a fresh hash.
func (h *hasher) verify(ctx context.Context, encoded, password string) (ok, rehash bool, err error) {
	p, err := parseHash(encoded)
	if err != nil {
		return false, false, err
	}
	key, err := h.derive(ctx, password, p.salt, p.time, p.memory, p.threads, uint32(len(p.key)))
	if err != nil {
		return false, false, err
	}
	if subtle.ConstantTimeCompare(key, p.key) != 1 {
		return false, false, nil
	}
	weaker := p.memory < h.params.Memory || p.time < h.params.Time
	return true, weaker, nil
}

// commonPasswords are the most-used passwords that are long enough to pass
// the length rule. The list is short on purpose: the length rule already
// rules out most of the usual suspects.
var commonPasswords = map[string]bool{}

func init() {
	for _, p := range []string{
		"password123", "password1234", "password12345", "password12", "password1!", "password!23", "passwordpassword",
		"p@ssw0rd123", "p@ssword123", "passw0rd123", "pa$$w0rd123", "mypassword1", "mypassword123",
		"qwertyuiop", "qwertyuiop123", "qwerty12345", "qwerty123456", "qwerty1234", "qwerty123!", "qwertyqwerty",
		"1q2w3e4r5t", "1q2w3e4r5t6y", "q1w2e3r4t5", "q1w2e3r4t5y6", "1qaz2wsx3edc", "zaq12wsxcde3", "qazwsxedcrfv",
		"asdfghjkl123", "asdfghjkl;'", "zxcvbnm12345", "abcdefghij", "abcdefghijk", "abc1234567", "a123456789", "123456789a",
		"1122334455", "1234512345", "1234554321", "1029384756", "1234567890a", "abcd123456", "abc123abc123",
		"iloveyou123", "iloveyou1234", "iloveyou12345", "letmein123", "letmein1234", "welcome123", "welcome1234",
		"changeme123", "adminadmin", "administrator", "admin12345", "admin123456", "root123456", "trustno1234",
		"sunshine123", "football123", "princess123", "superman123", "monkey12345", "dragon12345", "master12345",
		"michael1234", "baseball123", "starwars123", "computer123", "internet123", "whatever123", "secret12345",
		"testtesttest", "test123456", "testing12345", "temp123456", "default12345", "guest12345", "login12345",
		"correcthorsebatterystaple",
	} {
		commonPasswords[p] = true
	}
}

// sequenceOrRepeat reports whether s is one character repeated, or a run of
// consecutive characters going up or down (optionally wrapping 9 to 0).
func sequenceOrRepeat(s string) bool {
	if len(s) < 2 {
		return false
	}
	same, up, down := true, true, true
	for i := 1; i < len(s); i++ {
		a, b := s[i-1], s[i]
		if a != b {
			same = false
		}
		if b != a+1 && !(a == '9' && b == '0') {
			up = false
		}
		if b != a-1 && !(a == '0' && b == '9') {
			down = false
		}
	}
	return same || up || down
}

// CheckPassword reports whether a new password is acceptable for the account
// with the given email address. The rules follow current guidance: length
// matters, composition rules do not. A password must be 10 to 128
// characters, must not be the email address or its name part repeated, must
// not be one character repeated or a simple run, and must not be on a short
// list of the most common passwords.
//
// The error wraps ErrWeakPassword and says what to fix; it never repeats the
// password.
func CheckPassword(password, email string) error {
	weak := func(why string) error { return fmt.Errorf("%w: %s", ErrWeakPassword, why) }
	if strings.ContainsRune(password, 0) || !utf8.ValidString(password) {
		return weak("it contains characters that cannot be used")
	}
	n := utf8.RuneCountInString(password)
	switch {
	case n < 10:
		return weak("use at least 10 characters")
	case n > 128 || len(password) > 1024:
		return weak("use at most 128 characters")
	}
	lower := strings.ToLower(strings.TrimSpace(password))
	if lower == "" {
		return weak("it cannot be only spaces")
	}
	email = strings.ToLower(strings.TrimSpace(email))
	local, _, _ := strings.Cut(email, "@")
	if email != "" && (lower == email || lower == local || (local != "" && strings.ReplaceAll(lower, local, "") == "")) {
		return weak("it cannot be your email address")
	}
	if commonPasswords[lower] || sequenceOrRepeat(lower) {
		return weak("it is one of the most commonly used passwords")
	}
	return nil
}

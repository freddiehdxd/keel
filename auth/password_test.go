package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fastParams keeps tests quick. Production parameters are far larger.
var fastParams = PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2}

func TestHashAndVerify(t *testing.T) {
	h := newHasher(fastParams)
	ctx := context.Background()
	hash, err := h.hash(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("hash = %q", hash)
	}
	if strings.Contains(hash, "correct horse") {
		t.Fatal("the password is in the hash")
	}
	ok, rehash, err := h.verify(ctx, hash, "correct horse battery")
	if err != nil || !ok || rehash {
		t.Fatalf("verify(correct) = %v, rehash %v, err %v", ok, rehash, err)
	}
	ok, _, err = h.verify(ctx, hash, "correct horse batterY")
	if err != nil || ok {
		t.Fatalf("verify(wrong) = %v, err %v", ok, err)
	}
	// Two hashes of one password differ, because each has its own salt.
	again, _ := h.hash(ctx, "correct horse battery")
	if again == hash {
		t.Fatal("two hashes of the same password are identical")
	}
}

func TestVerifyAsksForRehashWhenParametersWereRaised(t *testing.T) {
	ctx := context.Background()
	old := newHasher(PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2})
	hash, _ := old.hash(ctx, "a long enough password")

	for name, p := range map[string]PasswordParams{
		"more memory": {Memory: 128, Time: 1, Threads: 1, Concurrent: 2},
		"more passes": {Memory: 64, Time: 2, Threads: 1, Concurrent: 2},
	} {
		ok, rehash, err := newHasher(p).verify(ctx, hash, "a long enough password")
		if err != nil || !ok || !rehash {
			t.Errorf("%s: ok %v, rehash %v, err %v; want ok and rehash", name, ok, rehash, err)
		}
	}
	// Lower current parameters must not weaken a stronger stored hash.
	strong := newHasher(PasswordParams{Memory: 256, Time: 2, Threads: 1, Concurrent: 2})
	strongHash, _ := strong.hash(ctx, "a long enough password")
	ok, rehash, err := old.verify(ctx, strongHash, "a long enough password")
	if err != nil || !ok || rehash {
		t.Errorf("stronger stored hash: ok %v, rehash %v, err %v", ok, rehash, err)
	}
}

func TestVerifyRejectsMalformedHashes(t *testing.T) {
	h := newHasher(fastParams)
	for _, bad := range []string{
		"", "plaintext", "$argon2id$", "$argon2i$v=19$m=64,t=1,p=1$c2FsdA$aGFzaA",
		"$argon2id$v=18$m=64,t=1,p=1$c2FsdA$aGFzaA", "$argon2id$v=19$m=0,t=1,p=1$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=64,t=0,p=1$c2FsdA$aGFzaA", "$argon2id$v=19$m=64,t=1,p=1$!!!$aGFzaA",
		"$argon2id$v=19$m=99999999999,t=1,p=1$c2FsdA$aGFzaA", "$argon2id$v=19$m=64,t=1,p=1$c2FsdA$",
	} {
		ok, _, err := h.verify(context.Background(), bad, "whatever")
		if ok {
			t.Errorf("verify accepted malformed hash %q", bad)
		}
		if err == nil {
			t.Errorf("verify(%q) returned no error", bad)
		}
	}
}

// A hash stored in the database must never be able to make the server
// allocate an absurd amount of memory.
func TestVerifyRefusesHugeStoredParameters(t *testing.T) {
	h := newHasher(fastParams)
	huge := "$argon2id$v=19$m=8388608,t=1,p=1$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA"
	done := make(chan struct{})
	go func() {
		_, _, _ = h.verify(context.Background(), huge, "x")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("verify started hashing with 8 GiB of memory")
	}
}

func TestHashingIsLimitedToAFewAtOnce(t *testing.T) {
	h := newHasher(PasswordParams{Memory: 8 * 1024, Time: 2, Threads: 1, Concurrent: 2})
	var running, peak int64
	h.onStart = func() {
		n := atomic.AddInt64(&running, 1)
		for {
			p := atomic.LoadInt64(&peak)
			if n <= p || atomic.CompareAndSwapInt64(&peak, p, n) {
				break
			}
		}
	}
	h.onDone = func() { atomic.AddInt64(&running, -1) }
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.hash(context.Background(), "a long enough password"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if peak > 2 {
		t.Fatalf("%d hashes ran at once; the limit is 2", peak)
	}
	if peak == 0 {
		t.Fatal("the hooks never ran")
	}
}

func TestHashGivesUpWhenTheRequestIsCancelledWhileWaiting(t *testing.T) {
	h := newHasher(PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 1})
	h.slots <- struct{}{} // the only slot is taken
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.hash(ctx, "a long enough password"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the context's error", err)
	}
}

func TestCheckPassword(t *testing.T) {
	good := []string{"correct horse battery", "Tr0ub4dor&3xyz", strings.Repeat("ñ", 10), "ten chars!", strings.Repeat("a1b2", 32)}
	for _, p := range good {
		if err := CheckPassword(p, "person@example.com"); err != nil {
			t.Errorf("CheckPassword(%q) = %v", p, err)
		}
	}
	bad := map[string]string{
		"too short":           "nine char",
		"empty":               "",
		"too long":            strings.Repeat("x", 129),
		"the email address":   "person@example.com",
		"the email, any case": "Person@Example.COM",
		"common password":     "password123",
		"common, any case":    "PassWord123",
		"common with padding": " qwertyuiop ",
		"one repeated letter": "aaaaaaaaaaaa",
		"digits in order":     "12345678901",
		"digits in reverse":   "98765432109",
		"keyboard row":        "qwertyuiop",
		"local part repeated": "personperson",
		"only spaces":         "            ",
		"contains a NUL":      "long enough\x00password",
	}
	for name, p := range bad {
		err := CheckPassword(p, "person@example.com")
		if !errors.Is(err, ErrWeakPassword) {
			t.Errorf("%s (%q): err = %v, want ErrWeakPassword", name, p, err)
		}
	}
	// The message says what to fix but never repeats the password.
	err := CheckPassword("password123", "person@example.com")
	if err == nil || strings.Contains(err.Error(), "password123") {
		t.Fatalf("err = %v", err)
	}
}

func TestNormalizeEmail(t *testing.T) {
	good := map[string]string{
		"person@example.com":             "person@example.com",
		"  Person@Example.COM ":          "person@example.com",
		"first.last+tag@sub.example.org": "first.last+tag@sub.example.org",
		"UPPER@EXAMPLE.CO.UK":            "upper@example.co.uk",
		"o'brien@example.ie":             "o'brien@example.ie",
		// A trailing line break from a pasted value is trimmed like a space.
		"person@example.com\n": "person@example.com",
		// The longest shape allowed: a 64-character name and 63-character
		// domain labels.
		strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + ".com": strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + ".com",
	}
	for in, want := range good {
		got, err := NormalizeEmail(in)
		if err != nil || got != want {
			t.Errorf("NormalizeEmail(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "   ", "no-at-sign", "two@@example.com", "a@b@example.com", "person@", "@example.com",
		"person@example", "person@.com", "person@example..com", "person@-example.com",
		"per son@example.com", "person@exa mple.com", "Name <person@example.com>", "person@example.com, other@example.com",
		"person@example.com\r\nBcc: x@y.zz", "person@exam\nple.com", "per\x00son@example.com",
		strings.Repeat("a", 65) + "@example.com", "person@" + strings.Repeat("b", 64) + ".com",
		strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 63) + ".com",
		"person@[127.0.0.1]", `"quoted local"@example.com`,
		// Letters outside ASCII: mail to them cannot be delivered without
		// extensions most servers lack, and some look or lower-case like
		// ASCII letters (the Kelvin sign becomes "k").
		"\u212Aevin@example.com", "jos\u00e9@example.com", "person@ex\u00e4mple.com", "p\u0435rson@example.com",
	}
	for _, in := range bad {
		if got, err := NormalizeEmail(in); !errors.Is(err, ErrInvalidEmail) {
			t.Errorf("NormalizeEmail(%q) = %q, %v; want ErrInvalidEmail", in, got, err)
		}
	}
}

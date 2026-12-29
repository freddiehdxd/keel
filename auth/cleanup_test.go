package auth

import (
	"context"
	"testing"
	"time"
)

func TestCleanupRemovesWhatIsNoLongerNeeded(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("ada@example.com") // one used sign-up token, some security events
	device := w.login("ada@example.com", meta).DeviceToken
	if device == "" {
		t.Fatal("the login gave no device token to test with")
	}
	// An unused, unexpired sign-up link for someone else.
	if err := w.s.SignUp(ctx, "grace@example.com", meta); err != nil {
		t.Fatal(err)
	}
	tokens := w.count(`select count(*) from keel.auth_tokens`)
	events := w.count(`select count(*) from keel.security_events`)
	if tokens != 2 || events == 0 || w.count(`select count(*) from keel.devices`) != 1 {
		t.Fatalf("setup: %d tokens, %d events", tokens, events)
	}

	// Nothing is old enough yet.
	if n, err := w.s.Cleanup(ctx, 0); err != nil || n != 0 {
		t.Fatalf("Cleanup right away = %d, %v; want nothing removed", n, err)
	}

	// After nine days the used link and the expired one are gone; devices
	// and events stay.
	w.advance(9 * 24 * time.Hour)
	if n, err := w.s.Cleanup(ctx, 0); err != nil || n != 2 {
		t.Fatalf("Cleanup after 9 days = %d, %v; want the 2 old links", n, err)
	}
	if w.count(`select count(*) from keel.devices`) != 1 || w.count(`select count(*) from keel.security_events`) != events {
		t.Fatal("a device or a security event was removed too early")
	}

	// A device unused for half a year is forgotten.
	w.advance(180 * 24 * time.Hour)
	w.s.Cleanup(ctx, 0)
	if w.count(`select count(*) from keel.devices`) != 0 {
		t.Fatal("a device unused for 189 days was kept")
	}
	if w.count(`select count(*) from keel.security_events`) != events {
		t.Fatal("security events were removed before a year had passed")
	}

	// Security events go after a year by default, or after the time given.
	w.advance(180 * 24 * time.Hour)
	w.s.Cleanup(ctx, 0)
	if left := w.count(`select count(*) from keel.security_events`); left != 0 {
		t.Fatalf("%d security events older than a year were kept", left)
	}
}

func TestCleanupKeepsEventsForTheTimeGiven(t *testing.T) {
	w := newWorld(t)
	w.signUp("ada@example.com")
	w.advance(40 * 24 * time.Hour)
	if _, err := w.s.Cleanup(context.Background(), 30*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if left := w.count(`select count(*) from keel.security_events`); left != 0 {
		t.Fatalf("%d events older than the 30 days given were kept", left)
	}
}

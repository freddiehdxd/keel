package authweb

import (
	"net/http"

	"github.com/freddiehdxd/keel/ui"
)

// LooksPath is the development page that shows every component in either
// look. It exists only in development builds.
const LooksPath = "/dev/looks"

// lookCookie remembers, in development, which look a developer is viewing.
const lookCookie = "keel_look"

// lookName returns the letter shown for a look.
func lookName(look string) string {
	if look == "b" {
		return "B"
	}
	return "A"
}

// lookButton makes the button for the look in use the primary one.
func lookButton(current, look string) ui.ButtonKind {
	if (current == "b") == (look == "b") {
		return ui.ButtonPrimary
	}
	return ui.ButtonSecondary
}

// lookFromCookie reads the development look cookie. Only "b" selects the
// alternative look; anything else is the default.
func lookFromCookie(r *http.Request) string {
	if c, err := r.Cookie(lookCookie); err == nil && c.Value == "b" {
		return "b"
	}
	return ""
}

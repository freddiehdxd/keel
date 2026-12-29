package ui

// The English text of everything Keel's components say by themselves. A site
// translates them by registering the same keys for another language.
func init() {
	Register("en", map[string]string{
		"ui.dismiss":        "Dismiss",
		"ui.close":          "Close",
		"ui.notifications":  "Notifications",
		"ui.confirm.cancel": "Cancel",
		"ui.confirm.accept": "Continue",

		"ui.nav.main":        "Main",
		"ui.nav.menu":        "Menu",
		"ui.skip":            "Skip to content",
		"ui.breadcrumb":      "Breadcrumb",
		"ui.pagination":      "Pagination",
		"ui.pagination.prev": "Previous",
		"ui.pagination.next": "Next",
		"ui.pagination.of":   "Page %d of %d",
		"ui.theme":           "Theme",
		"ui.theme.system":    "Match system",
		"ui.theme.light":     "Light",
		"ui.theme.dark":      "Dark",

		"ui.error.home":        "Back to the home page",
		"ui.error.400.title":   "That did not work",
		"ui.error.400.body":    "The request could not be understood. Go back and try again.",
		"ui.error.403.title":   "No access",
		"ui.error.403.body":    "You do not have access to this page, or the request was refused.",
		"ui.error.404.title":   "Page not found",
		"ui.error.404.body":    "This page does not exist, or it has moved.",
		"ui.error.405.title":   "Not available here",
		"ui.error.405.body":    "That action is not available on this page.",
		"ui.error.421.title":   "Wrong address",
		"ui.error.421.body":    "This server does not serve that address.",
		"ui.error.429.title":   "Too many requests",
		"ui.error.429.body":    "You have made too many requests. Wait a moment and try again.",
		"ui.error.500.title":   "Something went wrong",
		"ui.error.500.body":    "The problem is on our side. Try again in a moment.",
		"ui.error.503.title":   "Temporarily unavailable",
		"ui.error.503.body":    "The service is temporarily unavailable. Try again shortly.",
		"ui.error.other.title": "The request failed",
		"ui.error.other.body":  "Something stopped this request. Go back and try again.",
		"ui.error.network":     "Could not reach the server. Check your connection and try again.",
	})
}

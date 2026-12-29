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
	})
}

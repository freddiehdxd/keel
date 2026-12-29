package legal

import "github.com/freddiehdxd/keel/ui"

// Every string a visitor reads in the consent banner. In "legal.updated"
// the part in braces is the date.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		"legal.consent.title":          "Cookies",
		"legal.consent.body":           "We use the cookies this site needs to work. With your permission we also use optional ones. You can change your choice at any time.",
		"legal.consent.policy":         "Read the cookie policy",
		"legal.consent.necessary_only": "Necessary only",
		"legal.consent.accept_all":     "Accept all",
		"legal.consent.choose":         "Choose",
		"legal.consent.save":           "Save choices",
		"legal.consent.options":        "Optional cookies",
		"legal.consent.settings":       "Cookie settings",
		"legal.consent.saved":          "Your cookie choice was saved.",

		"legal.consent.necessary.name":        "Necessary",
		"legal.consent.necessary.description": "Needed for the site to work: logging in, security and remembering this choice. Always on.",

		"legal.category.analytics.name":          "Analytics",
		"legal.category.analytics.description":   "Help us understand how the site is used, so that we can improve it.",
		"legal.category.marketing.name":          "Marketing",
		"legal.category.marketing.description":   "Used to show you advertising that fits your interests and to measure it.",
		"legal.category.preferences.name":        "Preferences",
		"legal.category.preferences.description": "Remember choices you make that the site could work without.",

		"legal.updated": "Last updated: {date}",
	})
}

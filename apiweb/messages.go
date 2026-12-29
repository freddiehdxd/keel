package apiweb

import "github.com/freddiehdxd/keel/ui"

// Every string a visitor reads on the token page. A site translates them by
// registering the same keys for another language.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		"api.tokens.title": "Access tokens",
		"api.tokens.lead":  "A token lets a script or an app use your account without your password. Anyone who has a token can do what it allows, so keep it as safe as a password.",
		"api.tokens.back":  "Back to your account",

		// The box that shows a new token, once.
		"api.tokens.new.title":  "Your new token",
		"api.tokens.new.body":   "This is the token for %s. Copy it now and keep it somewhere safe. It will not be shown again.", // the token's name
		"api.tokens.new.label":  "Token",
		"api.tokens.new.copy":   "Copy",
		"api.tokens.new.copied": "Copied",
		"api.tokens.new.manual": "Press Ctrl+C or Cmd+C",

		// The list.
		"api.tokens.list.caption":       "Your access tokens",
		"api.tokens.list.name":          "Name",
		"api.tokens.list.token":         "Token",
		"api.tokens.list.scopes":        "Allowed to",
		"api.tokens.list.created":       "Created",
		"api.tokens.list.last_used":     "Last used",
		"api.tokens.list.expires":       "Expires",
		"api.tokens.list.actions":       "Actions",
		"api.tokens.list.no_scopes":     "Nothing extra",
		"api.tokens.list.never_used":    "Not used yet",
		"api.tokens.list.never_expires": "Never",
		"api.tokens.list.expired":       "Expired",
		"api.tokens.list.empty.title":   "No tokens yet",
		"api.tokens.list.empty.body":    "Create one below to use your account from a script or an app.",

		"api.tokens.revoke":             "Revoke",
		"api.tokens.revoke.confirm":     "Revoke the token %s? Anything that uses it stops working at once.", // the token's name
		"api.tokens.revoke_all":         "Revoke all tokens",
		"api.tokens.revoke_all.confirm": "Revoke every token? Anything that uses one stops working at once.",

		// The form.
		"api.tokens.create.title":     "Create a token",
		"api.tokens.create.name":      "Name",
		"api.tokens.create.name_hint": "What the token is for, such as Backup script.",
		"api.tokens.create.scopes":    "What it may do",
		"api.tokens.create.scope":     "%s (%s)", // the scope's description, its name
		"api.tokens.create.expires":   "Expires",
		"api.tokens.create.days_30":   "In 30 days",
		"api.tokens.create.days_90":   "In 90 days",
		"api.tokens.create.days_365":  "In 1 year",
		"api.tokens.create.never":     "Never",
		"api.tokens.create.submit":    "Create token",
		"api.tokens.confirm.body":     "To create a token, first confirm it is you.",
		"api.tokens.confirm.link":     "Confirm it is you",

		"api.tokens.error.name":     "Give the token a name of up to 80 characters.",
		"api.tokens.error.expires":  "Choose one of the expiry times in the list.",
		"api.tokens.error.too_many": "You have as many tokens as an account may have. Revoke one you no longer use, then try again.",
		"api.tokens.error.rate":     "You have created too many tokens in a short time. Wait a while and try again.",
		"api.tokens.error.other":    "The token could not be created. Check the form and try again.",

		"api.tokens.notice.revoked":     "The token was revoked.",
		"api.tokens.notice.revoked_all": "All your tokens were revoked.",
		"api.tokens.notice.gone":        "That token does not exist any more.",
	})
}

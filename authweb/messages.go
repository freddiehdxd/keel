package authweb

import "github.com/freddiehdxd/keel/ui"

// Every string a visitor reads on the account screens and in the account
// emails. %s is the site's name unless noted.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		// Shared
		"auth.email":           "Email address",
		"auth.password":        "Password",
		"auth.new_password":    "New password",
		"auth.password_hint":   "At least 10 characters. A few unrelated words work well.",
		"auth.or":              "or",
		"auth.google":          "Continue with Google",
		"auth.back_to_login":   "Back to log in",
		"auth.bot_failed":      "The check that you are not a bot did not pass. Please try again.",
		"auth.bot_unavailable": "The check that you are not a bot could not be completed. Please try again in a minute.",
		"auth.too_many":        "Too many attempts. Please wait %s and try again.",
		"auth.invalid_email":   "Enter a valid email address, like name@example.com.",
		"auth.weak_password":   "That password cannot be used: %s.",
		"auth.weak.short":      "use at least 10 characters",
		"auth.weak.long":       "use at most 128 characters",
		"auth.weak.email":      "it cannot be your email address",
		"auth.weak.common":     "it is one of the most commonly used passwords",
		"auth.weak.other":      "choose a different one",

		// Sign up
		"auth.signup.title":       "Create your account",
		"auth.signup.submit":      "Create account",
		"auth.signup.have":        "Already have an account?",
		"auth.signup.login":       "Log in",
		"auth.signup.sent.title":  "Check your email",
		"auth.signup.sent.body":   "If that address can be used for a new account, we have sent it a link. Open the link to choose a password and finish creating your account. It works once and expires in 24 hours.",
		"auth.signup.sent.nomail": "No email after a few minutes? Check the spam folder, or sign up again to get a new link.",

		// Verify
		"auth.verify.title":  "Choose a password",
		"auth.verify.body":   "Your email address %s is confirmed. Choose a password to finish creating your account.", // %s is the address
		"auth.verify.submit": "Create account",

		// Links that no longer work
		"auth.badlink.title": "This link does not work any more",
		"auth.badlink.body":  "Links from our emails work once and expire. This one was already used, has expired, or was not copied completely.",
		"auth.badlink.again": "Start again",

		// Log in
		"auth.login.title":       "Log in",
		"auth.login.submit":      "Log in",
		"auth.login.forgot":      "Forgot your password?",
		"auth.login.no_account":  "No account yet?",
		"auth.login.signup":      "Create one",
		"auth.login.just_signed": "Just signed up? Open the link we emailed you first.",
		"auth.login.failed":      "The email address or password is incorrect.",
		"auth.login.suspended":   "This account is suspended. Contact us if you think that is a mistake.",

		// Notices shown after a redirect
		"auth.notice.verified":          "Your account is ready. Log in to continue.",
		"auth.notice.reset":             "Your password was changed. Log in with the new one.",
		"auth.notice.google_failed":     "Logging in with Google did not work. Please try again.",
		"auth.notice.google_unverified": "Google has not confirmed an email address for that account, so it cannot be used to log in here.",
		"auth.notice.google_existing":   "That email address already has an account here. Log in with its password.",
		"auth.notice.logged_out":        "You are logged out.",
		"auth.notice.deleted":           "Your account was deleted.",
		"auth.notice.email_sent":        "We sent a confirmation link to the new address. Your email changes when that link is used.",
		"auth.notice.email_changed":     "Your email address was changed.",
		"auth.notice.password_changed":  "Your password was changed. Other devices were logged out.",
		"auth.notice.session_ended":     "That session was ended.",
		"auth.notice.others_ended":      "All other sessions were ended.",
		"auth.notice.confirmed":         "Thanks, that is confirmed. Make your change now.",

		// Forgot and reset
		"auth.forgot.title":      "Reset your password",
		"auth.forgot.body":       "Enter your email address and we will send you a link to choose a new password.",
		"auth.forgot.submit":     "Send reset link",
		"auth.forgot.sent.title": "Check your email",
		"auth.forgot.sent.body":  "If that address has an account, a link to choose a new password is on its way. It works once and expires in one hour.",
		"auth.reset.title":       "Choose a new password",
		"auth.reset.submit":      "Change password",

		// Account
		"auth.account.title":                   "Your account",
		"auth.account.logout":                  "Log out",
		"auth.account.email.title":             "Email address",
		"auth.account.email.current":           "You log in as %s.", // %s is the address
		"auth.account.email.new":               "New email address",
		"auth.account.email.submit":            "Send confirmation link",
		"auth.account.email.same":              "That is already your email address.",
		"auth.account.password.title":          "Password",
		"auth.account.password.none":           "This account logs in with Google and has no password. You can add one.",
		"auth.account.password.submit":         "Change password",
		"auth.account.password.add":            "Add password",
		"auth.account.sessions.title":          "Where you are logged in",
		"auth.account.sessions.current":        "This device",
		"auth.account.sessions.last":           "Last used %s from %s", // time, IP
		"auth.account.sessions.end":            "End session",
		"auth.account.sessions.others":         "Log out everywhere else",
		"auth.account.sessions.confirm_end":    "End this session? That device will have to log in again.",
		"auth.account.sessions.confirm_others": "Log out everywhere else? Every other device will have to log in again.",
		"auth.account.delete.title":            "Delete account",
		"auth.account.delete.body":             "This deletes your account and its data right away. It cannot be undone.",
		"auth.account.delete.confirm":          "Type DELETE to confirm",
		"auth.account.delete.submit":           "Delete my account",
		"auth.account.delete.mismatch":         "Type DELETE in capital letters to confirm.",

		// Confirm it's you
		"auth.confirm.title":       "Confirm it is you",
		"auth.confirm.body":        "For your security, enter your password to continue.",
		"auth.confirm.body_google": "For your security, continue with Google to confirm it is you.",
		"auth.confirm.submit":      "Continue",
		"auth.confirm.failed":      "That password is incorrect.",
		"auth.emailconfirm.title":  "Confirm your new email",
		"auth.emailconfirm.body":   "Select the button to make this your account's email address.",
		"auth.emailconfirm.submit": "Use this email address",
		"auth.device.unknown":      "Unknown browser",
		"auth.device.on":           "%s on %s", // browser, system

		// Emails. %s is the site's name.
		"auth.mail.verify.subject":       "Confirm your email for %s",
		"auth.mail.verify.body":          "Open this link to choose a password and finish creating your %s account:",
		"auth.mail.verify.after":         "The link works once and expires in 24 hours. If you did not sign up, you can ignore this email: no account is created unless the link is used.",
		"auth.mail.verify.button":        "Finish creating account",
		"auth.mail.exists.subject":       "You already have a %s account",
		"auth.mail.exists.body":          "Someone, probably you, tried to sign up for %s or switch an account to this email address. This address already has an account, so nothing was changed.",
		"auth.mail.exists.login":         "Log in:",
		"auth.mail.exists.reset":         "Forgot the password? Choose a new one:",
		"auth.mail.exists.button":        "Log in",
		"auth.mail.reset.subject":        "Reset your %s password",
		"auth.mail.reset.body":           "Open this link to choose a new password for your %s account:",
		"auth.mail.reset.after":          "The link works once and expires in one hour. If you did not ask for it, you can ignore this email: your password stays the same.",
		"auth.mail.reset.button":         "Choose a new password",
		"auth.mail.changed.subject":      "Your %s password was changed",
		"auth.mail.changed.body":         "The password for your %s account was just changed, and other devices were logged out.",
		"auth.mail.changed.after":        "If that was not you, choose a new password now:",
		"auth.mail.changed.button":       "Reset password",
		"auth.mail.newlogin.subject":     "New login to your %s account",
		"auth.mail.newlogin.body":        "Your %s account was just used to log in from a browser we have not seen before.",
		"auth.mail.newlogin.when":        "When: %s",
		"auth.mail.newlogin.where":       "From: %s",
		"auth.mail.newlogin.browser":     "Browser: %s",
		"auth.mail.newlogin.after":       "If that was you, there is nothing to do. If not, choose a new password now, which also logs that browser out:",
		"auth.mail.newlogin.button":      "Reset password",
		"auth.mail.emailconfirm.subject": "Confirm your new email for %s",
		"auth.mail.emailconfirm.body":    "Open this link to make this the email address of your %s account:",
		"auth.mail.emailconfirm.after":   "The link works once and expires in one hour. If you did not ask for this, you can ignore this email.",
		"auth.mail.emailconfirm.button":  "Use this email address",
		"auth.mail.emailchanged.subject": "The email for your %s account was changed",
		"auth.mail.emailchanged.body":    "The email address of your %s account was just changed to a different one. This address no longer logs in to it.",
		"auth.mail.emailchanged.after":   "If that was not you, contact us straight away.",

		"auth.mail.googlelinked.subject": "A Google account can now log in to your %s account",
		"auth.mail.googlelinked.body":    "A Google account with this email address was just used to log in to your %s account, and is now linked to it.",
		"auth.mail.googlelinked.after":   "If that was you, there is nothing to do. If not, choose a new password now and contact us:",
		"auth.mail.googlelinked.button":  "Reset password",

		"auth.mail.twofactor_on.subject":  "Two-step login is now on for your %s account",
		"auth.mail.twofactor_on.body":     "Two-step login was just switched on for your %s account. Logging in now needs a code from your authenticator app as well as your password or Google.",
		"auth.mail.twofactor_on.after":    "If that was not you, contact us straight away: someone else has been in your account.",
		"auth.mail.twofactor_off.subject": "Two-step login was switched off for your %s account",
		"auth.mail.twofactor_off.body":    "Two-step login was just switched off for your %s account. Logging in no longer asks for a code.",
		"auth.mail.twofactor_off.after":   "If that was you, or you asked us to do it, there is nothing to do. If not, choose a new password now, then switch two-step login back on:",
		"auth.mail.twofactor_off.button":  "Reset password",
		"auth.mail.recovery_new.subject":  "New recovery codes for your %s account",
		"auth.mail.recovery_new.body":     "New recovery codes were just made for your %s account. The old ones no longer work.",
		"auth.mail.recovery_new.after":    "If that was not you, choose a new password now, then make new recovery codes again:",
		"auth.mail.recovery_new.button":   "Reset password",
		"auth.mail.recovery_used.subject": "A recovery code was used to log in to your %s account",
		"auth.mail.recovery_used.body":    "A recovery code was just used to log in to your %s account, in place of a code from your authenticator app.",
		"auth.mail.recovery_used.left":    "Recovery codes you have left: %d. You can make new ones on your account page.", // %d is a number
		"auth.mail.recovery_used.after":   "If that was not you, choose a new password now, then make new recovery codes:",
		"auth.mail.recovery_used.button":  "Reset password",
	})
}

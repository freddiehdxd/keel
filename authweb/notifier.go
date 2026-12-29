package authweb

import (
	"bytes"
	"context"
	"html/template"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// notifier turns the flows' notifications into emails.
type notifier struct {
	sender   mail.Sender
	site     web.SiteConfig
	siteName string
	log      *slog.Logger
}

// NewNotifier returns the auth.Notifier that sends the account emails
// through sender. Pass a mail.Queue so that sending happens after the
// response: a request then takes the same time whether or not it causes an
// email. Links are built from the site's own address, never from a request.
func NewNotifier(sender mail.Sender, site web.SiteConfig, siteName string, log *slog.Logger) auth.Notifier {
	return &notifier{sender: sender, site: site, siteName: siteName, log: log}
}

// email is the content of one message before rendering.
type email struct {
	subject string
	// paragraphs are shown in order, before the link.
	paragraphs []string
	// link and button are the main link and its label; both may be empty.
	link, button string
	// after is shown below the link.
	after []string
}

// emailHTML is the HTML form of every account email. Email programs ignore
// stylesheets, so the few styles are inline; this template is only ever sent
// by mail and never served as a page.
var emailHTML = template.Must(template.New("email").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Subject}}</title></head>
<body style="margin:0;padding:24px;background:#f5f7fa;color:#0e1b2e;font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:16px;line-height:1.5">
<div style="max-width:520px;margin:0 auto;background:#ffffff;border:1px solid #dae1ea;border-radius:12px;padding:32px">
<p style="margin:0 0 20px;font-size:18px;font-weight:600">{{.Site}}</p>
{{range .Paragraphs}}<p style="margin:0 0 16px">{{.}}</p>
{{end}}{{if .Link}}<p style="margin:24px 0"><a href="{{.Link}}" style="display:inline-block;background:#2b59e3;color:#ffffff;text-decoration:none;font-weight:600;padding:12px 20px;border-radius:8px">{{.Button}}</a></p>
<p style="margin:0 0 16px;font-size:14px;color:#4a5a70;word-break:break-all">{{.Link}}</p>
{{end}}{{range .After}}<p style="margin:0 0 16px;font-size:14px;color:#4a5a70">{{.}}</p>
{{end}}</div></body></html>`))

// send renders and queues one email. It never fails the flow that called it:
// a problem is logged, without the address.
func (n *notifier) send(ctx context.Context, to string, e email) {
	var text strings.Builder
	for _, p := range e.paragraphs {
		text.WriteString(p + "\n\n")
	}
	if e.link != "" {
		text.WriteString(e.link + "\n\n")
	}
	for _, p := range e.after {
		text.WriteString(p + "\n\n")
	}
	var html bytes.Buffer
	err := emailHTML.Execute(&html, map[string]any{
		"Lang": ui.Lang(ctx), "Subject": e.subject, "Site": n.siteName,
		"Paragraphs": e.paragraphs, "Link": e.link, "Button": e.button, "After": e.after,
	})
	if err != nil {
		n.log.Error("could not render an account email", "error", err.Error())
		return
	}
	msg := mail.Message{To: to, Subject: e.subject, Text: strings.TrimSpace(text.String()) + "\n", HTML: html.String()}
	if err := n.sender.Send(ctx, msg); err != nil {
		n.log.Error("could not queue an account email", "error", err.Error())
	}
}

// link builds an address on the site that carries a token. On a site with
// more than one language it leads to the page in the language of the email.
func (n *notifier) link(ctx context.Context, path, token string) string {
	return n.site.Abs(i18n.Path(ctx, path) + "?token=" + url.QueryEscape(token))
}

// VerifySignUp implements auth.Notifier.
func (n *notifier) VerifySignUp(ctx context.Context, to, token string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.verify.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.verify.body", n.siteName)},
		link:       n.link(ctx, pathVerify, token),
		button:     ui.T(ctx, "auth.mail.verify.button"),
		after:      []string{ui.T(ctx, "auth.mail.verify.after")},
	})
}

// AccountExists implements auth.Notifier.
func (n *notifier) AccountExists(ctx context.Context, to string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.exists.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.exists.body", n.siteName), ui.T(ctx, "auth.mail.exists.login")},
		link:       n.site.Abs(i18n.Path(ctx, pathLogin)),
		button:     ui.T(ctx, "auth.mail.exists.button"),
		after:      []string{ui.T(ctx, "auth.mail.exists.reset") + " " + n.site.Abs(i18n.Path(ctx, pathForgot))},
	})
}

// PasswordReset implements auth.Notifier.
func (n *notifier) PasswordReset(ctx context.Context, to, token string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.reset.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.reset.body", n.siteName)},
		link:       n.link(ctx, pathReset, token),
		button:     ui.T(ctx, "auth.mail.reset.button"),
		after:      []string{ui.T(ctx, "auth.mail.reset.after")},
	})
}

// PasswordChanged implements auth.Notifier.
func (n *notifier) PasswordChanged(ctx context.Context, to string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.changed.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.changed.body", n.siteName), ui.T(ctx, "auth.mail.changed.after")},
		link:       n.site.Abs(i18n.Path(ctx, pathForgot)),
		button:     ui.T(ctx, "auth.mail.changed.button"),
	})
}

// NewLogin implements auth.Notifier.
func (n *notifier) NewLogin(ctx context.Context, to string, m auth.Meta, at time.Time) {
	browser := m.UserAgent
	if len(browser) > 120 {
		browser = browser[:120]
	}
	n.send(ctx, to, email{
		subject: ui.T(ctx, "auth.mail.newlogin.subject", n.siteName),
		paragraphs: []string{
			ui.T(ctx, "auth.mail.newlogin.body", n.siteName),
			ui.T(ctx, "auth.mail.newlogin.when", at.UTC().Format("2 Jan 2006 15:04 UTC")),
			ui.T(ctx, "auth.mail.newlogin.where", m.IP),
			ui.T(ctx, "auth.mail.newlogin.browser", browser),
			ui.T(ctx, "auth.mail.newlogin.after"),
		},
		link:   n.site.Abs(i18n.Path(ctx, pathForgot)),
		button: ui.T(ctx, "auth.mail.newlogin.button"),
	})
}

// ConfirmEmailChange implements auth.Notifier.
func (n *notifier) ConfirmEmailChange(ctx context.Context, toNew, token string) {
	n.send(ctx, toNew, email{
		subject:    ui.T(ctx, "auth.mail.emailconfirm.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.emailconfirm.body", n.siteName)},
		link:       n.link(ctx, pathEmailConfirm, token),
		button:     ui.T(ctx, "auth.mail.emailconfirm.button"),
		after:      []string{ui.T(ctx, "auth.mail.emailconfirm.after")},
	})
}

// EmailChanged implements auth.Notifier.
func (n *notifier) EmailChanged(ctx context.Context, toOld string) {
	n.send(ctx, toOld, email{
		subject:    ui.T(ctx, "auth.mail.emailchanged.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.emailchanged.body", n.siteName), ui.T(ctx, "auth.mail.emailchanged.after")},
	})
}

// GoogleLinked implements auth.Notifier.
func (n *notifier) GoogleLinked(ctx context.Context, to string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.googlelinked.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.googlelinked.body", n.siteName), ui.T(ctx, "auth.mail.googlelinked.after")},
		link:       n.site.Abs(i18n.Path(ctx, pathForgot)),
		button:     ui.T(ctx, "auth.mail.googlelinked.button"),
	})
}

// TwoFactorEnabled implements auth.Notifier.
func (n *notifier) TwoFactorEnabled(ctx context.Context, to string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.twofactor_on.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.twofactor_on.body", n.siteName), ui.T(ctx, "auth.mail.twofactor_on.after")},
	})
}

// TwoFactorDisabled implements auth.Notifier.
func (n *notifier) TwoFactorDisabled(ctx context.Context, to string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.twofactor_off.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.twofactor_off.body", n.siteName), ui.T(ctx, "auth.mail.twofactor_off.after")},
		link:       n.site.Abs(i18n.Path(ctx, pathForgot)),
		button:     ui.T(ctx, "auth.mail.twofactor_off.button"),
	})
}

// RecoveryCodesRegenerated implements auth.Notifier.
func (n *notifier) RecoveryCodesRegenerated(ctx context.Context, to string) {
	n.send(ctx, to, email{
		subject:    ui.T(ctx, "auth.mail.recovery_new.subject", n.siteName),
		paragraphs: []string{ui.T(ctx, "auth.mail.recovery_new.body", n.siteName), ui.T(ctx, "auth.mail.recovery_new.after")},
		link:       n.site.Abs(i18n.Path(ctx, pathForgot)),
		button:     ui.T(ctx, "auth.mail.recovery_new.button"),
	})
}

// RecoveryCodeUsed implements auth.Notifier.
func (n *notifier) RecoveryCodeUsed(ctx context.Context, to string, left int) {
	n.send(ctx, to, email{
		subject: ui.T(ctx, "auth.mail.recovery_used.subject", n.siteName),
		paragraphs: []string{
			ui.T(ctx, "auth.mail.recovery_used.body", n.siteName),
			ui.T(ctx, "auth.mail.recovery_used.left", left),
			ui.T(ctx, "auth.mail.recovery_used.after"),
		},
		link:   n.site.Abs(i18n.Path(ctx, pathForgot)),
		button: ui.T(ctx, "auth.mail.recovery_used.button"),
	})
}

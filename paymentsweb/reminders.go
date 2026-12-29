package paymentsweb

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
)

// SendReminders emails the accounts whose access, bought for a fixed time,
// is about to end or has just ended: when a week is left, when a day is
// left, and once after the end, each with a link to renew. It returns how
// many emails it handed to the sender. Run it once a day, from a scheduled
// job, with the same Config the site gives Mount.
//
// A subscription renews by itself and gets no reminder. Each reminder goes
// out at most once; see payments.Service.Reminders for exactly who is and
// is not reminded.
func SendReminders(ctx context.Context, c Config) (int, error) {
	if c.Payments == nil || c.Sender == nil {
		return 0, errors.New("paymentsweb: SendReminders needs Payments and Sender")
	}
	if c.PricingPath == "" {
		c.PricingPath = "/pricing"
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	due, err := c.Payments.Reminders(ctx)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, r := range due {
		to := r.Email
		if c.Email != nil {
			current, err := c.Email(ctx, r.UserID)
			if err != nil {
				c.Log.Error("could not look up the address for a reminder", "error", err.Error())
			} else if current != "" {
				to = current
			}
		}
		if to == "" {
			c.Log.Warn("no reminder was sent: the account's address is not known", "stage", r.Stage)
			continue
		}
		name := r.Plan.Name
		if name == "" {
			name = r.Name
		}
		subject := ui.T(ctx, "pay.mail.remind."+r.Stage+".subject", name)
		body := ui.T(ctx, "pay.mail.remind."+r.Stage+".body", name, date(ctx, r.Expires))
		button := ui.T(ctx, "pay.mail.remind.button")
		after := ui.T(ctx, "pay.mail.remind.after")
		link := c.Site.Abs(c.PricingPath)

		text := body + "\n\n" + button + ": " + link + "\n\n" + after + "\n"
		var html bytes.Buffer
		if err := receiptHTML.Execute(&html, map[string]any{
			"Lang": ui.Lang(ctx), "Subject": subject, "Site": c.SiteName, "Body": body, "Lines": []string(nil),
			"Link": link, "Button": button, "After": after,
		}); err != nil {
			c.Log.Error("could not render a reminder", "error", err.Error())
			continue
		}
		if err := c.Sender.Send(ctx, mail.Message{To: to, Subject: strings.TrimSpace(subject), Text: text, HTML: html.String()}); err != nil {
			c.Log.Error("could not queue a reminder", "error", err.Error())
			continue
		}
		sent++
	}
	return sent, nil
}

var _ = payments.ReminderWeek // the stages name the message keys above

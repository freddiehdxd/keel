package paymentsweb

import (
	"bytes"
	"context"
	"html/template"
	"strings"

	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
)

// receiptHTML is the HTML form of the receipt. Email programs ignore
// stylesheets, so the few styles are inline; this template is only ever sent
// by mail and never served as a page. It has the look of the account emails
// in authweb.
var receiptHTML = template.Must(template.New("receipt").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Subject}}</title></head>
<body style="margin:0;padding:24px;background:#f5f7fa;color:#0e1b2e;font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;font-size:16px;line-height:1.5">
<div style="max-width:520px;margin:0 auto;background:#ffffff;border:1px solid #dae1ea;border-radius:12px;padding:32px">
<p style="margin:0 0 20px;font-size:18px;font-weight:600">{{.Site}}</p>
<p style="margin:0 0 16px">{{.Body}}</p>
<table role="presentation" style="margin:0 0 20px;border-collapse:collapse;font-size:15px">
{{range .Lines}}<tr><td style="padding:2px 0;color:#4a5a70">{{.}}</td></tr>
{{end}}</table>
<p style="margin:24px 0"><a href="{{.Link}}" style="display:inline-block;background:#2b59e3;color:#ffffff;text-decoration:none;font-weight:600;padding:12px 20px;border-radius:8px">{{.Button}}</a></p>
<p style="margin:0 0 16px;font-size:14px;color:#4a5a70;word-break:break-all">{{.Link}}</p>
<p style="margin:0;font-size:14px;color:#4a5a70">{{.After}}</p>
</div></body></html>`))

// receipt emails a receipt for a payment that has just been recorded. It is
// what Mount registers with payments.Service.OnPaid. It never fails the
// webhook that called it: a problem is logged, without the address.
//
// A payment of nothing, such as the first invoice of a free trial, gets no
// receipt.
func (h *handler) receipt(ctx context.Context, r payments.Receipt) {
	if h.Sender == nil || r.Payment.Amount <= 0 {
		return
	}
	to := r.Email
	if h.Email != nil {
		current, err := h.Email(ctx, r.UserID)
		if err != nil {
			h.Log.Error("could not look up the address for a receipt", "error", err.Error())
		} else if current != "" {
			to = current
		}
	}
	if to == "" {
		h.Log.Warn("no receipt was sent: the account's address is not known", "payment", r.Payment.ID)
		return
	}

	amount := payments.FormatMoney(r.Payment.Amount, r.Payment.Currency)
	body := ui.T(ctx, "pay.mail.receipt.body_plain", amount)
	if r.Plan.ID != "" {
		what := r.Plan.Name
		if r.Price.ID != "" {
			what += " (" + priceSuffix(ctx, r.Price) + ")"
		}
		body = ui.T(ctx, "pay.mail.receipt.body", amount, what)
	}
	paidAt := r.Payment.PaidAt
	if paidAt.IsZero() {
		paidAt = r.Payment.CreatedAt
	}
	lines := []string{
		ui.T(ctx, "pay.mail.receipt.date", date(ctx, paidAt)),
		ui.T(ctx, "pay.mail.receipt.reference", r.Payment.ProviderID),
	}
	subject := ui.T(ctx, "pay.mail.receipt.subject", h.SiteName)
	link := h.Site.Abs(h.Path)
	after := ui.T(ctx, "pay.mail.receipt.after")

	text := body + "\n\n" + strings.Join(lines, "\n") + "\n\n" + ui.T(ctx, "pay.mail.receipt.button") + ": " + link + "\n\n" + after + "\n"
	var html bytes.Buffer
	err := receiptHTML.Execute(&html, map[string]any{
		"Lang": ui.Lang(ctx), "Subject": subject, "Site": h.SiteName, "Body": body, "Lines": lines,
		"Link": link, "Button": ui.T(ctx, "pay.mail.receipt.button"), "After": after,
	})
	if err != nil {
		h.Log.Error("could not render a receipt", "error", err.Error())
		return
	}
	if err := h.Sender.Send(ctx, mail.Message{To: to, Subject: subject, Text: text, HTML: html.String()}); err != nil {
		h.Log.Error("could not queue a receipt", "error", err.Error())
	}
}

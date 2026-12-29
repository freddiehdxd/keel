//go:build keeldev

package devmode

import (
	"html/template"
	"net/http"
	"regexp"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/mail"
)

// MountMail adds the captured-mail viewer when env is development: a list at
// MailPath, one message at MailPath/view?id=…, and its HTML body at
// MailPath/html?id=…. In development no email leaves the machine; this is
// where a developer reads the verification and reset messages. stylesheet is
// the URL of the site's CSS, so the pages are not unstyled; it may be empty.
func MountMail(r Router, env config.Env, c *mail.Capture, stylesheet string) {
	if !Enabled(env) || c == nil {
		return
	}
	v := &mailViewer{capture: c, stylesheet: stylesheet}
	r.Get(MailPath, v.list)
	r.Get(MailPath+"/view", v.view)
	r.Get(MailPath+"/html", v.html)
}

// mailViewer serves the dev-only mail pages.
type mailViewer struct {
	capture    *mail.Capture
	stylesheet string
}

// The pages use the site's stylesheet and Tailwind classes that Keel's own
// components already use, so nothing here needs inline styles.
var mailPages = template.Must(template.New("mail").Parse(`
{{define "head"}}<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>{{if .Stylesheet}}<link rel="stylesheet" href="{{.Stylesheet}}">{{end}}</head>
<body class="min-h-dvh bg-surface font-sans text-ink antialiased"><main class="mx-auto flex max-w-2xl flex-col gap-6 px-6 py-16">{{end}}
{{define "foot"}}</main></body></html>{{end}}

{{define "list"}}{{template "head" .}}
<h1 class="text-2xl font-semibold">Captured mail</h1>
<p class="text-ink-muted">In development no email is sent. Messages the site would have sent appear here, newest first.</p>
{{if .Messages}}<ul class="flex flex-col gap-4">{{range .Messages}}
<li class="rounded-keel border border-line bg-surface-raised p-6">
<a class="font-medium text-accent" href="{{$.Base}}/view?id={{.ID}}">{{.Subject}}</a>
<p class="text-sm text-ink-muted">To {{.To}} at {{.At.Format "15:04:05"}}</p></li>{{end}}</ul>
{{else}}<p class="rounded-keel border border-line bg-surface-raised p-6 text-ink-muted">Nothing yet. Sign up or ask for a password reset and the message will show up here.</p>{{end}}
{{template "foot" .}}{{end}}

{{define "view"}}{{template "head" .}}
<p><a class="text-sm font-medium text-accent" href="{{.Base}}">All captured mail</a></p>
<h1 class="text-2xl font-semibold">{{.Message.Subject}}</h1>
<p class="text-sm text-ink-muted">From {{.Message.From}} to {{.Message.To}} at {{.Message.At.Format "2006-01-02 15:04:05"}}</p>
<pre class="rounded-keel border border-line bg-surface-raised p-6 text-sm">{{range .Segments}}{{if .URL}}<a class="font-medium text-accent" href="{{.URL}}">{{.Text}}</a>{{else}}{{.Text}}{{end}}{{end}}</pre>
{{if .Message.HTML}}<p><a class="text-sm font-medium text-accent" href="{{.Base}}/html?id={{.Message.ID}}">Open the HTML version</a></p>{{end}}
{{template "foot" .}}{{end}}
`))

// segment is a piece of a message's text: plain, or a link.
type segment struct {
	Text string
	URL  string
}

// linkPattern finds http and https URLs in a message's text.
var linkPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

// linkify splits text into plain pieces and links, so the verification link
// in a captured message can be clicked.
func linkify(text string) []segment {
	var out []segment
	last := 0
	for _, loc := range linkPattern.FindAllStringIndex(text, -1) {
		if loc[0] > last {
			out = append(out, segment{Text: text[last:loc[0]]})
		}
		url := text[loc[0]:loc[1]]
		out = append(out, segment{Text: url, URL: url})
		last = loc[1]
	}
	if last < len(text) {
		out = append(out, segment{Text: text[last:]})
	}
	return out
}

// page writes one of the viewer's pages.
func (v *mailViewer) page(w http.ResponseWriter, name string, data map[string]any) {
	data["Base"] = MailPath
	data["Stylesheet"] = v.stylesheet
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = mailPages.ExecuteTemplate(w, name, data)
}

// list shows every captured message.
func (v *mailViewer) list(w http.ResponseWriter, _ *http.Request) {
	msgs, err := v.capture.List()
	if err != nil {
		http.Error(w, "could not read captured mail", http.StatusInternalServerError)
		return
	}
	v.page(w, "list", map[string]any{"Title": "Captured mail", "Messages": msgs, "Now": time.Now()})
}

// view shows one message's headers and text.
func (v *mailViewer) view(w http.ResponseWriter, r *http.Request) {
	msg, err := v.capture.Get(r.URL.Query().Get("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	v.page(w, "view", map[string]any{"Title": msg.Subject, "Message": msg, "Segments": linkify(msg.Text)})
}

// html serves a message's HTML body as its recipient's mail program would
// show it. The body is written as is, so the response carries its own strict
// policy: a sandbox with no scripts and nothing loaded from anywhere, with
// inline styles allowed because email HTML is styled inline.
func (v *mailViewer) html(w http.ResponseWriter, r *http.Request) {
	msg, err := v.capture.Get(r.URL.Query().Get("id"))
	if err != nil || msg.HTML == "" {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(msg.HTML))
}

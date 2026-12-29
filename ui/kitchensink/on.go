//go:build keeldev

package kitchensink

import (
	"net/http"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// perPage is the page size of the sample table.
const perPage = 6

// Mount adds the kitchen sink at Path and its example routes under it. page
// returns the site's layout settings for a page with the given title, the
// same function a site passes to authweb. It mounts nothing outside
// development.
func Mount(r Router, env config.Env, page func(r *http.Request, title string) ui.Page) {
	if !devmode.Enabled(env) {
		return
	}
	h := &handler{page: page}
	// The examples send one-time messages. The site normally mounts
	// web.Flash itself; wrapping again is harmless and lets the page work
	// alone.
	route := func(method, pattern string, fn http.HandlerFunc) {
		r.Method(method, pattern, web.Flash(false)(fn))
	}
	route(http.MethodGet, Path, h.show)
	route(http.MethodGet, Path+"/selftest", h.selfTest)
	route(http.MethodPost, Path+"/form", h.form)
	route(http.MethodGet, Path+"/modal", h.modal)
	route(http.MethodPost, Path+"/toast", h.toast)
	route(http.MethodPost, Path+"/delete", h.remove)
	route(http.MethodPost, Path+"/fail", h.fail)
	route(http.MethodPost, Path+"/drop", h.drop)
	route(http.MethodPost, Path+"/slow", h.slow)
	route(http.MethodGet, Path+"/error", h.errorPage)
}

// handler serves the kitchen sink.
type handler struct {
	page func(r *http.Request, title string) ui.Page
}

// viewFor reads the table's order and page from the request.
func viewFor(r *http.Request) view {
	s := ui.ParseSort(r, ui.Sort{Key: "name"}, sortKeys...)
	rows := sorted(s)
	p := ui.NewPager(ui.ParsePage(r), perPage, len(rows))
	end := min(p.Offset()+p.PerPage, len(rows))
	return view{Request: r, Sort: s, Pager: p, Rows: rows[p.Offset():end]}
}

// render writes a component.
func render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = c.Render(r.Context(), w)
}

// show serves the whole page.
func (h *handler) show(w http.ResponseWriter, r *http.Request) {
	h.document(w, r, false)
}

// selfTest serves the page with the script that exercises it, for the
// browser test.
func (h *handler) selfTest(w http.ResponseWriter, r *http.Request) {
	h.document(w, r, true)
}

// document serves the page.
func (h *handler) document(w http.ResponseWriter, r *http.Request, selfTest bool) {
	v := viewFor(r)
	v.SelfTest = selfTest
	p := h.page(r, "Kitchen sink")
	p.Preload = true
	p.NoIndex = true
	p.Messages = web.TakeFlash(w, r)
	if selfTest && r.URL.Query().Get("stage") == "" {
		// One message that is already in the page when it loads, as after
		// a plain form and a redirect.
		p.Messages = append(p.Messages, web.Message{Kind: web.KindSuccess, Text: "A message that was in the page when it loaded."})
	}
	render(w, r, http.StatusOK, document(p, v))
}

// form answers the sample form: the form again with its problems and a 422,
// or a clean form and a message.
func (h *handler) form(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		web.Error(w, r, http.StatusBadRequest)
		return
	}
	f := formView{
		Name: r.PostFormValue("name"), Email: r.PostFormValue("email"), Plan: r.PostFormValue("plan"),
		About: r.PostFormValue("about"), Size: r.PostFormValue("size"), Terms: r.PostFormValue("terms") != "",
	}
	if !f.validate() {
		render(w, r, http.StatusUnprocessableEntity, sampleForm(f))
		return
	}
	web.Notify(w, r, web.KindSuccess, f.Name+" was invited.")
	render(w, r, http.StatusOK, sampleForm(formView{}))
}

// modal serves a modal for htmx to load.
func (h *handler) modal(w http.ResponseWriter, r *http.Request) {
	render(w, r, http.StatusOK, loadedModal(time.Now().Format("15:04:05")))
}

// toast raises a toast of the kind the request names.
func (h *handler) toast(w http.ResponseWriter, r *http.Request) {
	texts := map[web.MessageKind]string{
		web.KindNotice:  "A new version is ready.",
		web.KindSuccess: "Your changes were saved.",
		web.KindWarning: "Your trial ends in three days.",
		web.KindError:   "The file could not be uploaded.",
	}
	kind := web.MessageKind(r.URL.Query().Get("kind"))
	text, ok := texts[kind]
	if !ok {
		kind, text = web.KindNotice, texts[web.KindNotice]
	}
	web.Notify(w, r, kind, text)
	if !web.IsHTMX(r) {
		// A plain form: go back to the page, where the message shows.
		http.Redirect(w, r, Path+"#overlays", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// remove pretends to delete a row: it answers with nothing, which removes
// the row from the page, and a message.
func (h *handler) remove(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		name = "The row"
	}
	web.Notify(w, r, web.KindSuccess, name+" was removed.")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
}

// fail answers with a server error, to show what a failed htmx request
// looks like.
func (h *handler) fail(w http.ResponseWriter, r *http.Request) {
	web.Error(w, r, http.StatusInternalServerError)
}

// drop ends the request without an answer, the way a lost connection does,
// to show what the page says when a request never arrives. net/http closes
// the connection on this panic, and Keel's middleware passes it on.
func (h *handler) drop(http.ResponseWriter, *http.Request) {
	panic(http.ErrAbortHandler)
}

// slow takes a moment, to show a button's loading state.
func (h *handler) slow(w http.ResponseWriter, r *http.Request) {
	select {
	case <-time.After(1200 * time.Millisecond):
	case <-r.Context().Done():
	}
	web.Notify(w, r, web.KindSuccess, "Done.")
	w.WriteHeader(http.StatusNoContent)
}

// errorPage shows the error page for a status.
func (h *handler) errorPage(w http.ResponseWriter, r *http.Request) {
	status, _ := strconv.Atoi(r.URL.Query().Get("status"))
	for _, s := range errorStatuses {
		if s == status {
			web.Error(w, r, status)
			return
		}
	}
	web.Error(w, r, http.StatusNotFound)
}

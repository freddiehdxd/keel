// Package stripefake is a small stand-in for Stripe's API, for tests. It
// runs inside the test process and keeps everything in memory. Stripe's own
// Go SDK is pointed at it, so a test exercises the real request encoding and
// the real response decoding.
//
// It is written from Stripe's API reference and has only the calls Keel
// makes: create and delete a customer, create and read a Checkout Session,
// open the billing portal, read and cancel a subscription, read an invoice,
// read a charge and read a dispute. It also answers at the addresses of the checkout page and the
// portal, and notes that a browser came by. It checks what Stripe checks about them: the secret key, that a
// customer or price exists, that a subscription checkout gets a recurring
// price and a payment checkout does not, that required parameters are
// there. Objects come back in the shape of the API version the SDK is built
// for, including the parts that are only present when asked for with
// "expand".
//
// A test plays the customer and Stripe's clock with Pay, Renew,
// FailRenewal, FailUpdate, PayOverdue, CancelAtPeriodEnd, End, Refund and
// Dispute. Each changes
// the stored objects and returns the events Stripe would send, which Sign
// and Deliver turn into signed webhook requests.
package stripefake

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

// Server is a running stand-in. Create one with New and Close it when done.
type Server struct {
	// URL is the server's address. Give it to the SDK as the API's base URL.
	URL string
	// Key is the secret key the server accepts.
	Key string
	// WebhookSecret signs the events Sign and Deliver produce.
	WebhookSecret string
	// Now is the server's clock. Tests replace it to move time.
	Now func() time.Time

	ts *httptest.Server

	mu        sync.Mutex
	prices    map[string]*price
	customers map[string]map[string]any
	sessions  map[string]*session
	subs      map[string]*subscription
	invoices  map[string]*invoice
	charges   map[string]*charge
	disputes  map[string]*dispute
	gone      map[string]bool
	portals   int
	replies   map[string]reply
	requests  []Request
	visits    []string
	failNext  int
}

// Request is one call the server received.
type Request struct {
	// Method and Path are the request line.
	Method, Path string
	// Form holds the parameters: the body of a POST, the query of a GET.
	Form url.Values
	// Version is the Stripe-Version header.
	Version string
}

// reply is a stored answer, for a repeated Idempotency-Key.
type reply struct {
	status int
	body   []byte
}

type price struct {
	id, currency, interval string
	amount                 int64
}

type session struct {
	id, mode, customer, successURL, cancelURL, reference string
	metadata, subMetadata, intentMetadata                map[string]string
	priceID                                              string
	amount                                               int64
	currency                                             string
	status, paymentStatus                                string
	paymentIntent, subscription                          string
	created                                              time.Time
}

type subscription struct {
	id, customer, priceID, status string
	metadata                      map[string]string
	periodStart, periodEnd        time.Time
	cancelAtPeriodEnd             bool
	canceledAt                    time.Time
	latestInvoice                 string
	created                       time.Time
}

type invoice struct {
	id, customer, subscription, status, reason string
	amount                                     int64
	currency                                   string
	paymentIntent                              string
	paid                                       bool
	paidAt, created                            time.Time
	metadata                                   map[string]string
}

type dispute struct {
	id, charge string
	amount     int64
}

type charge struct {
	id, customer, paymentIntent string
	amount, refunded            int64
	currency                    string
	metadata                    map[string]string
	created                     time.Time
}

// Event is an event as Stripe sends it to a webhook endpoint.
type Event struct {
	// ID is the event's id, "evt_...".
	ID string
	// Type is the event's type, such as "invoice.paid".
	Type string
	// Body is the JSON Stripe would post.
	Body []byte
}

// New starts a server that accepts the secret key.
func New(key string) *Server {
	s := &Server{
		Key:           key,
		WebhookSecret: "whsec_" + randomID(),
		Now:           time.Now,
		prices:        map[string]*price{},
		customers:     map[string]map[string]any{},
		sessions:      map[string]*session{},
		subs:          map[string]*subscription{},
		invoices:      map[string]*invoice{},
		charges:       map[string]*charge{},
		disputes:      map[string]*dispute{},
		gone:          map[string]bool{},
		replies:       map[string]reply{},
	}
	s.ts = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = s.ts.URL
	return s
}

// Close stops the server.
func (s *Server) Close() { s.ts.Close() }

// Client returns an HTTP client for the server.
func (s *Server) Client() *http.Client { return s.ts.Client() }

// AddPrice registers a price, as if it had been created in the Stripe
// dashboard. interval is "month" or "year" for a recurring price and "" for
// a one-time price.
func (s *Server) AddPrice(id string, amount int64, currency, interval string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prices[id] = &price{id: id, amount: amount, currency: currency, interval: interval}
}

// Requests returns the calls received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Count returns how many calls matched the method and path prefix.
func (s *Server) Count(method, pathPrefix string) int {
	n := 0
	for _, r := range s.Requests() {
		if r.Method == method && strings.HasPrefix(r.Path, pathPrefix) {
			n++
		}
	}
	return n
}

// FailNext makes the next n calls answer 500, as Stripe does on a bad day.
func (s *Server) FailNext(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = n
}

// randomID returns 16 random hex characters.
func randomID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// apiError is an error in Stripe's shape.
type apiError struct {
	status                     int
	kind, code, message, param string
}

func missing(what, id string) *apiError {
	return &apiError{status: 404, kind: "invalid_request_error", code: "resource_missing", message: "No such " + what + ": '" + id + "'", param: "id"}
}

// noCustomer is Stripe's answer when a call names a customer it does not
// have, or has deleted.
func noCustomer(id string) *apiError {
	return &apiError{status: 400, kind: "invalid_request_error", code: "resource_missing", message: "No such customer: '" + id + "'", param: "customer"}
}

func invalid(param, message string) *apiError {
	return &apiError{status: 400, kind: "invalid_request_error", message: message, param: param}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	// The pages a customer's browser is sent to: the checkout and the
	// billing portal. They need no key; the address is the secret.
	if r.Method == http.MethodGet && (strings.HasPrefix(r.URL.Path, "/c/pay/") || strings.HasPrefix(r.URL.Path, "/p/session/")) {
		s.mu.Lock()
		s.visits = append(s.visits, r.URL.Path)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!DOCTYPE html><title>Stripe stand-in</title><p>This is where the customer would pay.</p>")
		return
	}
	status, body := s.answer(r)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Request-Id", "req_"+randomID())
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// answer handles one request and returns the response.
func (s *Server) answer(r *http.Request) (int, []byte) {
	fail := func(e *apiError) (int, []byte) {
		inner := map[string]any{"type": e.kind, "message": e.message}
		if e.code != "" {
			inner["code"] = e.code
		}
		if e.param != "" {
			inner["param"] = e.param
		}
		body, _ := json.Marshal(map[string]any{"error": inner})
		return e.status, body
	}

	// Stripe takes the key as a bearer token.
	if got := r.Header.Get("Authorization"); got != "Bearer "+s.Key {
		return fail(&apiError{status: 401, kind: "invalid_request_error", message: "Invalid API Key provided: " + redact(got)})
	}
	if r.Method == http.MethodPost {
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
			return fail(invalid("", "Invalid request: the body must be form-encoded"))
		}
	}
	if err := r.ParseForm(); err != nil {
		return fail(invalid("", "Invalid request: the parameters could not be read"))
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Form: r.Form, Version: r.Header.Get("Stripe-Version")})
	if s.failNext > 0 {
		s.failNext--
		return fail(&apiError{status: 500, kind: "api_error", message: "An error occurred on Stripe's side"})
	}

	// A repeated Idempotency-Key gets the first answer again.
	idem := r.Header.Get("Idempotency-Key")
	if r.Method == http.MethodPost && idem != "" {
		if old, ok := s.replies[idem]; ok {
			return old.status, old.body
		}
	}
	obj, apiErr := s.route(r)
	if apiErr != nil {
		return fail(apiErr)
	}
	body, _ := json.Marshal(obj)
	if r.Method == http.MethodPost && idem != "" {
		s.replies[idem] = reply{200, body}
	}
	return 200, body
}

// redact shortens a credential for an error message, as Stripe does.
func redact(header string) string {
	key := strings.TrimPrefix(header, "Bearer ")
	if len(key) <= 8 {
		return "********"
	}
	return key[:8] + "********"
}

// route finds the call. The server's lock is held.
func (s *Server) route(r *http.Request) (map[string]any, *apiError) {
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	parts := strings.Split(path, "/")
	expand := map[string]bool{}
	for key, values := range r.Form {
		if key == "expand" || strings.HasPrefix(key, "expand[") {
			for _, v := range values {
				expand[v] = true
			}
		}
	}
	switch {
	case r.Method == "POST" && path == "customers":
		return s.createCustomer(r.Form)
	case r.Method == "DELETE" && len(parts) == 2 && parts[0] == "customers":
		if _, ok := s.customers[parts[1]]; !ok || s.gone[parts[1]] {
			return nil, missing("customer", parts[1])
		}
		s.removeCustomer(parts[1])
		return map[string]any{"id": parts[1], "object": "customer", "deleted": true}, nil
	case r.Method == "POST" && path == "checkout/sessions":
		return s.createSession(r.Form)
	case r.Method == "GET" && len(parts) == 3 && parts[0] == "checkout" && parts[1] == "sessions":
		cs, ok := s.sessions[parts[2]]
		if !ok {
			return nil, missing("checkout.session", parts[2])
		}
		return s.sessionJSON(cs), nil
	case r.Method == "POST" && path == "billing_portal/sessions":
		return s.createPortal(r.Form)
	case r.Method == "GET" && len(parts) == 2 && parts[0] == "subscriptions":
		sub, ok := s.subs[parts[1]]
		if !ok {
			return nil, missing("subscription", parts[1])
		}
		return s.subscriptionJSON(sub, expand["latest_invoice"]), nil
	case r.Method == "DELETE" && len(parts) == 2 && parts[0] == "subscriptions":
		sub, ok := s.subs[parts[1]]
		// Stripe answers "no such subscription" for one that was cancelled.
		if !ok || sub.status == "canceled" {
			return nil, missing("subscription", parts[1])
		}
		sub.status, sub.canceledAt = "canceled", s.Now()
		return s.subscriptionJSON(sub, false), nil
	case r.Method == "GET" && len(parts) == 2 && parts[0] == "invoices":
		inv, ok := s.invoices[parts[1]]
		if !ok {
			return nil, missing("invoice", parts[1])
		}
		return s.invoiceJSON(inv, expand["payments"]), nil
	case r.Method == "GET" && len(parts) == 2 && parts[0] == "charges":
		ch, ok := s.charges[parts[1]]
		if !ok {
			return nil, missing("charge", parts[1])
		}
		return s.chargeJSON(ch), nil
	case r.Method == "GET" && len(parts) == 2 && parts[0] == "disputes":
		d, ok := s.disputes[parts[1]]
		if !ok {
			return nil, missing("dispute", parts[1])
		}
		return s.disputeJSON(d, expand["charge"]), nil
	}
	return nil, &apiError{status: 404, kind: "invalid_request_error", message: "Unrecognized request URL (" + r.Method + ": " + r.URL.Path + ")."}
}

// nested returns the parameters under prefix[...], such as metadata.
func nested(form url.Values, prefix string) map[string]string {
	out := map[string]string{}
	for key, values := range form {
		if strings.HasPrefix(key, prefix+"[") && strings.HasSuffix(key, "]") && len(values) > 0 {
			out[key[len(prefix)+1:len(key)-1]] = values[0]
		}
	}
	return out
}

func (s *Server) createCustomer(form url.Values) (map[string]any, *apiError) {
	id := "cus_" + randomID()
	c := map[string]any{
		"id": id, "object": "customer", "email": nullable(form.Get("email")), "name": nullable(form.Get("name")),
		"metadata": nested(form, "metadata"), "created": s.Now().Unix(), "livemode": false,
		"balance": 0, "delinquent": false, "invoice_prefix": strings.ToUpper(randomID()[:8]),
	}
	s.customers[id] = c
	return c, nil
}

// nullable returns nil for "", which is how Stripe writes an unset string.
func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func absolute(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func (s *Server) createSession(form url.Values) (map[string]any, *apiError) {
	mode := form.Get("mode")
	if mode != "payment" && mode != "subscription" {
		return nil, invalid("mode", "Invalid mode: must be one of payment, setup, or subscription")
	}
	if !absolute(form.Get("success_url")) {
		return nil, invalid("success_url", "Not a valid URL")
	}
	if c := form.Get("cancel_url"); c != "" && !absolute(c) {
		return nil, invalid("cancel_url", "Not a valid URL")
	}
	customer := form.Get("customer")
	if customer != "" {
		if _, ok := s.customers[customer]; !ok || s.gone[customer] {
			return nil, noCustomer(customer)
		}
	}
	if form.Get("line_items[1][quantity]") != "" || form.Get("line_items[1][price]") != "" {
		return nil, invalid("line_items", "This stand-in takes one line item")
	}
	if form.Get("line_items[0][quantity]") != "1" {
		return nil, invalid("line_items[0][quantity]", "Missing required param: line_items[0][quantity].")
	}
	cs := &session{
		id: "cs_test_" + randomID() + randomID(), mode: mode, customer: customer,
		successURL: form.Get("success_url"), cancelURL: form.Get("cancel_url"), reference: form.Get("client_reference_id"),
		metadata: nested(form, "metadata"), subMetadata: nested(form, "subscription_data[metadata]"),
		intentMetadata: nested(form, "payment_intent_data[metadata]"),
		status:         "open", paymentStatus: "unpaid", created: s.Now(),
	}
	if mode == "payment" && len(cs.subMetadata) > 0 {
		return nil, invalid("subscription_data", "You can not pass `subscription_data` in `payment` mode.")
	}
	if mode == "subscription" && len(cs.intentMetadata) > 0 {
		return nil, invalid("payment_intent_data", "You can not pass `payment_intent_data` in `subscription` mode.")
	}
	if id := form.Get("line_items[0][price]"); id != "" {
		p, ok := s.prices[id]
		if !ok {
			return nil, missing("price", id)
		}
		if mode == "subscription" && p.interval == "" {
			return nil, invalid("line_items[0][price]", "You specified `subscription` mode but passed a one-time price. Checkout Sessions in subscription mode need at least one recurring price.")
		}
		if mode == "payment" && p.interval != "" {
			return nil, invalid("line_items[0][price]", "You specified `payment` mode but passed a recurring price. Either switch to `subscription` mode or use only one-time prices.")
		}
		cs.priceID, cs.amount, cs.currency = p.id, p.amount, p.currency
	} else {
		// A price made up on the spot.
		const data = "line_items[0][price_data]"
		currency, amount, name := form.Get(data+"[currency]"), form.Get(data+"[unit_amount]"), form.Get(data+"[product_data][name]")
		if currency == "" {
			return nil, invalid(data+"[currency]", "Missing required param: "+data+"[currency].")
		}
		if name == "" && form.Get(data+"[product]") == "" {
			return nil, invalid(data+"[product_data][name]", "Missing required param: "+data+"[product_data][name].")
		}
		n, err := strconv.ParseInt(amount, 10, 64)
		if err != nil || n < 0 {
			return nil, invalid(data+"[unit_amount]", "Invalid integer: "+amount)
		}
		if mode == "subscription" && form.Get(data+"[recurring][interval]") == "" {
			return nil, invalid(data+"[recurring]", "You specified `subscription` mode but passed a one-time price.")
		}
		cs.amount, cs.currency = n, strings.ToLower(currency)
	}
	s.sessions[cs.id] = cs
	return s.sessionJSON(cs), nil
}

func (s *Server) sessionJSON(cs *session) map[string]any {
	return map[string]any{
		"id": cs.id, "object": "checkout.session", "mode": cs.mode, "status": cs.status, "payment_status": cs.paymentStatus,
		"url":         s.URL + "/c/pay/" + cs.id,
		"success_url": cs.successURL, "cancel_url": nullable(cs.cancelURL), "client_reference_id": nullable(cs.reference),
		"customer": nullable(cs.customer), "metadata": cs.metadata,
		"amount_subtotal": cs.amount, "amount_total": cs.amount, "currency": cs.currency,
		"payment_intent": nullable(cs.paymentIntent), "subscription": nullable(cs.subscription),
		"created": cs.created.Unix(), "expires_at": cs.created.Add(24 * time.Hour).Unix(),
		"livemode": false, "ui_mode": "hosted", "payment_method_types": []string{"card"},
	}
}

func (s *Server) createPortal(form url.Values) (map[string]any, *apiError) {
	customer := form.Get("customer")
	if customer == "" {
		return nil, invalid("customer", "Missing required param: customer.")
	}
	if _, ok := s.customers[customer]; !ok || s.gone[customer] {
		return nil, noCustomer(customer)
	}
	if ret := form.Get("return_url"); ret != "" && !absolute(ret) {
		return nil, invalid("return_url", "Not a valid URL")
	}
	s.portals++
	id := "bps_" + randomID()
	return map[string]any{
		"id": id, "object": "billing_portal.session", "customer": customer, "return_url": nullable(form.Get("return_url")),
		"url": s.URL + "/p/session/" + id, "created": s.Now().Unix(), "livemode": false,
	}, nil
}

func (s *Server) priceJSON(id string) map[string]any {
	p := s.prices[id]
	out := map[string]any{
		"id": p.id, "object": "price", "active": true, "currency": p.currency, "unit_amount": p.amount,
		"product": "prod_" + p.id, "type": "one_time", "recurring": nil, "livemode": false, "metadata": map[string]string{},
	}
	if p.interval != "" {
		out["type"] = "recurring"
		out["recurring"] = map[string]any{"interval": p.interval, "interval_count": 1, "usage_type": "licensed"}
	}
	return out
}

func unixOrNull(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Unix()
}

func (s *Server) subscriptionJSON(sub *subscription, withInvoice bool) map[string]any {
	// Stripe gives the latest invoice as its id unless the request asks
	// for the whole of it.
	var latest any = nullable(sub.latestInvoice)
	if inv, ok := s.invoices[sub.latestInvoice]; ok && withInvoice {
		latest = s.invoiceJSON(inv, false)
	}
	return map[string]any{
		"id": sub.id, "object": "subscription", "status": sub.status, "customer": sub.customer,
		"cancel_at_period_end": sub.cancelAtPeriodEnd, "cancel_at": nil, "canceled_at": unixOrNull(sub.canceledAt),
		"collection_method": "charge_automatically", "created": sub.created.Unix(), "start_date": sub.created.Unix(),
		"currency": s.prices[sub.priceID].currency, "metadata": sub.metadata, "latest_invoice": latest,
		"livemode": false, "billing_cycle_anchor": sub.created.Unix(),
		"items": map[string]any{
			"object": "list", "has_more": false, "url": "/v1/subscription_items?subscription=" + sub.id,
			"data": []any{map[string]any{
				"id": "si_" + sub.id, "object": "subscription_item", "subscription": sub.id, "quantity": 1,
				"current_period_start": sub.periodStart.Unix(), "current_period_end": sub.periodEnd.Unix(),
				"created": sub.created.Unix(), "metadata": map[string]string{}, "price": s.priceJSON(sub.priceID),
			}},
		},
	}
}

func (s *Server) invoiceJSON(inv *invoice, withPayments bool) map[string]any {
	paid := int64(0)
	if inv.paid {
		paid = inv.amount
	}
	out := map[string]any{
		"id": inv.id, "object": "invoice", "status": inv.status, "billing_reason": inv.reason,
		"amount_due": inv.amount, "amount_paid": paid, "amount_remaining": inv.amount - paid, "total": inv.amount, "subtotal": inv.amount,
		"currency": inv.currency, "customer": inv.customer, "created": inv.created.Unix(),
		"collection_method": "charge_automatically", "livemode": false, "metadata": map[string]string{},
		"attempted": true, "attempt_count": 1,
		"status_transitions": map[string]any{"finalized_at": inv.created.Unix(), "paid_at": unixOrNull(inv.paidAt), "marked_uncollectible_at": nil, "voided_at": nil},
		"parent":             nil,
	}
	if inv.subscription != "" {
		out["parent"] = map[string]any{
			"type": "subscription_details", "quote_details": nil,
			"subscription_details": map[string]any{"subscription": inv.subscription, "metadata": inv.metadata},
		}
	}
	// Stripe leaves the payments out unless the request asks for them.
	if withPayments {
		data := []any{}
		if inv.paymentIntent != "" {
			status := "open"
			if inv.paid {
				status = "paid"
			}
			data = append(data, map[string]any{
				"id": "inpay_" + inv.id, "object": "invoice_payment", "invoice": inv.id, "is_default": true, "status": status,
				"amount_requested": inv.amount, "amount_paid": paid, "currency": inv.currency, "created": inv.created.Unix(), "livemode": false,
				"payment":            map[string]any{"type": "payment_intent", "payment_intent": inv.paymentIntent},
				"status_transitions": map[string]any{"canceled_at": nil, "paid_at": unixOrNull(inv.paidAt)},
			})
		}
		out["payments"] = map[string]any{"object": "list", "has_more": false, "url": "/v1/invoice_payments?invoice=" + inv.id, "data": data}
	}
	return out
}

func (s *Server) chargeJSON(ch *charge) map[string]any {
	return map[string]any{
		"id": ch.id, "object": "charge", "amount": ch.amount, "amount_captured": ch.amount, "amount_refunded": ch.refunded,
		"currency": ch.currency, "customer": nullable(ch.customer), "payment_intent": nullable(ch.paymentIntent),
		"refunded": ch.refunded >= ch.amount, "paid": true, "captured": true, "status": "succeeded",
		"created": ch.created.Unix(), "livemode": false, "metadata": ch.metadata, "disputed": false,
	}
}

func (s *Server) disputeJSON(d *dispute, withCharge bool) map[string]any {
	ch := s.charges[d.charge]
	var charge any = ch.id
	if withCharge {
		charge = s.chargeJSON(ch)
	}
	return map[string]any{
		"id": d.id, "object": "dispute", "amount": d.amount, "currency": ch.currency, "charge": charge,
		"payment_intent": nullable(ch.paymentIntent), "status": "needs_response", "reason": "fraudulent",
		"is_charge_refundable": false, "created": s.Now().Unix(), "livemode": false, "metadata": map[string]string{},
	}
}

// removeCustomer marks a customer as deleted and cancels its subscriptions,
// as Stripe does. The server's lock is held.
func (s *Server) removeCustomer(id string) {
	s.gone[id] = true
	for _, sub := range s.subs {
		if sub.customer == id && sub.status != "canceled" {
			sub.status, sub.canceledAt = "canceled", s.Now()
		}
	}
}

// event wraps an object as an event. The server's lock is held.
func (s *Server) event(typ string, object map[string]any) Event {
	id := "evt_" + randomID()
	body, _ := json.Marshal(map[string]any{
		"id": id, "object": "event", "api_version": sdk.APIVersion, "created": s.Now().Unix(), "type": typ,
		"livemode": false, "pending_webhooks": 1, "request": map[string]any{"id": nil, "idempotency_key": nil},
		"data": map[string]any{"object": object},
	})
	return Event{ID: id, Type: typ, Body: body}
}

// SessionID returns the id of the Checkout Session a checkout address leads
// to.
func (s *Server) SessionID(checkoutURL string) string {
	return checkoutURL[strings.LastIndexByte(checkoutURL, '/')+1:]
}

// newCharge records a successful charge. The server's lock is held.
func (s *Server) newCharge(customer string, amount int64, currency string, metadata map[string]string) *charge {
	ch := &charge{
		id: "ch_" + randomID(), customer: customer, paymentIntent: "pi_" + randomID(),
		amount: amount, currency: currency, metadata: metadata, created: s.Now(),
	}
	s.charges[ch.id] = ch
	return ch
}

// periodAfter returns the end of a period that starts at t.
func periodAfter(t time.Time, interval string) time.Time {
	if interval == "year" {
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 1, 0)
}

// Pay plays the customer paying on Stripe's checkout page, and returns the
// events Stripe sends. For a subscription that is the new subscription, the
// finished session and the first invoice; for a one-time payment the
// finished session and the charge. It panics on a session that is unknown
// or already paid, which is a mistake in the test.
//
// It lets a session be paid even after its customer was deleted. Whether
// Stripe does is not something its documentation settles, so the stand-in
// takes the case that is worse for the site.
func (s *Server) Pay(sessionID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs, ok := s.sessions[sessionID]
	if !ok || cs.status != "open" {
		panic("stripefake: Pay needs an open checkout session, got " + sessionID)
	}
	cs.status, cs.paymentStatus = "complete", "paid"
	if cs.mode == "payment" {
		ch := s.newCharge(cs.customer, cs.amount, cs.currency, cs.intentMetadata)
		cs.paymentIntent = ch.paymentIntent
		return []Event{
			s.event("charge.succeeded", s.chargeJSON(ch)),
			s.event("payment_intent.succeeded", map[string]any{"id": ch.paymentIntent, "object": "payment_intent", "amount": ch.amount, "currency": ch.currency, "status": "succeeded", "metadata": cs.intentMetadata}),
			s.event("checkout.session.completed", s.sessionJSON(cs)),
		}
	}
	now := s.Now()
	p := s.prices[cs.priceID]
	sub := &subscription{
		id: "sub_" + randomID(), customer: cs.customer, priceID: cs.priceID, status: "active",
		metadata: cs.subMetadata, periodStart: now, periodEnd: periodAfter(now, p.interval), created: now,
	}
	s.subs[sub.id] = sub
	cs.subscription = sub.id
	created := s.event("customer.subscription.created", s.subscriptionJSON(sub, false))
	inv, ch := s.bill(sub, "subscription_create", true)
	return []Event{
		created,
		s.event("charge.succeeded", s.chargeJSON(ch)),
		s.event("checkout.session.completed", s.sessionJSON(cs)),
		s.event("invoice.paid", s.invoiceJSON(inv, false)),
		s.event("customer.subscription.updated", s.subscriptionJSON(sub, false)),
	}
}

// bill makes an invoice for the subscription's current period. With paid it
// is charged; without, the charge was declined. The server's lock is held.
func (s *Server) bill(sub *subscription, reason string, paid bool) (*invoice, *charge) {
	p := s.prices[sub.priceID]
	inv := &invoice{
		id: "in_" + randomID(), customer: sub.customer, subscription: sub.id, reason: reason,
		amount: p.amount, currency: p.currency, created: s.Now(), metadata: sub.metadata, status: "open",
	}
	s.invoices[inv.id] = inv
	sub.latestInvoice = inv.id
	if !paid {
		inv.paymentIntent = "pi_" + randomID()
		return inv, nil
	}
	ch := s.newCharge(sub.customer, p.amount, p.currency, map[string]string{})
	inv.paymentIntent, inv.paid, inv.paidAt, inv.status = ch.paymentIntent, true, s.Now(), "paid"
	return inv, ch
}

// mustSub returns the subscription or panics. The server's lock is held.
func (s *Server) mustSub(id string) *subscription {
	sub, ok := s.subs[id]
	if !ok {
		panic("stripefake: no such subscription " + id)
	}
	return sub
}

// Renew plays a renewal that is paid: the subscription moves to its next
// period and a new invoice is charged.
func (s *Server) Renew(subscriptionID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.mustSub(subscriptionID)
	sub.periodStart, sub.periodEnd = sub.periodEnd, periodAfter(sub.periodEnd, s.prices[sub.priceID].interval)
	sub.status = "active"
	inv, _ := s.bill(sub, "subscription_cycle", true)
	return []Event{
		s.event("customer.subscription.updated", s.subscriptionJSON(sub, false)),
		s.event("invoice.paid", s.invoiceJSON(inv, false)),
	}
}

// FailRenewal plays a renewal whose charge is declined. Stripe moves the
// subscription to its next period all the same, marks it past due and
// leaves the invoice open.
func (s *Server) FailRenewal(subscriptionID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.mustSub(subscriptionID)
	sub.periodStart, sub.periodEnd = sub.periodEnd, periodAfter(sub.periodEnd, s.prices[sub.priceID].interval)
	sub.status = "past_due"
	inv, _ := s.bill(sub, "subscription_cycle", false)
	return []Event{
		s.event("invoice.payment_failed", s.invoiceJSON(inv, false)),
		s.event("customer.subscription.updated", s.subscriptionJSON(sub, false)),
	}
}

// FailUpdate plays a charge in the middle of a period that is declined: the
// customer moved to a dearer price and the difference could not be
// collected. The period that was paid for does not move; Stripe marks the
// subscription past due and its latest invoice is the one for the change.
func (s *Server) FailUpdate(subscriptionID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.mustSub(subscriptionID)
	sub.status = "past_due"
	inv, _ := s.bill(sub, "subscription_update", false)
	return []Event{
		s.event("invoice.payment_failed", s.invoiceJSON(inv, false)),
		s.event("customer.subscription.updated", s.subscriptionJSON(sub, false)),
	}
}

// PayOverdue plays a retry that goes through after FailRenewal: the open
// invoice is paid, with the payment it already had, and the subscription is
// active again.
func (s *Server) PayOverdue(subscriptionID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.mustSub(subscriptionID)
	inv := s.invoices[sub.latestInvoice]
	if inv == nil || inv.paid {
		panic("stripefake: PayOverdue needs a subscription whose last invoice is unpaid")
	}
	ch := s.newCharge(sub.customer, inv.amount, inv.currency, map[string]string{})
	ch.paymentIntent = inv.paymentIntent
	inv.paid, inv.paidAt, inv.status = true, s.Now(), "paid"
	sub.status = "active"
	return []Event{
		s.event("invoice.paid", s.invoiceJSON(inv, false)),
		s.event("customer.subscription.updated", s.subscriptionJSON(sub, false)),
	}
}

// CancelAtPeriodEnd plays the customer cancelling in the billing portal (or
// changing their mind, with cancel false): the subscription runs to the end
// of its period and does not renew.
func (s *Server) CancelAtPeriodEnd(subscriptionID string, cancel bool) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.mustSub(subscriptionID)
	sub.cancelAtPeriodEnd = cancel
	return []Event{s.event("customer.subscription.updated", s.subscriptionJSON(sub, false))}
}

// SwitchPrice plays the customer moving to another price in the billing
// portal.
func (s *Server) SwitchPrice(subscriptionID, priceID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.mustSub(subscriptionID)
	if _, ok := s.prices[priceID]; !ok {
		panic("stripefake: no such price " + priceID)
	}
	sub.priceID = priceID
	return []Event{s.event("customer.subscription.updated", s.subscriptionJSON(sub, false))}
}

// End plays the end of a subscription: its period ran out after a
// cancellation, or Stripe gave up on its payments.
func (s *Server) End(subscriptionID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.mustSub(subscriptionID)
	sub.status, sub.canceledAt = "canceled", s.Now()
	return []Event{s.event("customer.subscription.deleted", s.subscriptionJSON(sub, false))}
}

// Refund plays a refund of amount from the payment, made in the Stripe
// dashboard. An amount of 0 refunds all of it.
func (s *Server) Refund(paymentIntentID string, amount int64) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.charges {
		if ch.paymentIntent != paymentIntentID {
			continue
		}
		if amount <= 0 || ch.refunded+amount > ch.amount {
			amount = ch.amount - ch.refunded
		}
		ch.refunded += amount
		return []Event{s.event("charge.refunded", s.chargeJSON(ch))}
	}
	panic("stripefake: no charge for payment " + paymentIntentID)
}

// Dispute plays a chargeback: the cardholder's bank takes the whole payment
// back. No refund is made and no refund event is sent; Stripe reports the
// dispute and that the funds were withdrawn.
func (s *Server) Dispute(paymentIntentID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.charges {
		if ch.paymentIntent != paymentIntentID {
			continue
		}
		d := &dispute{id: "dp_" + randomID(), charge: ch.id, amount: ch.amount}
		s.disputes[d.id] = d
		return []Event{
			s.event("charge.dispute.created", s.disputeJSON(d, false)),
			s.event("charge.dispute.funds_withdrawn", s.disputeJSON(d, false)),
		}
	}
	panic("stripefake: no charge for payment " + paymentIntentID)
}

// RemoveCustomer plays someone deleting a customer in the Stripe dashboard.
func (s *Server) RemoveCustomer(customerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeCustomer(customerID)
}

// CustomerDeleted reports whether the customer has been deleted.
func (s *Server) CustomerDeleted(customerID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gone[customerID]
}

// Subscription returns the id of the subscription a paid checkout session
// started, or "".
func (s *Server) Subscription(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cs, ok := s.sessions[sessionID]; ok {
		return cs.subscription
	}
	return ""
}

// PaymentIntent returns the id of the payment a paid one-time checkout
// session made, or, for a subscription, of its latest invoice's payment.
func (s *Server) PaymentIntent(sessionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs, ok := s.sessions[sessionID]
	if !ok {
		return ""
	}
	if cs.paymentIntent != "" {
		return cs.paymentIntent
	}
	if sub, ok := s.subs[cs.subscription]; ok {
		if inv, ok := s.invoices[sub.latestInvoice]; ok {
			return inv.paymentIntent
		}
	}
	return ""
}

// SubscriptionStatus returns Stripe's status of a subscription, such as
// "active" or "canceled", or "" when there is none.
func (s *Server) SubscriptionStatus(subscriptionID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub, ok := s.subs[subscriptionID]; ok {
		return sub.status
	}
	return ""
}

// Visits returns the paths of the hosted pages a browser has opened: the
// checkout page of a session, "/c/pay/<id>", and the billing portal,
// "/p/session/<id>".
func (s *Server) Visits() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.visits...)
}

// Customers returns how many customers have been created.
func (s *Server) Customers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.customers)
}

// Sign returns the Stripe-Signature header for an event, made with the SDK's
// own helper and the server's WebhookSecret. at is the time in the
// signature; the zero time means now.
func (s *Server) Sign(e Event, at time.Time) string {
	if at.IsZero() {
		at = time.Now()
	}
	return webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: e.Body, Secret: s.WebhookSecret, Timestamp: at}).Header
}

// Deliver posts the events, signed, to a webhook endpoint, in order, the way
// Stripe does. It stops at the first one that is not answered with a 2xx and
// returns an error naming the event and the status.
func (s *Server) Deliver(endpoint string, events ...Event) error {
	for _, e := range events {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(e.Body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("Stripe-Signature", s.Sign(e, time.Time{}))
		req.Header.Set("User-Agent", "Stripe/1.0 (+https://stripe.com/docs/webhooks)")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode > 299 {
			return fmt.Errorf("stripefake: the endpoint answered %d to %s (%s)", res.StatusCode, e.Type, e.ID)
		}
	}
	return nil
}

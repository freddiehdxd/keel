package authweb

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/auth"
)

var (
	// keyOnPage finds the key shown as text on the set-up screen.
	keyOnPage = regexp.MustCompile(`[A-Z2-7]{4}(?: [A-Z2-7]{4}){7}`)
	// codesOnPage finds recovery codes on the screen that shows them.
	codesOnPage = regexp.MustCompile(`<li[^>]*>([0-9a-z]{5}-[0-9a-z]{5})</li>`)
	// pathOnPage finds the QR code's path.
	pathOnPage = regexp.MustCompile(`<path d="([^"]+)" fill="#000000">`)
)

// code returns what the authenticator app shows now for a key.
func (s *site) code(key string) string {
	s.t.Helper()
	c, err := auth.TOTPCode(key, *s.clock)
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

// wrongCode returns a code the app is not showing.
func (s *site) wrongCode(key string) string {
	for _, c := range []string{"000000", "111111", "222222", "333333"} {
		near := false
		for _, d := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
			if got, _ := auth.TOTPCode(key, s.clock.Add(d)); got == c {
				near = true
			}
		}
		if !near {
			return c
		}
	}
	return "444444"
}

// tick moves the clock to the next code.
func (s *site) tick() { *s.clock = s.clock.Add(30 * time.Second) }

// recoveryCodes reads the codes off the screen that shows them.
func recoveryCodes(t *testing.T, body string) []string {
	t.Helper()
	var codes []string
	for _, m := range codesOnPage.FindAllStringSubmatch(body, -1) {
		codes = append(codes, m[1])
	}
	if len(codes) != 10 {
		t.Fatalf("%d recovery codes on the page:\n%s", len(codes), body)
	}
	return codes
}

// setUp switches two-step login on for the logged-in client and returns the
// key and the recovery codes. It leaves the clock on the next code.
func (s *site) setUp(c *http.Client) (key string, codes []string) {
	s.t.Helper()
	page := s.do(c, "GET", pathTwoFactor, nil)
	if page.status != 200 {
		s.t.Fatalf("set-up page: %d -> %q", page.status, page.location)
	}
	key = strings.ReplaceAll(keyOnPage.FindString(page.body), " ", "")
	r := s.do(c, "POST", pathTwoFactor, url.Values{"code": {s.code(key)}})
	if r.status != 200 {
		s.t.Fatalf("confirming the set-up: %d\n%s", r.status, r.body)
	}
	s.tick()
	return key, recoveryCodes(s.t, r.body)
}

// hasCookie reports whether a response sets a cookie by name, and returns
// its Set-Cookie line.
func hasCookie(r response, name string) (string, bool) {
	for _, c := range r.header.Values("Set-Cookie") {
		if strings.HasPrefix(c, name+"=") {
			return c, true
		}
	}
	return "", false
}

func TestTwoStepLoginJourney(t *testing.T) {
	s := newSite(t, siteOptions{twoFactor: true})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	phone := s.newClient()
	s.logIn(phone, "p@example.com", password)

	// The account page offers it.
	account := s.get(pathAccount)
	if !strings.Contains(account.body, "Two-step login") || !strings.Contains(account.body, `href="/account/two-factor"`) {
		t.Fatalf("the account page does not offer two-step login:\n%s", account.body)
	}

	// The set-up screen: a QR code, and the key as text.
	page := s.get(pathTwoFactor)
	if page.status != 200 {
		t.Fatalf("set-up page: %d", page.status)
	}
	checkNoInline(t, pathTwoFactor, page.body)
	if !strings.Contains(page.body, `<meta name="robots" content="noindex">`) || page.header.Get("Cache-Control") != "no-store" {
		t.Error("the set-up page may be indexed or cached")
	}
	key := strings.ReplaceAll(keyOnPage.FindString(page.body), " ", "")
	if len(key) != 32 {
		t.Fatalf("no key on the set-up page:\n%s", page.body)
	}
	// The QR code on the page is the one for this account's otpauth link.
	want, err := auth.QRCode(auth.TwoFactorSetup{Secret: key, Account: "p@example.com"}.URL("Test Site"))
	if err != nil {
		t.Fatal(err)
	}
	drawn := pathOnPage.FindStringSubmatch(page.body)
	if drawn == nil || drawn[1] != want.Path || !strings.Contains(page.body, `viewBox="0 0 `+itoa(want.Size)+" "+itoa(want.Size)+`"`) {
		t.Fatalf("the QR code on the page is not the one for the account's link")
	}
	if !strings.Contains(page.body, `<rect width="100%" height="100%" fill="#ffffff">`) {
		t.Fatal("the QR code has no white background")
	}
	// Reloading shows the same key.
	if again := s.get(pathTwoFactor); !strings.Contains(again.body, keyOnPage.FindString(page.body)) {
		t.Fatal("reloading the set-up page changed the key")
	}

	// A wrong code: the same screen again, with what to do.
	r := s.post(pathTwoFactor, url.Values{"code": {s.wrongCode(key)}})
	if r.status != 422 || !strings.Contains(r.body, "That code is not right") || !strings.Contains(r.body, keyOnPage.FindString(page.body)) {
		t.Fatalf("a wrong code at set-up: %d\n%s", r.status, r.body)
	}
	// The right one: the recovery codes, once.
	r = s.post(pathTwoFactor, url.Values{"code": {s.code(key)}})
	if r.status != 200 || !strings.Contains(r.body, "Save these codes now") || !strings.Contains(r.body, "never again") {
		t.Fatalf("confirming the set-up: %d\n%s", r.status, r.body)
	}
	checkNoInline(t, "recovery codes", r.body)
	if r.header.Get("Cache-Control") != "no-store" {
		t.Error("the recovery codes may be cached")
	}
	codes := recoveryCodes(t, r.body)
	if _, ok := hasCookie(r, "keel_session"); !ok {
		t.Fatal("switching two-step login on did not replace the session cookie")
	}
	if got := s.mail.last(t, "p@example.com"); !strings.Contains(got.Subject, "Two-step login is now on") {
		t.Fatalf("last email: %q", got.Subject)
	}
	// The other browser was logged out; this one carries on.
	if r := s.do(phone, "GET", pathAccount, nil); r.status != 303 || !strings.HasPrefix(r.location, "/login") {
		t.Fatalf("the other browser after two-step login was switched on: %d", r.status)
	}
	account = s.get(pathAccount)
	if account.status != 200 || !strings.Contains(account.body, "Two-step login is on") || !strings.Contains(account.body, "Recovery codes left: 10.") {
		t.Fatalf("the account page after set-up: %d\n%s", account.status, account.body)
	}
	checkNoInline(t, pathAccount, account.body)
	// The codes are not shown again anywhere.
	for _, p := range []string{pathAccount, pathTwoFactor} {
		if strings.Contains(s.get(p).body, codes[0]) {
			t.Fatalf("%s shows a recovery code again", p)
		}
	}
	// The set-up screen is closed now.
	if r := s.get(pathTwoFactor); r.status != 303 || r.location != pathAccount {
		t.Fatalf("the set-up page when already on: %d -> %q", r.status, r.location)
	}
	s.tick()

	// Logging in now takes two steps.
	s.post(pathLogout, url.Values{})
	r = s.do(s.client, "POST", pathLogin, url.Values{"email": {"p@example.com"}, "password": {password}, "next": {"/members"}})
	if r.status != 303 || r.location != "/login/code?next=%2Fmembers" {
		t.Fatalf("the password step: %d -> %q", r.status, r.location)
	}
	if _, ok := hasCookie(r, "keel_session"); ok {
		t.Fatal("a session cookie was set before the code was entered")
	}
	pending, ok := hasCookie(r, "keel_login")
	if !ok || !strings.Contains(pending, "HttpOnly") || !strings.Contains(pending, "Max-Age=300") || !strings.Contains(pending, "SameSite=Lax") || !strings.Contains(pending, "Path=/") || strings.Contains(pending, "Domain=") {
		t.Fatalf("the pending-login cookie: %q", pending)
	}
	// Nothing is open yet.
	if r := s.get("/members"); r.status != 303 || !strings.HasPrefix(r.location, "/login") {
		t.Fatalf("the members page between the two steps: %d", r.status)
	}
	form := s.get("/login/code?next=%2Fmembers")
	if form.status != 200 || !strings.Contains(form.body, "Enter your code") || !strings.Contains(form.body, `autocomplete="one-time-code"`) || !strings.Contains(form.body, `name="next" value="/members"`) {
		t.Fatalf("the code screen: %d\n%s", form.status, form.body)
	}
	checkNoInline(t, pathLoginCode, form.body)
	if !strings.Contains(form.body, `<meta name="robots" content="noindex">`) {
		t.Error("the code screen may be indexed")
	}
	r = s.post(pathLoginCode, url.Values{"code": {s.wrongCode(key)}, "next": {"/members"}})
	if r.status != 401 || !strings.Contains(r.body, "That code is not right") {
		t.Fatalf("a wrong code: %d\n%s", r.status, r.body)
	}
	if _, ok := hasCookie(r, "keel_session"); ok {
		t.Fatal("a wrong code set a session cookie")
	}
	r = s.post(pathLoginCode, url.Values{"code": {s.code(key)}, "next": {"/members"}})
	if r.status != 303 || r.location != "/members" {
		t.Fatalf("the right code: %d -> %q\n%s", r.status, r.location, r.body)
	}
	if _, ok := hasCookie(r, "keel_session"); !ok {
		t.Fatal("no session cookie after the code")
	}
	if c, ok := hasCookie(r, "keel_login"); !ok || !strings.Contains(c, "Max-Age=0") {
		t.Fatalf("the pending-login cookie was not cleared: %q", c)
	}
	if r := s.get("/members"); r.status != 200 || !strings.Contains(r.body, "members area for p@example.com") {
		t.Fatalf("the members page after both steps: %d", r.status)
	}
	// The code screen is not for someone already logged in.
	if r := s.get(pathLoginCode); r.status != 303 || r.location != pathAccount {
		t.Fatalf("the code screen when logged in: %d -> %q", r.status, r.location)
	}

	// A recovery code in place of the phone, and a return address that
	// points off the site is ignored.
	s.tick()
	s.post(pathLogout, url.Values{})
	s.logIn(s.client, "p@example.com", password)
	form = s.get("/login/code?recovery=1")
	if form.status != 200 || !strings.Contains(form.body, "Recovery code") || !strings.Contains(form.body, `name="recovery" value="1"`) {
		t.Fatalf("the recovery screen: %d\n%s", form.status, form.body)
	}
	if r := s.post(pathLoginCode, url.Values{"code": {"zzzzz-zzzzz"}, "recovery": {"1"}}); r.status != 401 || !strings.Contains(r.body, "That recovery code is not right") || !strings.Contains(r.body, `name="recovery" value="1"`) {
		t.Fatalf("a wrong recovery code: %d\n%s", r.status, r.body)
	}
	r = s.post(pathLoginCode, url.Values{"code": {strings.ToUpper(codes[0])}, "recovery": {"1"}, "next": {"https://evil.example/"}})
	if r.status != 303 || r.location != pathAccount {
		t.Fatalf("a recovery code: %d -> %q", r.status, r.location)
	}
	if got := s.mail.last(t, "p@example.com"); !strings.Contains(got.Subject, "A recovery code was used") || !strings.Contains(got.Text, "left: 9") {
		t.Fatalf("last email: %q\n%s", got.Subject, got.Text)
	}
	if !strings.Contains(s.get(pathAccount).body, "Recovery codes left: 9.") {
		t.Fatal("the account page does not show nine codes left")
	}

	// New recovery codes: shown once, and the old ones stop working.
	r = s.post(pathRecoveryCodes, url.Values{})
	if r.status != 200 || !strings.Contains(r.body, "Save these codes now") || strings.Contains(r.body, "Two-step login is on. Other devices") {
		t.Fatalf("new recovery codes: %d\n%s", r.status, r.body)
	}
	fresh := recoveryCodes(t, r.body)
	if fresh[0] == codes[1] {
		t.Fatal("the new codes are the old ones")
	}
	if got := s.mail.last(t, "p@example.com"); !strings.Contains(got.Subject, "New recovery codes") {
		t.Fatalf("last email: %q", got.Subject)
	}
	other := s.newClient()
	s.logIn(other, "p@example.com", password)
	if r := s.do(other, "POST", pathLoginCode, url.Values{"code": {codes[1]}, "recovery": {"1"}}); r.status != 401 {
		t.Fatalf("an old recovery code after new ones were made: %d", r.status)
	}
	if r := s.do(other, "POST", pathLoginCode, url.Values{"code": {fresh[0]}, "recovery": {"1"}}); r.status != 303 {
		t.Fatalf("a new recovery code: %d", r.status)
	}

	// Switching it off: one step again, and the other browser is logged out.
	r = s.post(pathTwoFactorOff, url.Values{})
	if r.status != 303 || r.location != pathAccount {
		t.Fatalf("switching off: %d -> %q", r.status, r.location)
	}
	account = s.get(pathAccount)
	if !strings.Contains(account.body, "Two-step login is off.") || !strings.Contains(account.body, `href="/account/two-factor"`) {
		t.Fatalf("the account page after switching off:\n%s", account.body)
	}
	if got := s.mail.last(t, "p@example.com"); !strings.Contains(got.Subject, "Two-step login was switched off") {
		t.Fatalf("last email: %q", got.Subject)
	}
	if r := s.do(other, "GET", pathAccount, nil); r.status != 303 {
		t.Fatalf("the other browser after switching off: %d", r.status)
	}
	if r := s.logIn(s.newClient(), "p@example.com", password); r.status != 303 || r.location != pathAccount {
		t.Fatalf("login after switching off: %d -> %q", r.status, r.location)
	}
}

// Before the password is right, an account with two-step login must look
// exactly like one without, and like no account at all.
func TestAWrongPasswordLooksTheSameWithAndWithoutTwoStepLogin(t *testing.T) {
	s := newSite(t, siteOptions{twoFactor: true})
	s.register("with@example.com")
	s.register("without@example.com")
	c := s.newClient()
	s.logIn(c, "with@example.com", password)
	s.setUp(c)

	with := s.logIn(s.newClient(), "with@example.com", "the wrong password")
	without := s.logIn(s.newClient(), "without@example.com", "the wrong password")
	nobody := s.logIn(s.newClient(), "nobody@example.com", "the wrong password")
	if with.status != 401 || blank(with, "with@example.com") != blank(without, "without@example.com") || blank(with, "with@example.com") != blank(nobody, "nobody@example.com") {
		t.Fatalf("a failed login differs (status %d, %d, %d)", with.status, without.status, nobody.status)
	}
	if _, ok := hasCookie(with, "keel_login"); ok {
		t.Fatal("a wrong password set the pending-login cookie")
	}
	// The code screen gives nothing away either: without a pending login it
	// just sends the visitor to log in.
	for _, method := range []string{"GET", "POST"} {
		var form url.Values
		if method == "POST" {
			form = url.Values{"code": {"123456"}}
		}
		r := s.do(s.newClient(), method, pathLoginCode, form)
		if r.status != 303 || r.location != pathLogin {
			t.Fatalf("%s the code screen without a pending login: %d -> %q", method, r.status, r.location)
		}
	}
}

func TestTheSecondStepExpiresAndLocks(t *testing.T) {
	s := newSite(t, siteOptions{twoFactor: true})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	key, _ := s.setUp(s.client)

	// Five minutes without a code: back to the start, with the reason.
	slow := s.newClient()
	s.logIn(slow, "p@example.com", password)
	*s.clock = s.clock.Add(5 * time.Minute)
	r := s.do(slow, "POST", pathLoginCode, url.Values{"code": {s.code(key)}})
	if r.status != 303 || r.location != pathLogin {
		t.Fatalf("a code after five minutes: %d -> %q", r.status, r.location)
	}
	if c, ok := hasCookie(r, "keel_login"); !ok || !strings.Contains(c, "Max-Age=0") {
		t.Fatal("the stale pending-login cookie was not cleared")
	}
	if page := s.do(slow, "GET", pathLogin, nil); !strings.Contains(page.body, "more than five minutes") {
		t.Fatalf("the login page does not say why:\n%s", page.body)
	}
	s.logIn(slow, "p@example.com", password)
	*s.clock = s.clock.Add(5 * time.Minute)
	if r := s.do(slow, "GET", pathLoginCode, nil); r.status != 303 || r.location != pathLogin {
		t.Fatalf("the code screen after five minutes: %d -> %q", r.status, r.location)
	}

	// Five wrong codes: a wait, even for the right one.
	guesser := s.newClient()
	s.logIn(guesser, "p@example.com", password)
	for i := 0; i < 5; i++ {
		if r := s.do(guesser, "POST", pathLoginCode, url.Values{"code": {s.wrongCode(key)}}); r.status != 401 {
			t.Fatalf("wrong code %d: %d", i+1, r.status)
		}
	}
	r = s.do(guesser, "POST", pathLoginCode, url.Values{"code": {s.code(key)}})
	if r.status != 429 || !strings.Contains(r.body, "Too many attempts. Please wait") || r.header.Get("Retry-After") == "" {
		t.Fatalf("after five wrong codes: %d\n%s", r.status, r.body)
	}
	if _, ok := hasCookie(r, "keel_session"); ok {
		t.Fatal("a session cookie was set during the wait")
	}
}

func TestTwoStepChangesAskToConfirmAfterTenMinutes(t *testing.T) {
	s := newSite(t, siteOptions{twoFactor: true})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	*s.clock = s.clock.Add(11 * time.Minute)

	r := s.get(pathTwoFactor)
	if r.status != 303 || r.location != "/account/confirm?next=%2Faccount%2Ftwo-factor" {
		t.Fatalf("the set-up page with an old login: %d -> %q", r.status, r.location)
	}
	if r := s.post(pathTwoFactor, url.Values{"code": {"123456"}}); r.status != 303 || r.location != "/account/confirm?next=%2Faccount%2Ftwo-factor" {
		t.Fatalf("confirming a set-up with an old login: %d -> %q", r.status, r.location)
	}
	// Confirming brings the visitor back to the set-up.
	r = s.post(pathConfirm, url.Values{"password": {password}, "next": {pathTwoFactor}})
	if r.status != 303 || r.location != pathTwoFactor {
		t.Fatalf("confirm: %d -> %q", r.status, r.location)
	}
	key, _ := s.setUp(s.client)

	*s.clock = s.clock.Add(11 * time.Minute)
	for _, path := range []string{pathTwoFactorOff, pathRecoveryCodes} {
		if r := s.post(path, url.Values{}); r.status != 303 || r.location != "/account/confirm?next=%2Faccount" {
			t.Fatalf("%s with an old login: %d -> %q", path, r.status, r.location)
		}
	}
	// Nothing changed: logging in still asks for the code.
	c := s.newClient()
	if r := s.logIn(c, "p@example.com", password); r.location != pathLoginCode {
		t.Fatalf("login: %d -> %q", r.status, r.location)
	}
	if r := s.do(c, "POST", pathLoginCode, url.Values{"code": {s.code(key)}}); r.status != 303 {
		t.Fatalf("the code: %d", r.status)
	}
	// A set-up that was never started cannot be confirmed: start one.
	s.register("q@example.com")
	q := s.newClient()
	s.logIn(q, "q@example.com", password)
	if r := s.do(q, "POST", pathTwoFactor, url.Values{"code": {"123456"}}); r.status != 303 || r.location != pathTwoFactor {
		t.Fatalf("confirming without a set-up: %d -> %q", r.status, r.location)
	}
	// Logged out, the two-step pages send the visitor to log in.
	for _, path := range []string{pathTwoFactorOff, pathRecoveryCodes, pathTwoFactor} {
		if r := s.do(s.newClient(), "POST", path, url.Values{}); r.status != 303 || !strings.HasPrefix(r.location, "/login") {
			t.Fatalf("%s logged out: %d -> %q", path, r.status, r.location)
		}
	}
}

func TestWithoutTheKeyTwoStepLoginIsNotOffered(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	if body := s.get(pathAccount).body; strings.Contains(body, "Two-step login") || strings.Contains(body, pathTwoFactor) {
		t.Fatal("the account page offers two-step login on a site without the key")
	}
	r := s.get(pathTwoFactor)
	if r.status != 404 || !strings.Contains(r.body, "Two-step login is not available") {
		t.Fatalf("the set-up page without the key: %d\n%s", r.status, r.body)
	}
	if r := s.post(pathTwoFactor, url.Values{"code": {"123456"}}); r.status != 404 {
		t.Fatalf("confirming without the key: %d", r.status)
	}
	for _, path := range []string{pathTwoFactorOff, pathRecoveryCodes} {
		if r := s.post(path, url.Values{}); r.status != 303 || r.location != pathAccount {
			t.Fatalf("%s without two-step login: %d -> %q", path, r.status, r.location)
		}
	}
}

func TestThePendingLoginCookieIsLockedDown(t *testing.T) {
	s := newSite(t, siteOptions{twoFactor: true, secure: true})
	ctx := context.Background()
	// Set two-step login up through the logic: the secure cookies of this
	// site do not travel over the test server's plain HTTP.
	u, err := s.auth.CreateVerifiedUser(ctx, "p@example.com", password, auth.RoleUser)
	if err != nil || u == nil {
		t.Fatal(err)
	}
	res, err := s.auth.Login(ctx, "p@example.com", password, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	setup, err := s.auth.SetUpTwoFactor(ctx, res.SessionToken, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.auth.ConfirmTwoFactor(ctx, res.SessionToken, s.code(setup.Secret), auth.Meta{}); err != nil {
		t.Fatal(err)
	}
	r := s.logIn(s.newClient(), "p@example.com", password)
	if r.status != 303 || r.location != pathLoginCode {
		t.Fatalf("login: %d -> %q", r.status, r.location)
	}
	cookies := r.header.Values("Set-Cookie")
	if len(cookies) != 1 || !strings.HasPrefix(cookies[0], "__Host-keel_login=") {
		t.Fatalf("cookies after the password step = %v", cookies)
	}
	for _, flag := range []string{"Secure", "HttpOnly", "SameSite=Lax", "Path=/", "Max-Age=300"} {
		if !strings.Contains(cookies[0], flag) {
			t.Errorf("the pending-login cookie lacks %s: %s", flag, cookies[0])
		}
	}
	if strings.Contains(cookies[0], "Domain=") {
		t.Errorf("the pending-login cookie has a Domain: %s", cookies[0])
	}
}

// An admin acting as an account is turned away from everything that changes
// how the account logs in, with a message, and the account's own session
// list says who the visitor is.
func TestAnActingAdminIsTurnedAway(t *testing.T) {
	s := newSite(t, siteOptions{})
	ctx := context.Background()
	s.register("member@example.com")
	if _, err := s.auth.CreateVerifiedUser(ctx, "admin@example.com", password, auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	admin, err := s.auth.Login(ctx, "admin@example.com", password, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	member, err := s.auth.UserByEmail(ctx, "member@example.com")
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.auth.StartActing(ctx, admin.SessionToken, member.ID, "ticket 12", auth.Meta{IP: "192.0.2.10", UserAgent: "AdminBrowser"})
	if err != nil {
		t.Fatal(err)
	}
	support := s.newClient()
	base, _ := url.Parse(s.srv.URL)
	support.Jar.SetCookies(base, []*http.Cookie{{Name: "keel_session", Value: token, Path: "/"}})

	if r := s.do(support, "GET", pathAccount, nil); r.status != 200 || !strings.Contains(r.body, "You log in as member@example.com.") || !strings.Contains(r.body, "Support staff") {
		t.Fatalf("the account page while acting: %d\n%s", r.status, r.body)
	}
	for path, form := range map[string]url.Values{
		pathAccountPassword: {"password": {"a brand new password"}},
		pathAccountEmail:    {"email": {"other@example.com"}},
		pathAccountDelete:   {"confirm": {"DELETE"}},
		pathConfirm:         {"password": {password}},
		pathTwoFactorOff:    {},
		pathRecoveryCodes:   {},
	} {
		r := s.do(support, "POST", path, form)
		if r.status != 303 || r.location != pathAccount {
			t.Fatalf("%s while acting: %d -> %q", path, r.status, r.location)
		}
		if page := s.do(support, "GET", pathAccount, nil); !strings.Contains(page.body, "That cannot be done while acting as this account.") {
			t.Fatalf("%s while acting: no message", path)
		}
	}
	// The member can still log in with the old password and sees the visit.
	own := s.newClient()
	if r := s.logIn(own, "member@example.com", password); r.status != 303 || r.location != pathAccount {
		t.Fatalf("the member's login: %d -> %q", r.status, r.location)
	}
	if page := s.do(own, "GET", pathAccount, nil); !strings.Contains(page.body, "Support staff") {
		t.Fatal("the member's session list does not mark the support session")
	}
	if s.mail.count() != 1 {
		t.Fatalf("%d emails were sent; only the sign-up one was expected", s.mail.count())
	}
}

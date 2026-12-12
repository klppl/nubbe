package webadmin_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/webadmin"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func intPtr(i int) *int       { return &i }

var csrfInputRe = regexp.MustCompile(`name="csrf_token"\s+value="([^"]+)"`)

func extractCSRF(t *testing.T, body string) string {
	t.Helper()
	m := csrfInputRe.FindStringSubmatch(body)
	if len(m) < 2 {
		t.Fatalf("csrf_token hidden input not found in body:\n%s", body)
	}
	return m[1]
}

func assertSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	checks := map[string]string{
		"Content-Security-Policy": "default-src 'self'",
		"X-Frame-Options":         "DENY",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "same-origin",
	}
	for k, want := range checks {
		if got := h.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
}

type testEnv struct {
	svc *memory.Service
	h   http.Handler
}

func newTestEnv(t *testing.T, opts webadmin.Options) *testEnv {
	t.Helper()
	svc := memory.New(memory.Options{
		Hostname:   "irc.example.test",
		Version:    "1.2.3-test",
		BcryptCost: bcrypt.MinCost,
	})
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "admin", adminapi.UserParams{
		Password: strPtr("adminpass"),
		Admin:    boolPtr(true),
		Nick:     strPtr("adm"),
		Realname: strPtr("Admin User"),
	}); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{
		Password:    strPtr("alicepass"),
		Admin:       boolPtr(false),
		Nick:        strPtr("ali"),
		Realname:    strPtr("Alice User"),
		MaxNetworks: intPtr(5),
	}); err != nil {
		t.Fatalf("seed alice: %v", err)
	}
	net, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name: strPtr("Libera"),
		Addr: strPtr("ircs://irc.libera.chat:6697"),
		Nick: strPtr("ali"),
	})
	if err != nil {
		t.Fatalf("seed alice network: %v", err)
	}
	_ = svc.SetNetworkState("alice", net.ID, adminapi.Connected, "", 3, time.Now().UTC().Add(-10*time.Minute))
	_ = svc.SetDownstreamCount("alice", 1)

	svc.AppendLog(adminapi.LogRecord{Level: slog.LevelInfo, Message: "server started"})
	svc.AppendLog(adminapi.LogRecord{Level: slog.LevelWarn, Message: "upstream timeout", Attrs: map[string]string{"user": "alice"}})
	svc.AppendLog(adminapi.LogRecord{Level: slog.LevelError, Message: "tls handshake failed"})

	h, err := webadmin.New(svc, opts)
	if err != nil {
		t.Fatalf("webadmin.New: %v", err)
	}
	return &testEnv{svc: svc, h: h}
}

func (e *testEnv) do(req *http.Request) *httptest.ResponseRecorder {
	if req.RemoteAddr == "" {
		req.RemoteAddr = "127.0.0.1:12345"
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) login(t *testing.T, basePath, username, password string) (sessionCookie *http.Cookie, csrfToken string) {
	t.Helper()
	prefix := strings.TrimRight(basePath, "/")

	// GET /login to obtain login CSRF cookie and token.
	getReq := httptest.NewRequest(http.MethodGet, prefix+"/login", nil)
	getRec := e.do(getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET %s/login status = %d, want 200", prefix, getRec.Code)
	}
	loginCSRF := extractCSRF(t, getRec.Body.String())
	var loginCookie *http.Cookie
	for _, c := range getRec.Result().Cookies() {
		if c.Name == "nubbe_login_csrf" {
			loginCookie = c
		}
	}
	if loginCookie == nil {
		t.Fatalf("missing nubbe_login_csrf cookie")
	}

	form := url.Values{
		"username":   {username},
		"password":   {password},
		"csrf_token": {loginCSRF},
	}
	postReq := httptest.NewRequest(http.MethodPost, prefix+"/login", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(loginCookie)
	postRec := e.do(postReq)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s/login (%s) status = %d, want 303; body:\n%s", prefix, username, postRec.Code, postRec.Body.String())
	}

	for _, c := range postRec.Result().Cookies() {
		if c.Name == "nubbe_session" && c.Value != "" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatalf("missing nubbe_session cookie after login")
	}

	// Fetch dashboard to extract per-session CSRF token.
	dashReq := httptest.NewRequest(http.MethodGet, prefix+"/", nil)
	dashReq.AddCookie(sessionCookie)
	dashRec := e.do(dashReq)
	if dashRec.Code != http.StatusOK {
		t.Fatalf("GET %s/ status = %d, want 200", prefix, dashRec.Code)
	}
	csrfToken = extractCSRF(t, dashRec.Body.String())
	return sessionCookie, csrfToken
}

func TestLoginSuccessFailureAndSessionRotation(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})

	// GET /login renders title, htmx-config, and security headers.
	rec := env.do(httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d, want 200", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())
	body := rec.Body.String()
	if !strings.Contains(body, "Nubbe admin") {
		t.Errorf("login page missing title 'Nubbe admin'")
	}
	if !strings.Contains(body, `"includeIndicatorStyles":false`) {
		t.Errorf("login page missing htmx-config includeIndicatorStyles:false")
	}
	if strings.Contains(body, "<script>") {
		t.Errorf("login page must not contain inline <script> tags")
	}

	loginCSRF := extractCSRF(t, body)
	loginCookie := rec.Result().Cookies()[0]

	// Wrong password -> 401.
	badForm := url.Values{"username": {"admin"}, "password": {"wrong"}, "csrf_token": {loginCSRF}}
	badReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(badForm.Encode()))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badReq.AddCookie(loginCookie)
	badRec := env.do(badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad password status = %d, want 401", badRec.Code)
	}
	assertSecurityHeaders(t, badRec.Header())

	// Valid login -> session created.
	sess1, _ := env.login(t, "/", "admin", "adminpass")

	// Logging in again while presenting sess1 must rotate the session ID and invalidate sess1.
	form2 := url.Values{"username": {"admin"}, "password": {"adminpass"}, "csrf_token": {loginCSRF}}
	req2 := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form2.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.AddCookie(loginCookie)
	req2.AddCookie(sess1)
	rec2 := env.do(req2)
	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("re-login status = %d, want 303", rec2.Code)
	}
	var sess2 *http.Cookie
	for _, c := range rec2.Result().Cookies() {
		if c.Name == "nubbe_session" {
			sess2 = c
		}
	}
	if sess2 == nil || sess2.Value == sess1.Value {
		t.Fatalf("expected rotated session ID on login; old=%q new=%v", sess1.Value, sess2)
	}

	// Old session must no longer be accepted.
	oldCheck := httptest.NewRequest(http.MethodGet, "/", nil)
	oldCheck.AddCookie(sess1)
	oldRec := env.do(oldCheck)
	if oldRec.Code != http.StatusSeeOther {
		t.Fatalf("old rotated session should redirect to login, got %d", oldRec.Code)
	}
}

func TestLoginRateLimitPerIPAndUsername(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})

	getRec := env.do(httptest.NewRequest(http.MethodGet, "/login", nil))
	loginCSRF := extractCSRF(t, getRec.Body.String())
	loginCookie := getRec.Result().Cookies()[0]

	// 10 failed attempts from same IP across distinct usernames -> 401 each; 11th -> 429 (IP limit).
	for i := 1; i <= 11; i++ {
		form := url.Values{
			"username":   {fmt.Sprintf("user-%d", i)},
			"password":   {"wrong"},
			"csrf_token": {loginCSRF},
		}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = "198.51.100.10:50000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(loginCookie)
		rec := env.do(req)
		want := http.StatusUnauthorized
		if i == 11 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("IP attempt %d: status = %d, want %d", i, rec.Code, want)
		}
	}

	// 10 failed attempts against same username from different IPs -> 401 each; 11th -> 429 (username limit).
	for i := 1; i <= 11; i++ {
		form := url.Values{
			"username":   {"alice"},
			"password":   {"wrong"},
			"csrf_token": {loginCSRF},
		}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = fmt.Sprintf("203.0.113.%d:40000", i)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(loginCookie)
		rec := env.do(req)
		want := http.StatusUnauthorized
		if i == 11 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("username attempt %d: status = %d, want %d", i, rec.Code, want)
		}
	}
}

func TestCSRFRejectionAndHeaderAcceptance(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})

	// POST /login without CSRF token -> 403.
	loginReq := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=admin&password=adminpass"))
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := env.do(loginReq); rec.Code != http.StatusForbidden {
		t.Fatalf("POST /login without CSRF = %d, want 403", rec.Code)
	}

	sess, csrf := env.login(t, "/", "admin", "adminpass")

	// Authenticated POST without CSRF -> 403.
	noCSRF := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader("username=bob&password=pw"))
	noCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	noCSRF.AddCookie(sess)
	rec := env.do(noCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /users without CSRF = %d, want 403", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())

	// Authenticated POST with wrong CSRF -> 403.
	badCSRF := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader("username=bob&password=pw&csrf_token=wrong"))
	badCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badCSRF.AddCookie(sess)
	if rec := env.do(badCSRF); rec.Code != http.StatusForbidden {
		t.Fatalf("POST /users with wrong CSRF = %d, want 403", rec.Code)
	}

	// Authenticated POST with valid X-CSRF-Token header (htmx path) -> 303.
	hdrCSRF := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader("username=charlie&password=pw&enabled=on"))
	hdrCSRF.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hdrCSRF.Header.Set("X-CSRF-Token", csrf)
	hdrCSRF.AddCookie(sess)
	if rec := env.do(hdrCSRF); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /users with X-CSRF-Token = %d, want 303", rec.Code)
	}
}

func TestOriginMismatchRejection(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	sess, csrf := env.login(t, "/", "admin", "adminpass")

	// Mismatched Origin -> 403.
	form := url.Values{"csrf_token": {csrf}}
	req := httptest.NewRequest(http.MethodPost, "http://admin.example.test:8099/logout", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(sess)
	rec := env.do(req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("mismatched Origin status = %d, want 403", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())

	// Origin: null -> 403.
	nullReq := httptest.NewRequest(http.MethodPost, "http://admin.example.test:8099/logout", strings.NewReader(form.Encode()))
	nullReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	nullReq.Header.Set("Origin", "null")
	nullReq.AddCookie(sess)
	if rec := env.do(nullReq); rec.Code != http.StatusForbidden {
		t.Fatalf("Origin: null status = %d, want 403", rec.Code)
	}

	// Matching Origin -> allowed (303 logout).
	okReq := httptest.NewRequest(http.MethodPost, "http://admin.example.test:8099/logout", strings.NewReader(form.Encode()))
	okReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okReq.Header.Set("Origin", "http://admin.example.test:8099")
	okReq.AddCookie(sess)
	if rec := env.do(okReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("matching Origin status = %d, want 303", rec.Code)
	}
}

func TestNonAdminAuthorization(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	sess, csrf := env.login(t, "/", "alice", "alicepass")

	// Admin-only routes and other users' routes must return 403.
	forbiddenGets := []string{
		"/users",
		"/users/new",
		"/users/admin/edit",
		"/users/admin/networks",
		"/users/admin/networks/new",
		"/logs",
		"/fragments/logs",
	}
	for _, p := range forbiddenGets {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.AddCookie(sess)
		rec := env.do(req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("non-admin GET %s = %d, want 403", p, rec.Code)
		}
	}

	forbiddenPosts := []string{
		"/users",
		"/users/admin/edit",
		"/users/admin/delete",
		"/users/alice/delete",
		"/users/admin/networks",
	}
	for _, p := range forbiddenPosts {
		form := url.Values{"csrf_token": {csrf}, "username": {"x"}, "password": {"pw"}, "addr": {"ircs://x:6697"}}
		req := httptest.NewRequest(http.MethodPost, p, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sess)
		rec := env.do(req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("non-admin POST %s = %d, want 403", p, rec.Code)
		}
	}

	// Dashboard and status fragment must NOT leak other users (admin).
	dashReq := httptest.NewRequest(http.MethodGet, "/fragments/status", nil)
	dashReq.AddCookie(sess)
	dashRec := env.do(dashReq)
	if dashRec.Code != http.StatusOK {
		t.Fatalf("non-admin GET /fragments/status = %d, want 200", dashRec.Code)
	}
	if strings.Contains(dashRec.Body.String(), "admin") {
		t.Errorf("non-admin status fragment leaked admin user:\n%s", dashRec.Body.String())
	}

	// Non-admin self-edit page must not expose privileged fields, and forged privileged fields must be ignored.
	editGet := httptest.NewRequest(http.MethodGet, "/users/alice/edit", nil)
	editGet.AddCookie(sess)
	editRec := env.do(editGet)
	if editRec.Code != http.StatusOK {
		t.Fatalf("non-admin GET own edit = %d, want 200", editRec.Code)
	}
	if strings.Contains(editRec.Body.String(), `name="admin"`) || strings.Contains(editRec.Body.String(), `name="max_networks"`) {
		t.Errorf("non-admin edit form exposed privileged inputs")
	}

	editForm := url.Values{
		"csrf_token":   {csrf},
		"nick":         {"alice_new"},
		"realname":     {"Alice Updated"},
		"admin":        {"on"},
		"enabled":      {""},
		"max_networks": {"999"},
	}
	editPost := httptest.NewRequest(http.MethodPost, "/users/alice/edit", strings.NewReader(editForm.Encode()))
	editPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	editPost.AddCookie(sess)
	if rec := env.do(editPost); rec.Code != http.StatusSeeOther {
		t.Fatalf("non-admin POST own edit = %d, want 303", rec.Code)
	}

	us, err := env.svc.GetUser(context.Background(), "alice")
	if err != nil {
		t.Fatalf("GetUser(alice): %v", err)
	}
	if us.Nick != "alice_new" || us.Realname != "Alice Updated" {
		t.Errorf("non-admin self-edit did not update nick/realname: %+v", us.User)
	}
	if us.Admin || !us.Enabled || us.MaxNetworks != 5 {
		t.Errorf("non-admin self-edit altered privileged fields: %+v", us.User)
	}

	// Non-admin CAN create and delete own network.
	netForm := url.Values{
		"csrf_token": {csrf},
		"name":       {"OFTC"},
		"addr":       {"ircs://irc.oftc.net:6697"},
		"enabled":    {"on"},
	}
	netReq := httptest.NewRequest(http.MethodPost, "/users/alice/networks", strings.NewReader(netForm.Encode()))
	netReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	netReq.AddCookie(sess)
	if rec := env.do(netReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("non-admin create own network = %d, want 303", rec.Code)
	}
}

func TestAdminCRUDRoundTripAndLogs(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	sess, csrf := env.login(t, "/", "admin", "adminpass")

	// Dashboard has htmx polling and hx-headers.
	dashReq := httptest.NewRequest(http.MethodGet, "/", nil)
	dashReq.AddCookie(sess)
	dashRec := env.do(dashReq)
	if dashRec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", dashRec.Code)
	}
	dashBody := dashRec.Body.String()
	if !strings.Contains(dashBody, `hx-trigger="every 30s"`) || !strings.Contains(dashBody, `hx-headers="`) {
		t.Errorf("dashboard missing htmx polling or hx-headers")
	}

	// Create user with XSS payload in realname to also verify HTML escaping.
	createUserForm := url.Values{
		"csrf_token":   {csrf},
		"username":     {"bob"},
		"password":     {"bobpass1"},
		"nick":         {"bobby"},
		"realname":     {`<script>alert("xss")</script>`},
		"max_networks": {"3"},
		"enabled":      {"on"},
	}
	req := httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(createUserForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(sess)
	if rec := env.do(req); rec.Code != http.StatusSeeOther {
		t.Fatalf("create user = %d, want 303", rec.Code)
	}

	// Users list displays bob with escaped realname.
	listReq := httptest.NewRequest(http.MethodGet, "/users", nil)
	listReq.AddCookie(sess)
	listRec := env.do(listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /users = %d, want 200", listRec.Code)
	}
	if strings.Contains(listRec.Body.String(), `<script>alert("xss")</script>`) {
		t.Fatalf("unescaped XSS payload found in /users output")
	}
	if !strings.Contains(listRec.Body.String(), "&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;") {
		t.Errorf("expected escaped realname in /users output")
	}

	// Edit bob: promote to admin, change password, update nick.
	editUserForm := url.Values{
		"csrf_token":   {csrf},
		"nick":         {"bob2"},
		"realname":     {"Bob Two"},
		"password":     {"bobpass2"},
		"admin":        {"on"},
		"enabled":      {"on"},
		"max_networks": {"10"},
	}
	editReq := httptest.NewRequest(http.MethodPost, "/users/bob/edit", strings.NewReader(editUserForm.Encode()))
	editReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	editReq.AddCookie(sess)
	if rec := env.do(editReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("edit user = %d, want 303", rec.Code)
	}
	if _, err := env.svc.Authenticate(context.Background(), "bob", "bobpass2"); err != nil {
		t.Fatalf("bob new password auth failed: %v", err)
	}

	// Create network for bob.
	createNetForm := url.Values{
		"csrf_token":               {csrf},
		"name":                     {"EFnet"},
		"addr":                     {"ircs://irc.efnet.org:6697"},
		"nick":                     {"bob_ef"},
		"username":                 {"bobuser"},
		"realname":                 {"Bob EF"},
		"pass":                     {"supersecret"},
		"connect_commands":         {"MODE %nick% +i\nPRIVMSG NickServ :IDENTIFY bob cmdsecret\n"},
		"certfp":                   {"ABABABABABABABABABABABABABABABABABABABABABABABABABABABABABABABAB"},
		"tls_insecure_skip_verify": {"on"},
		"proxy":                    {"socks5://tor:torpass@127.0.0.1:9050"},
		"auto_away":                {"on"},
		"enabled":                  {"on"},
	}
	netReq := httptest.NewRequest(http.MethodPost, "/users/bob/networks", strings.NewReader(createNetForm.Encode()))
	netReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	netReq.AddCookie(sess)
	if rec := env.do(netReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("create network = %d, want 303", rec.Code)
	}

	nets, err := env.svc.ListNetworks(context.Background(), "bob")
	if err != nil || len(nets) != 1 {
		t.Fatalf("ListNetworks(bob): len=%d err=%v", len(nets), err)
	}
	n := nets[0]
	if n.Name != "EFnet" || !n.HasConnectCommands || !n.TLSInsecureSkipVerify || !n.AutoAway || !n.HasPass ||
		n.Proxy != "socks5://tor:xxxxx@127.0.0.1:9050" {
		t.Fatalf("unexpected created network: %+v", n)
	}

	// Edit network page must show the TLS warning and hide saved credentials.
	netEditGet := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/users/bob/networks/%d/edit", n.ID), nil)
	netEditGet.AddCookie(sess)
	netEditRec := env.do(netEditGet)
	if netEditRec.Code != http.StatusOK {
		t.Fatalf("GET network edit = %d, want 200", netEditRec.Code)
	}
	if strings.Contains(netEditRec.Body.String(), "supersecret") || strings.Contains(netEditRec.Body.String(), "cmdsecret") ||
		strings.Contains(netEditRec.Body.String(), "torpass") {
		t.Errorf("network edit page leaked a saved credential into HTML")
	}
	if !strings.Contains(netEditRec.Body.String(), "IDENTIFY &lt;redacted&gt;") {
		t.Errorf("network edit page missing redacted perform command preview")
	}
	if !strings.Contains(netEditRec.Body.String(), "Anyone in between could read and change your traffic") {
		t.Errorf("network edit page missing visible TLS insecure warning")
	}

	// Replace commands, clear the server password, and disable TLS skip verify.
	updateNetForm := url.Values{
		"csrf_token":       {csrf},
		"name":             {"EFnet-2"},
		"addr":             {"ircs://irc.efnet.org:6697"},
		"clear_pass":       {"on"},
		"connect_commands": {"JOIN #three"},
		"enabled":          {"on"},
	}
	netEditPost := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/users/bob/networks/%d/edit", n.ID), strings.NewReader(updateNetForm.Encode()))
	netEditPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	netEditPost.AddCookie(sess)
	if rec := env.do(netEditPost); rec.Code != http.StatusSeeOther {
		t.Fatalf("update network = %d, want 303", rec.Code)
	}
	updated, err := env.svc.GetNetwork(context.Background(), "bob", n.ID)
	if err != nil {
		t.Fatalf("GetNetwork: %v", err)
	}
	if updated.Name != "EFnet-2" || updated.HasPass || updated.TLSInsecureSkipVerify || !updated.HasConnectCommands {
		t.Fatalf("unexpected updated network: %+v", updated)
	}
	if updated.Proxy == "" {
		t.Errorf("a form without the proxy field cleared the proxy")
	}
	if !strings.Contains(netEditRec.Body.String(), `value="socks5://tor:xxxxx@127.0.0.1:9050"`) {
		t.Errorf("network edit page doesn't show the redacted proxy")
	}

	postEdit := func(form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		form.Set("csrf_token", csrf)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/users/bob/networks/%d/edit", n.ID), strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sess)
		return env.do(req)
	}
	bad := postEdit(url.Values{"host": {"example.org"}, "port": {"invalid"}, "connect_commands": {"PRIVMSG NickServ :submitted-secret"}})
	if bad.Code != http.StatusBadRequest || strings.Contains(bad.Body.String(), "submitted-secret") {
		t.Fatal("invalid network edit must not echo submitted connect commands")
	}
	edit := url.Values{"name": {"EFnet-2"}, "addr": {"ircs://irc.efnet.org:6697"}, "enabled": {"on"}}
	if rec := postEdit(edit); rec.Code != http.StatusSeeOther {
		t.Fatalf("blank commands update: status = %d", rec.Code)
	}
	updated, err = env.svc.GetNetwork(context.Background(), "bob", n.ID)
	if err != nil || !updated.HasConnectCommands {
		t.Fatal("blank commands update must preserve the saved commands")
	}
	edit.Set("clear_connect_commands", "on")
	if rec := postEdit(edit); rec.Code != http.StatusSeeOther {
		t.Fatalf("clear commands update: status = %d", rec.Code)
	}
	updated, err = env.svc.GetNetwork(context.Background(), "bob", n.ID)
	if err != nil || updated.HasConnectCommands {
		t.Fatal("clear commands update must remove the saved commands")
	}

	// Delete network.
	delNetForm := url.Values{"csrf_token": {csrf}}
	delNetReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/users/bob/networks/%d/delete", n.ID), strings.NewReader(delNetForm.Encode()))
	delNetReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delNetReq.AddCookie(sess)
	if rec := env.do(delNetReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete network = %d, want 303", rec.Code)
	}
	if nets, _ := env.svc.ListNetworks(context.Background(), "bob"); len(nets) != 0 {
		t.Fatalf("expected 0 networks after delete, got %d", len(nets))
	}

	// Delete user.
	delUserReq := httptest.NewRequest(http.MethodPost, "/users/bob/delete", strings.NewReader(delNetForm.Encode()))
	delUserReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	delUserReq.AddCookie(sess)
	if rec := env.do(delUserReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete user = %d, want 303", rec.Code)
	}

	// 404 on deleted user.
	notFoundReq := httptest.NewRequest(http.MethodGet, "/users/bob/edit", nil)
	notFoundReq.AddCookie(sess)
	if rec := env.do(notFoundReq); rec.Code != http.StatusNotFound {
		t.Fatalf("GET deleted user = %d, want 404", rec.Code)
	}

	// Admin logs page and fragment with level filter.
	logsReq := httptest.NewRequest(http.MethodGet, "/fragments/logs?level=WARN", nil)
	logsReq.AddCookie(sess)
	logsRec := env.do(logsReq)
	if logsRec.Code != http.StatusOK {
		t.Fatalf("GET /fragments/logs = %d, want 200", logsRec.Code)
	}
	assertSecurityHeaders(t, logsRec.Header())
	logsBody := logsRec.Body.String()
	if !strings.Contains(logsBody, "upstream timeout") || !strings.Contains(logsBody, "tls handshake failed") {
		t.Errorf("expected WARN and ERROR logs in output:\n%s", logsBody)
	}
	if strings.Contains(logsBody, "server started") {
		t.Errorf("INFO log should have been filtered out by level=WARN")
	}
}

func TestSessionCookieFlagsBasePathLogoutAndStaticHeaders(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{
		SecureCookies: true,
		BasePath:      "/admin/",
		SessionTTL:    time.Hour,
	})

	sess, csrf := env.login(t, "/admin", "admin", "adminpass")
	if !sess.HttpOnly {
		t.Errorf("expected HttpOnly cookie")
	}
	if !sess.Secure {
		t.Errorf("expected Secure cookie when SecureCookies=true")
	}
	if sess.SameSite != http.SameSiteStrictMode {
		t.Errorf("SameSite = %v, want Strict", sess.SameSite)
	}
	if sess.Path != "/admin" {
		t.Errorf("cookie Path = %q, want %q", sess.Path, "/admin")
	}

	// Static files served with security headers.
	staticReq := httptest.NewRequest(http.MethodGet, "/admin/static/style.css", nil)
	staticRec := env.do(staticReq)
	if staticRec.Code != http.StatusOK {
		t.Fatalf("GET static style.css = %d, want 200", staticRec.Code)
	}
	assertSecurityHeaders(t, staticRec.Header())

	// Path outside BasePath returns 404 with security headers.
	outRec := env.do(httptest.NewRequest(http.MethodGet, "/other", nil))
	if outRec.Code != http.StatusNotFound {
		t.Fatalf("GET /other = %d, want 404", outRec.Code)
	}
	assertSecurityHeaders(t, outRec.Header())

	// Logout destroys session and clears cookie.
	logoutForm := url.Values{"csrf_token": {csrf}}
	logoutReq := httptest.NewRequest(http.MethodPost, "/admin/logout", strings.NewReader(logoutForm.Encode()))
	logoutReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	logoutReq.AddCookie(sess)
	logoutRec := env.do(logoutReq)
	if logoutRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/logout = %d, want 303", logoutRec.Code)
	}
	if loc := logoutRec.Header().Get("Location"); loc != "/admin/login" {
		t.Errorf("logout redirect = %q, want /admin/login", loc)
	}

	// Reusing logged-out session cookie must fail and redirect to login.
	afterReq := httptest.NewRequest(http.MethodGet, "/admin/", nil)
	afterReq.AddCookie(sess)
	afterRec := env.do(afterReq)
	if afterRec.Code != http.StatusSeeOther {
		t.Fatalf("GET /admin/ after logout = %d, want 303", afterRec.Code)
	}
}

func TestSessionExpiryAndDefaultCookieFlags(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{
		SecureCookies: false,
		SessionTTL:    40 * time.Millisecond,
	})

	sess, _ := env.login(t, "/", "admin", "adminpass")
	if sess.Secure {
		t.Errorf("expected Secure=false when SecureCookies=false")
	}
	if sess.Path != "/" {
		t.Errorf("default cookie Path = %q, want %q", sess.Path, "/")
	}

	time.Sleep(60 * time.Millisecond)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(sess)
	rec := env.do(req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expired session GET / = %d, want 303 redirect to login", rec.Code)
	}

	// htmx polling request with expired session gets 401 + HX-Redirect.
	hxReq := httptest.NewRequest(http.MethodGet, "/fragments/status", nil)
	hxReq.Header.Set("HX-Request", "true")
	hxReq.AddCookie(sess)
	hxRec := env.do(hxReq)
	if hxRec.Code != http.StatusUnauthorized || hxRec.Header().Get("HX-Redirect") != "/login" {
		t.Fatalf("expired htmx fragment: code=%d HX-Redirect=%q", hxRec.Code, hxRec.Header().Get("HX-Redirect"))
	}
}

func TestNetworkFormFields(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	sess, csrf := env.login(t, "/", "alice", "alicepass")

	page := httptest.NewRequest(http.MethodGet, "/users/alice/networks/new", nil)
	page.AddCookie(sess)
	body := env.do(page).Body.String()
	for _, want := range []string{`name="host"`, `name="port"`, `value="plain"`, "Libera.Chat — irc.libera.chat", "network-form.js", "nick <strong>ali</strong>"} {
		if !strings.Contains(body, want) {
			t.Errorf("new network page missing %q", want)
		}
	}

	post := func(form url.Values) *httptest.ResponseRecorder {
		form.Set("csrf_token", csrf)
		req := httptest.NewRequest(http.MethodPost, "/users/alice/networks", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(sess)
		return env.do(req)
	}
	addrOf := func(name string) string {
		nets, err := env.svc.ListNetworks(context.Background(), "alice")
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nets {
			if n.Name == name {
				return n.Addr
			}
		}
		return ""
	}

	// Host, port and connection kind.
	if rec := post(url.Values{"name": {"Quake"}, "host": {"irc.quakenet.org"}, "conn": {"plain"}, "enabled": {"on"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("create plain = %d", rec.Code)
	}
	if got := addrOf("Quake"); got != "irc+insecure://irc.quakenet.org:6667" {
		t.Errorf("plain addr = %q", got)
	}

	// A preset without JavaScript fills host, port and name.
	if rec := post(url.Values{"preset": {"oftc"}, "conn": {"tls"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("create preset = %d", rec.Code)
	}
	if got := addrOf("OFTC"); got != "ircs://irc.oftc.net:6697" {
		t.Errorf("preset addr = %q", got)
	}

	// A bad port redisplays the form with a clear message and the input kept.
	rec := post(url.Values{"name": {"Bad"}, "host": {"irc.example.org"}, "port": {"http"}, "conn": {"tls"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "is not a valid port") || !strings.Contains(rec.Body.String(), `value="irc.example.org"`) {
		t.Errorf("bad port = %d %q", rec.Code, rec.Body.String())
	}

	// The edit page splits the stored address back into fields.
	nets, _ := env.svc.ListNetworks(context.Background(), "alice")
	for _, n := range nets {
		if n.Name != "Quake" {
			continue
		}
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/users/alice/networks/%d/edit", n.ID), nil)
		req.AddCookie(sess)
		body := env.do(req).Body.String()
		if !strings.Contains(body, `value="irc.quakenet.org"`) || !strings.Contains(body, `value="6667"`) || !strings.Contains(body, `value="plain" checked`) {
			t.Errorf("edit page does not show host, port and connection")
		}
	}

	// Non-positive network IDs are rejected with 400.
	for _, badID := range []string{"0", "-1", "abc"} {
		req := httptest.NewRequest(http.MethodGet, "/users/alice/networks/"+badID+"/edit", nil)
		req.AddCookie(sess)
		rec := env.do(req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET /users/alice/networks/%s/edit = %d, want 400", badID, rec.Code)
		}
	}
}

package webadmin_test

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/webadmin"
)

func TestBrowserTOTPEndToEnd(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	srv := bouncer.NewServer(db)
	if err := srv.Start(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	svc := srv.AdminService()
	for _, name := range []string{"alice", "admin"} {
		if _, err := svc.CreateUser(t.Context(), name, adminapi.UserParams{Password: strPtr("test-password"), Admin: boolPtr(name == "admin")}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := webadmin.New(svc, webadmin.Options{})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{h: h}
	aliceCookie, aliceCSRF := env.login(t, "", "alice", "test-password")
	adminCookie, adminCSRF := env.login(t, "", "admin", "test-password")
	path := "/users/alice/two-factor"
	post := func(path string, form url.Values, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		t.Helper()
		form.Set("csrf_token", csrf)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		return env.do(req)
	}
	if rec := post(path+"/enroll", url.Values{"password": {"test-password"}}, aliceCookie, aliceCSRF); rec.Code != http.StatusSeeOther {
		t.Fatalf("enrollment = %d: %s", rec.Code, rec.Body.String())
	}
	get := httptest.NewRequest(http.MethodGet, path, nil)
	get.AddCookie(aliceCookie)
	rec := env.do(get)
	match := regexp.MustCompile(`secret=([A-Z2-7]{32})`).FindStringSubmatch(rec.Body.String())
	if rec.Code != http.StatusOK || len(match) != 2 || !strings.Contains(rec.Body.String(), "otpauth://totp/") {
		t.Fatalf("missing enrollment URI: %s", rec.Body.String())
	}
	code := testAuthenticatorCode(t, match[1])
	rec = post(path+"/confirm", url.Values{"otp": {code}}, aliceCookie, aliceCSRF)
	codes := regexp.MustCompile(`<code>([A-Z2-7]{4}(?:-[A-Z2-7]{4}){3})</code>`).FindAllStringSubmatch(rec.Body.String(), -1)
	if rec.Code != http.StatusOK || len(codes) != 10 {
		t.Fatalf("confirmation = %d, got %d recovery codes: %s", rec.Code, len(codes), rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("recovery response is cacheable")
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(aliceCookie)
	if rec := env.do(req); rec.Code != http.StatusSeeOther {
		t.Fatalf("previous session still active: %d", rec.Code)
	}
	login := func(code string, want int) {
		t.Helper()
		rec := env.do(httptest.NewRequest(http.MethodGet, "/login", nil))
		csrf := extractCSRF(t, rec.Body.String())
		var cookie *http.Cookie
		for _, c := range rec.Result().Cookies() {
			if c.Name == "nubbe_login_csrf" {
				cookie = c
			}
		}
		if cookie == nil {
			t.Fatal("missing login cookie")
		}
		rec = post("/login", url.Values{"username": {"alice"}, "password": {"test-password"}, "otp": {code}}, cookie, csrf)
		if rec.Code != want {
			t.Fatalf("login status %d, want %d: %s", rec.Code, want, rec.Body.String())
		}
	}
	login("", http.StatusUnauthorized)
	login(codes[0][1], http.StatusSeeOther)
	login(codes[0][1], http.StatusUnauthorized)
	if rec := post(path+"/reset", url.Values{}, adminCookie, adminCSRF); rec.Code != http.StatusSeeOther {
		t.Fatalf("admin reset = %d: %s", rec.Code, rec.Body.String())
	}
	login("", http.StatusSeeOther)
}

func testAuthenticatorCode(t *testing.T, secret string) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha1.New, key)
	mac.Write(binary.BigEndian.AppendUint64(nil, uint64(time.Now().Unix()/30)))
	hash := mac.Sum(nil)
	value := binary.BigEndian.Uint32(hash[hash[len(hash)-1]&15:]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

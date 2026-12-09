package webadmin_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/webadmin"
)

func TestNetworkAuthWeb(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{BasePath: "/admin"})
	sess, csrf := env.login(t, "/admin", "alice", "alicepass")
	do := func(method, path string, form url.Values, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/admin"+path, strings.NewReader(form.Encode()))
		req.AddCookie(sess)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := env.do(req)
		if rec.Code != want {
			t.Fatalf("%s %s: got %d, want %d\n%s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}
	auth := "/users/alice/networks/1/auth"
	do(http.MethodGet, "/users/admin/networks/1/auth", nil, http.StatusForbidden)
	do(http.MethodGet, "/users/admin/devices", nil, http.StatusForbidden)
	do(http.MethodPost, "/users/admin/networks/1/auth/reset", url.Values{"csrf_token": {csrf}}, http.StatusForbidden)
	do(http.MethodPost, auth+"/reset", nil, http.StatusForbidden)

	form := url.Values{"csrf_token": {csrf}, "username": {"nickserv"}, "password": {"test-sasl-password"}}
	do(http.MethodPost, auth+"/set-plain", form, http.StatusSeeOther)
	body := do(http.MethodGet, auth, nil, http.StatusOK)
	if !strings.Contains(body, `value="nickserv"`) || !strings.Contains(body, `type="password"`) || strings.Contains(body, form.Get("password")) {
		t.Fatal("missing SASL status or password leaked")
	}
	form = url.Values{"csrf_token": {csrf}, "mechanism": {"SCRAM-SHA-256"}, "username": {"scramuser"}, "password": {"test-sasl-password"}}
	do(http.MethodPost, auth+"/set-plain", form, http.StatusSeeOther)
	body = do(http.MethodGet, auth, nil, http.StatusOK)
	if !strings.Contains(body, `value="SCRAM-SHA-256" selected`) || !strings.Contains(body, `value="scramuser"`) {
		t.Fatal("SCRAM mechanism not shown as selected")
	}
	form.Set("mechanism", "MD5")
	do(http.MethodPost, auth+"/set-plain", form, http.StatusBadRequest)
	form = url.Values{"csrf_token": {csrf}, "key_type": {"ed25519"}}
	do(http.MethodPost, auth+"/generate", form, http.StatusSeeOther)
	body = do(http.MethodGet, auth, nil, http.StatusOK)
	if !strings.Contains(body, "SHA-512") || !strings.Contains(body, "NickServ") || !strings.Contains(body, "EXTERNAL") {
		t.Fatal("missing certificate fingerprints or EXTERNAL status")
	}
	do(http.MethodPost, auth+"/reset", form, http.StatusSeeOther)
	do(http.MethodPost, "/users/alice/networks/1/reconnect", form, http.StatusSeeOther)
	if err := env.svc.SetDeviceCertificates("alice", []adminapi.DeviceCertificate{{ID: 7, Label: "alice-laptop", Fingerprint: strings.Repeat("12", 64)}}); err != nil {
		t.Fatal(err)
	}
	body = do(http.MethodGet, "/users/alice/devices", nil, http.StatusOK)
	if !strings.Contains(body, "alice-laptop") {
		t.Fatal("device certificate missing")
	}
	do(http.MethodPost, "/users/alice/devices/7/delete", form, http.StatusSeeOther)
	body = do(http.MethodGet, "/users/alice/devices", nil, http.StatusOK)
	if strings.Contains(body, "alice-laptop") {
		t.Fatal("device certificate was not deleted")
	}
}

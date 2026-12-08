package webadmin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/webadmin"
)

func TestBuffextrasSettingsWeb(t *testing.T) {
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

	// Enable buffextras on user account.
	do(http.MethodPost, "/users/alice/edit", url.Values{
		"csrf_token":         {csrf},
		"nick":               {"alice"},
		"realname":           {"Alice"},
		"buffextras_present": {"1"},
		"buffextras":         {"on"},
	}, http.StatusSeeOther)

	u, err := env.svc.GetUser(context.Background(), "alice")
	if err != nil || !u.Buffextras {
		t.Fatalf("user Buffextras = %v (err=%v), want true", u.Buffextras, err)
	}

	// Override to false on network 1, then back to inherit ("").
	do(http.MethodPost, "/users/alice/networks/1/edit", url.Values{
		"csrf_token": {csrf},
		"name":       {"libera"},
		"addr":       {"ircs://irc.libera.chat:6697"},
		"buffextras": {"false"},
		"enabled":    {"on"},
	}, http.StatusSeeOther)

	ns, err := env.svc.GetNetwork(context.Background(), "alice", 1)
	if err != nil || ns.Buffextras == nil || *ns.Buffextras {
		t.Fatalf("network Buffextras = %v (err=%v), want false", ns.Buffextras, err)
	}

	do(http.MethodPost, "/users/alice/networks/1/edit", url.Values{
		"csrf_token": {csrf},
		"name":       {"libera"},
		"addr":       {"ircs://irc.libera.chat:6697"},
		"buffextras": {""},
		"enabled":    {"on"},
	}, http.StatusSeeOther)

	ns, err = env.svc.GetNetwork(context.Background(), "alice", 1)
	if err != nil || ns.Buffextras != nil {
		t.Fatalf("network Buffextras after inherit = %v (err=%v), want nil", ns.Buffextras, err)
	}

	// Uncheck on user account disables it.
	do(http.MethodPost, "/users/alice/edit", url.Values{
		"csrf_token":         {csrf},
		"nick":               {"alice"},
		"realname":           {"Alice"},
		"buffextras_present": {"1"},
	}, http.StatusSeeOther)
	u, err = env.svc.GetUser(context.Background(), "alice")
	if err != nil || u.Buffextras {
		t.Fatalf("user Buffextras after uncheck = %v (err=%v), want false", u.Buffextras, err)
	}
}

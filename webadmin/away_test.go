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

func TestAwaySettingsWeb(t *testing.T) {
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

	// Non-admin user updates their own away settings.
	do(http.MethodPost, "/users/alice/edit", url.Values{
		"csrf_token":   {csrf},
		"nick":         {"alice"},
		"realname":     {"Alice"},
		"away_message": {"Out to lunch"},
		"away_delay":   {"120"},
		"away_nick":    {"%nick%_afk"},
	}, http.StatusSeeOther)

	u, err := env.svc.GetUser(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if u.AwayMessage != "Out to lunch" || u.AwayDelay != 120 || u.AwayNick != "%nick%_afk" {
		t.Fatalf("user away = (%q, %d, %q)", u.AwayMessage, u.AwayDelay, u.AwayNick)
	}

	body := do(http.MethodGet, "/users/alice/edit", nil, http.StatusOK)
	if !strings.Contains(body, `value="Out to lunch"`) || !strings.Contains(body, `value="%nick%_afk"`) {
		t.Fatal("user edit form missing saved away settings")
	}

	// Update network away overrides.
	do(http.MethodPost, "/users/alice/networks/1/edit", url.Values{
		"csrf_token":   {csrf},
		"name":         {"libera"},
		"addr":         {"ircs://irc.libera.chat:6697"},
		"auto_away":    {"on"},
		"away_message": {"Busy"},
		"away_delay":   {"0"},
		"away_nick":    {"alice_busy"},
		"enabled":      {"on"},
	}, http.StatusSeeOther)

	ns, err := env.svc.GetNetwork(context.Background(), "alice", 1)
	if err != nil {
		t.Fatal(err)
	}
	if ns.AwayMessage != "Busy" || ns.AwayDelay != 0 || ns.AwayNick != "alice_busy" {
		t.Fatalf("network away = (%q, %d, %q)", ns.AwayMessage, ns.AwayDelay, ns.AwayNick)
	}
}

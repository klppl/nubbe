package webadmin_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

// newPluginUITestEnv extends the plugins test env with panels and actions
// for the "auth" plugin in every scope.
func newPluginUITestEnv(t *testing.T) *testEnv {
	t.Helper()
	env := newPluginsTestEnv(t)
	fields := []adminapi.PluginSetting{
		{Key: "ip", Label: "IP address", Help: "IPv4 or IPv6"},
		{Key: "minutes", Type: "number", Default: "10"},
		{Key: "perm", Label: "Permanent", Type: "bool"},
		{Key: "kind", Type: "select", Options: []string{"soft", "hard"}},
		{Key: "token", Label: "Token", Type: "secret"},
		{Key: "notes", Type: "list"},
	}
	panel := adminapi.PluginPanel{
		Key: "bans", Title: "Active bans", Help: "Banned addresses.", Columns: []string{"IP", "Reason"},
		Rows: []adminapi.PluginPanelRow{{
			Cells:   []string{"192.0.2.1", "<script>x</script>"},
			Actions: []adminapi.PluginRowAction{{Action: "unban", Values: map[string]string{"ip": "192.0.2.1"}}, {Action: "missing"}},
		}},
	}
	for _, scope := range []string{"user", "network", "server"} {
		env.svc.SetPluginUI(memory.PluginUIDecl{
			Plugin: "auth",
			Scope:  scope,
			Panels: []adminapi.PluginPanel{panel, {Key: "empty", Title: "Nothing here", Columns: []string{"x"}, Empty: "No entries yet."}},
			Actions: []adminapi.PluginAction{
				{Key: "ban", Label: "Ban", Help: "Ban an address.", Fields: fields},
				{Key: "unban", LegacyKey: "remove-ban", Label: "Unban", Confirm: "Really unban?", Danger: true, Fields: []adminapi.PluginSetting{{Key: "ip"}, {Key: "token", Type: "secret"}}},
			},
			Run: func(username string, networkID int64, action string, values map[string]string) (string, error) {
				if values["ip"] == "bad" {
					return "", errors.New("cannot ban that")
				}
				if action == "unban" {
					return "", nil
				}
				return scope + ": banned " + values["ip"] + " perm=" + values["perm"] + " notes=" + strings.ReplaceAll(values["notes"], "\n", ","), nil
			},
		})
	}
	return env
}

func TestPluginUIWeb(t *testing.T) {
	env := newPluginUITestEnv(t)
	sess, csrf := env.login(t, "/admin", "alice", "alicepass")
	do := func(sess *http.Cookie, method, path string, form url.Values, want int) *httptest.ResponseRecorder {
		t.Helper()
		var rec *httptest.ResponseRecorder
		if method == http.MethodGet {
			rec = env.get(sess, "/admin"+path)
		} else {
			rec = env.postForm(sess, "/admin"+path, form)
		}
		if rec.Code != want {
			t.Fatalf("%s %s: got %d, want %d\n%s", method, path, rec.Code, want, rec.Body.String())
		}
		assertSecurityHeaders(t, rec.Header())
		return rec
	}
	form := func(token string, kv ...string) url.Values {
		v := url.Values{}
		if token != "" {
			v.Set("csrf_token", token)
		}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Add(kv[i], kv[i+1])
		}
		return v
	}

	// Panels and actions on the plugin card.
	body := do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String()
	for _, want := range []string{
		`id="plugin-auth"`,
		"Active bans", "Banned addresses.", "<th>Reason</th>", "&lt;script&gt;x&lt;/script&gt;",
		`action="/admin/users/alice/plugins/auth/actions/unban"`, `name="field.ip" value="192.0.2.1"`,
		`class="btn btn-sm btn-danger">Unban</button>`,
		"No entries yet.",
		`action="/admin/users/alice/plugins/auth/actions/ban"`, "Ban an address.",
		`name="field.minutes" type="number" step="1" placeholder="10"`,
		`name="field.perm" type="checkbox"`, `name="field.kind"`, `<option value="hard">`,
		`name="field.token" type="password"`, `<textarea id="pa-auth-ban-notes" name="field.notes"`,
		`name="confirm" type="checkbox" value="yes" required`, "Really unban?",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("plugins page missing %q", want)
		}
	}
	if strings.Contains(body, "<script>x") {
		t.Error("panel cell not escaped")
	}
	if strings.Contains(body, "actions/missing") {
		t.Error("row action for an undeclared action rendered")
	}

	// Non-admins only act on their own plugins, and never on the server.
	do(sess, http.MethodPost, "/users/admin/plugins/auth/actions/ban", form(csrf, "field.ip", "x"), http.StatusForbidden)
	do(sess, http.MethodPost, "/users/admin/networks/1/plugins/auth/actions/ban", form(csrf, "field.ip", "x"), http.StatusForbidden)
	do(sess, http.MethodGet, "/server/plugins/auth", nil, http.StatusForbidden)
	do(sess, http.MethodPost, "/server/plugins/auth/actions/ban", form(csrf, "field.ip", "x"), http.StatusForbidden)
	// CSRF is required.
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/ban", form("", "field.ip", "x"), http.StatusForbidden)
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/ban", form("wrong", "field.ip", "x"), http.StatusForbidden)
	if runs := env.svc.PluginActionRuns(); len(runs) != 0 {
		t.Fatalf("rejected requests ran actions: %+v", runs)
	}

	// Running an action redirects back with the result as flash message.
	rec := do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/ban",
		form(csrf, "field.ip", "192.0.2.7", "field.perm", "false", "field.perm", "true", "field.notes", "a\r\nb", "field.token", "test-secret-token"), http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/admin/users/alice/plugins#plugin-auth" {
		t.Fatalf("Location = %q", loc)
	}
	runs := env.svc.PluginActionRuns()
	if len(runs) != 1 || runs[0].Username != "alice" || runs[0].NetworkID != 0 || runs[0].Values["minutes"] != "10" || runs[0].Values["token"] != "test-secret-token" {
		t.Fatalf("runs = %+v", runs)
	}
	body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String()
	if !strings.Contains(body, "user: banned 192.0.2.7 perm=true notes=a,b") || !strings.Contains(body, "alert-ok") {
		t.Errorf("result message not shown")
	}
	if strings.Contains(body, "test-secret-token") {
		t.Error("secret echoed")
	}
	// The message is shown once.
	if body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String(); strings.Contains(body, "banned 192.0.2.7") {
		t.Error("flash shown twice")
	}

	// Errors are shown as flash messages too.
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/ban", form(csrf, "field.ip", "bad"), http.StatusSeeOther)
	body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String()
	if !strings.Contains(body, "cannot ban that") || !strings.Contains(body, "alert-error") {
		t.Error("action error not shown")
	}
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/ban", form(csrf, "field.minutes", "soon"), http.StatusSeeOther)
	if body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String(); !strings.Contains(body, "is not a number") {
		t.Error("validation error not shown")
	}
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/nope", form(csrf), http.StatusNotFound)
	do(sess, http.MethodPost, "/users/alice/plugins/nope/actions/ban", form(csrf), http.StatusNotFound)

	// Confirmation: row buttons go through a confirmation page.
	body = do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/unban", form(csrf, "field.ip", "192.0.2.1"), http.StatusOK).Body.String()
	for _, want := range []string{"Really unban?", `name="confirm" value="yes"`, `name="field.ip" value="192.0.2.1"`, `action="/admin/users/alice/plugins/auth/actions/unban"`, `href="/admin/users/alice/plugins#plugin-auth"`, "btn btn-danger"} {
		if !strings.Contains(body, want) {
			t.Errorf("confirmation page missing %q", want)
		}
	}
	if len(env.svc.PluginActionRuns()) != 1 {
		t.Fatal("action ran before confirmation")
	}
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/remove-ban", form(csrf, "field.ip", "192.0.2.1", "confirm", "yes"), http.StatusSeeOther)
	if runs := env.svc.PluginActionRuns(); len(runs) != 2 || runs[1].Action != "unban" {
		t.Fatalf("runs after confirm = %+v", runs)
	}
	if body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String(); !strings.Contains(body, "Unban: done.") {
		t.Error("default result message not shown")
	}
	// Secrets are never carried through the confirmation page.
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/unban", form(csrf, "field.token", "test-secret-token"), http.StatusSeeOther)
	if body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String(); !strings.Contains(body, "Tick the confirmation box") {
		t.Error("missing confirmation error not shown")
	}

	// Network scope.
	body = do(sess, http.MethodGet, "/users/alice/networks/1/plugins", nil, http.StatusOK).Body.String()
	if !strings.Contains(body, `action="/admin/users/alice/networks/1/plugins/auth/actions/ban"`) {
		t.Error("network page has no network actions")
	}
	rec = do(sess, http.MethodPost, "/users/alice/networks/1/plugins/auth/actions/ban", form(csrf, "field.ip", "192.0.2.8"), http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/admin/users/alice/networks/1/plugins#plugin-auth" {
		t.Errorf("Location = %q", loc)
	}
	if body = do(sess, http.MethodGet, "/users/alice/networks/1/plugins", nil, http.StatusOK).Body.String(); !strings.Contains(body, "network: banned 192.0.2.8") {
		t.Error("network result not shown")
	}

	// Disabled plugins show no panels.
	if err := env.svc.SetUserPluginEnabled(t.Context(), "alice", 0, "auth", boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	if body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String(); strings.Contains(body, "Active bans") {
		t.Error("panels shown for a disabled plugin")
	}
	do(sess, http.MethodPost, "/users/alice/plugins/auth/actions/ban", form(csrf, "field.ip", "x"), http.StatusSeeOther)
	if body = do(sess, http.MethodGet, "/users/alice/plugins", nil, http.StatusOK).Body.String(); !strings.Contains(body, "not enabled") {
		t.Error("disabled plugin error not shown")
	}

	// Admins: server page, other users' plugins, users and networks links.
	adminSess, adminCSRF := env.login(t, "/admin", "admin", "adminpass")
	body = do(adminSess, http.MethodGet, "/server/plugins/auth", nil, http.StatusOK).Body.String()
	for _, want := range []string{"Active bans", `action="/admin/server/plugins/auth/actions/ban"`, `href="/admin/server/plugins"`} {
		if !strings.Contains(body, want) {
			t.Errorf("server plugin page missing %q", want)
		}
	}
	rec = do(adminSess, http.MethodPost, "/server/plugins/auth/actions/ban", form(adminCSRF, "field.ip", "192.0.2.9"), http.StatusSeeOther)
	if loc := rec.Header().Get("Location"); loc != "/admin/server/plugins/auth" {
		t.Errorf("Location = %q", loc)
	}
	if body = do(adminSess, http.MethodGet, "/server/plugins/auth", nil, http.StatusOK).Body.String(); !strings.Contains(body, "server: banned 192.0.2.9") {
		t.Error("server result not shown")
	}
	if runs := env.svc.PluginActionRuns(); runs[len(runs)-1].Username != "" {
		t.Errorf("server action ran as %q", runs[len(runs)-1].Username)
	}
	do(adminSess, http.MethodPost, "/server/plugins/auth/actions/ban", form("", "field.ip", "x"), http.StatusForbidden)
	do(adminSess, http.MethodGet, "/server/plugins/nope", nil, http.StatusNotFound)
	do(adminSess, http.MethodPost, "/users/alice/networks/1/plugins/auth/actions/ban", form(adminCSRF, "field.ip", "192.0.2.10"), http.StatusSeeOther)

	body = do(adminSess, http.MethodGet, "/users", nil, http.StatusOK).Body.String()
	if !strings.Contains(body, `href="/admin/users/alice/plugins"`) {
		t.Error("users list has no plugins link")
	}
	body = do(adminSess, http.MethodGet, "/users/alice/networks", nil, http.StatusOK).Body.String()
	if !strings.Contains(body, `href="/admin/users/alice/networks/1/plugins"`) {
		t.Error("networks list has no plugins link")
	}
}

func TestPluginUIWebServerPageWithoutUI(t *testing.T) {
	env := newPluginsTestEnv(t)
	sess, _ := env.login(t, "/admin", "admin", "adminpass")
	rec := env.get(sess, "/admin/server/plugins/auth")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "no server-wide panels or actions") {
		t.Fatalf("got %d:\n%s", rec.Code, rec.Body.String())
	}
}

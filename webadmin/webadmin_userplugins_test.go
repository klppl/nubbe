package webadmin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/webadmin"
)

func newPluginsTestEnv(t *testing.T) *testEnv {
	t.Helper()
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost, UserPlugins: []memory.PluginDecl{{
		Name:        "auth",
		Description: "Identifies with services.",
		Settings: []adminapi.PluginSetting{
			{Key: "greeting", Label: "Greeting", Type: "text", Default: "hi"},
			{Key: "count", Type: "number", Default: "3"},
			{Key: "loud", Label: "Be loud", Type: "bool"},
			{Key: "mode", Type: "select", Options: []string{"fast", "slow"}},
			{Key: "password", Label: "Password", Type: "secret"},
			{Key: "masks", Label: "Masks", Type: "list", Scope: "network"},
		},
	}}})
	ctx := context.Background()
	for _, u := range []struct {
		name, pass string
		admin      bool
	}{{"admin", "adminpass", true}, {"alice", "alicepass", false}} {
		if _, err := svc.CreateUser(ctx, u.name, adminapi.UserParams{Password: strPtr(u.pass), Admin: boolPtr(u.admin)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Name: strPtr("Libera"), Addr: strPtr("ircs://irc.libera.chat:6697")}); err != nil {
		t.Fatal(err)
	}
	h, err := webadmin.New(svc, webadmin.Options{BasePath: "/admin"})
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{svc: svc, h: h}
}

func userPlugin(t *testing.T, svc adminapi.Service, user string, networkID int64) adminapi.UserPlugin {
	t.Helper()
	plugins, err := svc.ListUserPlugins(context.Background(), user, networkID)
	if err != nil || len(plugins) != 1 {
		t.Fatalf("ListUserPlugins = %+v, %v", plugins, err)
	}
	return plugins[0]
}

func pluginSetting(t *testing.T, p adminapi.UserPlugin, key string) adminapi.UserPluginSetting {
	t.Helper()
	for _, st := range p.Settings {
		if st.Key == key {
			return st
		}
	}
	t.Fatalf("no setting %q", key)
	return adminapi.UserPluginSetting{}
}

func TestUserPluginsWeb(t *testing.T) {
	env := newPluginsTestEnv(t)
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
		assertSecurityHeaders(t, rec.Header())
		return rec.Body.String()
	}
	withCSRF := func(kv ...string) url.Values {
		v := url.Values{"csrf_token": {csrf}}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Add(kv[i], kv[i+1])
		}
		return v
	}

	// Non-admins only manage their own plugins.
	do(http.MethodGet, "/users/admin/plugins", nil, http.StatusForbidden)
	do(http.MethodGet, "/users/admin/networks/1/plugins", nil, http.StatusForbidden)
	do(http.MethodPost, "/users/admin/plugins/auth/enabled", withCSRF("state", "disabled"), http.StatusForbidden)
	do(http.MethodPost, "/users/admin/plugins/auth/settings", withCSRF("setting.greeting", "x"), http.StatusForbidden)
	// CSRF is required.
	do(http.MethodPost, "/users/alice/plugins/auth/enabled", url.Values{"state": {"disabled"}}, http.StatusForbidden)
	do(http.MethodPost, "/users/alice/plugins/auth/settings", url.Values{"setting.greeting": {"x"}}, http.StatusForbidden)
	do(http.MethodPost, "/users/alice/plugins/auth/clear", url.Values{"key": {"password"}}, http.StatusForbidden)
	if p := userPlugin(t, env.svc, "alice", 0); !p.Enabled || pluginSetting(t, p, "greeting").IsSet {
		t.Fatalf("state changed by rejected requests: %+v", p)
	}

	body := do(http.MethodGet, "/users/alice/plugins", nil, http.StatusOK)
	for _, want := range []string{"Identifies with services.", `href="/admin/users/alice/plugins" class="active"`, "Default (enabled)", `type="checkbox"`, `type="password"`, `placeholder="hi"`, "not set", `name="setting.mode"`} {
		if !strings.Contains(body, want) {
			t.Errorf("plugins page missing %q", want)
		}
	}
	if strings.Contains(body, "setting.masks") {
		t.Error("network setting shown on the user-wide page")
	}

	// State.
	do(http.MethodPost, "/users/alice/plugins/auth/enabled", withCSRF("state", "disabled"), http.StatusSeeOther)
	if p := userPlugin(t, env.svc, "alice", 0); p.Enabled || p.EnabledOverride == nil {
		t.Fatalf("after disable: %+v", p)
	}
	do(http.MethodPost, "/users/alice/plugins/auth/enabled", withCSRF("state", "bogus"), http.StatusBadRequest)
	do(http.MethodPost, "/users/alice/plugins/auth/enabled", withCSRF("state", "inherit"), http.StatusSeeOther)
	if p := userPlugin(t, env.svc, "alice", 0); !p.Enabled || p.EnabledOverride != nil {
		t.Fatalf("after inherit: %+v", p)
	}

	// Settings: untouched fields keep following their defaults.
	form := withCSRF("setting.greeting", "hello", "setting.count", "", "setting.loud", "false", "setting.mode", "", "setting.password", "")
	do(http.MethodPost, "/users/alice/plugins/auth/settings", form, http.StatusSeeOther)
	p := userPlugin(t, env.svc, "alice", 0)
	if st := pluginSetting(t, p, "greeting"); st.Value != "hello" {
		t.Fatalf("greeting = %+v", st)
	}
	for _, key := range []string{"count", "loud", "mode", "password"} {
		if pluginSetting(t, p, key).IsSet {
			t.Errorf("%s stored although untouched", key)
		}
	}
	form = withCSRF("setting.greeting", "hello", "setting.loud", "false", "setting.loud", "true", "setting.mode", "slow", "setting.password", "test-secret-value")
	do(http.MethodPost, "/users/alice/plugins/auth/settings", form, http.StatusSeeOther)
	p = userPlugin(t, env.svc, "alice", 0)
	if pluginSetting(t, p, "loud").Value != "true" || pluginSetting(t, p, "mode").Value != "slow" || !pluginSetting(t, p, "password").IsSet {
		t.Fatalf("after second save: %+v", p.Settings)
	}
	body = do(http.MethodGet, "/users/alice/plugins?saved=1", nil, http.StatusOK)
	if strings.Contains(body, "test-secret-value") {
		t.Fatal("secret rendered")
	}
	for _, want := range []string{"Plugin settings saved.", `value="hello"`, " checked", `value="slow" selected`, ">set<", `formaction="/admin/users/alice/plugins/auth/clear"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page after save missing %q", want)
		}
	}
	// An empty secret field keeps the stored value; clear removes it.
	do(http.MethodPost, "/users/alice/plugins/auth/settings", withCSRF("setting.password", ""), http.StatusSeeOther)
	if !pluginSetting(t, userPlugin(t, env.svc, "alice", 0), "password").IsSet {
		t.Fatal("empty secret field cleared the secret")
	}
	do(http.MethodPost, "/users/alice/plugins/auth/clear", withCSRF("key", "password"), http.StatusSeeOther)
	if pluginSetting(t, userPlugin(t, env.svc, "alice", 0), "password").IsSet {
		t.Fatal("clear did not remove the secret")
	}
	do(http.MethodPost, "/users/alice/plugins/auth/clear", withCSRF(), http.StatusBadRequest)

	// Validation errors are shown on the page.
	body = do(http.MethodPost, "/users/alice/plugins/auth/settings", withCSRF("setting.count", "many"), http.StatusBadRequest)
	if !strings.Contains(body, "is not a number") || !strings.Contains(body, "alert-error") {
		t.Fatalf("validation error not shown:\n%s", body)
	}
	do(http.MethodPost, "/users/alice/plugins/nope/settings", withCSRF("setting.x", "y"), http.StatusNotFound)

	// Network page.
	body = do(http.MethodGet, "/users/alice/networks/1/plugins", nil, http.StatusOK)
	for _, want := range []string{"Plugins for Libera", "Same as all networks (enabled)", `name="setting.masks"`} {
		if !strings.Contains(body, want) {
			t.Errorf("network page missing %q", want)
		}
	}
	if strings.Contains(body, "setting.greeting") {
		t.Error("user-wide setting shown on the network page")
	}
	do(http.MethodPost, "/users/alice/networks/1/plugins/auth/settings", withCSRF("setting.masks", "a\r\nb"), http.StatusSeeOther)
	do(http.MethodPost, "/users/alice/networks/1/plugins/auth/enabled", withCSRF("state", "disabled"), http.StatusSeeOther)
	np := userPlugin(t, env.svc, "alice", 1)
	if pluginSetting(t, np, "masks").Value != "a\nb" || np.Enabled {
		t.Fatalf("network plugin = %+v", np)
	}
	if !userPlugin(t, env.svc, "alice", 0).Enabled {
		t.Fatal("network override changed the user-wide state")
	}
	do(http.MethodGet, "/users/alice/networks/99/plugins", nil, http.StatusNotFound)
	do(http.MethodGet, "/users/alice/networks/x/plugins", nil, http.StatusBadRequest)

	// Links to the pages.
	body = do(http.MethodGet, "/users/alice/edit", nil, http.StatusOK)
	if !strings.Contains(body, `href="/admin/users/alice/plugins"`) {
		t.Error("account page has no plugins link")
	}
	body = do(http.MethodGet, "/users/alice/networks/1/edit", nil, http.StatusOK)
	if !strings.Contains(body, `href="/admin/users/alice/networks/1/plugins"`) {
		t.Error("network page has no plugins link")
	}

	// Admins manage other users' plugins.
	adminSess, adminCSRF := env.login(t, "/admin", "admin", "adminpass")
	req := httptest.NewRequest(http.MethodPost, "/admin/users/alice/plugins/auth/enabled", strings.NewReader(url.Values{"csrf_token": {adminCSRF}, "state": {"disabled"}}.Encode()))
	req.AddCookie(adminSess)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := env.do(req); rec.Code != http.StatusSeeOther {
		t.Fatalf("admin POST: %d", rec.Code)
	}
	if userPlugin(t, env.svc, "alice", 0).Enabled {
		t.Fatal("admin change not applied")
	}
}

func TestUserPluginsWebNoPlugins(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	sess, _ := env.login(t, "/", "alice", "alicepass")
	req := httptest.NewRequest(http.MethodGet, "/users/alice/plugins", nil)
	req.AddCookie(sess)
	rec := env.do(req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "no plugins are loaded") {
		t.Fatalf("got %d:\n%s", rec.Code, rec.Body.String())
	}
}

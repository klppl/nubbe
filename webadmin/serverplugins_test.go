package webadmin_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/highlight"
	"github.com/klppl/nubbe/webadmin"
)

type rawSettingsPlugin struct{}

func (rawSettingsPlugin) Name() string                        { return "test-raw-options" }
func (rawSettingsPlugin) Configure(map[string][]string) error { return nil }

func init() {
	plugin.Register(func() plugin.Plugin { return rawSettingsPlugin{} })
}

func TestManageServerPluginsAndSettings(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	admin, csrf := env.login(t, "", "admin", "adminpass")
	alice, aliceCSRF := env.login(t, "", "alice", "alicepass")
	pluginsPath := "/server/plugins"
	settingsPath := "/server/settings/title"
	post := func(cookie *http.Cookie, path string, form url.Values, want int) {
		t.Helper()
		rec := env.postForm(cookie, path, form)
		if rec.Code != want {
			t.Fatalf("POST %s = %d, want %d\n%s", path, rec.Code, want, rec.Body.String())
		}
	}
	get := func(path string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(admin)
		rec := env.do(req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
		assertSecurityHeaders(t, rec.Header())
		return rec.Body.String()
	}
	load := url.Values{"name": {"highlight"}, "action": {"load"}, "confirm": {"yes"}, "setting.keyword": {"ops\r\n<em>alert</em>"}}
	edit := url.Values{"action": {"save"}, "value": {"<script>changed</script>"}}
	post(admin, pluginsPath, load, http.StatusForbidden)
	post(admin, settingsPath, edit, http.StatusForbidden)
	load.Set("csrf_token", aliceCSRF)
	edit.Set("csrf_token", aliceCSRF)
	post(alice, pluginsPath, load, http.StatusForbidden)
	post(alice, settingsPath, edit, http.StatusForbidden)
	load.Set("csrf_token", csrf)
	load.Del("confirm")
	post(admin, pluginsPath, load, http.StatusBadRequest)
	load.Set("confirm", "yes")
	post(admin, pluginsPath, load, http.StatusSeeOther)
	body := get(pluginsPath)
	for _, want := range []string{"Admin managed", "Unload", "ops", "&lt;em&gt;alert&lt;/em&gt;", `href="/server/plugins/highlight"`} {
		if !strings.Contains(body, want) {
			t.Errorf("plugins page missing %q", want)
		}
	}
	unload := url.Values{"name": {"highlight"}, "action": {"unload"}, "csrf_token": {csrf}, "confirm": {"yes"}}
	post(admin, pluginsPath, unload, http.StatusSeeOther)
	if body := get(pluginsPath); !strings.Contains(body, "unloaded") {
		t.Fatal("unloaded plugin is missing from catalog")
	}

	raw := url.Values{
		"name": {"test-raw-options"}, "action": {"load"}, "confirm": {"yes"},
		"csrf_token": {csrf}, "raw": {"token \"credential with spaces\""},
	}
	post(admin, pluginsPath, raw, http.StatusSeeOther)
	if body := get(pluginsPath); !strings.Contains(body, "Stored values are write-only") ||
		strings.Contains(body, "credential with spaces") {
		t.Fatal("raw editor is missing or echoed its configuration")
	}
	raw.Set("action", "config")
	raw.Set("raw", "token {\n}\n")
	post(admin, pluginsPath, raw, http.StatusBadRequest)

	edit.Set("csrf_token", csrf)
	post(admin, settingsPath, edit, http.StatusSeeOther)
	body = get("/server")
	if !strings.Contains(body, "Override") || !strings.Contains(body, "&lt;script&gt;changed&lt;/script&gt;") {
		t.Fatal("settings page did not render the escaped override")
	}
	edit.Set("action", "reset")
	post(admin, settingsPath, edit, http.StatusSeeOther)
	if body := get("/server"); strings.Contains(body, "changed") {
		t.Fatal("settings page still displays reset value")
	}
}

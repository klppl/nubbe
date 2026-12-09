package webadmin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/webadmin"
)

func TestAccountConfigEndToEnd(t *testing.T) {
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
	ctx := t.Context()
	svc := srv.AdminService()
	for _, name := range []string{"source", "target"} {
		if _, err := svc.CreateUser(ctx, name, adminapi.UserParams{Password: strPtr("test-password")}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.UpdateUser(ctx, "source", adminapi.UserParams{AwayMessage: strPtr("out")}); err != nil {
		t.Fatal(err)
	}
	commands := []string{"PRIVMSG NickServ :IDENTIFY perform-secret"}
	disabled := false
	network, err := svc.CreateNetwork(ctx, "source", adminapi.NetworkParams{
		Name: strPtr("Libera"), Addr: strPtr("ircs://example.org"), ConnectCommands: &commands,
		Pass: strPtr("network-secret"), Proxy: strPtr("socks5://proxy:proxy-secret@127.0.0.1:1080"), Enabled: &disabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateChannel(ctx, "source", network.ID, "#test", adminapi.ChannelParams{Key: strPtr("channel-secret")}); err != nil {
		t.Fatal(err)
	}
	record, err := db.GetUser(ctx, "source")
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"enabled": "true", "token": "plugin-secret"} {
		if err := db.StorePluginData(ctx, record.ID, &database.PluginData{
			Plugin: "example", Kind: database.PluginDataKindSetting, Key: key, Value: value,
		}); err != nil {
			t.Fatal(err)
		}
	}
	api := httpapi.NewHandler(svc, nil)
	export := func(query string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/users/source/config"+query, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("export status %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	safe := export("")
	full := export("?include_secrets=true")
	for _, secret := range []string{"perform-secret", "network-secret", "proxy-secret", "channel-secret", "plugin-secret", "test-password"} {
		if strings.Contains(safe, secret) || (secret != "test-password" && !strings.Contains(full, secret)) {
			t.Fatalf("incorrect export classification for %q", secret)
		}
	}
	doc, err := adminapi.ReadAccountConfig(strings.NewReader(full))
	if err != nil || len(doc.Networks) != 1 {
		t.Fatalf("bad configuration format: %v", err)
	}
	if _, err := svc.ImportAccountConfig(ctx, "target", doc, adminapi.AccountConfigImportOptions{DryRun: true}); err == nil {
		t.Fatal("secret import allowed without opt-in")
	}

	h, err := webadmin.New(svc, webadmin.Options{})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{h: h}
	cookie, csrf := env.login(t, "", "target", "test-password")
	post := func(path, config string) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{"configuration": {config}, "csrf_token": {csrf}, "include_secrets": {"true"}}
		req := httptest.NewRequest(http.MethodPost, "/users/target/config/"+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		return env.do(req)
	}
	if rec := post("apply", full); rec.Code != http.StatusBadRequest {
		t.Fatalf("apply without preview = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post("preview", full); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Import preview") {
		t.Fatalf("preview = %d: %s", rec.Code, rec.Body.String())
	}
	if nets, err := svc.ListNetworks(ctx, "target"); err != nil || len(nets) != 0 {
		t.Fatalf("preview modified target networks: %+v, %v", nets, err)
	}
	changed := strings.Replace(full, "Libera", "changed", 1)
	if rec := post("apply", changed); rec.Code != http.StatusBadRequest {
		t.Fatalf("changed import accepted: %d", rec.Code)
	}
	if rec := post("apply", full); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Import complete") {
		t.Fatalf("apply = %d: %s", rec.Code, rec.Body.String())
	}
	restored, err := svc.ExportAccountConfig(ctx, "target", true)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(doc)
	b, _ := json.Marshal(restored)
	if string(a) != string(b) {
		t.Fatal("imported configuration did not round-trip")
	}
	if _, err := svc.ImportAccountConfig(ctx, "target", doc, adminapi.AccountConfigImportOptions{IncludeSecrets: true}); err == nil {
		t.Fatal("conflicting re-import succeeded")
	}
}

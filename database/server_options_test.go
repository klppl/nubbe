package database

import (
	"reflect"
	"testing"
)

func testServerOptionsRoundTrip(t *testing.T, db Database) {
	t.Helper()
	ctx := t.Context()
	last := ServerPlugin{Name: "last", Position: 3, Config: map[string][]string{"key": {"spaced value", "second"}}}
	first := ServerPlugin{Name: "first", Position: 1, Config: map[string][]string{}}
	for _, p := range []ServerPlugin{last, first} {
		if err := db.StoreServerPlugin(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.ListServerPlugins(ctx)
	if err != nil || !reflect.DeepEqual(got, []ServerPlugin{first, last}) {
		t.Fatalf("plugins = %+v, %v", got, err)
	}
	first.Config["key"] = []string{"updated"}
	if err := db.StoreServerPlugin(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteServerPlugin(ctx, last.Name); err != nil {
		t.Fatal(err)
	}
	got, err = db.ListServerPlugins(ctx)
	if err != nil || !reflect.DeepEqual(got, []ServerPlugin{first}) {
		t.Fatalf("updated plugins = %+v, %v", got, err)
	}

	if err := db.StoreServerSetting(ctx, "title", "first"); err != nil {
		t.Fatal(err)
	}
	if err := db.StoreServerSetting(ctx, "title", ""); err != nil {
		t.Fatal(err)
	}
	if err := db.StoreServerSetting(ctx, "motd", "first\nsecond"); err != nil {
		t.Fatal(err)
	}
	settings, err := db.ListServerSettings(ctx)
	if err != nil || !reflect.DeepEqual(settings, map[string]string{"title": "", "motd": "first\nsecond"}) {
		t.Fatalf("settings = %v, %v", settings, err)
	}
	if err := db.DeleteServerSetting(ctx, "title"); err != nil {
		t.Fatal(err)
	}
	settings, err = db.ListServerSettings(ctx)
	if err != nil || !reflect.DeepEqual(settings, map[string]string{"motd": "first\nsecond"}) {
		t.Fatalf("settings after reset = %v, %v", settings, err)
	}

	if err := db.StoreServerPluginData(ctx, "fail2ban", "ban:198.51.100.1", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := db.StoreServerPluginData(ctx, "fail2ban", "ban:198.51.100.1", "v2"); err != nil {
		t.Fatal(err)
	}
	if err := db.StoreServerPluginData(ctx, "other", "k", "x"); err != nil {
		t.Fatal(err)
	}
	pdata, err := db.ListServerPluginData(ctx, "fail2ban")
	if err != nil || !reflect.DeepEqual(pdata, map[string]string{"ban:198.51.100.1": "v2"}) {
		t.Fatalf("server plugin data = %v, %v", pdata, err)
	}
	if err := db.DeleteServerPluginData(ctx, "fail2ban", "ban:198.51.100.1"); err != nil {
		t.Fatal(err)
	}
	pdata, err = db.ListServerPluginData(ctx, "fail2ban")
	if err != nil || len(pdata) != 0 {
		t.Fatalf("server plugin data after delete = %v, %v", pdata, err)
	}
}

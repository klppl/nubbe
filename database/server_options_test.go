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
}

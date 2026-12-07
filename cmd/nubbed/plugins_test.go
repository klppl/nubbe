package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/plugin"
)

func TestCompiledPlugins(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite support is disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := bouncer.NewServer(db)
	ctx := t.Context()
	if err := srv.SetFilePlugins(ctx, []plugin.PluginConfig{
		{Name: "highlight", Config: map[string][]string{"keyword": {"alert"}}},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := srv.AdminService().ListServerPlugins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(plugin.Registered()) || got[0].Name != "highlight" || !got[0].Loaded ||
		!slices.Equal(got[0].Values["keyword"], []string{"alert"}) {
		t.Fatalf("unexpected plugin catalog: %+v", got)
	}

	err = srv.SetFilePlugins(ctx, []plugin.PluginConfig{{Name: "does-not-exist"}})
	if err == nil || !strings.Contains(err.Error(), "does-not-exist") || !strings.Contains(err.Error(), "highlight") {
		t.Fatalf("expected error listing available plugins, got %v", err)
	}
}

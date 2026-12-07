package httpapi_test

import (
	"errors"
	"slices"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
	_ "github.com/klppl/nubbe/plugins/highlight"
)

func TestServerOptionsRoundTrip(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	svc.SetPlugins([]adminapi.PluginInfo{{Name: "file-plugin"}})
	svc.SetServerInfo(adminapi.ServerInfo{Title: "file title", MaxUserNetworks: 3})
	_, c := startUnixServer(t, svc, nil)
	ctx := t.Context()
	got, err := c.ListServerPlugins(ctx)
	if err != nil || len(got) != 2 || got[0].Source != adminapi.PluginSourceConfig ||
		got[1].Name != "highlight" || got[1].Loaded {
		t.Fatalf("initial catalog: %+v, %v", got, err)
	}
	if err := c.UnloadServerPlugin(ctx, "file-plugin"); !errors.Is(err, adminapi.ErrForbidden) {
		t.Fatalf("unload file plugin: %v", err)
	}
	if err := c.LoadServerPlugin(ctx, "highlight", map[string][]string{"keyword": {"one", "two"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateServerPluginConfig(ctx, "highlight", map[string][]string{"unknown": {"bad"}}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid plugin config: %v", err)
	}
	if err := c.UpdateServerPluginConfig(ctx, "highlight", map[string][]string{"keyword": {"new\nlist"}}); err != nil {
		t.Fatal(err)
	}
	got, err = c.ListServerPlugins(ctx)
	if err != nil || !got[1].Loaded || got[1].Source != adminapi.PluginSourceAdmin ||
		!slices.Equal(got[1].Values["keyword"], []string{"new", "list"}) {
		t.Fatalf("updated catalog: %+v, %v", got, err)
	}
	if err := c.UnloadServerPlugin(ctx, "highlight"); err != nil {
		t.Fatal(err)
	}
	got, err = c.ListServerPlugins(ctx)
	if err != nil || got[1].Loaded {
		t.Fatalf("catalog after unload: %+v, %v", got, err)
	}

	if err := c.UpdateServerSetting(ctx, "title", ""); err != nil {
		t.Fatal(err)
	}
	settings, err := c.GetServerSettings(ctx)
	if err != nil || settings[0].Value != "" || settings[0].Source != "override" {
		t.Fatalf("overridden settings: %+v, %v", settings, err)
	}
	if err := c.ResetServerSetting(ctx, "title"); err != nil {
		t.Fatal(err)
	}
	settings, err = c.GetServerSettings(ctx)
	if err != nil || settings[0].Value != "file title" || settings[0].Source != "config" {
		t.Fatalf("reset settings: %+v, %v", settings, err)
	}
	if err := c.UpdateServerSetting(ctx, "max-user-networks", "bad"); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid setting: %v", err)
	}
}

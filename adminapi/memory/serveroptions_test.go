package memory_test

import (
	"errors"
	"slices"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/plugin"
)

type memorySecretPlugin struct{}

func (memorySecretPlugin) Name() string { return "memory-test-secret" }

func (memorySecretPlugin) ServerSettings() []plugin.Setting {
	return []plugin.Setting{{Key: "token", Type: plugin.SettingSecret}, {Key: "label", Type: plugin.SettingText}}
}

func (memorySecretPlugin) Configure(map[string][]string) error { return nil }

func init() {
	plugin.Register(func() plugin.Plugin { return memorySecretPlugin{} })
}

func TestServerOptionsMemory(t *testing.T) {
	s := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	ctx := t.Context()
	name := memorySecretPlugin{}.Name()
	if err := s.LoadServerPlugin(ctx, name, map[string][]string{"token": {"test-credential"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.LoadServerPlugin(ctx, name, nil); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("duplicate load = %v", err)
	}
	if err := s.UpdateServerPluginConfig(ctx, name, map[string][]string{"label": {"test"}}); err != nil {
		t.Fatal(err)
	}
	get := func() adminapi.ServerPlugin {
		t.Helper()
		plugins, err := s.ListServerPlugins(ctx)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(plugins, func(p adminapi.ServerPlugin) bool { return p.Name == name })
		if i < 0 {
			t.Fatal("plugin missing from catalog")
		}
		return plugins[i]
	}
	got := get()
	if !got.HasSecret["token"] || len(got.Values["token"]) > 0 || !slices.Equal(got.Values["label"], []string{"test"}) {
		t.Fatalf("unexpected secret and label visibility: %+v", got)
	}
	if err := s.UpdateServerPluginConfig(ctx, name, map[string][]string{"token": {""}}); err != nil {
		t.Fatal(err)
	}
	if get().HasSecret["token"] {
		t.Fatal("secret was not cleared")
	}
	if err := s.UpdateServerSetting(ctx, "title", "new title"); err != nil {
		t.Fatal(err)
	}
	info, err := s.ServerInfo(ctx)
	if err != nil || info.Title != "new title" {
		t.Fatalf("effective info = %+v, %v", info, err)
	}
}

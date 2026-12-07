package memory

import (
	"context"
	"errors"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
)

var testPluginDecls = []PluginDecl{
	{
		Name:        "ignore",
		Description: "ignores people",
		Settings: []adminapi.PluginSetting{
			{Key: "masks", Type: "list", Scope: "network"},
			{Key: "global-masks", Type: "list"},
		},
	},
	{
		Name:  "auth",
		OptIn: true,
		Settings: []adminapi.PluginSetting{
			{Key: "password", Type: "secret"},
			{Key: "count", Type: "number", Default: "3"},
			{Key: "loud", Type: "bool"},
			{Key: "mode", Type: "select", Options: []string{"a", "b"}},
			{Key: "name"},
		},
	},
}

func TestUserPlugins(t *testing.T) {
	ctx := context.Background()
	empty := New(Options{BcryptCost: bcrypt.MinCost})
	if _, err := empty.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("test-password")}); err != nil {
		t.Fatal(err)
	}
	if _, err := empty.ListUserPlugins(ctx, "alice", 0); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("no plugins: %v", err)
	}

	s := New(Options{BcryptCost: bcrypt.MinCost, UserPlugins: testPluginDecls})
	if _, err := s.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("test-password")}); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org")})
	if err != nil {
		t.Fatal(err)
	}

	plugins, err := s.ListUserPlugins(ctx, "alice", 0)
	if err != nil || len(plugins) != 2 {
		t.Fatalf("ListUserPlugins = %+v, %v", plugins, err)
	}
	if p := plugins[0]; !p.Enabled || p.OptIn || len(p.Settings) != 1 || p.Settings[0].Key != "global-masks" {
		t.Fatalf("ignore = %+v", p)
	}
	if p := plugins[1]; p.Enabled || !p.OptIn || len(p.Settings) != 5 || p.Settings[4].Type != "text" || p.Settings[4].Scope != "user" {
		t.Fatalf("auth = %+v", p)
	}

	if err := s.SetUserPluginEnabled(ctx, "alice", 0, "auth", boolPtr(true)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserPluginEnabled(ctx, "alice", n.ID, "auth", boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	netPlugins, _ := s.ListUserPlugins(ctx, "alice", n.ID)
	if p := netPlugins[1]; p.Enabled || p.EnabledOverride == nil || *p.EnabledOverride {
		t.Fatalf("auth on network = %+v", p)
	}
	if p := netPlugins[0]; len(p.Settings) != 1 || p.Settings[0].Key != "masks" {
		t.Fatalf("ignore on network = %+v", p)
	}
	if err := s.SetUserPluginEnabled(ctx, "alice", n.ID, "auth", nil); err != nil {
		t.Fatal(err)
	}
	netPlugins, _ = s.ListUserPlugins(ctx, "alice", n.ID)
	if p := netPlugins[1]; !p.Enabled || p.EnabledOverride != nil {
		t.Fatalf("auth on network after inherit = %+v", p)
	}

	err = s.SetUserPluginSettings(ctx, "alice", 0, "auth", map[string]string{"password": "test-secret", "count": " 7", "loud": "1", "mode": "b"})
	if err != nil {
		t.Fatal(err)
	}
	plugins, _ = s.ListUserPlugins(ctx, "alice", 0)
	want := map[string]string{"password": "", "count": "7", "loud": "true", "mode": "b"}
	for _, st := range plugins[1].Settings {
		if w, ok := want[st.Key]; ok && (st.Value != w || !st.IsSet) {
			t.Errorf("%s = %+v, want %q", st.Key, st, w)
		}
	}
	// All or nothing.
	if err := s.SetUserPluginSettings(ctx, "alice", 0, "auth", map[string]string{"count": "1", "mode": "c"}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid select: %v", err)
	}
	plugins, _ = s.ListUserPlugins(ctx, "alice", 0)
	if st := plugins[1].Settings[1]; st.Value != "7" {
		t.Fatalf("count written despite invalid batch: %+v", st)
	}
	for _, tc := range []struct {
		id     int64
		plugin string
		values map[string]string
		want   error
	}{
		{0, "ignore", map[string]string{"masks": "x"}, adminapi.ErrInvalid},
		{n.ID, "ignore", map[string]string{"global-masks": "x"}, adminapi.ErrInvalid},
		{0, "auth", map[string]string{"nope": "x"}, adminapi.ErrInvalid},
		{0, "auth", map[string]string{"name": "a\nb"}, adminapi.ErrInvalid},
		{0, "nope", map[string]string{"x": "y"}, adminapi.ErrNotFound},
		{n.ID + 1, "ignore", map[string]string{"masks": "x"}, adminapi.ErrNotFound},
	} {
		if err := s.SetUserPluginSettings(ctx, "alice", tc.id, tc.plugin, tc.values); !errors.Is(err, tc.want) {
			t.Errorf("SetUserPluginSettings(%d, %s, %v) = %v, want %v", tc.id, tc.plugin, tc.values, err, tc.want)
		}
	}
	if err := s.SetUserPluginSettings(ctx, "alice", n.ID, "ignore", map[string]string{"masks": " a \r\n\r\nb"}); err != nil {
		t.Fatal(err)
	}
	netPlugins, _ = s.ListUserPlugins(ctx, "alice", n.ID)
	if st := netPlugins[0].Settings[0]; st.Value != "a\nb" {
		t.Fatalf("masks = %+v", st)
	}
	if err := s.SetUserPluginSettings(ctx, "alice", 0, "auth", map[string]string{"password": ""}); err != nil {
		t.Fatal(err)
	}
	plugins, _ = s.ListUserPlugins(ctx, "alice", 0)
	if st := plugins[1].Settings[0]; st.IsSet {
		t.Fatalf("password after reset = %+v", st)
	}
	if _, err := s.ListUserPlugins(ctx, "bob", 0); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if err := s.SetUserPluginEnabled(ctx, "alice", 0, "nope", nil); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("unknown plugin: %v", err)
	}
}

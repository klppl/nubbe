package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestUserPluginsCLI(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost, UserPlugins: []memory.PluginDecl{{
		Name:        "ignore",
		Description: "ignores people",
		Settings: []adminapi.PluginSetting{
			{Key: "masks", Type: "list", Scope: "network"},
			{Key: "token", Type: "secret", Scope: "network"},
			{Key: "count", Type: "number", Default: "3"},
		},
	}}})
	ctx := context.Background()
	password, addr := "test-login-password", "ircs://irc.example.org"
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: &password}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: &addr}); err != nil {
		t.Fatal(err)
	}
	sock := startTestAPIServer(t, svc)
	run := func(stdin string, args ...string) string {
		t.Helper()
		out, _, err := runCLI(t, sock, stdin, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}

	out := run("", "plugin", "list", "alice")
	if !strings.Contains(out, "ignore") || !strings.Contains(out, "enabled") || !strings.Contains(out, "(default: 3)") {
		t.Fatalf("plugin list:\n%s", out)
	}
	run("", "plugin", "disable", "alice", "ignore", "-network", "1")
	run("", "plugin", "set", "alice", "ignore", "masks=a", "masks=b", "-network", "1")
	run("test-secret-value\n", "plugin", "set", "alice", "ignore", "-stdin", "token", "-network", "1")
	run("", "plugin", "set", "alice", "ignore", "count=5")

	var plugins []httpapi.UserPlugin
	out = run("", "plugin", "list", "alice", "-network", "1", "-o", "json")
	if strings.Contains(out, "test-secret-value") {
		t.Fatal("secret leaked")
	}
	if err := json.Unmarshal([]byte(out), &plugins); err != nil || len(plugins) != 1 {
		t.Fatalf("json list: %v\n%s", err, out)
	}
	p := plugins[0]
	if p.Enabled || p.EnabledOverride == nil || *p.EnabledOverride {
		t.Fatalf("state = %+v", p)
	}
	for _, st := range p.Settings {
		if st.Key == "masks" && st.Value != "a\nb" {
			t.Errorf("masks = %+v", st)
		}
		if st.Key == "token" && (!st.IsSet || st.Value != "") {
			t.Errorf("token = %+v", st)
		}
	}
	out = run("", "plugin", "list", "alice", "-network", "1")
	if !strings.Contains(out, "(set)") || !strings.Contains(out, "a, b") || !strings.Contains(out, "set here") {
		t.Fatalf("text list:\n%s", out)
	}

	run("", "plugin", "inherit", "alice", "ignore", "-network", "1")
	run("", "plugin", "set", "alice", "ignore", "token=", "-network", "1")
	out = run("", "plugin", "list", "alice", "-network", "1", "-o", "json")
	if err := json.Unmarshal([]byte(out), &plugins); err != nil || plugins[0].EnabledOverride != nil {
		t.Fatalf("after inherit: %v %s", err, out)
	}
	for _, st := range plugins[0].Settings {
		if st.Key == "token" && st.IsSet {
			t.Error("token still set after reset")
		}
	}

	for _, args := range [][]string{
		{"plugin"},
		{"plugin", "frob", "alice"},
		{"plugin", "list"},
		{"plugin", "enable", "alice"},
		{"plugin", "set", "alice", "ignore"},
		{"plugin", "set", "alice", "ignore", "novalue"},
		{"plugin", "set", "alice", "ignore", "count=x"},
		{"plugin", "enable", "alice", "nope"},
		{"plugin", "list", "alice", "-network", "-3"},
	} {
		if _, _, err := runCLI(t, sock, "", args...); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
	if _, _, err := runCLI(t, sock, "", "plugin", "set", "alice", "ignore", "-stdin", "token", "-network", "1"); err == nil {
		t.Error("empty stdin accepted")
	}
}

func TestParsePluginValues(t *testing.T) {
	got, err := parsePluginValues([]string{"a=1", "l=x", "l=y", "e=", "eq=b=c"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": "1", "l": "x\ny", "e": "", "eq": "b=c"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if _, err := parsePluginValues([]string{"=x"}); err == nil {
		t.Error("empty key accepted")
	}
}

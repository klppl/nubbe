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

func TestPluginUICLI(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost, UserPlugins: []memory.PluginDecl{{Name: "fail2ban"}}})
	ctx := context.Background()
	password, addr := "test-login-password", "ircs://irc.example.org"
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: &password}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: &addr}); err != nil {
		t.Fatal(err)
	}
	decl := func(scope string) memory.PluginUIDecl {
		return memory.PluginUIDecl{
			Plugin: "fail2ban",
			Scope:  scope,
			Panels: []adminapi.PluginPanel{
				{Key: "bans", Title: "Bans", Columns: []string{"ip", "count"}, Rows: []adminapi.PluginPanelRow{{
					Cells: []string{"192.0.2.1", "5"}, Actions: []adminapi.PluginRowAction{{Action: "unban", Values: map[string]string{"ip": "192.0.2.1"}}},
				}}},
				{Key: "none", Title: "Nothing", Columns: []string{"x"}, Empty: "No entries."},
			},
			Actions: []adminapi.PluginAction{
				{Key: "unban", Label: "Unban", Confirm: "Sure?", Danger: true, Fields: []adminapi.PluginSetting{
					{Key: "ip", Help: "address"}, {Key: "mode", Type: "select", Options: []string{"a", "b"}, Default: "a"}, {Key: "token", Type: "secret"},
				}},
			},
			Run: func(username string, networkID int64, action string, values map[string]string) (string, error) {
				return scope + " " + username + " unbanned " + values["ip"] + " token=" + values["token"], nil
			},
		}
	}
	svc.SetPluginUI(decl("server"))
	svc.SetPluginUI(decl("network"))
	sock := startTestAPIServer(t, svc)
	run := func(stdin string, args ...string) string {
		t.Helper()
		out, _, err := runCLI(t, sock, stdin, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}

	out := run("", "plugin", "ui", "fail2ban")
	for _, want := range []string{"== Bans ==", "IP", "COUNT", "ACTIONS", "192.0.2.1", "unban ip=192.0.2.1", "No entries.", "Actions:", "[danger] confirm: Sure?", "mode=", "select (a|b) default a", "token="} {
		if !strings.Contains(out, want) {
			t.Errorf("plugin ui output missing %q:\n%s", want, out)
		}
	}
	if out := run("", "plugin", "ui", "fail2ban", "-server"); !strings.Contains(out, "== Bans ==") {
		t.Errorf("-server output:\n%s", out)
	}
	if out := run("", "plugin", "ui", "alice", "fail2ban"); !strings.Contains(out, "No panels or actions.") {
		t.Errorf("user scope output:\n%s", out)
	}
	var ui httpapi.PluginUI
	out = run("", "plugin", "ui", "alice", "fail2ban", "-network", "1", "-o", "json")
	if err := json.Unmarshal([]byte(out), &ui); err != nil || len(ui.Panels) != 2 || ui.Actions[0].Scope != "network" {
		t.Fatalf("json ui: %v\n%s", err, out)
	}

	if out := run("", "plugin", "run", "fail2ban", "unban", "ip=192.0.2.1"); !strings.Contains(out, "server  unbanned 192.0.2.1") {
		t.Errorf("server run:\n%s", out)
	}
	out = run("test-secret-token\n", "plugin", "run", "alice", "fail2ban", "unban", "ip=192.0.2.2", "-network", "1", "-stdin", "token", "-o", "json")
	var res httpapi.PluginActionResult
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Message != "network alice unbanned 192.0.2.2 token=test-secret-token" {
		t.Fatalf("json run: %v\n%s", err, out)
	}
	if runs := svc.PluginActionRuns(); len(runs) != 2 || runs[1].NetworkID != 1 || runs[1].Values["mode"] != "a" {
		t.Fatalf("runs = %+v", runs)
	}

	for _, args := range [][]string{
		{"plugin", "ui"},
		{"plugin", "ui", "alice", "fail2ban", "-server"},
		{"plugin", "ui", "fail2ban", "-network", "1"},
		{"plugin", "ui", "a", "b", "c"},
		{"plugin", "ui", "fail2ban", "x=y"},
		{"plugin", "run", "fail2ban"},
		{"plugin", "run", "alice", "fail2ban", "unban", "bogus"},
		{"plugin", "run", "alice", "fail2ban", "unban", "ip=1", "-network", "-1"},
		{"plugin", "run", "fail2ban", "nope"},
		{"plugin", "run", "fail2ban", "unban", "mode=c"},
		{"plugin", "ui", "bob", "fail2ban"},
	} {
		if _, _, err := runCLI(t, sock, "", args...); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
}

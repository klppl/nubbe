package plugin_test

import (
	"context"
	"errors"
	"testing"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

type uiPlugin struct{ last *plugin.UIRequest }

func (p *uiPlugin) Name() string { return "ui" }

func (p *uiPlugin) Actions() []plugin.Action {
	return []plugin.Action{
		{Key: "ban", Label: "Ban", Scope: plugin.ScopeServer, Fields: []plugin.Setting{{Key: "ip"}, {Key: "minutes", Type: plugin.SettingNumber, Default: "15"}}},
		{Key: "ping", Label: "Ping", Scope: plugin.ScopeNetwork},
		{Key: "hello", Label: "Hello"},
	}
}

func (p *uiPlugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	p.last = req
	if key == "ping" {
		return nil, nil
	}
	return &plugin.ActionResult{Message: key + " " + req.Values["ip"] + " " + req.Values["minutes"]}, nil
}

func (p *uiPlugin) Panels(ctx context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeServer {
		return nil, nil
	}
	return []plugin.Panel{{Key: "bans", Columns: []string{"IP"}, Rows: []plugin.PanelRow{{Cells: []string{"192.0.2.1"}, Actions: []plugin.RowAction{{Action: "unban", Values: map[string]string{"ip": "192.0.2.1"}}}}}}}, nil
}

func TestPluginUI(t *testing.T) {
	p := &uiPlugin{}
	env := plugintest.New(t, func() plugin.Plugin { return p }, nil)
	m := env.Manager
	ctx := context.Background()

	if _, _, err := m.PluginUI(ctx, "ui", plugin.UIRequest{Scope: plugin.ScopeServer}); err == nil {
		t.Fatal("server scope allowed without admin")
	}
	panels, actions, err := m.PluginUI(ctx, "ui", plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true})
	if err != nil || len(panels) != 1 || len(actions) != 1 || actions[0].Key != "ban" {
		t.Fatalf("server UI = %v, %v, %v", panels, actions, err)
	}
	_, actions, err = m.PluginUI(ctx, "ui", plugin.UIRequest{Scope: plugin.ScopeUser, User: "u"})
	if err != nil || len(actions) != 1 || actions[0].Key != "hello" {
		t.Fatalf("user UI actions = %v, %v", actions, err)
	}
	if _, _, err := m.PluginUI(ctx, "ui", plugin.UIRequest{Scope: plugin.ScopeNetwork, User: "u"}); err == nil {
		t.Fatal("network scope without network accepted")
	}

	res, err := m.RunAction(ctx, "ui", "ban", plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true, Values: map[string]string{"ip": "192.0.2.1"}})
	if err != nil || res.Message != "ban 192.0.2.1 15" {
		t.Fatalf("RunAction(ban) = %v, %v", res, err)
	}
	if _, err := m.RunAction(ctx, "ui", "ban", plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true, Values: map[string]string{"minutes": "x"}}); err == nil {
		t.Fatal("invalid number accepted")
	}
	if _, err := m.RunAction(ctx, "ui", "ban", plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true, Values: map[string]string{"bogus": "1"}}); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := m.RunAction(ctx, "ui", "ban", plugin.UIRequest{Scope: plugin.ScopeUser, User: "u"}); !errors.Is(err, plugin.ErrUnknownAction) {
		t.Fatalf("server action in user scope: %v", err)
	}
	res, err = m.RunAction(ctx, "ui", "ping", plugin.UIRequest{Scope: plugin.ScopeNetwork, User: "u", Network: "n"})
	if err != nil || res == nil || p.last.Network != "n" {
		t.Fatalf("RunAction(ping) = %v, %v", res, err)
	}

	if err := env.Host.SetSetting(ctx, "u", "", plugin.EnabledKey, "false"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RunAction(ctx, "ui", "hello", plugin.UIRequest{Scope: plugin.ScopeUser, User: "u"}); err == nil {
		t.Fatal("action ran for a user with the plugin disabled")
	}
}

type badActionPlugin struct {
	name    string
	actions []plugin.Action
}

func (p badActionPlugin) Name() string { return p.name }
func (p badActionPlugin) Actions() []plugin.Action {
	return p.actions
}
func (badActionPlugin) RunAction(context.Context, string, *plugin.UIRequest) (*plugin.ActionResult, error) {
	return nil, nil
}

func TestInvalidActionDeclarations(t *testing.T) {
	cases := []struct {
		name    string
		actions []plugin.Action
	}{
		{"space in action key", []plugin.Action{{Key: "a b"}}},
		{"space in field key", []plugin.Action{{Key: "ok", Fields: []plugin.Setting{{Key: "bad key"}}}}},
		{"invalid number default", []plugin.Action{{Key: "ok", Fields: []plugin.Setting{{Key: "n", Type: plugin.SettingNumber, Default: "not-a-number"}}}}},
		{"invalid select default", []plugin.Action{{Key: "ok", Fields: []plugin.Setting{{Key: "s", Type: plugin.SettingSelect, Options: []string{"a", "b"}, Default: "c"}}}}},
		{"multiline text default", []plugin.Action{{Key: "ok", Fields: []plugin.Setting{{Key: "t", Default: "line1\nline2"}}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := plugin.NewRegistry()
			reg.Register(func() plugin.Plugin { return badActionPlugin{name: "badaction", actions: tc.actions} })
			if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "badaction"}}, plugin.Options{Registry: reg}); err == nil {
				t.Fatalf("%s: invalid action declaration accepted", tc.name)
			}
		})
	}
}

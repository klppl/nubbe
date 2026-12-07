package bouncer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/plugin"
)

const pluginUITestName = "test-pluginui"

// pluginUITestPlugin exposes one panel and a few actions in every scope and
// records the requests it receives.
type pluginUITestPlugin struct {
	mu   sync.Mutex
	reqs []plugin.UIRequest
}

var pluginUITestInstance = &pluginUITestPlugin{}

func init() {
	plugin.Register(func() plugin.Plugin { return pluginUITestInstance })
}

func (p *pluginUITestPlugin) Name() string { return pluginUITestName }

func (p *pluginUITestPlugin) Panels(ctx context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, *req)
	p.mu.Unlock()
	return []plugin.Panel{{
		Key:     "scope",
		Title:   "Scope",
		Columns: []string{"scope", "user", "network", "admin"},
		Rows: []plugin.PanelRow{{
			Cells:   []string{string(req.Scope), req.User, req.Network, fmt.Sprint(req.Admin)},
			Actions: []plugin.RowAction{{Action: "echo", Values: map[string]string{"text": "row"}}},
		}},
		Empty: "nothing",
	}}, nil
}

func (p *pluginUITestPlugin) Actions() []plugin.Action {
	fields := []plugin.Setting{
		{Key: "text", Label: "Text"},
		{Key: "n", Type: plugin.SettingNumber},
		{Key: "secret", Type: plugin.SettingSecret, Default: "hidden-default"},
	}
	return []plugin.Action{
		{Key: "echo", Label: "Echo", Fields: fields},
		{Key: "echo", Label: "Echo", Scope: plugin.ScopeNetwork, Fields: fields},
		{Key: "echo", Label: "Echo", Scope: plugin.ScopeServer, Fields: fields, Confirm: "Sure?", Danger: true},
		{Key: "fail", Scope: plugin.ScopeServer},
	}
}

func (p *pluginUITestPlugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	if key == "fail" {
		return nil, errors.New("it broke")
	}
	return &plugin.ActionResult{Message: fmt.Sprintf("%s/%s/%s text=%s n=%s", req.Scope, req.User, req.Network, req.Values["text"], req.Values["n"])}, nil
}

func startPluginUITestServer(t *testing.T) (*Server, adminapi.Service, int64) {
	t.Helper()
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: pluginUITestName}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	svc := srv.AdminService()
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Name: ptr("net"), Addr: ptr("ircs://irc.example.org"), Enabled: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	return srv, svc, n.ID
}

func TestAdminServicePluginUI(t *testing.T) {
	_, svc, netID := startPluginUITestServer(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name      string
		user      string
		networkID int64
		cells     []string
	}{
		{"server", "", 0, []string{"server", "", "", "true"}},
		{"user", testUsername, 0, []string{"user", testUsername, "", "false"}},
		{"network", testUsername, netID, []string{"network", testUsername, "net", "false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ui, err := svc.GetPluginUI(ctx, tc.user, tc.networkID, pluginUITestName)
			if err != nil {
				t.Fatalf("GetPluginUI: %v", err)
			}
			if len(ui.Panels) != 1 || len(ui.Panels[0].Rows) != 1 {
				t.Fatalf("panels = %+v", ui.Panels)
			}
			if got := strings.Join(ui.Panels[0].Rows[0].Cells, ","); got != strings.Join(tc.cells, ",") {
				t.Errorf("cells = %q, want %q", got, tc.cells)
			}
			if ra := ui.Panels[0].Rows[0].Actions; len(ra) != 1 || ra[0].Values["text"] != "row" {
				t.Errorf("row actions = %+v", ra)
			}
			if len(ui.Actions) == 0 || ui.Actions[0].Key != "echo" {
				t.Fatalf("actions = %+v", ui.Actions)
			}
			for _, f := range ui.Actions[0].Fields {
				if f.Scope != "" || f.Type == "" {
					t.Errorf("field %+v: want empty scope and a type", f)
				}
				if f.Key == "secret" && f.Default != "" {
					t.Errorf("secret field default leaked: %q", f.Default)
				}
			}

			msg, err := svc.RunPluginAction(ctx, tc.user, tc.networkID, pluginUITestName, "echo", map[string]string{"text": "hi", "n": " 7 "})
			if err != nil {
				t.Fatalf("RunPluginAction: %v", err)
			}
			want := fmt.Sprintf("%s/%s/%s text=hi n=7", tc.cells[0], tc.cells[1], tc.cells[2])
			if msg != want {
				t.Errorf("message = %q, want %q", msg, want)
			}
		})
	}

	ui, err := svc.GetPluginUI(ctx, "", 0, pluginUITestName)
	if err != nil {
		t.Fatal(err)
	}
	if len(ui.Actions) != 2 || ui.Actions[0].Confirm != "Sure?" || !ui.Actions[0].Danger || ui.Actions[0].Scope != "server" {
		t.Errorf("server actions = %+v", ui.Actions)
	}

	// Errors.
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"unknown plugin", func() error { _, err := svc.GetPluginUI(ctx, "", 0, "nope"); return err }(), adminapi.ErrNotFound},
		{"unknown user", func() error { _, err := svc.GetPluginUI(ctx, "nobody", 0, pluginUITestName); return err }(), adminapi.ErrNotFound},
		{"unknown network", func() error { _, err := svc.GetPluginUI(ctx, testUsername, netID+100, pluginUITestName); return err }(), adminapi.ErrNotFound},
		{"server with network", func() error { _, err := svc.GetPluginUI(ctx, "", netID, pluginUITestName); return err }(), adminapi.ErrInvalid},
		{"unknown action", func() error {
			_, err := svc.RunPluginAction(ctx, testUsername, 0, pluginUITestName, "nope", nil)
			return err
		}(), adminapi.ErrNotFound},
		{"invalid value", func() error {
			_, err := svc.RunPluginAction(ctx, testUsername, 0, pluginUITestName, "echo", map[string]string{"n": "x"})
			return err
		}(), adminapi.ErrInvalid},
		{"unknown field", func() error {
			_, err := svc.RunPluginAction(ctx, testUsername, 0, pluginUITestName, "echo", map[string]string{"zzz": "x"})
			return err
		}(), adminapi.ErrInvalid},
		{"plugin error", func() error {
			_, err := svc.RunPluginAction(ctx, "", 0, pluginUITestName, "fail", nil)
			return err
		}(), adminapi.ErrInvalid},
	} {
		if !errors.Is(tc.err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, tc.err, tc.want)
		}
	}

	// Disabled plugins have no UI.
	if err := svc.SetUserPluginEnabled(ctx, testUsername, 0, pluginUITestName, ptr(false)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetPluginUI(ctx, testUsername, netID, pluginUITestName); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("GetPluginUI on disabled plugin: err = %v, want invalid", err)
	}
}

func TestAdminServicePluginUINoPlugins(t *testing.T) {
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	_, err := srv.AdminService().GetPluginUI(context.Background(), "", 0, "x")
	if !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("err = %v, want invalid", err)
	}
}

func TestService_pluginUI(t *testing.T) {
	srv, svc, _ := startPluginUITestServer(t)
	u := srv.getUser(testUsername)
	if _, err := svc.CreateUser(context.Background(), "boss", adminapi.UserParams{Password: ptr(testPassword), Admin: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	boss := srv.getUser("boss")
	run := func(u *user, line string) string {
		t.Helper()
		out, err := runServiceAs(t, srv, u, line)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		return strings.Join(out, "\n")
	}

	out := run(u, "plugin ui "+pluginUITestName)
	for _, want := range []string{"== Scope ==", "scope | user | network | admin", "user | " + testUsername + " |  | false [echo text=row]", "action echo (Echo)", "text=<text> Text", "n=<number>", "secret=<secret>"} {
		if !strings.Contains(out, want) {
			t.Errorf("plugin ui missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hidden-default") {
		t.Error("secret default leaked")
	}
	if out := run(u, "plugin ui "+pluginUITestName+" -network net"); !strings.Contains(out, "network | "+testUsername+" | net") {
		t.Errorf("plugin ui -network:\n%s", out)
	}
	if out := run(u, "plugin run "+pluginUITestName+" echo text=a n=3 -network net"); out != "network/"+testUsername+"/net text=a n=3" {
		t.Errorf("plugin run = %q", out)
	}

	// Server scope: administrators only, confirmation with -yes.
	if out := run(boss, "plugin ui "+pluginUITestName+" -server"); !strings.Contains(out, "server |  |  | true") || !strings.Contains(out, "[danger] [needs -yes: Sure?]") {
		t.Errorf("plugin ui -server:\n%s", out)
	}
	if _, err := runServiceAs(t, srv, boss, "plugin run "+pluginUITestName+" echo -server"); err == nil || !strings.Contains(err.Error(), "Sure?") {
		t.Errorf("run without -yes: %v", err)
	}
	if out := run(boss, "plugin run "+pluginUITestName+" echo text=x -server -yes"); out != "server// text=x n=" {
		t.Errorf("plugin run -server = %q", out)
	}

	for _, line := range []string{
		"plugin ui",
		"plugin ui nope",
		"plugin ui " + pluginUITestName + " -server",
		"plugin ui " + pluginUITestName + " -network nope",
		"plugin run " + pluginUITestName,
		"plugin run " + pluginUITestName + " nope",
		"plugin run " + pluginUITestName + " echo n=many",
		"plugin run " + pluginUITestName + " echo bogus",
		"plugin run " + pluginUITestName + " echo zzz=1",
		"plugin run " + pluginUITestName + " echo text=a text=b", // not a list
		"plugin run " + pluginUITestName + " echo -server -yes",
	} {
		if _, err := runServiceAs(t, srv, u, line); err == nil {
			t.Errorf("%q: expected an error", line)
		}
	}
}

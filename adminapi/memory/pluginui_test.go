package memory

import (
	"context"
	"errors"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
)

func TestPluginUI(t *testing.T) {
	ctx := context.Background()
	s := New(Options{BcryptCost: bcrypt.MinCost, UserPlugins: testPluginDecls})
	if _, err := s.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("test-password")}); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org")})
	if err != nil {
		t.Fatal(err)
	}

	s.SetPluginUI(PluginUIDecl{
		Plugin: "ignore",
		Scope:  "network",
		Panels: []adminapi.PluginPanel{{Key: "masks", Columns: []string{"mask"}, Rows: []adminapi.PluginPanelRow{{
			Cells:   []string{"spammer"},
			Actions: []adminapi.PluginRowAction{{Action: "remove", Values: map[string]string{"mask": "spammer"}}},
		}}}},
		Actions: []adminapi.PluginAction{
			{Key: "remove", Label: "Remove", Fields: []adminapi.PluginSetting{{Key: "mask"}}},
			{Key: "count", Fields: []adminapi.PluginSetting{{Key: "n", Type: "number"}, {Key: "pw", Type: "secret", Default: "x"}}},
		},
	})
	s.SetPluginUI(PluginUIDecl{
		Plugin:  "fail2ban",
		Scope:   "server",
		Actions: []adminapi.PluginAction{{Key: "unban", Fields: []adminapi.PluginSetting{{Key: "ip"}}}},
		Run: func(username string, networkID int64, action string, values map[string]string) (string, error) {
			if values["ip"] == "" {
				return "", errors.New("ip required")
			}
			return "Unbanned " + values["ip"], nil
		},
	})

	ui, err := s.GetPluginUI(ctx, "alice", n.ID, "ignore")
	if err != nil {
		t.Fatal(err)
	}
	if len(ui.Panels) != 1 || len(ui.Actions) != 2 || ui.Actions[0].Scope != "network" || ui.Actions[1].Fields[1].Default != "" || ui.Actions[0].Fields[0].Type != "text" {
		t.Fatalf("ui = %+v", ui)
	}
	// Returned data is a copy.
	ui.Panels[0].Rows[0].Actions[0].Values["mask"] = "changed"
	ui, _ = s.GetPluginUI(ctx, "alice", n.ID, "ignore")
	if ui.Panels[0].Rows[0].Actions[0].Values["mask"] != "spammer" {
		t.Error("GetPluginUI returned shared data")
	}

	// Other scopes have no panels.
	if ui, err := s.GetPluginUI(ctx, "alice", 0, "ignore"); err != nil || len(ui.Panels)+len(ui.Actions) != 0 {
		t.Errorf("user scope = %+v, %v", ui, err)
	}

	msg, err := s.RunPluginAction(ctx, "alice", n.ID, "ignore", "remove", map[string]string{"mask": "spammer"})
	if err != nil || msg != "Remove: done." {
		t.Errorf("RunPluginAction = %q, %v", msg, err)
	}
	msg, err = s.RunPluginAction(ctx, "", 0, "fail2ban", "unban", map[string]string{"ip": "192.0.2.1"})
	if err != nil || msg != "Unbanned 192.0.2.1" {
		t.Errorf("RunPluginAction server = %q, %v", msg, err)
	}
	runs := s.PluginActionRuns()
	if len(runs) != 2 || runs[0].Values["mask"] != "spammer" || runs[1].Username != "" {
		t.Errorf("runs = %+v", runs)
	}

	for name, err := range map[string]error{
		"unknown plugin":  func() error { _, err := s.GetPluginUI(ctx, "alice", 0, "nope"); return err }(),
		"unknown user":    func() error { _, err := s.GetPluginUI(ctx, "bob", 0, "ignore"); return err }(),
		"unknown network": func() error { _, err := s.GetPluginUI(ctx, "alice", 99, "ignore"); return err }(),
		"unknown action":  func() error { _, err := s.RunPluginAction(ctx, "alice", n.ID, "ignore", "nope", nil); return err }(),
		"server w/ net":   func() error { _, err := s.GetPluginUI(ctx, "", n.ID, "fail2ban"); return err }(),
		"bad number": func() error {
			_, err := s.RunPluginAction(ctx, "alice", n.ID, "ignore", "count", map[string]string{"n": "x"})
			return err
		}(),
		"unknown field": func() error {
			_, err := s.RunPluginAction(ctx, "alice", n.ID, "ignore", "remove", map[string]string{"x": "1"})
			return err
		}(),
		"run error":       func() error { _, err := s.RunPluginAction(ctx, "", 0, "fail2ban", "unban", nil); return err }(),
		"opt-in disabled": func() error { _, err := s.GetPluginUI(ctx, "alice", 0, "auth"); return err }(),
		"no plugins at all": func() error {
			_, err := New(Options{BcryptCost: bcrypt.MinCost}).GetPluginUI(ctx, "", 0, "x")
			return err
		}(),
	} {
		want := adminapi.ErrInvalid
		switch name {
		case "unknown plugin", "unknown user", "unknown network", "unknown action":
			want = adminapi.ErrNotFound
		}
		if !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", name, err, want)
		}
	}
}

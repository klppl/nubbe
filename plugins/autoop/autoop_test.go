package autoop

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestMaskValidationAntiSpoofing(t *testing.T) {
	bad := []string{
		"alice",
		"alice!*@*",
		"*!*@*",
		"*!*@*.*",
		"*!*@?.?",
		"alice@example.net",
		"alice!user",
		"!user@example.net",
		"alice!@example.net",
		"alice!user@",
	}
	for _, m := range bad {
		if _, err := validateHostMask(m); err == nil {
			t.Errorf("validateHostMask(%q) succeeded, want rejection", m)
		}
	}

	good := []string{
		"*!alice@alice.example.net",
		"bob!~bob@2001:db8::1",
		"*!*@*.staff.example.org",
	}
	for _, m := range good {
		if _, err := validateHostMask(m); err != nil {
			t.Errorf("validateHostMask(%q) failed: %v", m, err)
		}
	}
}

func TestAutoOpAndAutoVoiceFlow(t *testing.T) {
	env := plugintest.New(t, New, nil)
	env.Backend.NetworkNames["me"] = []string{"libera"}
	env.Connected("me", "libera", "opbot")
	ctx := context.Background()

	// Add op rule for #ops and voice rule for #help.
	if _, err := env.Command("me", "libera", false, "autoop", "add", "*!alice@alice.example.net", "#ops", "op"); err != nil {
		t.Fatalf("autoop add op: %v", err)
	}
	if _, err := env.Command("me", "libera", false, "autoop", "add", "*!bob@*.staff.example.net", "#help", "voice"); err != nil {
		t.Fatalf("autoop add voice: %v", err)
	}
	// Spoofable mask rejected by command.
	if _, err := env.Command("me", "libera", false, "autoop", "add", "alice!*@*", "#ops", "op"); err == nil {
		t.Fatal("expected wildcard host mask to be rejected")
	}

	// Before we have op in #ops, joining does not send MODE.
	env.Upstream("me", "libera", ":alice!alice@alice.example.net JOIN #ops")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("expected no MODE when not op, got %+v", sent)
	}

	// Receive 353 RPL_NAMREPLY showing us as @opbot in #ops and #help.
	env.Upstream("me", "libera", ":irc.example 353 opbot = #ops :@opbot carol")
	env.Upstream("me", "libera", ":irc.example 353 opbot = #help :@opbot")

	// Spoofed nick from wrong host must NOT get opped.
	env.Upstream("me", "libera", ":alice!evil@attacker.example JOIN #ops")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("spoofed host was opped: %+v", sent)
	}

	// Matching host joins #ops -> MODE #ops +o alice2.
	env.Upstream("me", "libera", ":alice2!alice@alice.example.net JOIN #ops")
	sent := env.Backend.Sent()
	if len(sent) != 1 || sent[0].Msg.Command != "MODE" || strings.Join(sent[0].Msg.Params, " ") != "#ops +o alice2" {
		t.Fatalf("expected MODE #ops +o alice2, got %+v", sent)
	}

	// Matching voice host joins #help -> MODE #help +v bob.
	env.Upstream("me", "libera", ":bob!bob@ny.staff.example.net JOIN #help")
	sent = env.Backend.Sent()
	if len(sent) != 1 || sent[0].Msg.Command != "MODE" || strings.Join(sent[0].Msg.Params, " ") != "#help +v bob" {
		t.Fatalf("expected MODE #help +v bob, got %+v", sent)
	}

	// Matching host joins wrong channel (#help for alice) -> no MODE.
	env.Upstream("me", "libera", ":alice!alice@alice.example.net JOIN #help")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("wrong channel triggered MODE: %+v", sent)
	}

	// Losing op via MODE -o stops auto-op.
	env.Upstream("me", "libera", ":chanserv!s@s MODE #ops -o opbot")
	env.Upstream("me", "libera", ":alice!alice@alice.example.net JOIN #ops")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("sent MODE after losing op: %+v", sent)
	}

	// Panels and RunAction.
	panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{
		Scope:   plugin.ScopeNetwork,
		User:    "me",
		Network: "libera",
	})
	if err != nil || len(panels) != 1 || len(panels[0].Rows) != 2 || len(actions) != 2 {
		t.Fatalf("PluginUI = %+v, %+v, %v", panels, actions, err)
	}
	if _, err := env.Manager.RunAction(ctx, pluginName, "remove-rule", plugin.UIRequest{
		Scope:   plugin.ScopeNetwork,
		User:    "me",
		Network: "libera",
		Values:  map[string]string{"mask": "*!alice@alice.example.net"},
	}); err != nil {
		t.Fatalf("remove-rule: %v", err)
	}
}

type trailingHook struct {
	heldEvent **plugin.MessageEvent
}

func (trailingHook) Name() string { return "trailing" }

func (p trailingHook) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev.Msg.Command == "JOIN" {
		*p.heldEvent = ev
	}
	return plugin.Continue
}

func TestAutoOpDelayedMode(t *testing.T) {
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.delayUnitFn = func(secs int) time.Duration { return time.Duration(secs) * 50 * time.Millisecond }
		return p
	}
	var joinEvent *plugin.MessageEvent
	reg := plugin.NewRegistry()
	reg.Register(factory)
	reg.Register(func() plugin.Plugin { return trailingHook{heldEvent: &joinEvent} })
	m, err := plugin.NewManager([]plugin.PluginConfig{{Name: pluginName}, {Name: "trailing"}}, plugin.Options{
		Registry: reg,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	backend := plugintest.NewBackend()
	m.SetBackend(backend)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := m.Init(ctx); err != nil {
		t.Fatal(err)
	}
	env := &plugintest.Env{Manager: m, Backend: backend, Host: m.HostFor(pluginName), Name: pluginName}
	env.Backend.NetworkNames["me"] = []string{"libera"}
	env.Connected("me", "libera", "opbot")

	if err := env.Host.SetSetting(ctx, "me", "libera", KeyDelay, "2"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Command("me", "libera", false, "autoop", "add", "*!alice@alice.example.net", "#ops", "op"); err != nil {
		t.Fatal(err)
	}
	env.Upstream("me", "libera", ":irc.example 353 opbot = #ops :@opbot")
	env.Upstream("me", "libera", ":alice!alice@alice.example.net JOIN #ops")
	if joinEvent == nil || joinEvent.Host != m.HostFor("trailing") {
		t.Fatal("JOIN did not reach the trailing plugin")
	}
	if err := m.HostFor("trailing").SetSetting(ctx, "me", "libera", plugin.EnabledKey, "false"); err != nil {
		t.Fatal(err)
	}

	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("delayed mode fired immediately: %+v", sent)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if sent := env.Backend.Sent(); len(sent) == 1 && sent[0].Msg.Command == "MODE" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for delayed MODE")
}

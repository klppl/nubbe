package plugin

import (
	"context"
	"slices"
	"testing"
)

type opsTestPlugin struct {
	name      string
	panicHook bool
}

func (p *opsTestPlugin) Name() string { return p.name }

func (p *opsTestPlugin) OnUpstreamMessage(_ context.Context, _ *MessageEvent) Verdict {
	if p.panicHook {
		panic("boom")
	}
	return Continue
}

func (p *opsTestPlugin) OnUpstreamConnected(_ context.Context, _ *ConnEvent)      {}
func (p *opsTestPlugin) OnUpstreamDisconnected(_ context.Context, _ *ConnEvent)   {}
func (p *opsTestPlugin) OnDownstreamConnected(_ context.Context, _ *ConnEvent)    {}
func (p *opsTestPlugin) OnDownstreamDisconnected(_ context.Context, _ *ConnEvent) {}

func (p *opsTestPlugin) Commands() []Command {
	return []Command{
		{
			Name:    "ops test",
			Usage:   "",
			Desc:    "test command",
			Handler: func(context.Context, *CommandContext, []string) error { return nil },
		},
	}
}

func TestManagerPluginInfos(t *testing.T) {
	var nilMgr *Manager
	if infos := nilMgr.PluginInfos(); infos != nil {
		t.Fatalf("nil manager PluginInfos() = %v, want nil", infos)
	}

	reg := NewRegistry()
	reg.Register(func() Plugin { return &opsTestPlugin{name: "ops-demo", panicHook: true} })

	emptyMgr, err := NewManager(nil, Options{Registry: reg})
	if err != nil {
		t.Fatalf("NewManager(nil): %v", err)
	}
	if infos := emptyMgr.PluginInfos(); infos != nil {
		t.Fatalf("empty manager PluginInfos() = %v, want nil", infos)
	}

	mgr, err := NewManager([]PluginConfig{{Name: "ops-demo"}}, Options{
		Registry:  reg,
		MaxPanics: 2,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	infos := mgr.PluginInfos()
	if len(infos) != 1 {
		t.Fatalf("len(PluginInfos()) = %d, want 1", len(infos))
	}
	got := infos[0]
	if got.Name != "ops-demo" {
		t.Errorf("Name = %q, want ops-demo", got.Name)
	}
	if wantHooks := []string{"upstream-message", "connection"}; !slices.Equal(got.Hooks, wantHooks) {
		t.Errorf("Hooks = %v, want %v", got.Hooks, wantHooks)
	}
	if wantCmds := []string{"ops test"}; !slices.Equal(got.Commands, wantCmds) {
		t.Errorf("Commands = %v, want %v", got.Commands, wantCmds)
	}
	if got.Disabled {
		t.Errorf("Disabled = true before panics, want false")
	}

	// Mutating returned slices must not affect subsequent calls.
	got.Hooks[0] = "mutated"
	got.Commands[0] = "mutated"
	infos2 := mgr.PluginInfos()
	if infos2[0].Hooks[0] != "upstream-message" || infos2[0].Commands[0] != "ops test" {
		t.Errorf("returned slices were not cloned: %+v", infos2[0])
	}

	// Trigger MaxPanics to disable the plugin.
	mgr.UpstreamMessage(context.Background(), &MessageEvent{})
	mgr.UpstreamMessage(context.Background(), &MessageEvent{})
	infos3 := mgr.PluginInfos()
	if !infos3[0].Disabled {
		t.Errorf("Disabled = false after exceeding MaxPanics, want true")
	}
}

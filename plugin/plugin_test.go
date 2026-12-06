package plugin_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

type basePlugin struct {
	name string
}

func (p *basePlugin) Name() string { return p.name }

type configurablePlugin struct {
	basePlugin
	cfg map[string][]string
	err error
}

func (p *configurablePlugin) Configure(cfg map[string][]string) error {
	p.cfg = cfg
	return p.err
}

type msgHookPlugin struct {
	basePlugin
	onUpstreamMsg   func(context.Context, *plugin.MessageEvent) plugin.Verdict
	onUpstreamSend  func(context.Context, *plugin.MessageEvent) plugin.Verdict
	onDownstreamSnd func(context.Context, *plugin.MessageEvent) plugin.Verdict
	onDownstreamMsg func(context.Context, *plugin.MessageEvent) plugin.Verdict
}

func (p *msgHookPlugin) OnUpstreamMessage(ctx context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if p.onUpstreamMsg != nil {
		return p.onUpstreamMsg(ctx, ev)
	}
	return plugin.Continue
}

func (p *msgHookPlugin) OnUpstreamSend(ctx context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if p.onUpstreamSend != nil {
		return p.onUpstreamSend(ctx, ev)
	}
	return plugin.Continue
}

func (p *msgHookPlugin) OnDownstreamSend(ctx context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if p.onDownstreamSnd != nil {
		return p.onDownstreamSnd(ctx, ev)
	}
	return plugin.Continue
}

func (p *msgHookPlugin) OnDownstreamMessage(ctx context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if p.onDownstreamMsg != nil {
		return p.onDownstreamMsg(ctx, ev)
	}
	return plugin.Continue
}

type connHookPlugin struct {
	basePlugin
	onUpConn   func(context.Context, *plugin.ConnEvent)
	onUpDisc   func(context.Context, *plugin.ConnEvent)
	onDownConn func(context.Context, *plugin.ConnEvent)
	onDownDisc func(context.Context, *plugin.ConnEvent)
}

func (p *connHookPlugin) OnUpstreamConnected(ctx context.Context, ev *plugin.ConnEvent) {
	if p.onUpConn != nil {
		p.onUpConn(ctx, ev)
	}
}

func (p *connHookPlugin) OnUpstreamDisconnected(ctx context.Context, ev *plugin.ConnEvent) {
	if p.onUpDisc != nil {
		p.onUpDisc(ctx, ev)
	}
}

func (p *connHookPlugin) OnDownstreamConnected(ctx context.Context, ev *plugin.ConnEvent) {
	if p.onDownConn != nil {
		p.onDownConn(ctx, ev)
	}
}

func (p *connHookPlugin) OnDownstreamDisconnected(ctx context.Context, ev *plugin.ConnEvent) {
	if p.onDownDisc != nil {
		p.onDownDisc(ctx, ev)
	}
}

type cmdPlugin struct {
	basePlugin
	cmds []plugin.Command
}

func (p *cmdPlugin) Commands() []plugin.Command { return p.cmds }

func newBufferLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

func assertPanics(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected panic, got none", name)
		}
	}()
	fn()
}

func TestRegistryRegistrationAndDuplicates(t *testing.T) {
	reg := plugin.NewRegistry()

	assertPanics(t, "nil factory", func() {
		reg.Register(nil)
	})
	assertPanics(t, "nil plugin", func() {
		reg.Register(func() plugin.Plugin { return nil })
	})
	assertPanics(t, "empty name", func() {
		reg.Register(func() plugin.Plugin { return &basePlugin{name: ""} })
	})

	reg.Register(func() plugin.Plugin { return &basePlugin{name: "zeta"} })
	reg.Register(func() plugin.Plugin { return &basePlugin{name: "alpha"} })

	assertPanics(t, "duplicate name", func() {
		reg.Register(func() plugin.Plugin { return &basePlugin{name: "alpha"} })
	})

	want := []string{"alpha", "zeta"}
	if got := reg.Registered(); !slices.Equal(got, want) {
		t.Fatalf("Registered() = %v, want %v", got, want)
	}
}

func TestNilManagerSafe(t *testing.T) {
	var m *plugin.Manager
	ctx := context.Background()
	ev := &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Msg:     irc.MustParseMessage("PRIVMSG #test :hi"),
	}
	cev := &plugin.ConnEvent{User: "alice", Network: "libera"}

	if got := m.UpstreamMessage(ctx, ev); got != plugin.Continue {
		t.Fatalf("UpstreamMessage = %v, want Continue", got)
	}
	if got := m.UpstreamSend(ctx, ev); got != plugin.Continue {
		t.Fatalf("UpstreamSend = %v, want Continue", got)
	}
	if got := m.DownstreamSend(ctx, ev); got != plugin.Continue {
		t.Fatalf("DownstreamSend = %v, want Continue", got)
	}
	if got := m.DownstreamMessage(ctx, ev); got != plugin.Continue {
		t.Fatalf("DownstreamMessage = %v, want Continue", got)
	}
	m.UpstreamConnected(ctx, cev)
	m.UpstreamDisconnected(ctx, cev)
	m.DownstreamConnected(ctx, cev)
	m.DownstreamDisconnected(ctx, cev)

	if cmds := m.Commands(); cmds != nil {
		t.Fatalf("Commands() = %v, want nil", cmds)
	}
	if names := m.Plugins(); names != nil {
		t.Fatalf("Plugins() = %v, want nil", names)
	}
	if m.IsDisabled("anything") {
		t.Fatalf("IsDisabled = true, want false")
	}
}

func TestOrderingAndDropShortCircuit(t *testing.T) {
	reg := plugin.NewRegistry()
	var order []string

	// Register in reverse order to prove configured order wins.
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "third"},
			onUpstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				order = append(order, "third")
				return plugin.Continue
			},
		}
	})
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "second"},
			onUpstreamMsg: func(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
				order = append(order, "second")
				if ev.Msg.Trailing() == "drop-me" {
					return plugin.Drop
				}
				return plugin.Continue
			},
		}
	})
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "first"},
			onUpstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				order = append(order, "first")
				return plugin.Continue
			},
		}
	})

	m, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "first"},
		{Name: "second"},
		{Name: "third"},
	}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	if got, want := m.Plugins(), []string{"first", "second", "third"}; !slices.Equal(got, want) {
		t.Fatalf("Plugins() = %v, want %v", got, want)
	}

	ctx := context.Background()
	ev := &plugin.MessageEvent{Msg: irc.MustParseMessage("PRIVMSG #chan :hello")}
	if got := m.UpstreamMessage(ctx, ev); got != plugin.Continue {
		t.Fatalf("UpstreamMessage(hello) = %v, want Continue", got)
	}
	if want := []string{"first", "second", "third"}; !slices.Equal(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}

	order = nil
	evDrop := &plugin.MessageEvent{Msg: irc.MustParseMessage("PRIVMSG #chan :drop-me")}
	if got := m.UpstreamMessage(ctx, evDrop); got != plugin.Drop {
		t.Fatalf("UpstreamMessage(drop-me) = %v, want Drop", got)
	}
	if want := []string{"first", "second"}; !slices.Equal(order, want) {
		t.Fatalf("order after Drop = %v, want %v", order, want)
	}
}

func TestAllMessageHooksDropAndContinue(t *testing.T) {
	reg := plugin.NewRegistry()
	var calls []string

	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "dropper"},
			onUpstreamSend: func(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
				calls = append(calls, "up-send")
				if ev.Msg.Trailing() == "block" {
					return plugin.Drop
				}
				return plugin.Continue
			},
			onDownstreamSnd: func(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
				calls = append(calls, "down-send")
				if ev.Msg.Trailing() == "block" {
					return plugin.Drop
				}
				return plugin.Continue
			},
			onDownstreamMsg: func(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
				calls = append(calls, "down-msg")
				if ev.Msg.Trailing() == "block" {
					return plugin.Drop
				}
				return plugin.Continue
			},
		}
	})
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "observer"},
			onUpstreamSend: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				calls = append(calls, "observer-up-send")
				return plugin.Continue
			},
			onDownstreamSnd: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				calls = append(calls, "observer-down-send")
				return plugin.Continue
			},
			onDownstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				calls = append(calls, "observer-down-msg")
				return plugin.Continue
			},
		}
	})

	m, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "dropper"},
		{Name: "observer"},
	}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	block := func() *plugin.MessageEvent {
		return &plugin.MessageEvent{Msg: irc.MustParseMessage("PRIVMSG #c :block")}
	}
	pass := func() *plugin.MessageEvent {
		return &plugin.MessageEvent{Msg: irc.MustParseMessage("PRIVMSG #c :ok")}
	}

	if m.UpstreamSend(ctx, block()) != plugin.Drop {
		t.Fatal("UpstreamSend should Drop")
	}
	if m.DownstreamSend(ctx, block()) != plugin.Drop {
		t.Fatal("DownstreamSend should Drop")
	}
	if m.DownstreamMessage(ctx, block()) != plugin.Drop {
		t.Fatal("DownstreamMessage should Drop")
	}
	if want := []string{"up-send", "down-send", "down-msg"}; !slices.Equal(calls, want) {
		t.Fatalf("calls on Drop = %v, want %v", calls, want)
	}

	calls = nil
	if m.UpstreamSend(ctx, pass()) != plugin.Continue {
		t.Fatal("UpstreamSend should Continue")
	}
	if m.DownstreamSend(ctx, pass()) != plugin.Continue {
		t.Fatal("DownstreamSend should Continue")
	}
	if m.DownstreamMessage(ctx, pass()) != plugin.Continue {
		t.Fatal("DownstreamMessage should Continue")
	}
	want := []string{
		"up-send", "observer-up-send",
		"down-send", "observer-down-send",
		"down-msg", "observer-down-msg",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls on Continue = %v, want %v", calls, want)
	}
}

func TestMessageEventCopyOnWrite(t *testing.T) {
	orig := irc.MustParseMessage("@time=2026-01-01T00:00:00Z :nick!u@h PRIVMSG #chan :original")
	ev := &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Msg:     orig,
	}

	m1 := ev.Mutable()
	if m1 == orig {
		t.Fatal("Mutable() returned original pointer; expected a copy")
	}
	if ev.Msg != m1 {
		t.Fatal("ev.Msg was not updated to the copy")
	}
	m1.Params[1] = "rewritten"
	m1.Tags["custom"] = "1"

	// Subsequent Mutable() call must reuse the same copy without re-copying.
	m2 := ev.Mutable()
	if m2 != m1 {
		t.Fatal("second Mutable() call allocated a new copy; expected reuse")
	}

	// Original message must remain untouched.
	if orig.Params[1] != "original" {
		t.Fatalf("original message params mutated: %q", orig.Params[1])
	}
	if _, ok := orig.Tags["custom"]; ok {
		t.Fatal("original message tags mutated")
	}

	// Replacing ev.Msg directly with another shared message causes next Mutable() to copy again.
	other := irc.MustParseMessage("PRIVMSG #chan :other")
	ev.Msg = other
	m3 := ev.Mutable()
	if m3 == other {
		t.Fatal("Mutable() did not copy after direct ev.Msg replacement")
	}
	m3.Params[1] = "mutated-other"
	if other.Params[1] != "other" {
		t.Fatalf("replacement message mutated in place: %q", other.Params[1])
	}

	// Nil safety.
	var nilEv *plugin.MessageEvent
	if nilEv.Mutable() != nil {
		t.Fatal("nil MessageEvent.Mutable() != nil")
	}
	if (&plugin.MessageEvent{}).Mutable() != nil {
		t.Fatal("nil Msg Mutable() != nil")
	}
}

func TestMessageMutationFlowsAcrossPlugins(t *testing.T) {
	reg := plugin.NewRegistry()
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "rewriter"},
			onUpstreamMsg: func(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
				msg := ev.Mutable()
				msg.Params[1] = strings.ToUpper(msg.Params[1])
				return plugin.Continue
			},
		}
	})
	var seen string
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "reader"},
			onUpstreamMsg: func(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
				seen = ev.Msg.Params[1]
				return plugin.Continue
			},
		}
	})

	m, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "rewriter"},
		{Name: "reader"},
	}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	orig := irc.MustParseMessage("PRIVMSG #chan :hello")
	ev := &plugin.MessageEvent{Msg: orig}
	if m.UpstreamMessage(context.Background(), ev) != plugin.Continue {
		t.Fatal("expected Continue")
	}
	if seen != "HELLO" || ev.Msg.Params[1] != "HELLO" {
		t.Fatalf("seen=%q ev.Msg=%q, want HELLO", seen, ev.Msg.Params[1])
	}
	if orig.Params[1] != "hello" {
		t.Fatalf("orig mutated to %q", orig.Params[1])
	}
}

func TestPanicRecoveryAndAutoDisable(t *testing.T) {
	reg := plugin.NewRegistry()
	var buggyCalls, healthyCalls int

	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "buggy"},
			onUpstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				buggyCalls++
				panic("boom")
			},
		}
	})
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "healthy"},
			onUpstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				healthyCalls++
				return plugin.Continue
			},
		}
	})

	logger, logBuf := newBufferLogger()
	m, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "buggy"},
		{Name: "healthy"},
	}, plugin.Options{
		Registry:  reg,
		Logger:    logger,
		MaxPanics: 3,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	ev := &plugin.MessageEvent{Msg: irc.MustParseMessage("PRIVMSG #chan :hi")}

	for i := 0; i < 6; i++ {
		if got := m.UpstreamMessage(ctx, ev); got != plugin.Continue {
			t.Fatalf("iteration %d: got %v, want Continue", i, got)
		}
	}

	if buggyCalls != 3 {
		t.Fatalf("buggyCalls = %d, want 3 (auto-disabled after MaxPanics=3)", buggyCalls)
	}
	if healthyCalls != 6 {
		t.Fatalf("healthyCalls = %d, want 6", healthyCalls)
	}
	if !m.IsDisabled("buggy") {
		t.Fatal("expected buggy to be disabled")
	}
	if m.IsDisabled("healthy") {
		t.Fatal("expected healthy not to be disabled")
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "plugin panicked") {
		t.Fatalf("expected panic log entry, got:\n%s", logs)
	}
	if !strings.Contains(logs, "disabling plugin after repeated panics") {
		t.Fatalf("expected disable log entry, got:\n%s", logs)
	}
}

func TestDefaultMaxPanics(t *testing.T) {
	reg := plugin.NewRegistry()
	var calls int
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "panicker"},
			onUpstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				calls++
				panic("fail")
			},
		}
	})

	logger, _ := newBufferLogger()
	m, err := plugin.NewManager([]plugin.PluginConfig{{Name: "panicker"}}, plugin.Options{
		Registry: reg,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	ev := &plugin.MessageEvent{Msg: irc.MustParseMessage("PING :1")}
	for i := 0; i < plugin.DefaultMaxPanics+5; i++ {
		m.UpstreamMessage(ctx, ev)
	}
	if calls != plugin.DefaultMaxPanics {
		t.Fatalf("calls = %d, want DefaultMaxPanics (%d)", calls, plugin.DefaultMaxPanics)
	}
	if !m.IsDisabled("panicker") {
		t.Fatal("expected panicker to be disabled")
	}
}

func TestConnectionHooksAndPanicRecovery(t *testing.T) {
	reg := plugin.NewRegistry()
	var events []string

	reg.Register(func() plugin.Plugin {
		return &connHookPlugin{
			basePlugin: basePlugin{name: "flaky-conn"},
			onUpConn:   func(_ context.Context, _ *plugin.ConnEvent) { panic("up-conn") },
			onUpDisc:   func(_ context.Context, _ *plugin.ConnEvent) { panic("up-disc") },
			onDownConn: func(_ context.Context, _ *plugin.ConnEvent) { panic("down-conn") },
			onDownDisc: func(_ context.Context, _ *plugin.ConnEvent) { panic("down-disc") },
		}
	})
	reg.Register(func() plugin.Plugin {
		return &connHookPlugin{
			basePlugin: basePlugin{name: "good-conn"},
			onUpConn:   func(_ context.Context, ev *plugin.ConnEvent) { events = append(events, "up-conn:"+ev.Network) },
			onUpDisc:   func(_ context.Context, ev *plugin.ConnEvent) { events = append(events, "up-disc:"+ev.Network) },
			onDownConn: func(_ context.Context, ev *plugin.ConnEvent) { events = append(events, "down-conn:"+ev.User) },
			onDownDisc: func(_ context.Context, ev *plugin.ConnEvent) { events = append(events, "down-disc:"+ev.User) },
		}
	})

	logger, _ := newBufferLogger()
	m, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "flaky-conn"},
		{Name: "good-conn"},
	}, plugin.Options{
		Registry:  reg,
		Logger:    logger,
		MaxPanics: 2,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	cev := &plugin.ConnEvent{User: "alice", Network: "libera"}
	m.UpstreamConnected(ctx, cev)
	m.UpstreamDisconnected(ctx, cev)
	if !m.IsDisabled("flaky-conn") {
		t.Fatal("expected flaky-conn disabled after 2 panics")
	}
	m.DownstreamConnected(ctx, cev)
	m.DownstreamDisconnected(ctx, cev)

	want := []string{"up-conn:libera", "up-disc:libera", "down-conn:alice", "down-disc:alice"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

func TestCommandsAggregationAndPanicIsolation(t *testing.T) {
	reg := plugin.NewRegistry()
	var replies []string

	reg.Register(func() plugin.Plugin {
		return &cmdPlugin{
			basePlugin: basePlugin{name: "alpha"},
			cmds: []plugin.Command{
				{
					Name:  "ping",
					Usage: "ping [text]",
					Desc:  "reply pong",
					Handler: func(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
						cmdCtx.Reply("pong " + strings.Join(args, " "))
						return nil
					},
				},
			},
		}
	})
	reg.Register(func() plugin.Plugin {
		return &cmdPlugin{
			basePlugin: basePlugin{name: "beta"},
			cmds: []plugin.Command{
				{
					Name:  "explode",
					Admin: true,
					Desc:  "always panics",
					Handler: func(_ context.Context, _ *plugin.CommandContext, _ []string) error {
						panic("cmd boom")
					},
				},
			},
		}
	})

	logger, _ := newBufferLogger()
	m, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "alpha"},
		{Name: "beta"},
	}, plugin.Options{
		Registry:  reg,
		Logger:    logger,
		MaxPanics: 1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	cmds := m.Commands()
	if len(cmds) != 2 || cmds[0].Name != "ping" || cmds[1].Name != "explode" || !cmds[1].Admin {
		t.Fatalf("unexpected commands: %+v", cmds)
	}

	cmdCtx := &plugin.CommandContext{
		User:    "alice",
		Network: "libera",
		Admin:   true,
		Reply:   func(text string) { replies = append(replies, text) },
	}
	if err := cmds[0].Handler(context.Background(), cmdCtx, []string{"hi"}); err != nil {
		t.Fatalf("ping handler: %v", err)
	}
	if !slices.Equal(replies, []string{"pong hi"}) {
		t.Fatalf("replies = %v, want [pong hi]", replies)
	}

	// Trigger panic in explode; it should recover, return an error, and disable beta.
	if err := cmds[1].Handler(context.Background(), cmdCtx, nil); err == nil {
		t.Fatal("expected error from panicking command")
	}
	if !m.IsDisabled("beta") {
		t.Fatal("expected beta to be disabled")
	}

	// Subsequent Commands() should omit beta's commands, and stale handle should fail cleanly.
	remaining := m.Commands()
	if len(remaining) != 1 || remaining[0].Name != "ping" {
		t.Fatalf("remaining commands = %+v, want only ping", remaining)
	}
	if err := cmds[1].Handler(context.Background(), cmdCtx, nil); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected disabled error, got %v", err)
	}
}

func TestNewManagerValidation(t *testing.T) {
	reg := plugin.NewRegistry()
	var captured *configurablePlugin
	reg.Register(func() plugin.Plugin {
		captured = &configurablePlugin{basePlugin: basePlugin{name: "cfg"}}
		return captured
	})
	reg.Register(func() plugin.Plugin {
		return &configurablePlugin{basePlugin: basePlugin{name: "badcfg"}, err: errors.New("bad value")}
	})
	reg.Register(func() plugin.Plugin {
		return &basePlugin{name: "plain"}
	})
	reg.Register(func() plugin.Plugin {
		return &cmdPlugin{
			basePlugin: basePlugin{name: "cmd1"},
			cmds: []plugin.Command{{
				Name:    "dup",
				Handler: func(context.Context, *plugin.CommandContext, []string) error { return nil },
			}},
		}
	})
	reg.Register(func() plugin.Plugin {
		return &cmdPlugin{
			basePlugin: basePlugin{name: "cmd2"},
			cmds: []plugin.Command{{
				Name:    "DUP",
				Handler: func(context.Context, *plugin.CommandContext, []string) error { return nil },
			}},
		}
	})

	// Unknown plugin
	if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "missing"}}, plugin.Options{Registry: reg}); err == nil {
		t.Fatal("expected error for unknown plugin")
	}
	// Duplicate plugin in config
	if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "plain"}, {Name: "plain"}}, plugin.Options{Registry: reg}); err == nil {
		t.Fatal("expected error for duplicate plugin config")
	}
	// Config passed to non-Configurable plugin
	if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "plain", Config: map[string][]string{"k": {"v"}}}}, plugin.Options{Registry: reg}); err == nil {
		t.Fatal("expected error when configuring non-Configurable plugin")
	}
	// Configure error propagated
	if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "badcfg"}}, plugin.Options{Registry: reg}); err == nil {
		t.Fatal("expected error from Configure")
	}
	// Duplicate command names across plugins (case-insensitive)
	if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "cmd1"}, {Name: "cmd2"}}, plugin.Options{Registry: reg}); err == nil {
		t.Fatal("expected error for conflicting command names")
	}

	// Config map is defensively cloned
	input := map[string][]string{"key": {"a", "b"}}
	if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "cfg", Config: input}}, plugin.Options{Registry: reg}); err != nil {
		t.Fatalf("NewManager(cfg): %v", err)
	}
	input["key"][0] = "mutated"
	if captured.cfg["key"][0] != "a" {
		t.Fatalf("plugin config was not cloned; saw %q", captured.cfg["key"][0])
	}
}

func TestZeroAllocWhenNoHookImplemented(t *testing.T) {
	reg := plugin.NewRegistry()
	reg.Register(func() plugin.Plugin { return &basePlugin{name: "noop"} })

	m, err := plugin.NewManager([]plugin.PluginConfig{{Name: "noop"}}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	ev := &plugin.MessageEvent{Msg: irc.MustParseMessage("PRIVMSG #c :hello")}
	cev := &plugin.ConnEvent{User: "alice", Network: "libera"}

	allocs := testing.AllocsPerRun(100, func() {
		_ = m.UpstreamMessage(ctx, ev)
		_ = m.UpstreamSend(ctx, ev)
		_ = m.DownstreamSend(ctx, ev)
		_ = m.DownstreamMessage(ctx, ev)
		m.UpstreamConnected(ctx, cev)
		m.UpstreamDisconnected(ctx, cev)
		m.DownstreamConnected(ctx, cev)
		m.DownstreamDisconnected(ctx, cev)
		_ = m.Commands()
	})
	if allocs != 0 {
		t.Fatalf("allocs = %v, want 0 when no plugin implements hooks", allocs)
	}

	var nilMgr *plugin.Manager
	nilAllocs := testing.AllocsPerRun(100, func() {
		_ = nilMgr.UpstreamMessage(ctx, ev)
		_ = nilMgr.UpstreamSend(ctx, ev)
		_ = nilMgr.DownstreamSend(ctx, ev)
		_ = nilMgr.DownstreamMessage(ctx, ev)
		nilMgr.UpstreamConnected(ctx, cev)
		nilMgr.UpstreamDisconnected(ctx, cev)
		nilMgr.DownstreamConnected(ctx, cev)
		nilMgr.DownstreamDisconnected(ctx, cev)
		_ = nilMgr.Commands()
	})
	if nilAllocs != 0 {
		t.Fatalf("nil manager allocs = %v, want 0", nilAllocs)
	}
}

func TestConcurrentDispatchRace(t *testing.T) {
	reg := plugin.NewRegistry()
	var okCount atomic.Int64

	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "flaky"},
			onUpstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				panic("concurrent panic")
			},
		}
	})
	reg.Register(func() plugin.Plugin {
		return &msgHookPlugin{
			basePlugin: basePlugin{name: "counter"},
			onUpstreamMsg: func(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
				okCount.Add(1)
				return plugin.Continue
			},
		}
	})

	logger, _ := newBufferLogger()
	m, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "flaky"},
		{Name: "counter"},
	}, plugin.Options{
		Registry:  reg,
		Logger:    logger,
		MaxPanics: 5,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	const goroutines = 8
	const perG = 50
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func() {
			defer wg.Done()
			ctx := context.Background()
			ev := &plugin.MessageEvent{Msg: irc.MustParseMessage("PRIVMSG #c :hi")}
			for i := 0; i < perG; i++ {
				m.UpstreamMessage(ctx, ev)
			}
		}()
	}
	wg.Wait()

	if got := okCount.Load(); got != goroutines*perG {
		t.Fatalf("okCount = %d, want %d", got, goroutines*perG)
	}
	if !m.IsDisabled("flaky") {
		t.Fatal("expected flaky to be disabled")
	}
}

// Package plugintest provides an in-memory plugin.Backend and helpers to
// test Nubbe plugins against the real plugin.Manager and scoped hosts.
package plugintest

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/ircutil"
)

// Sent is a message a plugin sent through its Host.
type Sent struct {
	User            string
	Network         string
	Msg             *irc.Message
	Upstream        bool
	ClientID        uint64
	ExcludeClientID uint64
}

type valueKey struct {
	plugin, kind, user, network, key string
}

// Backend is an in-memory plugin.Backend. Every user and network is
// accepted; configure ClientCounts and NetworkNames as needed.
type Backend struct {
	writeMu  sync.Mutex
	mu       sync.Mutex
	sent     []Sent
	values   map[valueKey]string
	counters map[string]*testCounter

	// ClientCounts maps "user/network" (network may be empty) to the value
	// returned by ClientCount.
	ClientCounts map[string]int
	// UpstreamNicks maps "user/network" to the current nick of an already
	// connected upstream returned by UpstreamNick.
	UpstreamNicks map[string]string
	// NetworkNames maps users to the value returned by Networks.
	NetworkNames map[string][]string
	// SendErr, if set, is returned by the send methods.
	SendErr error
	Log     *slog.Logger
}

var _ plugin.Backend = (*Backend)(nil)

// NewBackend returns an empty Backend.
func NewBackend() *Backend {
	return &Backend{
		values:        make(map[valueKey]string),
		counters:      make(map[string]*testCounter),
		ClientCounts:  make(map[string]int),
		UpstreamNicks: make(map[string]string),
		NetworkNames:  make(map[string][]string),
		Log:           slog.New(slog.DiscardHandler),
	}
}

func (b *Backend) send(user, network string, msg *irc.Message, upstream bool, clientID, excludeClientID uint64) error {
	if msg == nil {
		return fmt.Errorf("nil message")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.SendErr != nil {
		return b.SendErr
	}
	b.sent = append(b.sent, Sent{
		User:            user,
		Network:         network,
		Msg:             msg.Copy(),
		Upstream:        upstream,
		ClientID:        clientID,
		ExcludeClientID: excludeClientID,
	})
	return nil
}

func (b *Backend) SendToUpstream(user, network string, msg *irc.Message) error {
	return b.send(user, network, msg, true, 0, 0)
}

func (b *Backend) SendToDownstreams(user, network string, msg *irc.Message) error {
	return b.send(user, network, msg, false, 0, 0)
}

func (b *Backend) SendToDownstream(user, network string, clientID uint64, msg *irc.Message) error {
	if clientID == 0 {
		return fmt.Errorf("invalid client ID")
	}
	return b.send(user, network, msg, false, clientID, 0)
}

func (b *Backend) SendToOtherDownstreams(user, network string, excludeClientID uint64, msg *irc.Message) error {
	return b.send(user, network, msg, false, 0, excludeClientID)
}

func (b *Backend) Logger() *slog.Logger { return b.Log }

// Sent returns and clears the messages sent so far.
func (b *Backend) Sent() []Sent {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.sent
	b.sent = nil
	return out
}

func (b *Backend) PluginValue(p, kind, user, network, key string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.values[valueKey{p, kind, user, network, key}]
	return v, ok
}

func (b *Backend) SetPluginValue(ctx context.Context, p, kind, user, network, key, value string) error {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.values[valueKey{p, kind, user, network, key}] = value
	return nil
}

func (b *Backend) DeletePluginValue(ctx context.Context, p, kind, user, network, key string) error {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.values, valueKey{p, kind, user, network, key})
	return nil
}

func (b *Backend) UpdatePluginValue(ctx context.Context, p, kind, user, network, key string, edit func(string, bool) (string, bool, error)) error {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	old, exists := b.PluginValue(p, kind, user, network, key)
	value, keep, err := edit(old, exists)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	addr := valueKey{p, kind, user, network, key}
	if keep {
		b.values[addr] = value
	} else {
		delete(b.values, addr)
	}
	return nil
}

func (b *Backend) ListPluginValues(p, kind, user, network, prefix string) map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]string)
	for k, v := range b.values {
		if k.plugin == p && k.kind == kind && k.user == user && k.network == network && strings.HasPrefix(k.key, prefix) {
			out[k.key] = v
		}
	}
	return out
}

func (b *Backend) ClientCount(user, network string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ClientCounts[user+"/"+network]
}

func (b *Backend) UpstreamNick(user, network string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	nick, ok := b.UpstreamNicks[user+"/"+network]
	return nick, ok && nick != ""
}

func (b *Backend) setUpstreamNick(user, network, nick string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.UpstreamNicks[user+"/"+network] = nick
}

func (b *Backend) Networks(user string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.NetworkNames[user])
}

func (b *Backend) Users() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.NetworkNames))
}

type testCounter struct {
	val atomic.Uint64
}

func (c *testCounter) Inc()         { c.val.Add(1) }
func (c *testCounter) Add(n uint64) { c.val.Add(n) }

func (b *Backend) PluginCounter(pluginName, name, _ string) plugin.Counter {
	full, ok := plugin.MetricName(pluginName, name)
	if !ok {
		return plugin.NoopCounter()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.counters == nil {
		b.counters = make(map[string]*testCounter)
	}
	c := b.counters[full]
	if c == nil {
		c = &testCounter{}
		b.counters[full] = c
	}
	return c
}

// CounterValue returns the current value of the named plugin counter.
func (b *Backend) CounterValue(pluginName, name string) uint64 {
	full, ok := plugin.MetricName(pluginName, name)
	if !ok {
		return 0
	}
	b.mu.Lock()
	c := b.counters[full]
	b.mu.Unlock()
	if c == nil {
		return 0
	}
	return c.val.Load()
}

// Env is a plugin loaded into a real plugin.Manager backed by a Backend.
type Env struct {
	Manager *plugin.Manager
	Backend *Backend
	// Host is the plugin's scoped host.
	Host plugin.Host
	Name string
}

// New registers factory in a fresh registry, loads it with cfg (may be nil)
// into a Manager backed by a new Backend, and calls Init.
func New(t testing.TB, factory func() plugin.Plugin, cfg map[string][]string) *Env {
	t.Helper()
	reg := plugin.NewRegistry()
	reg.Register(factory)
	names := reg.Registered()
	if len(names) != 1 {
		t.Fatalf("plugintest: expected one plugin, got %v", names)
	}
	m, err := plugin.NewManager([]plugin.PluginConfig{{Name: names[0], Config: cfg}}, plugin.Options{
		Registry: reg,
		Logger:   slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("plugintest: NewManager: %v", err)
	}
	b := NewBackend()
	m.SetBackend(b)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := m.Init(ctx); err != nil {
		t.Fatalf("plugintest: Init: %v", err)
	}
	return &Env{Manager: m, Backend: b, Host: m.HostFor(names[0]), Name: names[0]}
}

// Upstream dispatches a raw IRC line as an upstream message and returns the
// resulting message (nil if dropped).
func (e *Env) Upstream(user, network, line string) *irc.Message {
	return e.dispatch(user, network, line, func(ctx context.Context, ev *plugin.MessageEvent) plugin.Verdict {
		ev.Nick, _ = e.Backend.UpstreamNick(user, network)
		verdict := e.Manager.UpstreamMessage(ctx, ev)
		if verdict == plugin.Continue && len(ev.Msg.Params) > 0 {
			msg := ev.Msg
			switch msg.Command {
			case "001":
				e.Backend.setUpstreamNick(user, network, msg.Params[0])
			case "NICK":
				if msg.Prefix != nil && ev.Nick != "" && ircutil.Fold(msg.Prefix.Name) == ircutil.Fold(ev.Nick) {
					e.Backend.setUpstreamNick(user, network, msg.Params[0])
				}
			}
		}
		return verdict
	})
}

// Downstream dispatches a raw IRC line as a message from a client and returns
// the resulting message (nil if dropped).
func (e *Env) Downstream(user, network, line string) *irc.Message {
	return e.dispatch(user, network, line, e.Manager.DownstreamMessage)
}

// UpstreamSend dispatches a raw IRC line about to be sent upstream.
func (e *Env) UpstreamSend(user, network, line string) *irc.Message {
	return e.dispatch(user, network, line, e.Manager.UpstreamSend)
}

// DownstreamSend dispatches a raw IRC line about to be sent to clients.
func (e *Env) DownstreamSend(user, network, line string) *irc.Message {
	return e.dispatch(user, network, line, e.Manager.DownstreamSend)
}

func (e *Env) dispatch(user, network, line string, fn func(context.Context, *plugin.MessageEvent) plugin.Verdict) *irc.Message {
	msg, err := irc.ParseMessage(line)
	if err != nil {
		panic(fmt.Sprintf("plugintest: invalid IRC line %q: %v", line, err))
	}
	ev := &plugin.MessageEvent{User: user, Network: network, Msg: msg}
	if fn(context.Background(), ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

// Connected dispatches an upstream-connected event. It returns the number of
// join holds taken and a func that reports how many are still held.
func (e *Env) Connected(user, network, nick string) (holds int, outstanding func() int) {
	return e.connected(user, network, nick, false)
}

// Resumed dispatches an upstream-connected event for a session resumed by
// nubbe-engine (ConnEvent.Resumed set). It returns the number of join holds
// taken, which should be zero.
func (e *Env) Resumed(user, network, nick string) (holds int) {
	holds, _ = e.connected(user, network, nick, true)
	return holds
}

func (e *Env) connected(user, network, nick string, resumed bool) (holds int, outstanding func() int) {
	e.Backend.setUpstreamNick(user, network, nick)
	var mu sync.Mutex
	held := 0
	ev := &plugin.ConnEvent{User: user, Network: network, Nick: nick, Resumed: resumed}
	ev.SetJoinHolder(func() func() {
		mu.Lock()
		defer mu.Unlock()
		held++
		holds++
		var once sync.Once
		return func() {
			once.Do(func() {
				mu.Lock()
				held--
				mu.Unlock()
			})
		}
	})
	e.Manager.UpstreamConnected(context.Background(), ev)
	return holds, func() int {
		mu.Lock()
		defer mu.Unlock()
		return held
	}
}

// Command runs a BouncerServ command provided by the plugin and returns its
// replies.
func (e *Env) Command(user, network string, admin bool, words ...string) ([]string, error) {
	for _, cmd := range e.Manager.Commands() {
		cw := strings.Fields(cmd.Name)
		if len(cw) > len(words) {
			continue
		}
		match := true
		for i := range cw {
			if !strings.EqualFold(cw[i], words[i]) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		var replies []string
		cctx := &plugin.CommandContext{
			User:    user,
			Network: network,
			Admin:   admin,
			Reply:   func(s string) { replies = append(replies, s) },
		}
		err := cmd.Handler(context.Background(), cctx, words[len(cw):])
		return replies, err
	}
	return nil, fmt.Errorf("plugintest: no command matches %q", strings.Join(words, " "))
}

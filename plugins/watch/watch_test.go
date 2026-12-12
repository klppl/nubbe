package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/ircutil"
	"github.com/klppl/nubbe/plugin/plugintest"
)

const (
	user    = "alice"
	network = "libera"
)

type clock struct{ t atomic.Int64 }

func (c *clock) Now() time.Time      { return time.Unix(c.t.Load(), 0) }
func (c *clock) Add(d time.Duration) { c.t.Add(int64(d / time.Second)) }

func newClock(start int64) *clock {
	c := &clock{}
	c.t.Store(start)
	return c
}

func newEnv(t *testing.T) (*plugintest.Env, *Plugin, *clock) {
	t.Helper()
	var p *Plugin
	clk := newClock(1_800_000_000)
	env := plugintest.New(t, func() plugin.Plugin {
		p = New().(*Plugin)
		p.writeInterval = time.Hour
		p.flushInterval = time.Hour
		p.nowFn = clk.Now
		return p
	}, nil)
	env.Backend.NetworkNames[user] = []string{network}
	return env, p, clk
}

func notices(sent []plugintest.Sent) []string {
	var out []string
	for _, s := range sent {
		if !s.Upstream && s.Msg.Command == "NOTICE" && s.Msg.Prefix.Name == "BouncerServ" {
			out = append(out, s.Msg.Params[1])
		}
	}
	return out
}

func stored(t *testing.T, env *plugintest.Env, nick string) (record, bool) {
	t.Helper()
	raw, ok := env.Host.Store().Get(user, network, seenPrefix+nick)
	if !ok {
		return record{}, false
	}
	var rec record
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatalf("bad record %q: %v", raw, err)
	}
	return rec, true
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func cmd(t *testing.T, env *plugintest.Env, words ...string) string {
	t.Helper()
	replies, err := env.Command(user, network, false, words...)
	if err != nil {
		t.Fatalf("%v: %v", words, err)
	}
	return strings.Join(replies, "\n")
}

func TestAddListDel(t *testing.T) {
	env, _, _ := newEnv(t)
	if s := cmd(t, env, "watch", "list"); !strings.Contains(s, "not watching anyone") {
		t.Fatalf("list = %q", s)
	}
	if _, err := env.Command(user, network, false, "watch", "add", "bad,nick"); err == nil || !strings.Contains(err.Error(), "bad,nick") {
		t.Fatalf("watch add invalid nick: err = %v, want invalid nick error", err)
	}
	cmd(t, env, "watch", "add", "Bob", "carol", "bob")
	if got := env.Host.Setting(user, network, KeyNicks); got != "Bob\ncarol" {
		t.Fatalf("nicks = %q", got)
	}
	if s := cmd(t, env, "watch", "add", "BOB"); !strings.Contains(s, "nothing to add") {
		t.Fatalf("add = %q", s)
	}
	s := cmd(t, env, "watch", "list")
	if !strings.Contains(s, "Bob: never seen") || !strings.Contains(s, "carol: never seen") {
		t.Fatalf("list = %q", s)
	}
	cmd(t, env, "watch", "del", "bob")
	if got := env.Host.Setting(user, network, KeyNicks); got != "carol" {
		t.Fatalf("nicks = %q", got)
	}
	if _, err := env.Command(user, "", false, "watch", "list"); err == nil {
		t.Fatal("list without a network succeeded")
	}
	if s, err := env.Command(user, "", false, "watch", "list", "-network", network); err != nil || !strings.Contains(strings.Join(s, ""), "carol") {
		t.Fatalf("list -network = %v, %v", s, err)
	}
}

func TestEventsAndNotices(t *testing.T) {
	env, _, clk := newEnv(t)
	cmd(t, env, "watch", "add", "bob", "dave")

	for _, line := range []string{
		":carol!c@host JOIN #chan",
		":carol!c@host PRIVMSG #chan :hi",
		":irc.server.example NOTICE alice :server notice",
	} {
		if m := env.Upstream(user, network, line); m == nil {
			t.Fatalf("%q dropped", line)
		}
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("unexpected sends for unwatched nicks: %v", sent)
	}

	env.Upstream(user, network, ":Bob!b@host JOIN #chan")
	env.Upstream(user, network, ":bob!b@host PRIVMSG #chan :hello")
	env.Upstream(user, network, ":bob!b@host PART #chan :later")
	env.Upstream(user, network, ":op!o@host KICK #other bob :out")
	env.Upstream(user, network, ":bob!b@host NICK dave")
	env.Upstream(user, network, ":dave!b@host QUIT :Ping timeout")
	got := notices(env.Backend.Sent())
	want := []string{
		"watch: Bob (Bob!b@host) joined #chan",
		"watch: bob left #chan (later)",
		"watch: bob was kicked from #other by op",
		"watch: bob is now known as dave",
		"watch: dave quit (Ping timeout)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("notices = %q, want %q", got, want)
	}

	clk.Add(90 * time.Minute)
	if s := cmd(t, env, "seen", "BOB"); !strings.Contains(s, "1h30m ago") || !strings.Contains(s, "changing nick to dave") {
		t.Fatalf("seen bob = %q", s)
	}
	if s := cmd(t, env, "seen", "dave"); !strings.Contains(s, "quitting (Ping timeout)") {
		t.Fatalf("seen dave = %q", s)
	}
	// Verify nick_from direction when someone changes nick into a watched nick.
	env.Upstream(user, network, ":stranger!s@host NICK dave")
	env.Backend.Sent()
	if s := cmd(t, env, "seen", "dave"); !strings.Contains(s, "changing nick from stranger") {
		t.Fatalf("seen dave after NICK = %q", s)
	}
	if s := cmd(t, env, "seen", "zed"); !strings.Contains(s, "not watched") {
		t.Fatalf("seen zed = %q", s)
	}

	// Private messages don't reveal a channel.
	env.Upstream(user, network, ":bob!b@host PRIVMSG alice :psst")
	if s := cmd(t, env, "seen", "bob"); !strings.Contains(s, "sending you a private message") {
		t.Fatalf("seen bob = %q", s)
	}

	// notify off: still recorded, no notice.
	if err := env.Host.SetSetting(context.Background(), user, network, KeyNotify, "false"); err != nil {
		t.Fatal(err)
	}
	env.Upstream(user, network, ":bob!b@host JOIN #quiet")
	if got := notices(env.Backend.Sent()); len(got) != 0 {
		t.Fatalf("notices with notify off: %q", got)
	}
	if s := cmd(t, env, "seen", "bob"); !strings.Contains(s, "joining #quiet") {
		t.Fatalf("seen bob = %q", s)
	}
}

func TestThrottledWritesAndFlush(t *testing.T) {
	env, p, clk := newEnv(t)
	cmd(t, env, "watch", "add", "bob")

	// The first sighting is written right away.
	env.Upstream(user, network, ":bob!b@host JOIN #a")
	waitFor(t, func() bool { _, ok := stored(t, env, "bob"); return ok })

	// Further activity within the write interval stays in memory.
	env.Upstream(user, network, ":bob!b@host PRIVMSG #b :x")
	time.Sleep(20 * time.Millisecond)
	if rec, _ := stored(t, env, "bob"); rec.What != "join" {
		t.Fatalf("stored = %+v, want the throttled join", rec)
	}
	// ...but is visible right away.
	if s := cmd(t, env, "seen", "bob"); !strings.Contains(s, "talking in #b") {
		t.Fatalf("seen = %q", s)
	}

	// Disconnecting flushes it.
	env.Manager.UpstreamDisconnected(context.Background(), &plugin.ConnEvent{User: user, Network: network})
	waitFor(t, func() bool { rec, _ := stored(t, env, "bob"); return rec.What == "message" && rec.Where == "#b" })

	// After the write interval, activity is written again.
	clk.Add(2 * time.Hour)
	env.Upstream(user, network, ":bob!b@host PART #b")
	waitFor(t, func() bool { rec, _ := stored(t, env, "bob"); return rec.What == "part" })

	// Shutdown flushes pending records.
	env.Upstream(user, network, ":bob!b@host JOIN #c")
	ctx, cancel := context.WithCancel(context.Background())
	if err := p.Init(ctx, env.Host); err != nil {
		t.Fatal(err)
	}
	cancel()
	waitFor(t, func() bool { rec, _ := stored(t, env, "bob"); return rec.What == "join" && rec.Where == "#c" })

	// Records survive a restart (read back from storage).
	p.mu.Lock()
	clear(p.cache)
	p.mu.Unlock()
	if s := cmd(t, env, "seen", "bob"); !strings.Contains(s, "joining #c") {
		t.Fatalf("seen from storage = %q", s)
	}
	if s := cmd(t, env, "watch", "list"); !strings.Contains(s, "bob: last seen") {
		t.Fatalf("list = %q", s)
	}

	// Unwatching forgets the record.
	cmd(t, env, "watch", "del", "bob")
	if _, ok := stored(t, env, "bob"); ok {
		t.Fatal("record kept after watch del")
	}
	if s := cmd(t, env, "seen", "bob"); !strings.Contains(s, "not watched") {
		t.Fatalf("seen = %q", s)
	}
}

func TestRegistered(t *testing.T) {
	if !slices.Contains(plugin.Registered(), pluginName) {
		t.Fatalf("%s not registered", pluginName)
	}
}

func TestPanelsAndActions(t *testing.T) {
	env, _, clk := newEnv(t)
	ctx := context.Background()
	netReq := plugin.UIRequest{Scope: plugin.ScopeNetwork, User: user, Network: network}

	// Non-network scopes return no panels/actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeUser, User: user}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("user UI = %v, %v, %v", panels, actions, err)
	}

	// Initially empty.
	panels, actions, err := env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil || len(panels) != 1 || panels[0].Title != "Watched nicks" || len(panels[0].Rows) != 0 || len(actions) != 2 {
		t.Fatalf("empty UI = %+v, %+v, %v", panels, actions, err)
	}

	// Watch two nicks via action.
	res, err := env.Manager.RunAction(ctx, pluginName, "watch", plugin.UIRequest{
		Scope: plugin.ScopeNetwork, User: user, Network: network,
		Values: map[string]string{"nicks": "Bob\ncarol"},
	})
	if err != nil || !strings.Contains(res.Message, "Bob, carol") {
		t.Fatalf("watch action = %v, %v", res, err)
	}

	// Activity for bob.
	env.Upstream(user, network, ":Bob!b@host PRIVMSG #go :hello")
	clk.Add(10 * time.Minute)

	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil || len(panels[0].Rows) != 2 {
		t.Fatalf("panels = %+v, %v", panels, err)
	}
	if panels[0].Rows[0].Cells[0] != "Bob" || !strings.Contains(panels[0].Rows[0].Cells[1], "10m ago") || panels[0].Rows[0].Cells[2] != "talking in #go" {
		t.Fatalf("bob row = %+v", panels[0].Rows[0])
	}
	if panels[0].Rows[1].Cells[0] != "carol" || panels[0].Rows[1].Cells[1] != "Never" {
		t.Fatalf("carol row = %+v", panels[0].Rows[1])
	}

	// Remove bob via row action.
	rmAct := panels[0].Rows[0].Actions[0]
	if rmAct.Action != "remove" || rmAct.Label != "Remove" {
		t.Fatalf("unexpected row action: %+v", rmAct)
	}
	if _, err := env.Manager.RunAction(ctx, pluginName, rmAct.Action, plugin.UIRequest{
		Scope: plugin.ScopeNetwork, User: user, Network: network, Values: rmAct.Values,
	}); err != nil {
		t.Fatalf("remove action: %v", err)
	}
	if got := env.Host.Setting(user, network, KeyNicks); got != "carol" {
		t.Fatalf("nicks after remove = %q, want carol", got)
	}
	if _, ok := stored(t, env, "bob"); ok {
		t.Fatal("last-seen record kept after remove action")
	}

	// Error paths.
	for _, tc := range []struct {
		action string
		values map[string]string
	}{
		{"watch", map[string]string{"nicks": ""}},
		{"watch", map[string]string{"nicks": "bad,nick"}},
		{"remove", map[string]string{"nick": ""}},
		{"remove", map[string]string{"nick": "nobody"}},
	} {
		if _, err := env.Manager.RunAction(ctx, pluginName, tc.action, plugin.UIRequest{
			Scope: plugin.ScopeNetwork, User: user, Network: network, Values: tc.values,
		}); err == nil {
			t.Errorf("RunAction(%s, %v) succeeded, want error", tc.action, tc.values)
		}
	}
}

func TestStatusMsgChannelClassification(t *testing.T) {
	env, _, _ := newEnv(t)
	cmd(t, env, "watch", "add", "bob")

	ev := &plugin.MessageEvent{
		User:         user,
		Network:      network,
		ChannelTypes: "#&",
		StatusMsg:    "@+",
		Msg:          irc.MustParseMessage(":bob!b@host PRIVMSG @#ops :heads up"),
	}
	env.Manager.UpstreamMessage(context.Background(), ev)
	if s := cmd(t, env, "seen", "bob"); !strings.Contains(s, "talking in #ops") {
		t.Fatalf("STATUSMSG misclassified: seen bob = %q", s)
	}
}

type hookWatchBackend struct {
	*plugintest.Backend
	onSet func(ctx context.Context, p, kind, u, net, key, val string) error
}

func (b *hookWatchBackend) SetPluginValue(ctx context.Context, p, kind, u, net, key, val string) error {
	if b.onSet != nil {
		return b.onSet(ctx, p, kind, u, net, key, val)
	}
	return b.Backend.SetPluginValue(ctx, p, kind, u, net, key, val)
}

func TestFlushErrorPreservesDirtyAndDeleteDoesNotResurrect(t *testing.T) {
	base := plugintest.NewBackend()
	var failNext atomic.Bool
	failNext.Store(true)
	enteredSet := make(chan struct{}, 1)
	unblockSet := make(chan struct{})
	var blockOnce sync.Once
	var blockSet atomic.Bool

	b := &hookWatchBackend{
		Backend: base,
		onSet: func(ctx context.Context, p, kind, u, net, key, val string) error {
			if kind == plugin.KindData && strings.HasPrefix(key, seenPrefix) {
				if failNext.Swap(false) {
					return errors.New("db busy")
				}
				if blockSet.Load() {
					blockOnce.Do(func() {
						enteredSet <- struct{}{}
						<-unblockSet
					})
				}
			}
			return base.SetPluginValue(ctx, p, kind, u, net, key, val)
		},
	}

	var p *Plugin
	clk := newClock(1_800_000_000)
	reg := plugin.NewRegistry()
	reg.Register(func() plugin.Plugin {
		p = New().(*Plugin)
		p.writeInterval = time.Hour
		p.flushInterval = time.Hour
		p.nowFn = clk.Now
		return p
	})
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: pluginName}}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	mgr.SetBackend(b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	host := mgr.HostFor(pluginName)
	if err := host.SetSetting(ctx, user, network, KeyNicks, "bob"); err != nil {
		t.Fatal(err)
	}

	// A recent write keeps the JOINs below from waking the background
	// writer, so only the explicit flushes in this test write.
	p.mu.Lock()
	p.cache[cacheKey{user, network, ircutil.Fold("bob")}] = &entry{lastWrite: clk.Now()}
	p.mu.Unlock()

	// First flush fails -> dirty flag must be preserved and retried.
	mgr.UpstreamMessage(ctx, &plugin.MessageEvent{
		User: user, Network: network, Msg: irc.MustParseMessage(":bob!b@host JOIN #a"),
	})
	p.flush(func(cacheKey) bool { return true }, true, false, plugin.UserNetwork{})
	if _, ok := host.Store().Get(user, network, seenPrefix+"bob"); ok {
		t.Fatal("unexpected stored value after failed flush")
	}
	p.flush(func(cacheKey) bool { return true }, true, false, plugin.UserNetwork{})
	if _, ok := host.Store().Get(user, network, seenPrefix+"bob"); !ok {
		t.Fatal("dirty flag was lost after failed flush; retry did not persist")
	}

	// Delete-vs-flush race: start a flush that blocks in Store.Set, concurrently
	// run removeNicks, and ensure the deleted seen: record is NOT resurrected.
	mgr.UpstreamMessage(ctx, &plugin.MessageEvent{
		User: user, Network: network, Msg: irc.MustParseMessage(":bob!b@host JOIN #b"),
	})
	blockSet.Store(true)
	flushDone := make(chan struct{})
	go func() {
		p.flush(func(cacheKey) bool { return true }, true, false, plugin.UserNetwork{})
		close(flushDone)
	}()
	<-enteredSet

	delDone := make(chan error, 1)
	go func() {
		_, err := p.removeNicks(ctx, host, user, network, []string{"bob"})
		delDone <- err
	}()
	// Give removeNicks a moment to block on persistMu, then unblock flush.
	time.Sleep(20 * time.Millisecond)
	close(unblockSet)
	<-flushDone
	if err := <-delDone; err != nil {
		t.Fatalf("removeNicks: %v", err)
	}
	if _, ok := host.Store().Get(user, network, seenPrefix+"bob"); ok {
		t.Fatal("deleted seen: record was resurrected by concurrent flush")
	}
}

func TestConcurrentWatchListEdits(t *testing.T) {
	env, p, _ := newEnv(t)
	ctx := context.Background()
	const n = 12
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if _, err := p.addNicks(ctx, env.Host, user, network, []string{fmt.Sprintf("nick%d", id)}, true); err != nil {
				t.Errorf("addNicks(%d): %v", id, err)
			}
		}(i)
	}
	wg.Wait()
	got := splitNicks(env.Host.Setting(user, network, KeyNicks))
	if len(got) != n {
		t.Fatalf("concurrent addNicks lost entries: got %d (%v), want %d", len(got), got, n)
	}
}

func TestDisconnectFlushesAndEvictsCache(t *testing.T) {
	env, p, _ := newEnv(t)
	cmd(t, env, "watch", "add", "bob")
	env.Upstream(user, network, ":bob!b@host JOIN #a")
	waitFor(t, func() bool { _, ok := stored(t, env, "bob"); return ok })

	env.Upstream(user, network, ":bob!b@host PRIVMSG #b :later")
	env.Manager.UpstreamDisconnected(context.Background(), &plugin.ConnEvent{User: user, Network: network})

	waitFor(t, func() bool {
		rec, ok := stored(t, env, "bob")
		if !ok || rec.Where != "#b" {
			return false
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.cache) == 0 && len(p.lists) == 0
	})
}

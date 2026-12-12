package nickserv

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
	"github.com/klppl/nubbe/plugins/internal/services"
)

const (
	user    = "alice"
	network = "libera"
	ns      = ":NickServ!NickServ@services.example"
	secret  = "hunter2secret"
)

func newEnv(t *testing.T) (*plugintest.Env, *Plugin) {
	t.Helper()
	var p *Plugin
	env := plugintest.New(t, func() plugin.Plugin {
		p = New().(*Plugin)
		p.identifyTimeout = time.Hour
		p.ghostDelay = time.Hour
		return p
	}, nil)
	env.Backend.NetworkNames[user] = []string{network}
	return env, p
}

func set(t *testing.T, env *plugintest.Env, key, value string) {
	t.Helper()
	if err := env.Host.SetSetting(context.Background(), user, network, key, value); err != nil {
		t.Fatalf("SetSetting(%s): %v", key, err)
	}
}

func lines(sent []plugintest.Sent) []string {
	var out []string
	for _, s := range sent {
		dir := "down"
		if s.Upstream {
			dir = "up"
		}
		out = append(out, dir+" "+s.Msg.String())
	}
	return out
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

func learned(env *plugintest.Env) string {
	v, _ := env.Host.Store().Get(user, network, storeNick)
	return v
}

func TestNoPasswordNoHoldLearnsNick(t *testing.T) {
	env, _ := newEnv(t)
	holds, _ := env.Connected(user, network, "alice")
	if holds != 0 {
		t.Fatalf("holds = %d", holds)
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("unexpected sends: %v", lines(sent))
	}
	waitFor(t, func() bool { return learned(env) == "alice" })
}

func TestIdentifyHoldsUntilLoggedIn(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyPassword, secret)

	holds, outstanding := env.Connected(user, network, "alice")
	if holds != 1 {
		t.Fatalf("holds = %d", holds)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG NickServ :IDENTIFY alice " + secret}) {
		t.Fatalf("sent = %v", got)
	}
	// The echo-message copy carries the password and is dropped.
	if m := env.Upstream(user, network, ":alice!a@host PRIVMSG NickServ :IDENTIFY alice "+secret); m != nil {
		t.Fatalf("echo not dropped: %v", m)
	}
	if m := env.Upstream(user, network, ":server 900 alice alice!a@host alice :You are now logged in as alice"); m == nil {
		t.Fatal("900 dropped")
	}
	if outstanding() != 0 {
		t.Fatal("joins still held")
	}
}

func TestIdentifyNoticeAndCustomService(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyPassword, secret)
	set(t, env, KeyAccount, "acct")
	set(t, env, KeyService, "NS")

	_, outstanding := env.Connected(user, network, "alice")
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG NS :IDENTIFY acct " + secret}) {
		t.Fatalf("sent = %v", got)
	}
	// Another bot saying the magic words is ignored.
	env.Upstream(user, network, ns+" NOTICE alice :You are now identified for acct.")
	if outstanding() != 1 {
		t.Fatal("released by the wrong service")
	}
	if m := env.Upstream(user, network, ":NS!NS@services NOTICE alice :You are now identified for acct."); m == nil {
		t.Fatal("services notice dropped")
	}
	if outstanding() != 0 {
		t.Fatal("joins still held")
	}
}

func TestIdentifyFailure(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyPassword, secret)
	_, outstanding := env.Connected(user, network, "alice")
	env.Backend.Sent()
	env.Upstream(user, network, ns+" NOTICE alice :Invalid password for alice.")
	if outstanding() != 0 {
		t.Fatal("joins still held")
	}
	sent := env.Backend.Sent()
	if len(sent) != 1 || sent[0].Upstream || sent[0].Msg.Prefix.Name != "BouncerServ" || !strings.Contains(sent[0].Msg.Params[1], "Invalid password") {
		t.Fatalf("sent = %v", lines(sent))
	}
	if strings.Contains(sent[0].Msg.String(), secret) {
		t.Fatal("password leaked")
	}
}

func TestIdentifyTimeout(t *testing.T) {
	env, p := newEnv(t)
	p.identifyTimeout = 20 * time.Millisecond
	set(t, env, KeyPassword, secret)
	_, outstanding := env.Connected(user, network, "alice")
	waitFor(t, func() bool { return outstanding() == 0 })
	sent := env.Backend.Sent()
	if len(sent) != 2 || !strings.Contains(sent[1].Msg.Params[1], "no reply") {
		t.Fatalf("sent = %v", lines(sent))
	}
}

func TestGhostOnFallbackNick(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyPassword, secret)
	set(t, env, KeyNick, "alice")

	env.Connected(user, network, "alice_")
	got := lines(env.Backend.Sent())
	want := []string{
		"up PRIVMSG NickServ :IDENTIFY alice " + secret,
		"up PRIVMSG NickServ :GHOST alice " + secret,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("sent = %v, want %v", got, want)
	}
	env.Upstream(user, network, ns+" NOTICE alice_ :alice has been ghosted.")
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("sent = %v", got)
	}
}

func TestGhostDelayFallback(t *testing.T) {
	env, p := newEnv(t)
	p.ghostDelay = 20 * time.Millisecond
	set(t, env, KeyPassword, secret)
	set(t, env, KeyNick, "alice")
	env.Connected(user, network, "alice_")
	env.Backend.Sent()
	var got []string
	waitFor(t, func() bool {
		got = append(got, lines(env.Backend.Sent())...)
		return len(got) > 0
	})
	if !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("sent = %v", got)
	}
}

func TestGhostDisabled(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyPassword, secret)
	set(t, env, KeyNick, "alice")
	set(t, env, KeyGhost, "false")
	env.Connected(user, network, "alice_")
	if got := lines(env.Backend.Sent()); len(got) != 1 {
		t.Fatalf("sent = %v", got)
	}
}

func TestKeepnick(t *testing.T) {
	env, p := newEnv(t)
	now := time.Unix(1000, 0)
	p.nowFn = func() time.Time { return now }
	set(t, env, KeyNick, "alice")

	env.Connected(user, network, "alice_")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("unexpected sends: %v", lines(sent))
	}
	env.Upstream(user, network, ":bob!b@host QUIT :bye")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("reacted to an unrelated quit: %v", lines(sent))
	}
	env.Upstream(user, network, ":Alice!x@host QUIT :bye")
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("sent = %v", got)
	}
	// Rate-limited.
	env.Upstream(user, network, ":alice!x@host NICK somethingelse")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("not rate-limited: %v", lines(sent))
	}
	now = now.Add(time.Minute)
	env.Upstream(user, network, ":alice!x@host NICK somethingelse")
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("sent = %v", got)
	}
	// Once we have it, the holder's events are ignored.
	env.Upstream(user, network, ":alice_!a@host NICK alice")
	now = now.Add(time.Minute)
	env.Upstream(user, network, ":alice!x@host QUIT :bye")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("reclaimed a nick we have: %v", lines(sent))
	}

	// keepnick off.
	set(t, env, KeyKeepNick, "false")
	env.Upstream(user, network, ":alice!a@host NICK other")
	now = now.Add(time.Minute)
	env.Upstream(user, network, ":alice!x@host QUIT :bye")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("keepnick off but reclaimed: %v", lines(sent))
	}
}

func TestDesiredNickLearning(t *testing.T) {
	env, _ := newEnv(t)
	env.Connected(user, network, "alice")
	waitFor(t, func() bool { return learned(env) == "alice" })

	// A later connection on a fallback nick doesn't overwrite it.
	env.Connected(user, network, "alice_")
	time.Sleep(20 * time.Millisecond)
	if got := learned(env); got != "alice" {
		t.Fatalf("learned = %q", got)
	}

	// An unaccepted client /nick (e.g. 433 ERR_NICKNAMEINUSE or typo) must NOT
	// overwrite the learned desired nick.
	env.Downstream(user, network, "NICK taken")
	env.Upstream(user, network, ":server 433 alice_ taken :Nickname is already in use")
	time.Sleep(20 * time.Millisecond)
	if got := learned(env); got != "alice" {
		t.Fatalf("unaccepted /nick overwrote learned nick: got %q, want alice", got)
	}

	// A client /nick confirmed by upstream updates it.
	env.Downstream(user, network, "NICK alicia")
	if got := learned(env); got != "alice" {
		t.Fatalf("learned before upstream confirmation: %q", got)
	}
	env.Upstream(user, network, ":alice_!a@host NICK alicia")
	waitFor(t, func() bool { return learned(env) == "alicia" })

	// The explicit setting wins and stops learning.
	set(t, env, KeyNick, "al")
	env.Downstream(user, network, "NICK other")
	env.Upstream(user, network, ":alicia!a@host NICK other")
	time.Sleep(20 * time.Millisecond)
	if got := learned(env); got != "alicia" {
		t.Fatalf("learned = %q", got)
	}
}

func TestCommands(t *testing.T) {
	env, _ := newEnv(t)
	if _, err := env.Command(user, network, false, "nickserv", "identify"); err == nil {
		t.Fatal("identify without password succeeded")
	}
	replies, err := env.Command(user, network, false, "nickserv", "set", secret)
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if strings.Contains(strings.Join(replies, "\n"), secret) {
		t.Fatal("password echoed")
	}
	if env.Host.Setting(user, network, KeyPassword) != secret {
		t.Fatal("password not stored")
	}
	if _, err := env.Command(user, network, false, "nickserv", "identify"); err == nil {
		t.Fatal("identify while disconnected succeeded")
	}

	env.Connected(user, network, "alice")
	env.Backend.Sent()
	if _, err := env.Command(user, "", false, "nickserv", "identify", "-network", network); err != nil {
		t.Fatalf("identify: %v", err)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG NickServ :IDENTIFY alice " + secret}) {
		t.Fatalf("sent = %v", got)
	}

	replies, err = env.Command(user, network, false, "nickserv", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	s := strings.Join(replies, "\n")
	if strings.Contains(s, secret) || !strings.Contains(s, "password set") || !strings.Contains(s, "identifying") {
		t.Fatalf("status = %v", replies)
	}

	if _, err := env.Command(user, network, false, "nickserv", "clear"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if env.Host.Setting(user, network, KeyPassword) != "" {
		t.Fatal("password not cleared")
	}
}

func TestRegistered(t *testing.T) {
	if !slices.Contains(plugin.Registered(), pluginName) {
		t.Fatalf("%s not registered", pluginName)
	}
}

func TestPanelsAndActions(t *testing.T) {
	env, p := newEnv(t)
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	p.nowFn = func() time.Time { return now }
	ctx := context.Background()
	netReq := plugin.UIRequest{Scope: plugin.ScopeNetwork, User: user, Network: network}

	// Non-network scope returns no panels/actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeUser, User: user}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("user UI = %v, %v, %v", panels, actions, err)
	}

	// Disconnected initial panel.
	panels, actions, err := env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil || len(panels) != 1 || panels[0].Title != "Status" || len(actions) != 2 {
		t.Fatalf("initial UI = %+v, %+v, %v", panels, actions, err)
	}
	if got := panels[0].Rows[0].Cells; got[0] != "—" || got[1] != "—" || got[2] != "—" || got[3] != "No" || got[4] != "Not connected" {
		t.Fatalf("initial row = %v", got)
	}

	// Error paths while disconnected / missing password.
	if _, err := env.Manager.RunAction(ctx, pluginName, "identify", netReq); err == nil {
		t.Fatal("identify without password succeeded")
	}
	if _, err := env.Manager.RunAction(ctx, pluginName, "regain", netReq); err == nil {
		t.Fatal("regain while disconnected succeeded")
	}

	set(t, env, KeyAccount, "aliceacct")
	set(t, env, KeyPassword, secret)
	set(t, env, KeyNick, "alice")
	if _, err := env.Manager.RunAction(ctx, pluginName, "identify", netReq); err == nil {
		t.Fatal("identify while disconnected succeeded")
	}

	// Connect on fallback nick.
	set(t, env, KeyGhost, "false")
	env.Connected(user, network, "alice_")
	env.Backend.Sent()

	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	for _, cell := range panels[0].Rows[0].Cells {
		if strings.Contains(cell, secret) {
			t.Fatalf("panel leaked password: %q", cell)
		}
	}
	if got := panels[0].Rows[0].Cells; got[0] != "aliceacct" || got[1] != "alice" || got[2] != "alice_" || got[3] != "In progress" || got[4] != "Identifying" {
		t.Fatalf("identifying row = %v", got)
	}

	// Confirm identification.
	env.Upstream(user, network, ":server 900 alice_ alice_!a@host aliceacct :You are now logged in")
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	if got := panels[0].Rows[0].Cells; got[3] != "Yes" || !strings.Contains(got[4], "Identified") || !strings.Contains(got[4], "2026-12-07T14:00:00Z") {
		t.Fatalf("identified row = %v", got)
	}

	// Regain nick without ghost sends NICK.
	res, err := env.Manager.RunAction(ctx, pluginName, "regain", netReq)
	if err != nil || !strings.Contains(res.Message, "alice") {
		t.Fatalf("regain(no ghost) = %v, %v", res, err)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("regain sent = %v", got)
	}

	// Regain nick with ghost enabled sends GHOST.
	set(t, env, KeyGhost, "true")
	res, err = env.Manager.RunAction(ctx, pluginName, "regain", netReq)
	if err != nil || !strings.Contains(res.Message, "GHOST") {
		t.Fatalf("regain(ghost) = %v, %v", res, err)
	}
	if strings.Contains(res.Message, secret) {
		t.Fatalf("regain message leaked password: %q", res.Message)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG NickServ :GHOST alice " + secret}) {
		t.Fatalf("regain ghost sent = %v", got)
	}

	// Identify now action.
	res, err = env.Manager.RunAction(ctx, pluginName, "identify", netReq)
	if err != nil || strings.Contains(res.Message, secret) {
		t.Fatalf("identify action = %v, %v", res, err)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG NickServ :IDENTIFY aliceacct " + secret}) {
		t.Fatalf("identify sent = %v", got)
	}

	// Identification failure updates panel without leaking password.
	env.Upstream(user, network, ns+" NOTICE alice_ :Invalid password for aliceacct.")
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI after fail: %v", err)
	}
	for _, cell := range panels[0].Rows[0].Cells {
		if strings.Contains(cell, secret) {
			t.Fatalf("panel leaked password on failure: %q", cell)
		}
	}
	if got := panels[0].Rows[0].Cells; got[3] != "No" || !strings.Contains(got[4], "Failed: Invalid password") {
		t.Fatalf("failed row = %v", got)
	}
}

func TestResumedDoesNotIdentify(t *testing.T) {
	env, p := newEnv(t)
	set(t, env, KeyPassword, secret)
	set(t, env, KeyGhost, "true")
	set(t, env, KeyNick, "alice")

	// Even on a fallback nick, a resumed session is left alone
	if holds := env.Resumed(user, network, "alice_"); holds != 0 {
		t.Fatalf("holds = %d, want 0", holds)
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("unexpected sends: %v", lines(sent))
	}
	p.mu.Lock()
	s := p.sessions[plugin.UserNetwork{User: user, Network: network}]
	p.mu.Unlock()
	if s == nil || s.phase != phaseIdle || s.nick != "alice_" || s.release != nil {
		t.Fatalf("session = %+v, want idle and tracking the nick", s)
	}
}

func TestLiveLoadedWithoutReconnect(t *testing.T) {
	env, _ := newEnv(t)
	ctx := context.Background()
	set(t, env, KeyPassword, secret)
	set(t, env, KeyNick, "alice")
	set(t, env, KeyKeepNick, "true")

	// Simulate an already-connected upstream without OnUpstreamConnected.
	env.Backend.UpstreamNicks[user+"/"+network] = "alice_"

	// Status command and Web UI panel must reflect the live connection.
	replies, err := env.Command(user, network, false, "nickserv", "status")
	if err != nil {
		t.Fatalf("nickserv status: %v", err)
	}
	if joined := strings.Join(replies, "\n"); strings.Contains(joined, "not connected") || !strings.Contains(joined, "alice_") {
		t.Fatalf("status replies = %q, want connected with nick alice_", joined)
	}

	netReq := plugin.UIRequest{Scope: plugin.ScopeNetwork, User: user, Network: network}
	panels, _, err := env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	if got := panels[0].Rows[0].Cells; got[2] != "alice_" || got[4] == "Not connected" {
		t.Fatalf("panel row = %v, want connected nick alice_", got)
	}

	// Identify command must work without reconnect.
	if _, err := env.Command(user, network, false, "nickserv", "identify"); err != nil {
		t.Fatalf("nickserv identify: %v", err)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG NickServ :IDENTIFY alice " + secret}) {
		t.Fatalf("identify sent = %v", got)
	}

	// Regain action must work on a fresh plugin instance without prior commands.
	env2, _ := newEnv(t)
	set(t, env2, KeyNick, "alice")
	set(t, env2, KeyKeepNick, "true")
	env2.Backend.UpstreamNicks[user+"/"+network] = "alice_"
	if _, err := env2.Manager.RunAction(ctx, pluginName, "regain", netReq); err != nil {
		t.Fatalf("regain action: %v", err)
	}
	if got := lines(env2.Backend.Sent()); !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("regain sent = %v", got)
	}

	// Keepnick on QUIT works on a fresh plugin instance without prior commands.
	env3, _ := newEnv(t)
	set(t, env3, KeyNick, "alice")
	set(t, env3, KeyKeepNick, "true")
	env3.Manager.UpstreamMessage(ctx, &plugin.MessageEvent{
		User:    user,
		Network: network,
		Nick:    "alice_",
		Msg:     irc.MustParseMessage(":alice!u@h QUIT :gone"),
	})
	if got := lines(env3.Backend.Sent()); !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("keepnick sent = %v", got)
	}
}

func TestGhostHoldsJoinsUntilNickRegained(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyPassword, secret)
	set(t, env, KeyNick, "alice")

	holds, outstanding := env.Connected(user, network, "alice_")
	if holds != 1 || outstanding() != 1 {
		t.Fatalf("holds = %d/%d, want 1", holds, outstanding())
	}
	env.Backend.Sent()

	// IDENTIFY succeeds before GHOST finishes: joins must remain held.
	env.Upstream(user, network, ":server 900 alice_ alice_!a@host alice :You are now logged in")
	if outstanding() != 1 {
		t.Fatal("joins were released before GHOST and NICK regain completed")
	}

	// Services confirm GHOST -> NICK alice is sent; joins stay held for NICK confirmation.
	env.Upstream(user, network, ns+" NOTICE alice_ :alice has been ghosted.")
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up NICK alice"}) {
		t.Fatalf("sent = %v, want [up NICK alice]", got)
	}
	if outstanding() != 1 {
		t.Fatal("joins released before upstream confirmed NICK alice")
	}

	// Upstream confirms NICK alice -> joins are now released.
	env.Upstream(user, network, ":alice_!a@host NICK alice")
	if outstanding() != 0 {
		t.Fatal("joins still held after regaining desired nick")
	}
}

func TestEchoesExpireCappedAndCleared(t *testing.T) {
	env, p := newEnv(t)
	now := time.Unix(2000, 0)
	p.nowFn = func() time.Time { return now }
	set(t, env, KeyPassword, secret)

	env.Connected(user, network, "alice")
	env.Backend.Sent()

	// Repeated identify calls without echo-message must stay bounded by services.MaxEchoes.
	for i := 0; i < services.MaxEchoes+10; i++ {
		if _, err := env.Command(user, network, false, "nickserv", "identify"); err != nil {
			t.Fatalf("identify %d: %v", i, err)
		}
	}
	p.mu.Lock()
	count := len(p.sessions[plugin.UserNetwork{User: user, Network: network}].echoes)
	p.mu.Unlock()
	if count > services.MaxEchoes {
		t.Fatalf("echoes count = %d, exceeds cap %d", count, services.MaxEchoes)
	}

	// Clearing password must wipe s.echoes immediately.
	if _, err := env.Command(user, network, false, "nickserv", "clear"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	p.mu.Lock()
	count = len(p.sessions[plugin.UserNetwork{User: user, Network: network}].echoes)
	p.mu.Unlock()
	if count != 0 {
		t.Fatalf("echoes not cleared on nickserv clear: %d", count)
	}

	// Entries expire after services.EchoTTL.
	set(t, env, KeyPassword, secret)
	if _, err := env.Command(user, network, false, "nickserv", "identify"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(services.EchoTTL + time.Second)
	if m := env.Upstream(user, network, ":alice!a@host PRIVMSG NickServ :IDENTIFY alice "+secret); m == nil {
		t.Fatal("expired echo was still dropped")
	}
}

func TestServiceSettingValidation(t *testing.T) {
	for _, badService := range []string{"#general", "&local", "+modeless", "!chan", "NickServ,#leaks", "NickServ extra"} {
		t.Run(badService, func(t *testing.T) {
			env, _ := newEnv(t)
			set(t, env, KeyPassword, secret)
			set(t, env, KeyService, badService)

			_, outstanding := env.Connected(user, network, "alice")
			if outstanding() != 0 {
				t.Fatal("joins stayed held on invalid service nick")
			}
			for _, s := range env.Backend.Sent() {
				if s.Upstream && strings.Contains(s.Msg.String(), secret) {
					t.Fatalf("password leaked upstream to invalid service %q: %v", badService, s.Msg)
				}
			}
			if _, err := env.Command(user, network, false, "nickserv", "identify"); err == nil {
				t.Fatalf("nickserv identify accepted invalid service %q", badService)
			}
		})
	}
}

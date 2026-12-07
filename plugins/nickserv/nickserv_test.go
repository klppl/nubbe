package nickserv

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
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
	set(t, env, keyPassword, secret)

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
	set(t, env, keyPassword, secret)
	set(t, env, keyAccount, "acct")
	set(t, env, keyService, "NS")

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
	set(t, env, keyPassword, secret)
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
	set(t, env, keyPassword, secret)
	_, outstanding := env.Connected(user, network, "alice")
	waitFor(t, func() bool { return outstanding() == 0 })
	sent := env.Backend.Sent()
	if len(sent) != 2 || !strings.Contains(sent[1].Msg.Params[1], "no reply") {
		t.Fatalf("sent = %v", lines(sent))
	}
}

func TestGhostOnFallbackNick(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, keyPassword, secret)
	set(t, env, keyNick, "alice")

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
	set(t, env, keyPassword, secret)
	set(t, env, keyNick, "alice")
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
	set(t, env, keyPassword, secret)
	set(t, env, keyNick, "alice")
	set(t, env, keyGhost, "false")
	env.Connected(user, network, "alice_")
	if got := lines(env.Backend.Sent()); len(got) != 1 {
		t.Fatalf("sent = %v", got)
	}
}

func TestKeepnick(t *testing.T) {
	env, p := newEnv(t)
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	set(t, env, keyNick, "alice")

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
	set(t, env, keyKeepnick, "false")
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

	// A client /nick updates it.
	env.Downstream(user, network, "NICK alicia")
	waitFor(t, func() bool { return learned(env) == "alicia" })

	// The explicit setting wins and stops learning.
	set(t, env, keyNick, "al")
	env.Downstream(user, network, "NICK other")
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
	if env.Host.Setting(user, network, keyPassword) != secret {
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
	if env.Host.Setting(user, network, keyPassword) != "" {
		t.Fatal("password not cleared")
	}
}

func TestRegistered(t *testing.T) {
	if !slices.Contains(plugin.Registered(), pluginName) {
		t.Fatalf("%s not registered", pluginName)
	}
}

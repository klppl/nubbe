package qauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
	"github.com/klppl/nubbe/plugins/internal/services"
)

// Test vectors published by QuakeNet at
// https://www.quakenet.org/development/challengeauth (inputs are already
// lowercased and truncated there).
func TestChallengeResponseQuakeNetVectors(t *testing.T) {
	const challenge = "12345678901234567890123456789012"
	tests := []struct {
		algo, user, pass, want string
	}{
		{"HMAC-MD5", "mooking", "0000000000", "2ed1a1f1d2cd5487d2e18f27213286b9"},
		{"HMAC-MD5", "fishking", "ZZZZZZZZZZ", "8990cb478218b6c0063daf08dd7e1a72"},
		{"HMAC-SHA-1", "mooking", "0000000000", "d0328d41426bd2ace183467ce0a6305445e3d497"},
		{"HMAC-SHA-1", "fishking", "ZZZZZZZZZZ", "4de3f1c86dd0f59da44852d507e193c339c4b108"},
		{"HMAC-SHA-256", "mooking", "0000000000", "f6eced34321a69c270472d06c50e959c48e9fd323b2c5d3194f44b50a118a7ea"},
		{"HMAC-SHA-256", "fishking", "ZZZZZZZZZZ", "504056d53b2fc4fd783dc4f086dabc59f845d201e650b96dfa95dacc8cac2892"},
	}
	for _, tc := range tests {
		if got := challengeResponse(tc.algo, tc.user, tc.pass, challenge); got != tc.want {
			t.Errorf("%s(%s): got %s, want %s", tc.algo, tc.user, got, tc.want)
		}
	}
}

// The worked example on the same page exercises lowercasing ("[fishking]" ->
// "{fishking}") and truncation ("iLOVEfish12345" -> "iLOVEfish1").
func TestChallengeResponseWorkedExample(t *testing.T) {
	got := challengeResponse("HMAC-SHA-1", "[fishking]", "iLOVEfish12345", "3afabede5c2859fd821e315f889d9a6c")
	if want := "e683c83fd16a03b6d690ea231b4f346c32ae0aaa"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// Derive the SHA-256 response independently from the documented formula.
func TestChallengeResponseFormula(t *testing.T) {
	user, pass, chal := "Some[User]~", "correct horse battery staple", "0123456789abcdef0123456789abcdef"
	hexsum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	key := hexsum("some{user}^" + ":" + hexsum("correct ho"))
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(chal))
	want := hex.EncodeToString(mac.Sum(nil))
	if got := challengeResponse("HMAC-SHA-256", user, pass, chal); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got := challengeResponse("LEGACY-MD5", user, pass, chal); got != "" {
		t.Fatalf("unsupported algorithm returned %q", got)
	}
}

func TestPickAlgorithm(t *testing.T) {
	if got := pickAlgorithm([]string{"HMAC-MD5", "HMAC-SHA-1", "HMAC-SHA-256", "LEGACY-MD5"}); got != "HMAC-SHA-256" {
		t.Fatalf("got %q", got)
	}
	if got := pickAlgorithm([]string{"LEGACY-MD5", "HMAC-SHA-1"}); got != "HMAC-SHA-1" {
		t.Fatalf("got %q", got)
	}
	if got := pickAlgorithm([]string{"LEGACY-MD5"}); got != "" {
		t.Fatalf("got %q", got)
	}
}

const (
	user    = "alice"
	network = "quakenet"
	qPrefix = ":Q!TheQBot@CServe.quakenet.org"
	account = "fishking"
	secret  = "iLOVEfish12345"
)

func newEnv(t *testing.T) (*plugintest.Env, *Plugin) {
	t.Helper()
	var p *Plugin
	env := plugintest.New(t, func() plugin.Plugin {
		p = New().(*Plugin)
		p.authTimeout = time.Hour
		p.hideTimeout = time.Hour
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

func assertNoSecret(t *testing.T, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(s, secret) {
			t.Fatalf("password leaked: %q", s)
		}
	}
}

func TestNoCredentialsNoHold(t *testing.T) {
	env, _ := newEnv(t)
	holds, _ := env.Connected(user, network, "alice")
	if holds != 0 {
		t.Fatalf("holds = %d, want 0", holds)
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("unexpected sends: %v", lines(sent))
	}
}

func TestChallengeFlowWithHidehost(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)

	holds, outstanding := env.Connected(user, network, "alice")
	if holds != 1 || outstanding() != 1 {
		t.Fatalf("holds = %d/%d, want 1", holds, outstanding())
	}
	got := lines(env.Backend.Sent())
	if !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("sent = %v", got)
	}

	const chal = "3afabede5c2859fd821e315f889d9a6c"
	if m := env.Upstream(user, network, qPrefix+" NOTICE alice :CHALLENGE "+chal+" HMAC-MD5 HMAC-SHA-1 HMAC-SHA-256 LEGACY-MD5"); m != nil {
		t.Fatalf("CHALLENGE notice not hidden: %v", m)
	}
	want := "up PRIVMSG Q@CServe.quakenet.org :CHALLENGEAUTH " + account + " " +
		challengeResponse("HMAC-SHA-256", account, secret, chal) + " HMAC-SHA-256"
	got = lines(env.Backend.Sent())
	if !slices.Equal(got, []string{want}) {
		t.Fatalf("sent = %v, want %v", got, want)
	}
	assertNoSecret(t, got...)

	// echo-message copy of our CHALLENGEAUTH is hidden.
	if m := env.Upstream(user, network, ":alice!a@host PRIVMSG Q@CServe.quakenet.org :"+strings.TrimPrefix(want, "up PRIVMSG Q@CServe.quakenet.org :")); m != nil {
		t.Fatalf("echo not hidden: %v", m)
	}
	// Q's reminder during the flow is hidden.
	if m := env.Upstream(user, network, qPrefix+" NOTICE alice :Remember: NO-ONE from QuakeNet will ever ask for your password."); m != nil {
		t.Fatalf("Q reminder not hidden: %v", m)
	}

	// The nick may change before login completes.
	env.Upstream(user, network, ":alice!a@host NICK alice2")

	if m := env.Upstream(user, network, qPrefix+" NOTICE alice2 :You are now logged in as fishking."); m != nil {
		t.Fatalf("login notice not hidden: %v", m)
	}
	got = lines(env.Backend.Sent())
	if !slices.Equal(got, []string{"up MODE alice2 +x"}) {
		t.Fatalf("sent = %v", got)
	}
	if outstanding() != 1 {
		t.Fatal("joins released before +x")
	}
	if m := env.Upstream(user, network, ":server 396 alice2 fishking.users.quakenet.org :is now your hidden host"); m == nil {
		t.Fatal("396 dropped")
	}
	if outstanding() != 0 {
		t.Fatal("joins still held after 396")
	}

	replies, err := env.Command(user, network, false, "qauth", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	assertNoSecret(t, replies...)
	if !strings.Contains(strings.Join(replies, "\n"), "logged in as fishking (host hidden)") {
		t.Fatalf("status = %v", replies)
	}

	// Later Q notices pass through.
	if m := env.Upstream(user, network, qPrefix+" NOTICE alice2 :hello"); m == nil {
		t.Fatal("unrelated Q notice dropped")
	}
}

func TestPlainWithoutHidehost(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	set(t, env, KeyMethod, "plain")
	set(t, env, KeyHideHost, "false")

	_, outstanding := env.Connected(user, network, "alice")
	got := lines(env.Backend.Sent())
	if !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org :AUTH fishking " + secret}) {
		t.Fatalf("sent = %v", got)
	}
	// The echo-message copy carries the password: it must be dropped.
	if m := env.Upstream(user, network, ":alice!a@host PRIVMSG Q@CServe.quakenet.org :AUTH fishking "+secret); m != nil {
		t.Fatalf("password echo not hidden: %v", m)
	}
	env.Upstream(user, network, qPrefix+" NOTICE alice :You are now logged in as fishking.")
	if outstanding() != 0 {
		t.Fatal("joins still held")
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("unexpected sends: %v", lines(sent))
	}
}

func TestFailureReleasesAndNotifies(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	_, outstanding := env.Connected(user, network, "alice")
	env.Backend.Sent()

	env.Upstream(user, network, qPrefix+" NOTICE alice :CHALLENGE abc HMAC-SHA-256")
	env.Backend.Sent()
	if m := env.Upstream(user, network, qPrefix+" NOTICE alice :Username or password incorrect."); m != nil {
		t.Fatalf("failure notice not hidden: %v", m)
	}
	if outstanding() != 0 {
		t.Fatal("joins still held after failure")
	}
	sent := env.Backend.Sent()
	if len(sent) != 1 || sent[0].Upstream || sent[0].Msg.Prefix.Name != "BouncerServ" || sent[0].Msg.Command != "NOTICE" {
		t.Fatalf("sent = %v", lines(sent))
	}
	if !strings.Contains(sent[0].Msg.Params[1], "Username or password incorrect") {
		t.Fatalf("notice = %q", sent[0].Msg.Params[1])
	}
	assertNoSecret(t, lines(sent)...)
}

func TestNoSupportedAlgorithm(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	_, outstanding := env.Connected(user, network, "alice")
	env.Backend.Sent()
	env.Upstream(user, network, qPrefix+" NOTICE alice :CHALLENGE abc LEGACY-MD5")
	if outstanding() != 0 {
		t.Fatal("joins still held")
	}
	if sent := env.Backend.Sent(); len(sent) != 1 || sent[0].Upstream {
		t.Fatalf("sent = %v", lines(sent))
	}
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

func TestTimeouts(t *testing.T) {
	env, p := newEnv(t)
	p.authTimeout = 20 * time.Millisecond
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)

	// No reply from Q at all.
	_, outstanding := env.Connected(user, network, "alice")
	waitFor(t, func() bool { return outstanding() == 0 })
	sent := env.Backend.Sent()
	if len(sent) != 2 || sent[1].Upstream || !strings.Contains(sent[1].Msg.Params[1], "no reply from Q") {
		t.Fatalf("sent = %v", lines(sent))
	}

	// Login but no 396: joins are released after the hide timeout.
	p.authTimeout = time.Hour
	p.hideTimeout = 20 * time.Millisecond
	_, outstanding = env.Connected(user, network, "alice")
	env.Upstream(user, network, qPrefix+" NOTICE alice :CHALLENGE abc HMAC-SHA-256")
	env.Upstream(user, network, qPrefix+" NOTICE alice :You are now logged in as fishking.")
	if outstanding() != 1 {
		t.Fatal("released before hide timeout")
	}
	waitFor(t, func() bool { return outstanding() == 0 })
}

func TestDisconnectReleases(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	_, outstanding := env.Connected(user, network, "alice")
	env.Manager.UpstreamDisconnected(context.Background(), &plugin.ConnEvent{User: user, Network: network})
	if outstanding() != 0 {
		t.Fatal("joins still held after disconnect")
	}
}

func TestReauthWhenAsked(t *testing.T) {
	env, p := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	now := time.Unix(1000, 0)
	p.nowFn = func() time.Time { return now }

	env.Connected(user, network, "alice")
	env.Upstream(user, network, qPrefix+" NOTICE alice :CHALLENGE abc HMAC-SHA-256")
	env.Upstream(user, network, qPrefix+" NOTICE alice :You are now logged in as fishking.")
	env.Upstream(user, network, ":server 396 alice x :is now your hidden host")
	env.Backend.Sent()

	// Rate-limited right after a login.
	env.Upstream(user, network, qPrefix+" NOTICE alice :You are not authed.")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("re-auth not rate-limited: %v", lines(sent))
	}
	now = now.Add(2 * reauthInterval)
	env.Upstream(user, network, qPrefix+" NOTICE alice :You are not authed.")
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("sent = %v", got)
	}
}

func TestSpoofedQIgnored(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	_, outstanding := env.Connected(user, network, "alice")
	env.Backend.Sent()
	if m := env.Upstream(user, network, ":Q!evil@evil.example NOTICE alice :CHALLENGE abc HMAC-SHA-256"); m == nil {
		t.Fatal("spoofed Q notice dropped")
	}
	if sent := env.Backend.Sent(); len(sent) != 0 || outstanding() != 1 {
		t.Fatalf("reacted to spoofed Q: %v", lines(sent))
	}
}

func TestCommands(t *testing.T) {
	env, _ := newEnv(t)

	if _, err := env.Command(user, "", false, "qauth", "status"); err == nil {
		t.Fatal("status without network succeeded")
	}
	if _, err := env.Command(user, network, false, "qauth", "auth"); err == nil {
		t.Fatal("auth without credentials succeeded")
	}
	if _, err := env.Command(user, network, false, "qauth", "set", account); err == nil {
		t.Fatal("set with one argument succeeded")
	}
	replies, err := env.Command(user, "", false, "qauth", "set", "-network", network, account, secret)
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	assertNoSecret(t, replies...)
	if got := env.Host.Setting(user, network, KeyUsername); got != account {
		t.Fatalf("username = %q", got)
	}
	if got := env.Host.Setting(user, network, KeyPassword); got != secret {
		t.Fatal("password not stored")
	}
	if _, err := env.Command(user, "", false, "qauth", "set", "-network", "nope", account, secret); err == nil {
		t.Fatal("set on unknown network succeeded")
	}

	replies, err = env.Command(user, network, false, "qauth", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	assertNoSecret(t, replies...)
	if s := strings.Join(replies, "\n"); !strings.Contains(s, "account fishking, password set") || !strings.Contains(s, "not connected") {
		t.Fatalf("status = %v", replies)
	}

	if _, err := env.Command(user, network, false, "qauth", "auth"); err == nil {
		t.Fatal("auth while disconnected succeeded")
	}
	env.Connected(user, network, "alice")
	env.Backend.Sent()
	if _, err := env.Command(user, network, false, "qauth", "auth"); err != nil {
		t.Fatalf("auth: %v", err)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("sent = %v", got)
	}

	if _, err := env.Command(user, network, false, "qauth", "clear"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if env.Host.Setting(user, network, KeyUsername) != "" || env.Host.Setting(user, network, KeyPassword) != "" {
		t.Fatal("credentials not cleared")
	}
}

func TestRegistered(t *testing.T) {
	if !slices.Contains(plugin.Registered(), pluginName) {
		t.Fatalf("%s not registered: %v", pluginName, plugin.Registered())
	}
}

func TestPanelsAndActions(t *testing.T) {
	env, p := newEnv(t)
	now := time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)
	p.nowFn = func() time.Time { return now }
	ctx := context.Background()
	netReq := plugin.UIRequest{Scope: plugin.ScopeNetwork, User: user, Network: network}

	// Non-network scope returns no panels/actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeUser, User: user}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("user UI = %v, %v, %v", panels, actions, err)
	}

	// Disconnected without credentials.
	panels, actions, err := env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil || len(panels) != 1 || panels[0].Title != "Status" || len(actions) != 1 || actions[0].Key != "login" {
		t.Fatalf("initial UI = %+v, %+v, %v", panels, actions, err)
	}
	if got := panels[0].Rows[0].Cells; got[0] != "—" || got[1] != "challenge" || got[2] != "No" || got[3] != "Not connected" {
		t.Fatalf("initial row = %v", got)
	}

	// Login action fails without credentials.
	if _, err := env.Manager.RunAction(ctx, pluginName, "login", netReq); err == nil {
		t.Fatal("login without credentials succeeded")
	}

	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)

	// Login action fails while disconnected.
	if _, err := env.Manager.RunAction(ctx, pluginName, "login", netReq); err == nil {
		t.Fatal("login while disconnected succeeded")
	}

	// Connect and complete login + hidehost.
	env.Connected(user, network, "alice")
	env.Backend.Sent()
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	assertNoSecret(t, panels[0].Rows[0].Cells...)
	if got := panels[0].Rows[0].Cells; got[2] != "In progress" || !strings.Contains(got[3], "2026-12-07T13:00:00Z") {
		t.Fatalf("in-progress row = %v", got)
	}

	now = now.Add(time.Minute)
	env.Upstream(user, network, qPrefix+" NOTICE alice :CHALLENGE abc HMAC-SHA-256")
	env.Upstream(user, network, qPrefix+" NOTICE alice :You are now logged in as fishking.")
	env.Upstream(user, network, ":server 396 alice fishking.users.quakenet.org :is now your hidden host")
	env.Backend.Sent()

	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	assertNoSecret(t, panels[0].Rows[0].Cells...)
	if got := panels[0].Rows[0].Cells; got[0] != account || got[1] != "challenge" || got[2] != "Yes (+x)" || !strings.Contains(got[3], "2026-12-07T13:01:00Z") {
		t.Fatalf("logged-in row = %v", got)
	}

	// Trigger manual re-login via action and verify failure status is reflected without leaking secret.
	now = now.Add(time.Minute)
	res, err := env.Manager.RunAction(ctx, pluginName, "login", netReq)
	if err != nil || !strings.Contains(res.Message, network) {
		t.Fatalf("login action = %v, %v", res, err)
	}
	assertNoSecret(t, res.Message)
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("sent = %v", got)
	}
	env.Upstream(user, network, qPrefix+" NOTICE alice :Username or password incorrect.")
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI after fail: %v", err)
	}
	assertNoSecret(t, panels[0].Rows[0].Cells...)
	if got := panels[0].Rows[0].Cells; got[2] != "No" || !strings.Contains(got[3], "Failed: Username or password incorrect.") {
		t.Fatalf("failed row = %v", got)
	}
}

func TestResumedDoesNotLogIn(t *testing.T) {
	env, p := newEnv(t)
	set(t, env, KeyUsername, "alice")
	set(t, env, KeyPassword, secret)

	if holds := env.Resumed(user, network, "alice"); holds != 0 {
		t.Fatalf("holds = %d, want 0", holds)
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("unexpected sends: %v", lines(sent))
	}
	p.mu.Lock()
	s := p.sessions[plugin.UserNetwork{User: user, Network: network}]
	p.mu.Unlock()
	if s == nil || s.phase != phaseIdle || s.nick != "alice" {
		t.Fatalf("session = %+v, want idle and tracking the nick", s)
	}
}

func TestLiveLoadedWithoutReconnect(t *testing.T) {
	env, _ := newEnv(t)
	ctx := context.Background()
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)

	// Simulate an already-connected upstream without OnUpstreamConnected.
	env.Backend.UpstreamNicks[user+"/"+network] = "alice"

	// Status command and Web UI panel must reflect the live connection.
	replies, err := env.Command(user, network, false, "qauth", "status")
	if err != nil {
		t.Fatalf("qauth status: %v", err)
	}
	if joined := strings.Join(replies, "\n"); strings.Contains(joined, "not connected") {
		t.Fatalf("status replies = %q, want connected", joined)
	}

	netReq := plugin.UIRequest{Scope: plugin.ScopeNetwork, User: user, Network: network}
	panels, _, err := env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	if got := panels[0].Rows[0].Cells; got[3] == "Not connected" {
		t.Fatalf("panel row = %v, want connected", got)
	}

	// qauth auth command must initiate login without reconnect.
	if _, err := env.Command(user, network, false, "qauth", "auth"); err != nil {
		t.Fatalf("qauth auth: %v", err)
	}
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("auth sent = %v", got)
	}

	// Login action on a fresh plugin instance also works without reconnect.
	env2, _ := newEnv(t)
	set(t, env2, KeyUsername, account)
	set(t, env2, KeyPassword, secret)
	env2.Backend.UpstreamNicks[user+"/"+network] = "alice"
	if _, err := env2.Manager.RunAction(ctx, pluginName, "login", netReq); err != nil {
		t.Fatalf("login action: %v", err)
	}
	if got := lines(env2.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("login action sent = %v", got)
	}

	// Upstream Q notice on a fresh instance creates session and triggers re-auth.
	env3, _ := newEnv(t)
	set(t, env3, KeyUsername, account)
	set(t, env3, KeyPassword, secret)
	env3.Manager.UpstreamMessage(ctx, &plugin.MessageEvent{
		User:    user,
		Network: network,
		Nick:    "alice",
		Msg:     irc.MustParseMessage(qPrefix + " NOTICE alice :You are not authed."),
	})
	if got := lines(env3.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("re-auth sent = %v", got)
	}
}

func TestModeCombinedStringsAndOutsidePhaseHide(t *testing.T) {
	env, p := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)

	_, outstanding := env.Connected(user, network, "alice")
	env.Upstream(user, network, qPrefix+" NOTICE alice :CHALLENGE abc HMAC-SHA-256")
	env.Upstream(user, network, qPrefix+" NOTICE alice :You are now logged in as fishking.")
	env.Backend.Sent()

	// +i-x must NOT mark host as hidden or release joins.
	env.Upstream(user, network, ":alice!a@host MODE alice :+i-x")
	if outstanding() != 1 {
		t.Fatal("+i-x unexpectedly released joins")
	}

	// -i+x MUST mark host as hidden and release joins.
	env.Upstream(user, network, ":alice!a@host MODE alice :-i+x")
	if outstanding() != 0 {
		t.Fatal("-i+x failed to release joins")
	}
	p.mu.Lock()
	hidden := p.sessions[plugin.UserNetwork{User: user, Network: network}].hidden
	p.mu.Unlock()
	if !hidden {
		t.Fatal("s.hidden = false after -i+x")
	}

	// Removing -x outside phaseHide updates s.hidden to false.
	env.Upstream(user, network, ":alice!a@host MODE alice :-x")
	p.mu.Lock()
	hidden = p.sessions[plugin.UserNetwork{User: user, Network: network}].hidden
	p.mu.Unlock()
	if hidden {
		t.Fatal("s.hidden remained true after -x outside phaseHide")
	}
}

func TestHelpAuthenticateDoesNotTriggerReauth(t *testing.T) {
	env, _ := newEnv(t)
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)

	// Connected via resume (phaseIdle, not phaseDone).
	env.Resumed(user, network, "alice")
	env.Backend.Sent()

	// Q HELP AUTH mentions "authenticate" — must NOT trigger re-auth.
	env.Upstream(user, network, qPrefix+" NOTICE alice :AUTH allows you to authenticate with Q.")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("spurious re-auth on help text: %v", lines(sent))
	}

	// Specific Q re-auth prompt MUST trigger re-auth.
	env.Upstream(user, network, qPrefix+" NOTICE alice :You must be authed to use that command.")
	if got := lines(env.Backend.Sent()); !slices.Equal(got, []string{"up PRIVMSG Q@CServe.quakenet.org CHALLENGE"}) {
		t.Fatalf("expected re-auth on 'must be authed', got %v", got)
	}
}

func TestEchoesExpireCappedAndCleared(t *testing.T) {
	env, p := newEnv(t)
	now := time.Unix(2000, 0)
	p.nowFn = func() time.Time { return now }
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	set(t, env, KeyMethod, "plain")

	env.Connected(user, network, "alice")
	env.Backend.Sent()

	for i := 0; i < services.MaxEchoes+10; i++ {
		if _, err := env.Command(user, network, false, "qauth", "auth"); err != nil {
			t.Fatalf("auth %d: %v", i, err)
		}
	}
	p.mu.Lock()
	count := len(p.sessions[plugin.UserNetwork{User: user, Network: network}].echoes)
	p.mu.Unlock()
	if count > services.MaxEchoes {
		t.Fatalf("echoes count = %d, exceeds cap %d", count, services.MaxEchoes)
	}

	if _, err := env.Command(user, network, false, "qauth", "clear"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	p.mu.Lock()
	count = len(p.sessions[plugin.UserNetwork{User: user, Network: network}].echoes)
	p.mu.Unlock()
	if count != 0 {
		t.Fatalf("echoes not cleared on qauth clear: %d", count)
	}

	// Entries expire after services.EchoTTL.
	set(t, env, KeyUsername, account)
	set(t, env, KeyPassword, secret)
	if _, err := env.Command(user, network, false, "qauth", "auth"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(services.EchoTTL + time.Second)
	if m := env.Upstream(user, network, ":alice!a@host PRIVMSG Q@CServe.quakenet.org :AUTH "+account+" "+secret); m == nil {
		t.Fatal("expired echo was still dropped")
	}
}

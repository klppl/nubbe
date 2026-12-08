package ignore

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func newEnv(t *testing.T) *plugintest.Env {
	t.Helper()
	env := plugintest.New(t, New, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera", "oftc"}
	return env
}

func setMasks(t *testing.T, env *plugintest.Env, network, key string, masks ...string) {
	t.Helper()
	if err := env.Host.SetSetting(context.Background(), "alice", network, key, strings.Join(masks, "\n")); err != nil {
		t.Fatalf("SetSetting(%s, %s): %v", network, key, err)
	}
}

func TestRegistered(t *testing.T) {
	if !slices.Contains(plugin.Registered(), pluginName) {
		t.Fatalf("ignore not registered: %v", plugin.Registered())
	}
}

func TestDropsIgnoredSenders(t *testing.T) {
	env := newEnv(t)
	setMasks(t, env, "libera", KeyMasks, "Troll", "*!*@*.spam.example")

	dropped := []string{
		":troll!t@host PRIVMSG #chan :hello",
		":TROLL!t@host PRIVMSG alice :hi there",
		":troll!t@host NOTICE alice :notice",
		":troll!t@host PRIVMSG alice :\x01VERSION\x01",
		":troll!t@host PRIVMSG #chan :\x01ACTION waves\x01",
		":troll!t@host INVITE alice #trap",
		":someone!x@a.spam.example PRIVMSG #chan :spam",
		":Someone!X@A.SPAM.EXAMPLE NOTICE #chan :spam",
	}
	for _, line := range dropped {
		if env.Upstream("alice", "libera", line) != nil {
			t.Errorf("not dropped: %q", line)
		}
	}
	kept := []string{
		":friend!f@host PRIVMSG #chan :hello",
		":trolly!t@host PRIVMSG #chan :similar nick",
		":troll!t@host JOIN #chan",
		":troll!t@host PART #chan",
		":troll!t@host NICK troll2",
		":someone!x@spam.example.org PRIVMSG #chan :not matching",
	}
	for _, line := range kept {
		if env.Upstream("alice", "libera", line) == nil {
			t.Errorf("dropped: %q", line)
		}
	}
	// Network masks don't apply to other networks.
	if env.Upstream("alice", "oftc", ":troll!t@host PRIVMSG #chan :hello") == nil {
		t.Error("libera mask applied to oftc")
	}
	// Other users are unaffected.
	if env.Upstream("bob", "libera", ":troll!t@host PRIVMSG #chan :hello") == nil {
		t.Error("alice's mask applied to bob")
	}
}

func TestDropsIgnoredTAGMSG(t *testing.T) {
	env := newEnv(t)
	env.Connected("alice", "libera", "alice")
	setMasks(t, env, "libera", KeyMasks, "troll", "*!*@*.spam.example")

	dropped := []string{
		"@+typing=active :troll!t@host TAGMSG #chan",
		"@+draft/react=:+1:;+draft/reply=abc :troll!t@host TAGMSG #chan",
		"@+typing=active :someone!x@a.spam.example TAGMSG alice",
	}
	for _, line := range dropped {
		if env.Upstream("alice", "libera", line) != nil {
			t.Errorf("TAGMSG not dropped: %q", line)
		}
	}
	kept := []string{
		"@+typing=active :friend!f@host TAGMSG #chan",
		"@+typing=active :alice!a@host TAGMSG #chan",
	}
	for _, line := range kept {
		if env.Upstream("alice", "libera", line) == nil {
			t.Errorf("TAGMSG unexpectedly dropped: %q", line)
		}
	}
}

func TestGlobalMasks(t *testing.T) {
	env := newEnv(t)
	setMasks(t, env, "", KeyGlobalMasks, "*!*@bad.example")
	for _, network := range []string{"libera", "oftc"} {
		if env.Upstream("alice", network, ":x!y@bad.example PRIVMSG #c :hi") != nil {
			t.Errorf("global mask not applied on %s", network)
		}
	}
}

func TestNeverDropsServersOrSelf(t *testing.T) {
	env := newEnv(t)
	setMasks(t, env, "libera", KeyMasks, "*", "*!*@*")

	if env.Upstream("alice", "libera", ":irc.example.org NOTICE * :*** Looking up your hostname") == nil {
		t.Error("server notice dropped")
	}
	if env.Upstream("alice", "libera", "NOTICE alice :no prefix") == nil {
		t.Error("message without prefix dropped")
	}

	env.Connected("alice", "libera", "Alice")
	if env.Upstream("alice", "libera", ":alice!a@host PRIVMSG #chan :my own echo") == nil {
		t.Error("own message dropped")
	}
	if env.Upstream("alice", "libera", ":bob!b@host PRIVMSG #chan :everyone is ignored") != nil {
		t.Error("message matching * not dropped")
	}

	// Nick changes are tracked.
	env.Upstream("alice", "libera", ":Alice!a@host NICK alice_")
	if env.Upstream("alice", "libera", ":alice_!a@host PRIVMSG #chan :renamed") == nil {
		t.Error("own message dropped after nick change")
	}
	if env.Upstream("alice", "libera", ":alice!other@host PRIVMSG #chan :someone took my old nick") != nil {
		t.Error("old nick still treated as own")
	}
	// Someone else's nick change doesn't affect ours.
	env.Upstream("alice", "libera", ":bob!b@host NICK carol")
	if env.Upstream("alice", "libera", ":alice_!a@host PRIVMSG #chan :still me") == nil {
		t.Error("own message dropped after other nick change")
	}
}

func TestDisabledPluginDoesNotDrop(t *testing.T) {
	env := newEnv(t)
	setMasks(t, env, "libera", KeyMasks, "troll")
	if err := env.Host.SetSetting(context.Background(), "alice", "libera", plugin.EnabledKey, "false"); err != nil {
		t.Fatal(err)
	}
	if env.Upstream("alice", "libera", ":troll!t@host PRIVMSG #chan :hello") == nil {
		t.Error("dropped while disabled for the network")
	}
	if env.Upstream("alice", "oftc", ":troll!t@host PRIVMSG #chan :hello") == nil {
		t.Error("unexpected drop on oftc")
	}
}

func TestCommands(t *testing.T) {
	env := newEnv(t)
	run := func(network string, words ...string) []string {
		t.Helper()
		replies, err := env.Command("alice", network, false, words...)
		if err != nil {
			t.Fatalf("%v: %v", words, err)
		}
		return replies
	}

	replies := run("libera", "ignore", "list")
	if len(replies) != 2 || !strings.Contains(replies[0], "not ignoring anyone on libera") {
		t.Fatalf("list replies = %q", replies)
	}

	run("libera", "ignore", "add", "Troll", "spam!*@*")
	replies = run("libera", "ignore", "add", "troll")
	if !strings.Contains(strings.Join(replies, "\n"), "already ignoring") {
		t.Fatalf("duplicate add replies = %q", replies)
	}
	if got := env.Host.Setting("alice", "libera", KeyMasks); got != "Troll\nspam!*@*" {
		t.Fatalf("masks = %q", got)
	}
	if env.Upstream("alice", "libera", ":troll!t@h PRIVMSG #c :x") != nil {
		t.Fatal("mask added by command not applied")
	}

	run("", "ignore", "add", "-network", "oftc", "other")
	run("libera", "ignore", "add", "-global", "*!*@evil.example")
	if got := env.Host.Setting("alice", "oftc", KeyMasks); got != "other" {
		t.Fatalf("oftc masks = %q", got)
	}
	if got := env.Host.Setting("alice", "", KeyGlobalMasks); got != "*!*@evil.example" {
		t.Fatalf("global masks = %q", got)
	}

	replies = run("libera", "ignore", "list")
	joined := strings.Join(replies, "\n")
	if !strings.Contains(joined, "Troll, spam!*@*") || !strings.Contains(joined, "*!*@evil.example") {
		t.Fatalf("list replies = %q", replies)
	}

	replies = run("libera", "ignore", "del", "TROLL", "nobody")
	joined = strings.Join(replies, "\n")
	if !strings.Contains(joined, "nobody was not ignored") || !strings.Contains(joined, "no longer ignoring Troll") {
		t.Fatalf("del replies = %q", replies)
	}
	if got := env.Host.Setting("alice", "libera", KeyMasks); got != "spam!*@*" {
		t.Fatalf("masks after del = %q", got)
	}

	for _, args := range [][]string{
		{"ignore", "add"},
		{"ignore", "add", "bad mask"},
		{"ignore", "add", "a!b!c"},
		{"ignore", "add", "-network", "nope", "x"},
		{"ignore", "add", "-global", "-network", "oftc", "x"},
		{"ignore", "add", "-bogus", "x"},
		{"ignore", "list", "extra"},
	} {
		if _, err := env.Command("alice", "libera", false, args...); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
	// No current network.
	if _, err := env.Command("alice", "", false, "ignore", "add", "x"); err == nil || !strings.Contains(err.Error(), "-network") {
		t.Errorf("add without network: %v", err)
	}
}

func TestCompileMask(t *testing.T) {
	tests := []struct {
		in   string
		want mask
	}{
		{"Nick", mask{pattern: "nick"}},
		{"nick!user@host", mask{pattern: "nick!user@host", full: true}},
		{"*@host", mask{pattern: "*!*@host", full: true}},
		{"nick!user", mask{pattern: "nick!user@*", full: true}},
		{"!@", mask{pattern: "*!*@*", full: true}},
		{"[Foo]", mask{pattern: "{foo}"}},
	}
	for _, tc := range tests {
		if got := compileMask(tc.in); got != tc.want {
			t.Errorf("compileMask(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestGlobMatch(t *testing.T) {
	tests := []struct {
		pattern, s string
		want       bool
	}{
		{"", "", true},
		{"*", "", true},
		{"*", "anything", true},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"*!*@*.example", "n!u@h.example", true},
		{"*!*@*.example", "n!u@example", false},
		{"a*b*c", "aXXbYYc", true},
		{"a*b*c", "aXXbYY", false},
		{"**a", "bba", true},
		{"nick", "nick", true},
		{"nick", "nicks", false},
	}
	for _, tc := range tests {
		if got := globMatch(tc.pattern, tc.s); got != tc.want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", tc.pattern, tc.s, got, tc.want)
		}
	}
}

func TestCaseFolding(t *testing.T) {
	env := newEnv(t)
	setMasks(t, env, "libera", KeyMasks, "[Troll]")
	if env.Upstream("alice", "libera", ":{troll}!t@h PRIVMSG #c :x") != nil {
		t.Error("rfc1459 folding not applied")
	}
}

func TestMaskCacheBounded(t *testing.T) {
	p := New().(*Plugin)
	for i := 0; i < maxCompiled*2; i++ {
		p.masks(strings.Repeat("x", i+1))
	}
	if len(p.compiled) > maxCompiled {
		t.Fatalf("cache size = %d", len(p.compiled))
	}
}

func TestPanelsAndActions(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()

	// Server scope has no panels or actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("server UI = %v, %v, %v", panels, actions, err)
	}

	// Test both network scope and user (global) scope.
	for _, tc := range []struct {
		name    string
		req     plugin.UIRequest
		setting string
		network string
	}{
		{"network", plugin.UIRequest{Scope: plugin.ScopeNetwork, User: "alice", Network: "libera"}, KeyMasks, "libera"},
		{"user", plugin.UIRequest{Scope: plugin.ScopeUser, User: "alice"}, KeyGlobalMasks, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panels, actions, err := env.Manager.PluginUI(ctx, pluginName, tc.req)
			if err != nil || len(panels) != 1 || panels[0].Title != "Ignored masks" || len(panels[0].Rows) != 0 || len(actions) != 2 {
				t.Fatalf("empty UI = %+v, %+v, %v", panels, actions, err)
			}

			// Ignore two masks via action.
			addReq := tc.req
			addReq.Values = map[string]string{"masks": "Troll\n*!*@*.spam.example"}
			res, err := env.Manager.RunAction(ctx, pluginName, "ignore", addReq)
			if err != nil || !strings.Contains(res.Message, "Troll") {
				t.Fatalf("ignore action = %v, %v", res, err)
			}
			if got := env.Host.Setting("alice", tc.network, tc.setting); got != "Troll\n*!*@*.spam.example" {
				t.Fatalf("setting = %q", got)
			}

			panels, _, err = env.Manager.PluginUI(ctx, pluginName, tc.req)
			if err != nil || len(panels[0].Rows) != 2 {
				t.Fatalf("panels = %+v, %v", panels, err)
			}
			if panels[0].Rows[0].Cells[0] != "Troll" || len(panels[0].Rows[0].Actions) != 1 || panels[0].Rows[0].Actions[0].Action != "remove" {
				t.Fatalf("row 0 = %+v", panels[0].Rows[0])
			}

			// Remove via row action.
			rmAct := panels[0].Rows[0].Actions[0]
			rmReq := tc.req
			rmReq.Values = rmAct.Values
			if _, err := env.Manager.RunAction(ctx, pluginName, rmAct.Action, rmReq); err != nil {
				t.Fatalf("remove action: %v", err)
			}
			if got := env.Host.Setting("alice", tc.network, tc.setting); got != "*!*@*.spam.example" {
				t.Fatalf("setting after remove = %q", got)
			}

			// Error paths.
			for _, bad := range []struct {
				action string
				values map[string]string
			}{
				{"ignore", map[string]string{"masks": ""}},
				{"ignore", map[string]string{"masks": "bad mask"}},
				{"ignore", map[string]string{"masks": "a!b!c"}},
				{"remove", map[string]string{"mask": ""}},
				{"remove", map[string]string{"mask": "nobody"}},
			} {
				badReq := tc.req
				badReq.Values = bad.values
				if _, err := env.Manager.RunAction(ctx, pluginName, bad.action, badReq); err == nil {
					t.Errorf("RunAction(%s, %v) succeeded, want error", bad.action, bad.values)
				}
			}
		})
	}
}

func TestConcurrentIgnoreListEdits(t *testing.T) {
	var p *Plugin
	env := plugintest.New(t, func() plugin.Plugin {
		p = New().(*Plugin)
		return p
	}, nil)
	ctx := context.Background()
	tgt := target{network: "libera"}

	const n = 12
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if _, _, err := p.addMasks(ctx, env.Host, "alice", tgt, []string{fmt.Sprintf("troll%d", id)}); err != nil {
				t.Errorf("addMasks(%d): %v", id, err)
			}
		}(i)
	}
	wg.Wait()
	got := splitList(env.Host.Setting("alice", "libera", KeyMasks))
	if len(got) != n {
		t.Fatalf("concurrent addMasks lost entries: got %d (%v), want %d", len(got), got, n)
	}
}

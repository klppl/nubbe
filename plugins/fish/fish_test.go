package fish

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
	"golang.org/x/crypto/blowfish"
	"gopkg.in/irc.v4"
)

const testKey = "0123456789abcdef"

func TestKnownAnswers(t *testing.T) {
	// OpenSSL 3: printf 'fish test\000xx\000yy\000' | openssl enc -bf-{cbc,ecb}
	// -provider legacy -K 30313233343536373839616263646566 -nopad
	// CBC uses -iv 3132333435363738, prepended to the ciphertext before encoding.
	// ECB ciphertext 8d06192b3cbb1b4f5809e62934d01c78 is encoded with the FiSH alphabet.
	block, err := blowfish.NewCipher([]byte(testKey))
	if err != nil {
		t.Fatal(err)
	}
	for _, frame := range []string{
		"+OK Dhliw.fYV/B0sl/oo.dMS0M/",
		"+OK *MTIzNDU2NziZ+aIvKn82e/di5QHlV5IE",
		"mcps *MTIzNDU2NziZ+aIvKn82e/di5QHlV5IE",
	} {
		if got, ok := decrypt(block, frame); !ok || got != "fish test" {
			t.Errorf("decrypt(%s) = %q, %v", frame, got, ok)
		}
	}
	for _, invalid := range []string{"+OK *", "+OK ....", "+OK *aaa="} {
		if _, ok := decrypt(block, invalid); ok {
			t.Errorf("accepted malformed frame %q", invalid)
		}
	}
}

func TestFishBase64(t *testing.T) {
	data := make([]byte, 256)
	for i := range data {
		data[i] = byte(i)
	}
	if got := fishDecode(fishEncode(data)); !bytes.Equal(got, data) {
		t.Fatal("FiSH base64 did not round trip")
	}
	if fishDecode(".....z......") != nil {
		t.Fatal("accepted out-of-range sixth digit")
	}
}

func TestHooks(t *testing.T) {
	env := plugintest.New(t, New, nil)
	for _, target := range []string{"#CHAN", "Alice"} {
		if _, err := env.Command("user", "net", false, "fish", "setkey", target, testKey); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.Host.SetSetting(context.Background(), "user", "net", "mark", "[enc] "); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ out, in, want string }{
		{"PRIVMSG Alice :hello", ":alice!u@host PRIVMSG user :", "[enc] hello"},
		{"NOTICE Alice :hello", ":alice!u@host NOTICE user :", "[enc] hello"},
		{"PRIVMSG #chan :\x01ACTION waves\x01", ":alice!u@host PRIVMSG #chan :", "\x01ACTION [enc] waves\x01"},
		{"TOPIC #chan :hello", ":server 332 user #chan :", "[enc] hello"},
		{"TOPIC #chan :hello", ":alice!u@host TOPIC #chan :", "[enc] hello"},
	} {
		out := env.UpstreamSend("user", "net", tc.out)
		text := out.Params[1]
		if !strings.Contains(text, "+OK *") {
			t.Fatalf("expected ciphertext for %q", tc.out)
		}
		if got := env.UpstreamSend("user", "net", out.String()).Params[1]; got != text {
			t.Fatalf("already-encrypted line changed for %q", tc.out)
		}
		in := env.Upstream("user", "net", tc.in+text)
		if got := in.Params[len(in.Params)-1]; got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
		if got := env.Upstream("user", "other", tc.in+text).Params[len(in.Params)-1]; got != text {
			t.Errorf("key unexpectedly applied across networks")
		}
	}
	status := &plugin.MessageEvent{
		User: "user", Network: "net", StatusMsg: "+", ChannelTypes: "#&",
		Msg: &irc.Message{Command: "NOTICE", Params: []string{"+#chan", "hello"}},
	}
	if env.Manager.UpstreamSend(context.Background(), status) != plugin.Continue ||
		!strings.HasPrefix(status.Msg.Params[1], "+OK *") {
		t.Fatal("status-prefixed channel did not use the channel key")
	}
	if err := env.Host.SetSetting(context.Background(), "user", "net", "encrypt-outgoing", "false"); err != nil {
		t.Fatal(err)
	}
	if got := env.UpstreamSend("user", "net", "NOTICE Alice :hello").Params[1]; got != "hello" {
		t.Fatal("disabled outgoing encryption still changed message")
	}
}

func TestChunking(t *testing.T) {
	for _, mode := range []string{"ecb", "cbc"} {
		t.Run(mode, func(t *testing.T) {
			env := plugintest.New(t, New, nil)
			if err := setKey(context.Background(), env.Host, "user", "net", "#chan", mode, testKey); err != nil {
				t.Fatal(err)
			}
			plain := strings.Repeat("ü🥾abc", 100)
			first := env.UpstreamSend("user", "net", "PRIVMSG #chan :"+plain)
			parts := []string{first.Params[1]}
			for _, sent := range env.Backend.Sent() {
				parts = append(parts, sent.Msg.Params[1])
			}
			if len(parts) < 3 {
				t.Fatalf("got only %d chunks", len(parts))
			}
			var joined strings.Builder
			for i, part := range parts {
				if size := len("PRIVMSG #chan :") + len(part); size > 510 {
					t.Errorf("part %d is %d bytes", i, size)
				}
				msg := env.Upstream("user", "net", ":nick!u@host PRIVMSG #chan :"+part)
				if !utf8.ValidString(msg.Params[1]) {
					t.Fatalf("part %d split a UTF-8 rune", i)
				}
				joined.WriteString(msg.Params[1])
			}
			if joined.String() != plain {
				t.Fatal("chunks did not reconstruct message")
			}
			if env.UpstreamSend("user", "net", "TOPIC #chan :"+plain) != nil {
				t.Fatal("oversized topic was sent")
			}
		})
	}
}

func TestDH1080(t *testing.T) {
	for _, bad := range []string{"", dhEncode([]byte{0}), dhEncode([]byte{1}), dhEncode(dhUpper.Bytes()), dhEncode(dhPrime.Bytes())} {
		if dhPeer(bad) != nil {
			t.Fatal("accepted invalid DH public key")
		}
	}
	alice, bob := plugintest.New(t, New, nil), plugintest.New(t, New, nil)
	if _, err := alice.Command("alice", "net", false, "fish", "keyx", "bob"); err != nil {
		t.Fatal(err)
	}
	wait := func(env *plugintest.Env, prefix string) string {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			for _, sent := range env.Backend.Sent() {
				if sent.Upstream && strings.HasPrefix(sent.Msg.Params[1], prefix) {
					return sent.Msg.Params[1]
				}
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("did not send %s", prefix)
		return ""
	}
	init := wait(alice, "DH1080_INIT ")
	if bob.Upstream("bob", "net", fmt.Sprintf(":alice!u@host NOTICE bob :%s", init)) != nil {
		t.Fatal("INIT was delivered to clients")
	}
	finish := wait(bob, "DH1080_FINISH ")
	if alice.Upstream("alice", "net", fmt.Sprintf(":bob!u@host NOTICE alice :%s", finish)) != nil {
		t.Fatal("FINISH was delivered to clients")
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		mode, key := lookup(alice.Host, "alice", "net", "bob")
		if key != "" {
			peerMode, peerKey := lookup(bob.Host, "bob", "net", "alice")
			if mode != "cbc" || mode != peerMode || key != peerKey || len(key) != 43 {
				t.Fatal("parties did not derive the same CBC key")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("initiator did not store the derived key")
}

func TestPanelsAndActions(t *testing.T) {
	env := plugintest.New(t, New, nil)
	ctx := context.Background()
	netReq := plugin.UIRequest{Scope: plugin.ScopeNetwork, User: "alice", Network: "libera"}

	// User/server scopes have no panels or actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, "fish", plugin.UIRequest{Scope: plugin.ScopeUser, User: "alice"}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("user UI = %v, %v, %v", panels, actions, err)
	}
	if panels, actions, err := env.Manager.PluginUI(ctx, "fish", plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("server UI = %v, %v, %v", panels, actions, err)
	}

	// Empty Keys panel.
	panels, actions, err := env.Manager.PluginUI(ctx, "fish", netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	if len(panels) != 1 || panels[0].Title != "Keys" || len(panels[0].Rows) != 0 {
		t.Fatalf("empty panels = %+v", panels)
	}
	if len(actions) != 3 {
		t.Fatalf("actions = %+v", actions)
	}

	// Set a CBC key and an ECB key (and a short key to verify masking never leaks full key).
	const longSecret = "SuperSecretFishKey12345"
	const shortSecret = "ab"
	res, err := env.Manager.RunAction(ctx, "fish", "set-key", plugin.UIRequest{
		Scope: plugin.ScopeNetwork, User: "alice", Network: "libera",
		Values: map[string]string{"target": "#secret", "key": longSecret},
	})
	if err != nil || !strings.Contains(res.Message, "CBC") {
		t.Fatalf("set-key CBC = %v, %v", res, err)
	}
	if strings.Contains(res.Message, longSecret) {
		t.Fatalf("set-key message leaked secret: %q", res.Message)
	}
	res, err = env.Manager.RunAction(ctx, "fish", "set-key", plugin.UIRequest{
		Scope: plugin.ScopeNetwork, User: "alice", Network: "libera",
		Values: map[string]string{"target": "bob", "key": shortSecret, "mode": "ecb"},
	})
	if err != nil || !strings.Contains(res.Message, "ECB") {
		t.Fatalf("set-key ECB = %v, %v", res, err)
	}

	// Panel lists keys masked, never containing full secrets.
	panels, _, err = env.Manager.PluginUI(ctx, "fish", netReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	if len(panels[0].Rows) != 2 {
		t.Fatalf("rows = %+v", panels[0].Rows)
	}
	for _, row := range panels[0].Rows {
		for _, cell := range row.Cells {
			if strings.Contains(cell, longSecret) || strings.Contains(cell, shortSecret) {
				t.Fatalf("panel cell leaked secret: %q", cell)
			}
		}
		if len(row.Actions) != 1 || row.Actions[0].Action != "delete-key" || row.Actions[0].Label != "Delete" {
			t.Fatalf("unexpected row actions: %+v", row.Actions)
		}
	}
	// Verify long key shows prefix + ellipsis + length, short key shows only ellipsis + length.
	if panels[0].Rows[0].Cells[0] != "#secret" || panels[0].Rows[0].Cells[1] != "CBC" || !strings.HasPrefix(panels[0].Rows[0].Cells[2], "Su…") || !strings.Contains(panels[0].Rows[0].Cells[2], "23 bytes") {
		t.Fatalf("row 0 = %+v", panels[0].Rows[0])
	}
	if panels[0].Rows[1].Cells[0] != "bob" || panels[0].Rows[1].Cells[1] != "ECB" || panels[0].Rows[1].Cells[2] != "… (2 bytes)" {
		t.Fatalf("row 1 = %+v", panels[0].Rows[1])
	}

	// Delete via row action preset values.
	delAct := panels[0].Rows[0].Actions[0]
	if _, err := env.Manager.RunAction(ctx, "fish", delAct.Action, plugin.UIRequest{
		Scope: plugin.ScopeNetwork, User: "alice", Network: "libera", Values: delAct.Values,
	}); err != nil {
		t.Fatalf("delete-key: %v", err)
	}
	if _, key := lookup(env.Host, "alice", "libera", "#secret"); key != "" {
		t.Fatal("key not deleted")
	}

	// Start DH1080 key exchange via action.
	if _, err := env.Manager.RunAction(ctx, "fish", "key-exchange", plugin.UIRequest{
		Scope: plugin.ScopeNetwork, User: "alice", Network: "libera",
		Values: map[string]string{"nick": "carol"},
	}); err != nil {
		t.Fatalf("key-exchange: %v", err)
	}
	gotInit := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		for _, sent := range env.Backend.Sent() {
			if sent.Upstream && sent.Msg.Command == "NOTICE" && sent.Msg.Params[0] == "carol" && strings.HasPrefix(sent.Msg.Params[1], "DH1080_INIT ") {
				gotInit = true
			}
		}
		if gotInit {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !gotInit {
		t.Fatal("key-exchange action did not send DH1080_INIT")
	}

	// Error paths.
	badCalls := []struct {
		action string
		values map[string]string
	}{
		{"set-key", map[string]string{"target": "", "key": "secret"}},
		{"set-key", map[string]string{"target": "bad target", "key": "secret"}},
		{"set-key", map[string]string{"target": "#chan", "key": ""}},
		{"set-key", map[string]string{"target": "#chan", "key": strings.Repeat("x", 57)}},
		{"set-key", map[string]string{"target": "#chan", "key": "secret", "mode": "gcm"}},
		{"delete-key", map[string]string{"target": ""}},
		{"key-exchange", map[string]string{"nick": ""}},
		{"key-exchange", map[string]string{"nick": "#channel"}},
	}
	for _, tc := range badCalls {
		if _, err := env.Manager.RunAction(ctx, "fish", tc.action, plugin.UIRequest{
			Scope: plugin.ScopeNetwork, User: "alice", Network: "libera", Values: tc.values,
		}); err == nil {
			t.Errorf("RunAction(%s, %v) succeeded, want error", tc.action, tc.values)
		}
	}
}

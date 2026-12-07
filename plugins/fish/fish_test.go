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

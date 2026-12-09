package bouncer

import (
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

func TestBotMode(t *testing.T) {
	srv, network, uc := startChatHistoryServer(t, msgstore.DriverDB, "")

	tagged := createTestDownstream(t, srv)
	defer tagged.Close()
	registerDownstreamConnCaps(t, tagged, network, "message-tags")
	roundtrip(t, tagged)
	plain := createTestDownstream(t, srv)
	defer plain.Close()
	registerDownstreamConnCaps(t, plain, network)
	roundtrip(t, plain)

	// BouncerServ replies carry the bot tag, for clients that take tags.
	for _, tc := range []struct {
		dc   ircConn
		want bool
	}{{tagged, true}, {plain, false}} {
		tc.dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{serviceNick, "help"}})
		msg := readUntil(t, tc.dc, "BouncerServ reply", func(m *irc.Message) bool {
			return m.Prefix != nil && m.Prefix.Name == serviceNick
		}, nil)
		if _, ok := msg.Tags["bot"]; ok != tc.want {
			t.Errorf("bot tag on BouncerServ reply = %v, want %v: %v", ok, tc.want, msg)
		}
		roundtrip(t, tc.dc)
	}

	// An upstream bot's tag reaches clients with message-tags.
	uc.WriteMessage(&irc.Message{
		Tags:    irc.Tags{"bot": ""},
		Prefix:  &irc.Prefix{Name: "helper", User: "bot", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "beep"},
	})
	msg := readUntil(t, tagged, "bot PRIVMSG", func(m *irc.Message) bool { return m.Command == "PRIVMSG" }, nil)
	if _, ok := msg.Tags["bot"]; !ok {
		t.Errorf("upstream bot tag dropped: %v", msg)
	}

	// RPL_WHOISBOT goes to the client that asked, inside its WHOIS.
	plain.WriteMessage(&irc.Message{Command: "WHOIS", Params: []string{"helper"}})
	readUntil(t, uc, "upstream WHOIS", func(m *irc.Message) bool { return m.Command == "WHOIS" }, nil)
	for _, m := range []*irc.Message{
		{Prefix: testServerPrefix, Command: irc.RPL_WHOISUSER, Params: []string{testUsername, "helper", "bot", "example.org", "*", "Helper"}},
		{Prefix: testServerPrefix, Command: xirc.RPL_WHOISBOT, Params: []string{testUsername, "helper", "is a bot"}},
		{Prefix: testServerPrefix, Command: irc.RPL_ENDOFWHOIS, Params: []string{testUsername, "helper", "End of WHOIS"}},
	} {
		uc.WriteMessage(m)
	}
	readUntil(t, plain, "RPL_WHOISBOT", func(m *irc.Message) bool { return m.Command == xirc.RPL_WHOISBOT }, nil)
	for _, m := range roundtrip(t, tagged) {
		if m.Command == xirc.RPL_WHOISBOT {
			t.Errorf("another client's WHOIS reply leaked: %v", m)
		}
	}
}

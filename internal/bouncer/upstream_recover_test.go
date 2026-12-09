package bouncer

import (
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/xirc"
)

func TestEngine_recoveredLines(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	if !req.Recover {
		t.Fatal("nubbed did not ask the engine to recover saved lines")
	}
	dc := createTestDownstream(t, env.srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, env.network, "server-time")
	roundtrip(t, dc)

	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ts := "@time=" + xirc.FormatServerTime(t1)
	detachedAt := t1.Add(-time.Minute)
	lines := []string{
		ts + ";batch=old :bob!b@host PRIVMSG #chan :saved in channel",
		ts + " :oldnick!o@host JOIN #other",
		ts + " :carol!c@host PRIVMSG oldnick :saved private",
	}
	uc := req.reply(t, &engineproto.Reply{OK: true, Recovered: len(lines), RecoveredDetachedAt: &detachedAt}, lines...)
	registerUpstreamConn(t, uc)

	var privmsgs []*irc.Message
	msgs := readAllUntil(t, dc, "recovered notice", func(msg *irc.Message) bool {
		return msg.Command == "NOTICE" && msg.Prefix != nil && msg.Prefix.Name == serviceNick &&
			strings.Contains(msg.Params[1], "2 saved messages recovered")
	})
	for _, msg := range msgs {
		switch msg.Command {
		case "PRIVMSG":
			privmsgs = append(privmsgs, msg)
		case "JOIN":
			if msg.Params[0] == "#other" {
				t.Errorf("recovered JOIN was relayed: %v", msg)
			}
		}
	}
	if len(privmsgs) != 2 {
		t.Fatalf("client got %d recovered PRIVMSGs, want 2: %v", len(privmsgs), privmsgs)
	}
	if p := privmsgs[0]; p.Params[0] != "#chan" || p.Params[1] != "saved in channel" || p.Tags["time"] != xirc.FormatServerTime(t1) {
		t.Errorf("channel message = %v", p)
	}
	if p := privmsgs[1]; p.Params[0] != testUsername || p.Params[1] != "saved private" {
		t.Errorf("private message = %v, want it addressed to %q", p, testUsername)
	}

	info := lastConnect(t, env)
	if info == nil || !info.Engine || info.Resumed || !info.Gap || info.Recovered != 2 {
		t.Fatalf("LastConnect = %+v", info)
	}
	if !strings.Contains(info.Summary(), "2 saved messages recovered") {
		t.Errorf("summary = %q", info.Summary())
	}
}

package bouncer

import (
	"context"
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/engineproto"
)

// lastConnect returns the network's LastConnect from the admin API.
func lastConnect(t *testing.T, env *engineTestEnv) *adminapi.ConnectInfo {
	t.Helper()
	nets, err := env.srv.AdminService().ListNetworks(context.Background(), testUsername)
	if err != nil || len(nets) != 1 {
		t.Fatalf("ListNetworks = %+v, %v", nets, err)
	}
	return nets[0].LastConnect
}

func serviceStatus(t *testing.T, dc ircConn) string {
	t.Helper()
	dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{serviceNick, "network status"}})
	var lines []string
	for _, m := range roundtrip(t, dc) {
		if m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 {
			lines = append(lines, m.Params[1])
		}
	}
	return strings.Join(lines, "\n")
}

func TestResumeDiagnostics(t *testing.T) {
	for _, tt := range []struct {
		name     string
		buffered int
		gap      bool
		want     string
	}{
		{"replayed", 2, false, "2 buffered lines replayed"},
		{"gap", 0, true, "messages may have been missed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env := newEngineTestEnv(t, nil, nil)
			defer env.srv.Shutdown()
			req := env.engine.next(t, engineproto.OpConnect)
			var buffered []string
			for range tt.buffered {
				buffered = append(buffered, ":foo!f@host PRIVMSG #resumed :away")
			}
			uc := req.reply(t, &engineproto.Reply{OK: true, Resumed: true, State: resumeState(tt.buffered, tt.gap)}, buffered...)
			readAllUntil(t, uc, "NAMES", func(msg *irc.Message) bool { return msg.Command == "NAMES" })

			info := lastConnect(t, env)
			if info == nil || !info.Engine || !info.Resumed || info.Replayed != tt.buffered || info.Gap != tt.gap ||
				!info.DetachedAt.Equal(resumeBaseTime) {
				t.Fatalf("LastConnect = %+v", info)
			}

			dc := createTestDownstream(t, env.srv)
			defer dc.Close()
			registerDownstreamConn(t, dc, env.network)
			roundtrip(t, dc)
			if out := serviceStatus(t, dc); !strings.Contains(out, "resumed through nubbe-engine") || !strings.Contains(out, tt.want) {
				t.Errorf("network status = %q, want %q", out, tt.want)
			}
		})
	}
}

func TestResumeDiagnostics_freshEngineConnect(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()
	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	info := lastConnect(t, env)
	if info == nil || !info.Engine || info.Resumed || info.Replayed != 0 || info.At.IsZero() {
		t.Fatalf("LastConnect = %+v", info)
	}
	dc := createTestDownstream(t, env.srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, env.network)
	roundtrip(t, dc)
	if out := serviceStatus(t, dc); !strings.Contains(out, "new connection through nubbe-engine") {
		t.Errorf("network status = %q", out)
	}
}

package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

func livenessOptions() Options {
	return Options{PingInterval: 100 * time.Millisecond, PingTimeout: 100 * time.Millisecond}
}

// expectPing reads server-side lines until the liveness PING.
func (p *ircPeer) expectPing() {
	p.t.Helper()
	for {
		if line := p.read(); line == "PING :"+livenessToken {
			return
		}
	}
}

func TestLiveness_attached(t *testing.T) {
	_, client, _ := testEngine(t, livenessOptions())
	addr, accept := fakeIRC(t, nil)
	stream, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
	server := accept()

	// An answered PING keeps the connection, and the PONG is not relayed
	server.expectPing()
	server.send(":irc PONG irc :" + livenessToken)
	server.expectPing()
	server.send(":irc PONG irc :"+livenessToken, ":irc NOTICE * :after")
	if line := stream.read(); !strings.Contains(line, "NOTICE * :after") {
		t.Fatalf("stream got %q, want the NOTICE", line)
	}

	// A silent server is dropped, and nubbed sees the stream end
	server.expectPing()
	server.expectClosed()
	stream.expectClosed()
}

func TestLiveness_detached(t *testing.T) {
	_, client, _ := testEngine(t, livenessOptions())
	addr, accept := fakeIRC(t, nil)
	stream, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
	server := accept()
	server.send(":irc 001 Alex :Welcome")
	stream.read()
	stream.Close()
	waitDetached(t, client, 0, false)

	// The answered PONG is not buffered for the next nubbed
	server.expectPing()
	server.send(":irc PONG irc :" + livenessToken)
	server.expectPing()
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool {
		return len(s) == 1 && s[0].Buffered == 0
	})

	// A silent server is dropped and the session forgotten
	server.expectClosed()
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })
}

func TestLiveness_disabled(t *testing.T) {
	_, client, _ := testEngine(t, Options{PingInterval: -1})
	addr, accept := fakeIRC(t, nil)
	connect(t, client, &engineproto.DialOptions{Addr: addr})
	server := accept()
	server.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if line, err := server.r.ReadString('\n'); err == nil {
		t.Fatalf("server got %q with the liveness check disabled", line)
	}
}

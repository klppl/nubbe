package bouncer

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	"gopkg.in/irc.v4"
)

// newPipeConn returns a conn writing to one end of a pipe, and the other end.
func newPipeConn(t *testing.T, options connOptions) (*conn, ircConn) {
	t.Helper()
	a, b := net.Pipe()
	options.Logger = slog.New(slog.DiscardHandler)
	c := newConn(nil, newNetIRCConn(a), &options)
	t.Cleanup(func() { c.Close(); b.Close() })
	return c, newNetIRCConn(b)
}

func readCommand(t *testing.T, c ircConn) string {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	msg, err := c.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return msg.Command + " " + msg.Params[0]
}

func expectNothing(t *testing.T, c ircConn) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if msg, err := c.ReadMessage(); err == nil {
		t.Fatalf("unexpected message past the rate limit: %v", msg)
	}
}

func TestConnRateLimit(t *testing.T) {
	ctx := context.Background()
	c, peer := newPipeConn(t, connOptions{RateLimitDelay: time.Hour, RateLimitBurst: 2})
	for i := range 4 {
		c.SendMessage(ctx, &irc.Message{Command: "PRIVMSG", Params: []string{fmt.Sprint(i), "x"}})
	}
	if got := readCommand(t, peer); got != "PRIVMSG 0" {
		t.Fatalf("got %q", got)
	}
	if got := readCommand(t, peer); got != "PRIVMSG 1" {
		t.Fatalf("got %q", got)
	}
	expectNothing(t, peer)

	// A PONG overtakes the queued lines
	c.SendPriority(ctx, &irc.Message{Command: "PONG", Params: []string{"tok"}})
	if got := readCommand(t, peer); got != "PONG tok" {
		t.Fatalf("got %q, want the PONG", got)
	}

	// soju.im/SAFERATE turns the limit off, also for the line waiting for
	// a token
	c.rateLimit.Store(false)
	c.SendPriority(ctx, &irc.Message{Command: "PING", Params: []string{"wake"}})
	got := map[string]bool{}
	for range 3 {
		got[readCommand(t, peer)] = true
	}
	for _, want := range []string{"PING wake", "PRIVMSG 2", "PRIVMSG 3"} {
		if !got[want] {
			t.Errorf("missing %q after SAFERATE, got %v", want, got)
		}
	}
}

func TestConnNoRateLimit(t *testing.T) {
	ctx := context.Background()
	c, peer := newPipeConn(t, connOptions{RateLimitDelay: 0, RateLimitBurst: 1})
	for i := range 20 {
		c.SendMessage(ctx, &irc.Message{Command: "PRIVMSG", Params: []string{fmt.Sprint(i), "x"}})
	}
	for i := range 20 {
		if got, want := readCommand(t, peer), fmt.Sprintf("PRIVMSG %d", i); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

// A paste longer than the old 64-line queue is paced out without blocking
// the user goroutine, and the server's PINGs are still answered at once.
func TestUpstreamFlood_paste(t *testing.T) {
	db := createTempSqliteDB(t)
	dbUser := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, dbUser)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := *srv.Config()
	cfg.UpstreamFloodDelay = time.Hour
	cfg.UpstreamFloodBurst = 20 // enough for registration and the auto-away
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)

	const lines = 200
	for i := range lines {
		dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"#chan", fmt.Sprintf("line %d", i)}})
	}
	// The user goroutine is free: the bouncer answers the client
	roundtrip(t, dc)

	// Only the burst reaches the server; the PING is answered right away
	uc.WriteMessage(&irc.Message{Command: "PING", Params: []string{"alive"}})
	sent := 0
	for {
		uc.SetReadDeadline(time.Now().Add(5 * time.Second))
		msg, err := uc.ReadMessage()
		if err != nil {
			t.Fatalf("no PONG while %d lines were queued: %v", lines, err)
		}
		if msg.Command == "PONG" {
			break
		}
		if msg.Command == "PRIVMSG" {
			sent++
		}
	}
	if sent >= lines {
		t.Errorf("%d lines sent at once, want them paced", sent)
	}
}

func TestConnQueueRoom(t *testing.T) {
	ctx := context.Background()
	c, _ := newPipeConn(t, connOptions{RateLimitDelay: time.Hour, RateLimitBurst: 1, QueueSize: 4})
	if got := c.queueRoom(); got != 4 {
		t.Fatalf("empty queue room = %d", got)
	}
	// The first line is taken by the writer (blocked on the pipe); the
	// rest wait in the queue.
	for i := range 3 {
		c.SendMessage(ctx, &irc.Message{Command: "PRIVMSG", Params: []string{fmt.Sprint(i), "x"}})
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.queueRoom() != 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := c.queueRoom(); got != 2 {
		t.Fatalf("queue room = %d, want 2", got)
	}
}

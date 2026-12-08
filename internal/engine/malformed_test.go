package engine

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/xirc"
)

// A tag-only line used to panic the parser on the session's reader goroutine
// and crash the engine.
func TestTagOnlyLineDetached(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	nb, _ := connect(t, client, dial)
	srv := accept()
	srv.send(":irc 001 foo :hi")
	nb.expect(":irc 001 foo :hi")
	nb.Close()
	waitDetached(t, client, 0, false)

	srv.send("@a ", ":a!b@c PRIVMSG foo :after")
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool {
		return len(s) == 1 && !s[0].Attached && s[0].Buffered >= 1
	})
	next, rep := connect(t, client, dial)
	if !rep.Resumed {
		t.Fatalf("not resumed: %+v", rep)
	}
	for !strings.HasSuffix(next.read(), " :a!b@c PRIVMSG foo :after") {
	}
}

// The same line used to panic under the session lock while attached, which
// self-deadlocked the session: List, Close and shutdown hung.
func TestTagOnlyLineAttached(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, nil)
	nb, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
	srv := accept()
	srv.send(":irc 001 foo :hi")
	nb.expect(":irc 001 foo :hi")

	srv.send("@a ", ":a!b@c PRIVMSG foo :after")
	for nb.read() != ":a!b@c PRIVMSG foo :after" {
	}
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool {
		return len(s) == 1 && s[0].Attached && s[0].Nick == "foo"
	})
	srv.send("PING :live")
	nb.expect("PING :live")
}

// A panic on the server reader goroutine ends only that session.
func TestPanicReadingServer(t *testing.T) {
	var boom atomic.Bool
	now := func() time.Time {
		if boom.Load() {
			panic("test panic")
		}
		return epoch
	}
	_, client, _ := testEngine(t, Options{Now: now})
	addr, accept := fakeIRC(t, nil)
	nb, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
	srv := accept()
	srv.send(":irc 001 foo :hi")
	nb.expect(":irc 001 foo :hi")

	boom.Store(true)
	srv.send("PING :x")
	srv.expectClosed()
	nb.expectClosed()
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })
}

// A panic on the stream writer goroutine, here while detaching, ends only
// that session and does not leave the session lock held.
func TestPanicDetaching(t *testing.T) {
	var boom atomic.Bool
	now := func() time.Time {
		if boom.Load() {
			panic("test panic")
		}
		return epoch
	}
	_, client, _ := testEngine(t, Options{Now: now})
	addr, accept := fakeIRC(t, nil)
	nb, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
	srv := accept()
	srv.send(":irc 001 foo :hi")
	nb.expect(":irc 001 foo :hi")

	boom.Store(true)
	nb.Close()
	srv.expectClosed()
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })
}

// Blank and whitespace-only lines received while detached used to be replayed
// as "@time=… ", a tag-only line that crashed the resuming nubbed.
func TestBlankLineNotReplayed(t *testing.T) {
	_, client, _ := testEngine(t, Options{Now: func() time.Time { return epoch }})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	nb, _ := connect(t, client, dial)
	srv := accept()
	srv.send(":irc 001 foo :Welcome")
	nb.expect(":irc 001 foo :Welcome")
	nb.Close()
	waitDetached(t, client, 0, false)

	srv.send("", "   ", "@a ", ":a!b@c PRIVMSG foo :hi")
	waitDetached(t, client, 1, false)
	next, rep := connect(t, client, dial)
	if !rep.Resumed || rep.State.Buffered != 1 {
		t.Fatalf("unexpected resume: %+v", rep.State)
	}
	line := next.read()
	if _, err := xirc.ParseMessage(line); err != nil {
		t.Fatalf("replayed line %q: %v", line, err)
	}
	if want := "@time=2026-12-07T21:00:00.123Z :a!b@c PRIVMSG foo :hi"; line != want {
		t.Fatalf("got %q, want %q", line, want)
	}
}

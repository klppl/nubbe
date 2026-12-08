package bouncer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"
)

// countGoroutines returns how many goroutines have fn in their stack.
func countGoroutines(fn string) int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	count := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, fn) {
			count++
		}
	}
	return count
}

func waitGoroutines(t *testing.T, fn string, max int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for countGoroutines(fn) > max {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines still in %s, want at most %d", countGoroutines(fn), fn, max)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// fillUserQueue blocks the user goroutine and waits until its event queue is
// full. The returned function lets the user goroutine go on.
func fillUserQueue(t *testing.T, u *user) (release func()) {
	t.Helper()
	ch := make(chan struct{})
	blocked := make(chan struct{})
	u.events <- eventUserCall{fn: func(ctx context.Context, u *user) {
		close(blocked)
		<-ch
	}}
	<-blocked
	deadline := time.Now().Add(5 * time.Second)
	for len(u.events) < cap(u.events) {
		if time.Now().After(deadline) {
			t.Fatalf("user event queue did not fill up: %d/%d", len(u.events), cap(u.events))
		}
		time.Sleep(10 * time.Millisecond)
	}
	return func() { close(ch) }
}

func startUserWithUpstream(t *testing.T) (*Server, *user, ircConn) {
	t.Helper()
	db := createTempSqliteDB(t)
	record := createTestUser(t, db)
	_, upstream := createTestUpstream(t, db, record)
	t.Cleanup(func() { upstream.Close() })

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}

	uc := mustAccept(t, upstream)
	t.Cleanup(func() { uc.Close() })
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	u := srv.getUser(testUsername)
	if u == nil {
		t.Fatal("user not loaded")
	}
	return srv, u, uc
}

// flood keeps the upstream sending until the connection is closed.
func flood(uc ircConn) {
	go func() {
		for i := 0; ; i++ {
			err := uc.WriteMessage(&irc.Message{
				Prefix:  &irc.Prefix{Name: "flooder"},
				Command: "NOTICE",
				Params:  []string{testUsername, fmt.Sprintf("line %d", i)},
			})
			if err != nil {
				return
			}
		}
	}()
}

// Stopping a user whose event queue is full must not leave the upstream
// reader goroutine blocked forever on u.events.
func TestUserStopWithFullQueueDoesNotLeakReader(t *testing.T) {
	const reader = "bouncer.(*upstreamConn).readMessages"
	baseline := countGoroutines(reader)

	srv, u, uc := startUserWithUpstream(t)
	defer srv.Shutdown()

	flood(uc)
	release := fillUserQueue(t, u)

	stopped := make(chan error, 1)
	go func() { stopped <- u.stop(context.Background()) }()
	release()
	if err := <-stopped; err != nil {
		t.Fatalf("stop: %v", err)
	}

	waitGoroutines(t, reader, baseline)
}

// Shutdown must not hold s.lock while it waits on a full user queue: the user
// goroutine may need the lock to make progress.
func TestShutdownWithFullQueueAndLockingUser(t *testing.T) {
	srv, u, _ := startUserWithUpstream(t)

	ch := make(chan struct{})
	blocked := make(chan struct{})
	u.events <- eventUserCall{fn: func(ctx context.Context, u *user) {
		close(blocked)
		<-ch
		u.srv.getUser(u.Username) // takes s.lock
	}}
	<-blocked
	for len(u.events) < cap(u.events) {
		u.events <- eventUserCall{fn: func(ctx context.Context, u *user) {}}
	}

	done := make(chan struct{})
	go func() {
		srv.Shutdown()
		close(done)
	}()
	time.Sleep(100 * time.Millisecond) // let Shutdown block on the full queue
	close(ch)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown deadlocked")
	}
}

// A panic in the user goroutine must close that user's connections and let
// the user log in again without restarting nubbed.
func TestUserPanicStopsNetworksAndReloadsOnLogin(t *testing.T) {
	db := createTempSqliteDB(t)
	record := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, record)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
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

	u := srv.getUser(testUsername)
	u.events <- eventUserCall{fn: func(ctx context.Context, u *user) {
		panic("test panic")
	}}

	// The upstream connection is closed rather than leaked.
	uc.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, err := uc.ReadMessage()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("upstream connection still open after the user goroutine panicked")
		} else if err != nil {
			break
		}
	}
	uc.SetReadDeadline(time.Time{})

	// The next login loads the user again, which reconnects upstream.
	dc2 := createTestDownstream(t, srv)
	defer dc2.Close()
	registerDownstreamConn(t, dc2, network)
	uc2 := mustAccept(t, upstream)
	defer uc2.Close()
	registerUpstreamConn(t, uc2)
}

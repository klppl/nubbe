package engine

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

func TestReconfigure_trimsBuffer(t *testing.T) {
	e, client, _ := testEngine(t, Options{BufferLines: 10})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	server := detachWithLines(t, client, dial, accept, 3, false,
		":bob PRIVMSG #a :1", ":bob PRIVMSG #a :2", ":bob PRIVMSG #a :3")

	// Raising a limit keeps the buffer
	e.Reconfigure(Options{BufferLines: 20})
	waitDetached(t, client, 3, false)

	// Lowering it below what the session holds overflows to a gap
	e.Reconfigure(Options{BufferLines: 2})
	waitDetached(t, client, 0, true)
	if st := e.Stats(); st.BufferGaps != 1 || st.SessionsWithGap != 1 {
		t.Fatalf("stats after trim = %+v", st)
	}

	// Dropped: the session is in a gap
	server.send(":bob PRIVMSG #a :4", "PING :barrier")
	server.expect("PONG barrier")
	stream, rep := connect(t, client, dial)
	if !rep.Resumed || rep.State == nil || !rep.State.Gap || rep.State.Buffered != 0 {
		t.Fatalf("resume after trim = %+v", rep.State)
	}
	server.send(":bob PRIVMSG #a :live")
	stream.expect(":bob PRIVMSG #a :live")
}

func TestReconfigure_liveness(t *testing.T) {
	e, client, _ := testEngine(t, Options{PingInterval: -1})
	addr, accept := fakeIRC(t, nil)
	connect(t, client, &engineproto.DialOptions{Addr: addr})
	server := accept()
	e.Reconfigure(livenessOptions())
	server.expectPing()
	server.expectClosed()
}

func TestReconfigure_maxDetach(t *testing.T) {
	e, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, nil)
	detachWithLines(t, client, &engineproto.DialOptions{Addr: addr}, accept, 1, false, ":bob PRIVMSG #a :1")
	e.Reconfigure(Options{MaxDetach: 10 * time.Millisecond})
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })
}

// TestReconfigure_whileBuffering reloads limits while detached sessions
// buffer, for the race detector.
func TestReconfigure_whileBuffering(t *testing.T) {
	e, client, _ := testEngine(t, Options{BufferDir: t.TempDir(), BufferSync: time.Millisecond})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	const sessions = 4
	var servers []*ircPeer
	for i := range sessions {
		conn, _, err := client.Connect(context.Background(), fmt.Sprintf("s%d", i), dial)
		if err != nil {
			t.Fatal(err)
		}
		stream := peer(t, conn)
		server := accept()
		server.send(":irc 001 Alex :Welcome")
		stream.expect(":irc 001 Alex :Welcome")
		conn.Close()
		servers = append(servers, server)
	}
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool {
		for _, info := range s {
			if info.Attached {
				return false
			}
		}
		return len(s) == sessions
	})

	var wg sync.WaitGroup
	for _, server := range servers {
		wg.Go(func() {
			for i := range 300 {
				server.send(fmt.Sprintf(":bob PRIVMSG #a :line %d", i))
			}
		})
	}
	wg.Go(func() {
		for i := range 50 {
			e.Reconfigure(Options{
				BufferLines:  50 + i*10,
				BufferBytes:  8192 + i*512,
				BufferSync:   time.Duration(i%3) * time.Millisecond,
				MaxDetach:    time.Hour,
				PingInterval: time.Minute,
				AllowedUIDs:  []int{i},
			})
			e.Stats()
			client.List(context.Background())
		}
	})
	wg.Wait()

	// Every session still resumes
	for i, server := range servers {
		server.send("PING :barrier")
		server.expect("PONG barrier")
		conn, rep, err := client.Connect(context.Background(), fmt.Sprintf("s%d", i), dial)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if !rep.Resumed {
			t.Fatalf("session %d did not resume: %+v", i, rep)
		}
	}
}

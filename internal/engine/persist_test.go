package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

func persistOptions(dir string) Options {
	return Options{BufferDir: dir, Now: func() time.Time { return epoch }}
}

func connectRecover(t *testing.T, client *engineproto.Client, dial *engineproto.DialOptions) (*ircPeer, *engineproto.Reply) {
	t.Helper()
	conn, rep, err := client.ConnectRecover(context.Background(), "one", dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return peer(t, conn), rep
}

// detachWithLines registers a session, detaches it and has the server send
// lines while detached.
func detachWithLines(t *testing.T, client *engineproto.Client, dial *engineproto.DialOptions, accept func() *ircPeer, buffered int, gap bool, lines ...string) *ircPeer {
	t.Helper()
	stream, _ := connect(t, client, dial)
	server := accept()
	server.send(":irc 001 Alex :Welcome")
	stream.expect(":irc 001 Alex :Welcome")
	stream.Close()
	waitDetached(t, client, 0, false)
	server.send(lines...)
	waitDetached(t, client, buffered, gap)
	return server
}

func bufferFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*"+persistExt))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestPersistAcrossEngineRestart(t *testing.T) {
	dir := t.TempDir()
	_, client, stop := testEngine(t, persistOptions(dir))
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	server := detachWithLines(t, client, dial, accept, 2, false,
		":bob!b@h PRIVMSG #chan :one", "@time=2026-01-01T00:00:00.000Z :bob!b@h PRIVMSG Alex :two")
	if files := bufferFiles(t, dir); len(files) != 1 {
		t.Fatalf("buffer files = %v", files)
	}

	stop()
	server.expect("QUIT :nubbe-engine shutting down")
	server.Close()

	// A new engine on the same directory: the connection is new, and the
	// saved lines come first
	_, client2, _ := testEngine(t, persistOptions(dir))
	stream, rep := connectRecover(t, client2, dial)
	server2 := accept()
	if rep.Resumed || rep.Recovered != 2 || rep.RecoveredGap || rep.RecoveredDetachedAt == nil || !rep.RecoveredDetachedAt.Equal(epoch) {
		t.Fatalf("reply = %+v", rep)
	}
	want := []string{
		"@time=2026-12-07T21:00:00.123Z :bob!b@h PRIVMSG #chan :one",
		"@time=2026-01-01T00:00:00.000Z :bob!b@h PRIVMSG Alex :two",
	}
	if strings.Join(rep.RecoveredLines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("recovered lines = %q", rep.RecoveredLines)
	}
	server2.send(":irc NOTICE * :live")
	stream.expect(":irc NOTICE * :live")
	if files := bufferFiles(t, dir); len(files) != 0 {
		t.Fatalf("buffer files after recovery = %v", files)
	}
	// Recovered lines are not tracked as the new session's state
	waitSessions(t, client2, func(s []engineproto.SessionInfo) bool { return len(s) == 1 && s[0].Nick == "" })
}

func TestPersistAfterServerDisconnect(t *testing.T) {
	for _, tt := range []struct {
		name    string
		recover bool
	}{{"recover", true}, {"no recover", false}} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			options := persistOptions(dir)
			options.BufferSync = 10 * time.Millisecond // periodic sync
			_, client, _ := testEngine(t, options)
			addr, accept := fakeIRC(t, nil)
			dial := &engineproto.DialOptions{Addr: addr}
			server := detachWithLines(t, client, dial, accept, 1, false, ":bob!b@h PRIVMSG #chan :saved")
			server.Close()
			waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })

			var rep *engineproto.Reply
			if tt.recover {
				_, rep = connectRecover(t, client, dial)
			} else {
				_, rep = connect(t, client, dial)
			}
			accept()
			if want := map[bool]int{true: 1, false: 0}[tt.recover]; rep.Recovered != want || len(rep.RecoveredLines) != want {
				t.Fatalf("reply = %+v, want %d recovered", rep, want)
			}
			if files := bufferFiles(t, dir); len(files) != 0 {
				t.Fatalf("buffer files = %v", files)
			}
		})
	}
}

func TestPersistGap(t *testing.T) {
	dir := t.TempDir()
	options := persistOptions(dir)
	options.BufferLines = 1
	_, client, _ := testEngine(t, options)
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	server := detachWithLines(t, client, dial, accept, 0, true, ":bob!b@h PRIVMSG #chan :one", ":bob!b@h PRIVMSG #chan :two")
	server.Close()
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })
	_, rep := connectRecover(t, client, dial)
	accept()
	if rep.Recovered != 0 || !rep.RecoveredGap {
		t.Fatalf("reply = %+v", rep)
	}
}

func TestPersistRemovedOnResumeAndClose(t *testing.T) {
	dir := t.TempDir()
	_, client, _ := testEngine(t, persistOptions(dir))
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	server := detachWithLines(t, client, dial, accept, 1, false, ":bob!b@h PRIVMSG #chan :one")

	// A resume replays from memory and drops the file
	stream, rep := connectRecover(t, client, dial)
	if !rep.Resumed || rep.State.Buffered != 1 || rep.Recovered != 0 {
		t.Fatalf("reply = %+v", rep)
	}
	stream.read()
	if files := bufferFiles(t, dir); len(files) != 0 {
		t.Fatalf("buffer files after resume = %v", files)
	}

	stream.Close()
	waitDetached(t, client, 0, false)
	server.send(":bob!b@h PRIVMSG #chan :two")
	waitDetached(t, client, 1, false)
	if files := bufferFiles(t, dir); len(files) != 1 {
		t.Fatalf("buffer files after detach = %v", files)
	}
	go func() {
		server.expect("QUIT :Leaving")
		server.Close()
	}()
	if err := client.Close(context.Background(), "one", ""); err != nil {
		t.Fatal(err)
	}
	if files := bufferFiles(t, dir); len(files) != 0 {
		t.Fatalf("buffer files after close = %v", files)
	}
}

func TestPersisterTake(t *testing.T) {
	p, err := newPersister(t.TempDir(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		if err := os.WriteFile(p.path("s"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	header := `{"v":1,"session":"s","detached_at":"2026-12-07T21:00:00Z"}` + "\n"

	// A line cut short by a crash is dropped and reported as a gap
	write(header + "PRIVMSG #a :one\r\n" + "PRIVMSG #a :tw")
	rec, err := p.take("s", 10, 1000)
	if err != nil || rec == nil || len(rec.frames) != 1 || !rec.gap || rec.frames[0].raw != "PRIVMSG #a :one\r\n" {
		t.Fatalf("take = %+v, %v", rec, err)
	}
	if _, err := os.Stat(p.path("s")); !os.IsNotExist(err) {
		t.Fatalf("file still exists: %v", err)
	}

	// Limits apply on recovery too
	write(header + "PRIVMSG #a :one\r\nPRIVMSG #a :two\r\n")
	if rec, err := p.take("s", 1, 1000); err != nil || len(rec.frames) != 1 || !rec.gap {
		t.Fatalf("take with limit = %+v, %v", rec, err)
	}

	// A header for another session is refused
	write(`{"v":1,"session":"other"}` + "\n")
	if rec, err := p.take("s", 10, 1000); err == nil || !rec.gap {
		t.Fatalf("take with wrong header = %+v, %v", rec, err)
	}

	if rec, err := p.take("s", 10, 1000); rec != nil || err != nil {
		t.Fatalf("take without file = %+v, %v", rec, err)
	}
}

func TestPersisterExpire(t *testing.T) {
	p, err := newPersister(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	for _, s := range []string{"old", "live", "new"} {
		if err := os.WriteFile(p.path(s), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if s != "new" {
			os.Chtimes(p.path(s), old, old)
		}
	}
	p.expire(time.Hour, map[string]bool{"live": true})
	for s, want := range map[string]bool{"old": false, "live": true, "new": true} {
		if _, err := os.Stat(p.path(s)); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", s, err == nil, want)
		}
	}
}

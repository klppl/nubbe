package engine

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
	"gopkg.in/irc.v4"
)

const testTimeout = 3 * time.Second

var epoch = time.Date(2026, 12, 7, 21, 0, 0, 123456000, time.UTC)

func testEngine(t *testing.T, options Options) (*Engine, *engineproto.Client, context.CancelFunc) {
	t.Helper()
	options.Logger = slog.New(slog.DiscardHandler)
	// Use a short path on platforms with a small sockaddr_un.
	dir, err := os.MkdirTemp("/tmp", "nubbe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "engine.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("socket permissions = %v, %v", info, err)
	}
	e := New(options)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(closeTimeout + time.Second):
			t.Error("engine failed to shut down")
		}
	})
	return e, &engineproto.Client{Path: path, Timeout: testTimeout}, cancel
}

func fakeIRC(t *testing.T, config *tls.Config) (string, func() *ircPeer) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener.Addr().String(), func() *ircPeer {
		t.Helper()
		listener.SetDeadline(time.Now().Add(testTimeout))
		c, err := listener.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		var conn net.Conn = c
		if config != nil {
			conn = tls.Server(c, config)
		}
		t.Cleanup(func() { conn.Close() })
		return peer(t, conn)
	}
}

type ircPeer struct {
	t *testing.T
	net.Conn
	r *bufio.Reader
}

func peer(t *testing.T, conn net.Conn) *ircPeer {
	return &ircPeer{t: t, Conn: conn, r: bufio.NewReader(conn)}
}

func (p *ircPeer) send(lines ...string) {
	p.t.Helper()
	p.SetWriteDeadline(time.Now().Add(testTimeout))
	if _, err := io.WriteString(p, strings.Join(lines, "\r\n")+"\r\n"); err != nil {
		p.t.Fatal(err)
	}
}

func (p *ircPeer) read() string {
	p.t.Helper()
	p.SetReadDeadline(time.Now().Add(testTimeout))
	line, err := p.r.ReadString('\n')
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.TrimSuffix(line, "\r\n")
}

func (p *ircPeer) expect(want string) {
	p.t.Helper()
	if got := p.read(); got != want {
		p.t.Fatalf("got %q, want %q", got, want)
	}
}

func (p *ircPeer) expectClosed() {
	p.t.Helper()
	p.SetReadDeadline(time.Now().Add(testTimeout))
	_, err := p.r.ReadByte()
	if err != io.EOF {
		p.t.Fatalf("expected EOF, got %v", err)
	}
}

func connect(t *testing.T, client *engineproto.Client, dial *engineproto.DialOptions) (*ircPeer, *engineproto.Reply) {
	t.Helper()
	conn, rep, err := client.Connect(context.Background(), "one", dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return peer(t, conn), rep
}

func waitSessions(t *testing.T, client *engineproto.Client, ready func([]engineproto.SessionInfo) bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		got, err := client.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if ready(got) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("unexpected sessions: %+v", got)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitDetached(t *testing.T, client *engineproto.Client, buffered int, gap bool) {
	t.Helper()
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool {
		return len(s) == 1 && !s[0].Attached && s[0].DetachedAt != nil && s[0].Buffered == buffered && s[0].Gap == gap
	})
}

func TestDetachAndResume(t *testing.T) {
	_, client, _ := testEngine(t, Options{BufferLines: 20, BufferBytes: 4096, Now: func() time.Time { return epoch }})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr, LocalAddr: "127.0.0.1"}
	first, rep := connect(t, client, dial)
	server := accept()
	if rep.Resumed || rep.State != nil || rep.LocalAddr != server.RemoteAddr().String() || rep.RemoteAddr != addr {
		t.Fatalf("unexpected initial reply: %+v", rep)
	}
	first.send("CAP LS 302", "NICK Alex[", "USER a 0 * :Alex")
	server.expect("CAP LS 302")
	server.expect("NICK Alex[")
	server.expect("USER a 0 * :Alex")

	registration := []string{
		":irc 001 Alex[ :Welcome",
		":irc 002 Alex[ :Host",
		":irc 003 Alex[ :Created",
		":irc 004 Alex[ irc 1.0 iw m",
		":irc 005 Alex[ CASEMAPPING=rfc1459 :supported",
		":irc 005 Alex[ CHANTYPES=# :supported",
		":irc 396 Alex[ hidden :hidden host",
		":irc 221 Alex[ +iw",
	}
	traffic := []string{
		":irc CAP * LS * :multi-prefix sasl=PLAIN,EXTERNAL",
		":irc CAP * LS :server-time account-notify",
		":irc CAP * ACK :server-time multi-prefix",
		":irc CAP * ACK :-multi-prefix",
		":irc CAP * NEW :batch=1",
		":irc CAP * DEL :multi-prefix",
		":irc 900 Alex[ Alex[!a@b initial :logged in",
	}
	traffic = append(traffic, registration...)
	traffic = append(traffic,
		":Alex{!a@b ACCOUNT final",
		":alex{!a@b MODE Alex[ -w+x",
		":alex{!a@b JOIN #Keep final :Alex",
		":alex{!a@b JOIN #Part",
		":alex{!a@b PART #pART",
		":alex{!a@b JOIN #Kick",
		":mod!m@host KICK #kICK alex{ :bye",
		"PING irc :token",
	)
	server.send(traffic...)
	for _, line := range traffic {
		first.expect(line)
	}
	first.send("PONG irc token")
	server.expect("PONG irc token")
	first.Close()
	waitDetached(t, client, 0, false)

	server.send("PING irc :engine token")
	pong, err := irc.ParseMessage(server.read())
	if err != nil || pong.Command != "PONG" || !reflect.DeepEqual(pong.Params, []string{"irc", "engine token"}) {
		t.Fatalf("PONG = %+v, %v", pong, err)
	}

	const timed = "@time=2026-01-01T00:00:00.000Z :bob PRIVMSG #Keep :preserve"
	server.send("@label=1 :bob PRIVMSG #Keep :buffered", timed, ":Alex[!a@b JOIN #Away", ":Alex[!a@b NICK NewNick")
	waitDetached(t, client, 4, false)
	second, rep := connect(t, client, dial)
	s := rep.State
	if !rep.Resumed || s == nil || s.Gap || s.Buffered != 4 || s.Nick != "Alex[" || s.Account != "final" ||
		s.UserModes != "+ix" || !s.DetachedAt.Equal(epoch) || !reflect.DeepEqual(s.Channels, []string{"#Keep"}) ||
		!reflect.DeepEqual(s.Registration, registration) || !reflect.DeepEqual(s.CapsEnabled, []string{"server-time"}) ||
		!reflect.DeepEqual(s.CapsAvailable, map[string]string{"sasl": "PLAIN,EXTERNAL", "server-time": "", "account-notify": "", "batch": "1"}) {
		t.Fatalf("unexpected resume state: %+v", s)
	}
	server.send(":bob PRIVMSG #Away :live")
	const tag = "@time=2026-12-07T21:00:00.123Z"
	second.expect(tag + ";label=1 :bob PRIVMSG #Keep :buffered")
	second.expect(timed)
	second.expect(tag + " :Alex[!a@b JOIN #Away")
	second.expect(tag + " :Alex[!a@b NICK NewNick")
	second.expect(":bob PRIVMSG #Away :live")
	second.send("PRIVMSG #Away :response")
	server.expect("PRIVMSG #Away :response")
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool {
		return len(s) == 1 && s[0].Session == "one" && s[0].Addr == addr && s[0].Nick == "NewNick" &&
			s[0].Channels == 2 && s[0].Attached && s[0].DetachedAt == nil && s[0].ConnectedAt.Equal(epoch)
	})
}

func TestBufferGap(t *testing.T) {
	for _, tt := range []struct {
		name         string
		lines, bytes int
	}{{"lines", 1, 4096}, {"bytes", 20, 1}} {
		t.Run(tt.name, func(t *testing.T) {
			_, client, _ := testEngine(t, Options{BufferLines: tt.lines, BufferBytes: tt.bytes})
			addr, accept := fakeIRC(t, nil)
			dial := &engineproto.DialOptions{Addr: addr}
			first, _ := connect(t, client, dial)
			server := accept()
			server.send(":irc 001 Old :Welcome", ":irc 900 Old Old!u@h acc :logged in")
			first.expect(":irc 001 Old :Welcome")
			first.expect(":irc 900 Old Old!u@h acc :logged in")
			first.Close()
			waitDetached(t, client, 0, false)
			server.send(":Old!u@h NICK New", ":New!u@h JOIN #Away", ":irc 901 New New!u@h :logged out", "PING :barrier")
			pong, err := irc.ParseMessage(server.read())
			if err != nil || pong.Command != "PONG" {
				t.Fatalf("expected PONG, got %+v, %v", pong, err)
			}
			waitDetached(t, client, 0, true)
			second, rep := connect(t, client, dial)
			if s := rep.State; !rep.Resumed || s == nil || !s.Gap || s.Buffered != 0 || s.Nick != "New" ||
				s.Account != "" || !reflect.DeepEqual(s.Channels, []string{"#Away"}) {
				t.Fatalf("unexpected overflow resume: %+v", s)
			}
			server.send(":bob PRIVMSG #Away :live")
			second.expect(":bob PRIVMSG #Away :live")
		})
	}
}

func TestReplaceChangedFingerprint(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, nil)
	otherAddr, acceptOther := fakeIRC(t, nil)
	first, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
	server := accept()
	closeAfterQuit := make(chan string, 1)
	go func() {
		server.SetReadDeadline(time.Now().Add(testTimeout))
		line, _ := server.r.ReadString('\n')
		server.Close()
		closeAfterQuit <- line
	}()
	next, rep := connect(t, client, &engineproto.DialOptions{Addr: otherAddr})
	otherServer := acceptOther()
	if line := <-closeAfterQuit; !strings.HasPrefix(line, "QUIT :") {
		t.Fatalf("old connection received %q", line)
	}
	if rep.Resumed || rep.RemoteAddr != otherAddr {
		t.Fatalf("unexpected replacement reply: %+v", rep)
	}
	first.expectClosed()
	otherServer.send(":irc 001 New :Welcome")
	next.expect(":irc 001 New :Welcome")
}

func TestTakeover(t *testing.T) {
	_, client, _ := testEngine(t, Options{BufferLines: DefaultBufferLines, BufferBytes: DefaultBufferBytes})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	first, _ := connect(t, client, dial)
	server := accept()
	server.send(":irc 001 Alex :Welcome")
	first.expect(":irc 001 Alex :Welcome")
	// Fill the Unix send buffer with unread traffic. The second stream must
	// receive any lines that the writer couldn't deliver to the first.
	const count = 5000
	payload := strings.Repeat("x", 300)
	lines := make([]string, count)
	for i := range lines {
		lines[i] = fmt.Sprintf(":bob PRIVMSG Alex :%04d %s", i, payload)
	}
	server.send(lines...)
	second, rep := connect(t, client, dial)
	if !rep.Resumed || rep.State == nil || rep.State.Gap || rep.State.Nick != "Alex" {
		t.Fatalf("unexpected takeover state: %+v", rep.State)
	}
	server.send(":bob NOTICE Alex :end")
	readSequence := func(line string, index int) {
		t.Helper()
		if index >= count || line != lines[index] {
			t.Fatalf("line %d missing or out of order: %q", index, line)
		}
	}
	index := 0
	first.SetReadDeadline(time.Now().Add(testTimeout))
	for {
		line, err := first.r.ReadString('\n')
		if err != nil {
			if err != io.EOF {
				t.Fatal(err)
			}
			break
		}
		readSequence(rawMessage(line), index)
		index++
	}
	if index == count {
		t.Fatal("takeover did not exercise undelivered traffic")
	}
	replayed := 0
	for {
		line := second.read()
		if line == ":bob NOTICE Alex :end" {
			break
		}
		if strings.HasPrefix(line, "@time=") {
			line = strings.SplitN(line, " ", 2)[1]
			replayed++
		}
		readSequence(line, index)
		index++
	}
	if index != count || replayed != rep.State.Buffered {
		t.Fatalf("read %d lines, %d replayed (reply says %d)", index, replayed, rep.State.Buffered)
	}
}

func TestUpstreamDisconnect(t *testing.T) {
	for _, detached := range []bool{false, true} {
		t.Run(fmt.Sprint(detached), func(t *testing.T) {
			_, client, _ := testEngine(t, Options{})
			addr, accept := fakeIRC(t, nil)
			bouncer, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
			server := accept()
			if detached {
				bouncer.Close()
				waitDetached(t, client, 0, false)
			} else {
				server.send("ERROR :Closing Link")
			}
			server.Close()
			if !detached {
				bouncer.expect("ERROR :Closing Link")
				bouncer.expectClosed()
			}
			waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })
		})
	}
}

func TestCloseExpiryAndShutdown(t *testing.T) {
	var clock atomic.Int64
	now := func() time.Time { return epoch.Add(time.Duration(clock.Load())) }
	_, client, stop := testEngine(t, Options{MaxDetach: time.Hour, Now: now})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	bouncer, _ := connect(t, client, dial)
	server := accept()
	closeResult := make(chan error, 1)
	go func() { closeResult <- client.Close(context.Background(), "one", "") }()
	server.expect("QUIT :Leaving")
	server.Close()
	if err := <-closeResult; err != nil {
		t.Fatal(err)
	}
	bouncer.expectClosed()
	if err := client.Close(context.Background(), "one", "bye"); !engineproto.IsCode(err, engineproto.CodeNotFound) {
		t.Fatalf("close missing session = %v", err)
	}

	bouncer, _ = connect(t, client, dial)
	server = accept()
	bouncer.Close()
	waitDetached(t, client, 0, false)
	clock.Store(int64(time.Hour))
	server.expect("QUIT :Detached session expired")
	server.Close()
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool { return len(s) == 0 })

	bouncer, _ = connect(t, client, dial)
	server = accept()
	stop()
	server.expect("QUIT :nubbe-engine shutting down")
	server.Close()
	bouncer.expectClosed()
}

func TestTLSPinning(t *testing.T) {
	// Use the standard library's self-signed loopback certificate on the fake IRC server.
	fixture := httptest.NewTLSServer(nil)
	t.Cleanup(fixture.Close)
	cfg := &tls.Config{Certificates: fixture.TLS.Certificates}
	_, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, cfg)
	tlsOpts := &engineproto.TLSOptions{ServerName: "irc.invalid", CertFP: "sha-256:wrong"}
	dial := &engineproto.DialOptions{Addr: addr, TLS: tlsOpts}
	result := make(chan error, 1)
	go func() {
		_, _, err := client.Connect(context.Background(), "one", dial)
		result <- err
	}()
	bad := accept()
	bad.SetDeadline(time.Now().Add(testTimeout))
	if err := bad.Conn.(*tls.Conn).Handshake(); err == nil {
		t.Fatal("server handshake succeeded with the wrong pin")
	}
	if err := <-result; !engineproto.IsCode(err, engineproto.CodeDialFailed) || !strings.Contains(err.Error(), "fingerprint doesn't match") {
		t.Fatalf("wrong pin gave %v", err)
	}

	tlsOpts.CertFP = fmt.Sprintf("sha-256:%x", sha256.Sum256(fixture.Certificate().Raw))
	go func() {
		conn, _, err := client.Connect(context.Background(), "one", dial)
		if err == nil {
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(testTimeout))
			_, err = io.WriteString(conn, "NICK tls\r\n")
		}
		result <- err
	}()
	good := accept()
	good.expect("NICK tls")
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestBadRequests(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	for _, tt := range []struct{ request, code string }{
		{"{", engineproto.CodeBadRequest},
		{`{"v":99,"op":"list"}`, engineproto.CodeVersion},
		{`{"v":1,"op":"connect","session":"one"}`, engineproto.CodeBadRequest},
	} {
		conn, err := net.DialTimeout("unix", client.Path, testTimeout)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(testTimeout))
		_, err = io.WriteString(conn, tt.request+"\n")
		if err != nil {
			conn.Close()
			t.Fatal(err)
		}
		reply, err := engineproto.ReadReply(bufio.NewReader(conn))
		conn.Close()
		if err != nil || reply.OK || reply.Code != tt.code {
			t.Fatalf("request %q gave %+v, %v", tt.request, reply, err)
		}
	}
}

func TestListenReplacesStaleSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nubbe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "engine.sock")
	stale, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	if duplicate, err := Listen(path); err == nil {
		duplicate.Close()
		t.Fatal("second engine replaced a live listener")
	}
}

// TestConnectDuringShutdown: a shutdown that quits a session after it was
// dialed but before the client attached reports an internal error, not a
// failed dial.
func TestConnectDuringShutdown(t *testing.T) {
	_, client, stop := testEngine(t, Options{})
	addr, accept := fakeIRC(t, nil)
	testHookSessionAdded = func(s *session) {
		go func() {
			server := accept()
			server.expect("QUIT :nubbe-engine shutting down")
			server.Close()
		}()
		stop()
		waitFor := time.Now().Add(testTimeout)
		for time.Now().Before(waitFor) {
			s.mu.Lock()
			closing := s.closing
			s.mu.Unlock()
			if closing {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Error("session was not quit by shutdown")
	}
	t.Cleanup(func() { testHookSessionAdded = nil })
	_, _, err := client.Connect(context.Background(), "one", &engineproto.DialOptions{Addr: addr})
	if !engineproto.IsCode(err, engineproto.CodeInternal) || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("connect during shutdown = %v, want internal error", err)
	}
}

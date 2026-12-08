package engineproto

import (
	"bufio"
	"context"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// TestClientConnect checks framing: the reply line, then IRC lines that may
// arrive in the same read as the reply.
func TestClientConnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		req, err := ReadRequest(r)
		if err != nil || req.Op != OpConnect || req.Session != "u1/n2" || req.Dial.Addr != "irc.example.org:6697" {
			WriteReply(c, &Reply{Code: CodeBadRequest, Error: "unexpected request"})
			return
		}
		// Reply and the first buffered line in a single write.
		b := []byte(`{"v":1,"ok":true,"resumed":true,"state":{"nick":"alex","registration":[],"caps_available":{},"caps_enabled":[],"channels":["#a"],"buffered":1,"detached_at":"2026-01-01T00:00:00Z"}}` + "\n:bob PRIVMSG alex :hi\r\n")
		c.Write(b)
		line, _ := r.ReadString('\n')
		c.Write([]byte("echo " + line))
	}()

	cl := &Client{Path: path}
	conn, rep, err := cl.Connect(context.Background(), SessionID(1, 2), &DialOptions{Addr: "irc.example.org:6697", TLS: &TLSOptions{ServerName: "irc.example.org"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !rep.Resumed || rep.State.Nick != "alex" || rep.State.Buffered != 1 || len(rep.State.Channels) != 1 {
		t.Fatalf("reply = %+v", rep)
	}
	r := bufio.NewReader(conn)
	if line, _ := r.ReadString('\n'); line != ":bob PRIVMSG alex :hi\r\n" {
		t.Fatalf("buffered line = %q", line)
	}
	io.WriteString(conn, "PING x\r\n")
	if line, _ := r.ReadString('\n'); line != "echo PING x\r\n" {
		t.Fatalf("echo = %q", line)
	}
}

func TestClientError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		ReadRequest(bufio.NewReader(c))
		WriteReply(c, &Reply{Code: CodeDialFailed, Error: "connection refused"})
	}()
	_, _, err = (&Client{Path: path}).Connect(context.Background(), "s", &DialOptions{Addr: "x:1"})
	if !IsCode(err, CodeDialFailed) {
		t.Fatalf("err = %v, want dial_failed", err)
	}
}

func TestFingerprint(t *testing.T) {
	a := &DialOptions{Addr: "irc.example.org:6697", TLS: &TLSOptions{ServerName: "irc.example.org"}}
	b := &DialOptions{Addr: "irc.example.org:6697", TLS: &TLSOptions{ServerName: "irc.example.org"}}
	if a.Fingerprint() != b.Fingerprint() {
		t.Error("equal options have different fingerprints")
	}
	b.TLS.InsecureSkipVerify = true
	if a.Fingerprint() == b.Fingerprint() {
		t.Error("different options have the same fingerprint")
	}
}

// TestClientConnectLateCancel cancels the caller's context just as Connect
// returns. The returned stream must stay usable.
func TestClientConnectLateCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		if _, err := ReadRequest(r); err != nil {
			return
		}
		WriteReply(c, &Reply{OK: true})
		line, _ := r.ReadString('\n')
		c.Write([]byte("echo " + line))
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	testHookRoundTripDone = func() {
		cancel()
		// Give a still-registered cancellation hook time to fire.
		time.Sleep(50 * time.Millisecond)
	}
	defer func() { testHookRoundTripDone = nil }()

	cl := &Client{Path: path}
	conn, _, err := cl.Connect(ctx, "s", &DialOptions{Addr: "irc.example.org:6667"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "PING x\r\n"); err != nil {
		t.Fatalf("write after late cancel: %v", err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || line != "echo PING x\r\n" {
		t.Fatalf("read after late cancel = %q, %v", line, err)
	}
}

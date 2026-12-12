package engineproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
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

func TestRequestVersion(t *testing.T) {
	for _, tc := range []struct {
		req  Request
		want int
	}{
		{Request{Op: OpList}, 1},
		{Request{Op: OpConnect, Dial: &DialOptions{Addr: "a:1"}}, 1},
		{Request{Op: OpConnect, Dial: &DialOptions{Addr: "a:1", Proxy: "socks5://p:1"}}, 2},
	} {
		var b strings.Builder
		if err := WriteRequest(&b, &tc.req); err != nil {
			t.Fatal(err)
		}
		got, err := ReadRequest(bufio.NewReader(strings.NewReader(b.String())))
		if err != nil || got.Version != tc.want {
			t.Errorf("%+v: version %d, %v; want %d", tc.req, got.Version, err, tc.want)
		}
	}
	// The fingerprint of options without a proxy is unchanged, so
	// sessions dialed by older releases still resume
	old := DialOptions{Addr: "irc.example.org:6697"}
	if !strings.Contains(fmt.Sprint(mustJSON(t, old)), `{"addr":"irc.example.org:6697"}`) {
		t.Errorf("options without proxy encode as %s", mustJSON(t, old))
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An engine that only speaks version 1 refuses a proxied request with its
// own version: the client reports an upgrade error and never treats it as
// success.
func TestClientOldEngineRefusesProxy(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nubbe-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "engine.sock")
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
		if _, err := ReadRequest(bufio.NewReader(c)); err != nil {
			return
		}
		// What a version 1 engine answers to "v":2
		WriteReply(c, &Reply{Version: 1, Code: CodeVersion, Error: "protocol version 2, want 1"})
	}()
	cl := &Client{Path: path}
	_, _, err = cl.Connect(context.Background(), "s", &DialOptions{Addr: "x.onion:6667", Proxy: "socks5://127.0.0.1:9050"})
	if !IsCode(err, CodeVersion) {
		t.Fatalf("Connect = %v, want a version error", err)
	}
}

func TestReplyVersionCompatibility(t *testing.T) {
	t.Run("old engine", func(t *testing.T) {
		reply, err := ReadReply(bufio.NewReader(strings.NewReader("{\"v\":2,\"ok\":true}\n")))
		if err != nil || !reply.OK || reply.Version != 2 || reply.EngineVersion != "" {
			t.Fatalf("reply = %+v, error = %v", reply, err)
		}
	})
	t.Run("old nubbed", func(t *testing.T) {
		var wire strings.Builder
		if err := WriteReply(&wire, &Reply{Version: MinVersion, OK: true, EngineVersion: "0.7.0"}); err != nil {
			t.Fatal(err)
		}
		var oldReply struct {
			Version int  `json:"v"`
			OK      bool `json:"ok"`
		}
		if err := json.Unmarshal([]byte(wire.String()), &oldReply); err != nil || !oldReply.OK || oldReply.Version != MinVersion {
			t.Fatalf("legacy reply = %+v, error = %v", oldReply, err)
		}
		reply, err := ReadReply(bufio.NewReader(strings.NewReader(wire.String())))
		if err != nil || reply.EngineVersion != "0.7.0" {
			t.Fatalf("reply = %+v, error = %v", reply, err)
		}
	})
}

// TestClientUnavailable checks that a missing socket, and one nothing
// listens on, both report UnavailableError with a readable message.
func TestClientUnavailable(t *testing.T) {
	dir, err := os.MkdirTemp("", "nubbe-engine")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	missing := filepath.Join(dir, "missing.sock")
	stale := filepath.Join(dir, "stale.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close() // the socket file stays, nothing accepts

	for _, path := range []string{missing, stale} {
		c := &Client{Path: path, Timeout: time.Second}
		_, err := c.List(context.Background())
		var unavailable *UnavailableError
		if !errors.As(err, &unavailable) {
			t.Errorf("%s: err = %v, want UnavailableError", filepath.Base(path), err)
			continue
		}
		if want := "nubbe-engine isn't running at " + path + " (or is restarting)"; err.Error() != want {
			t.Errorf("%s: message = %q, want %q", filepath.Base(path), err.Error(), want)
		}
	}
}

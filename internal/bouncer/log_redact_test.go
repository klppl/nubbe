package bouncer

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/logging"
	"gopkg.in/irc.v4"
)

func TestRedactIRCLine(t *testing.T) {
	for _, tc := range []struct {
		line, secret string
		keep         string
	}{
		{"PASS hunter2", "hunter2", "PASS"},
		{"AUTHENTICATE Zm9vAGZvbwBiYXI=", "Zm9v", "AUTHENTICATE"},
		{"OPER admin s3cret", "s3cret", "OPER"},
		{"PRIVMSG BouncerServ :sasl set-plain bob s3cret", "s3cret", "sasl"},
		{"PRIVMSG *nubbe :plugin fish run set-key target=#c key=s3cret", "s3cret", "plugin"},
		{"PRIVMSG *Status :sasl set-plain bob s3cret", "s3cret", "sasl"},
		{"PRIVMSG nickserv :IDENTIFY bob s3cret", "s3cret", "IDENTIFY"},
		{"PRIVMSG Q@CServe.quakenet.org :AUTH bob s3cret", "s3cret", "AUTH"},
		{"PRIVMSG someone :identify me please", "please", "identify"},
	} {
		msg, err := irc.ParseMessage(tc.line)
		if err != nil {
			t.Fatal(err)
		}
		got := redactIRCLine(msg)
		if strings.Contains(got, tc.secret) || !strings.Contains(got, tc.keep) {
			t.Errorf("redactIRCLine(%q) = %q", tc.line, got)
		}
		if msg.String() == got {
			t.Errorf("message was not copied before redaction")
		}
	}

	for _, line := range []string{
		"PRIVMSG #chan :hello there",
		"PRIVMSG BouncerServ :help",
		"NICK bob",
	} {
		msg, _ := irc.ParseMessage(line)
		if got := redactIRCLine(msg); got != msg.String() {
			t.Errorf("redactIRCLine(%q) = %q, want unchanged", line, got)
		}
	}
}

func TestQueuedCredentialIsRedactedAfterClose(t *testing.T) {
	db := createTempSqliteDB(t)
	createTestUser(t, db)
	srv := NewServer(db)
	logs, err := logging.New(logging.Options{Writer: io.Discard, Level: slog.LevelDebug})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetLogging(logs)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	left, right := net.Pipe()
	defer right.Close()
	dc := newDownstreamConn(srv, newNetIRCConn(left), 1)
	dc.Close()
	u := srv.getUser(testUsername)
	msg := &irc.Message{Command: "AUTHENTICATE", Params: []string{"test-credential"}}
	u.sendEvent(eventDownstreamMessage{dc: dc, msg: msg})
	done := make(chan struct{})
	u.sendEvent(eventUserCall{fn: func(context.Context, *user) { close(done) }})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("queued messages were not processed")
	}
	for _, record := range logs.Recent(20, slog.LevelDebug) {
		if record.Message != "ignoring message on closed connection" {
			continue
		}
		line := record.Attrs["line"]
		if strings.Contains(line, "test-credential") || !strings.Contains(line, "<redacted>") {
			t.Fatal("closed connection did not log a redacted credential")
		}
		return
	}
	t.Fatal("closed connection message was not logged")

}

func TestUpstreamRegistrationErrorRedactsCredential(t *testing.T) {
	srv := NewServer(nil)
	srv.registerMetrics()
	srv.Logger = newDebugLogger(t)
	left, right := net.Pipe()
	defer right.Close()
	uc := &upstreamConn{conn: newConn(srv, newNetIRCConn(left), &connOptions{Logger: srv.Logger}), user: &user{}}
	defer uc.Close()
	client := newNetIRCConn(right)
	client.SetWriteDeadline(time.Now().Add(2 * time.Second))
	sent := make(chan error, 1)
	go func() {
		sent <- client.WriteMessage(&irc.Message{Command: "AUTHENTICATE", Params: []string{"test-credential"}})
	}()
	left.SetReadDeadline(time.Now().Add(2 * time.Second))
	err := uc.runUntilRegistered(t.Context())
	if sendErr := <-sent; sendErr != nil {
		t.Fatal(sendErr)
	}
	if err == nil || !strings.Contains(err.Error(), "received unexpected AUTHENTICATE message") || strings.Contains(err.Error(), "test-credential") {
		t.Fatalf("unexpected registration error: %v", err)
	}
}

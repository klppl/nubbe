package bouncer

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"gopkg.in/irc.v4"
)

func TestIRCSessionInventoryAndRevocation(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := t.Context()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	connect := func(name string) ircConn {
		t.Helper()
		c := createTestDownstream(t, srv)
		t.Cleanup(func() { c.Close() })
		for _, msg := range []*irc.Message{
			{Command: "PASS", Params: []string{testPassword}},
			{Command: "NICK", Params: []string{testUsername}},
			{Command: "USER", Params: []string{testUsername + "@" + name, "0", "*", testUsername}},
		} {
			if err := c.WriteMessage(msg); err != nil {
				t.Fatal(err)
			}
		}
		expectMessage(t, c, irc.RPL_WELCOME)
		return c
	}
	desktop, phone := connect("desktop"), connect("phone")
	sessions, err := svc.ListSessions(ctx, testUsername)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	if sessions[0].ClientName != "desktop" || sessions[1].ClientName != "phone" ||
		sessions[0].Since.IsZero() || sessions[1].Kind != "irc" {
		t.Fatalf("unexpected session metadata: %+v", sessions)
	}
	if err := desktop.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"*nubbe", "user sessions"}}); err != nil {
		t.Fatal(err)
	}
	readUntil(t, desktop, "phone session listed by BouncerServ", func(msg *irc.Message) bool {
		return msg.Command == "PRIVMSG" && strings.Contains(msg.Params[len(msg.Params)-1], sessions[1].ID)
	}, nil)
	if count, err := svc.RevokeSessions(ctx, testUsername, sessions[1].ID); count != 1 || err != nil {
		t.Fatalf("revoke phone = %d, %v", count, err)
	}
	expectClosedSession(t, phone)
	if err := desktop.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"*nubbe", "user update -password replacement -revoke-all-sessions"}}); err != nil {
		t.Fatal(err)
	}
	expectClosedSession(t, desktop)
	if _, err := svc.Authenticate(ctx, testUsername, "replacement"); err != nil {
		t.Fatalf("password update did not persist: %v", err)
	}
	sessions, err = svc.ListSessions(ctx, testUsername)
	if len(sessions) != 0 || err != nil {
		t.Fatalf("remaining sessions = %+v, %v", sessions, err)
	}
}

func expectClosedSession(t *testing.T, c ircConn) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, err := c.ReadMessage()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatalf("read closed session: %v", err)
		}
	}
}

package bouncer

import (
	"context"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
)

func TestExpandAwayNickAndParseDelay(t *testing.T) {
	nine := "9"
	uc := &upstreamConn{
		isupport: map[string]*string{"NICKLEN": &nine},
	}

	if got := uc.expandAwayNick("%nick%_away", "alex"); got != "alex_away" {
		t.Errorf("expandAwayNick(alex) = %q, want alex_away", got)
	}
	// NICKLEN=9: "alexander" + "_afk" (4) -> "alexa_afk"
	if got := uc.expandAwayNick("%nick%_afk", "alexander"); got != "alexa_afk" {
		t.Errorf("expandAwayNick(truncate) = %q, want alexa_afk", got)
	}
	if got := uc.expandAwayNick("longawaynick", "alex"); got != "longawayn" {
		t.Errorf("expandAwayNick(literal truncate) = %q, want longawayn", got)
	}

	// ParseAwayDelay checks.
	if v, err := adminapi.ParseAwayDelay("2m", false); err != nil || v != 120 {
		t.Errorf("ParseAwayDelay(2m) = (%d, %v), want (120, nil)", v, err)
	}
	if v, err := adminapi.ParseAwayDelay("inherit", true); err != nil || v != -1 {
		t.Errorf("ParseAwayDelay(inherit) = (%d, %v), want (-1, nil)", v, err)
	}
	if _, err := adminapi.ParseAwayDelay("-1", false); err == nil {
		t.Error("expected error for -1 on user delay")
	}
	if _, err := adminapi.ParseAwayDelay("500ms", false); err == nil {
		t.Error("expected error for sub-second delay")
	}
}

func TestServer_configurableAway(t *testing.T) {
	origUnit := awayDelayUnit
	awayDelayUnit = 80 * time.Millisecond
	t.Cleanup(func() { awayDelayUnit = origUnit })

	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	user.AwayMessage = "Out for coffee"
	user.AwayDelay = 3 // 3 * 80ms = 240ms
	user.AwayNick = "%nick%_afk"
	if err := db.StoreUser(context.Background(), user); err != nil {
		t.Fatalf("StoreUser: %v", err)
	}

	netRec, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)

	// Connect client 1 and drain any startup messages.
	dc1 := createTestDownstream(t, srv)
	registerDownstreamConn(t, dc1, netRec)
	roundtrip(t, dc1)
	roundtrip(t, uc)

	// Mark client 1 away briefly, then back BEFORE the 240ms delay elapses ->
	// must cancel the away timer and send neither AWAY nor away NICK.
	dc1.WriteMessage(&irc.Message{Command: "AWAY", Params: []string{"manual"}})
	roundtrip(t, dc1)
	for _, m := range roundtrip(t, uc) {
		if m.Command == "AWAY" || m.Command == "NICK" {
			t.Fatalf("AWAY/NICK sent immediately before delay elapsed: %v", m)
		}
	}
	dc1.WriteMessage(&irc.Message{Command: "AWAY"})
	roundtrip(t, dc1)
	time.Sleep(320 * time.Millisecond)
	for _, m := range roundtrip(t, uc) {
		if m.Command == "AWAY" || m.Command == "NICK" {
			t.Fatalf("AWAY/NICK sent despite returning before delay: %v", m)
		}
	}

	// Disconnect the last client -> no AWAY immediately, then after delay
	// expect AWAY :Out for coffee and NICK <nick>_afk.
	dc1.Close()
	for _, m := range roundtrip(t, uc) {
		if m.Command == "AWAY" {
			t.Fatalf("AWAY sent immediately on disconnect before delay elapsed: %v", m)
		}
	}

	var gotAwayReason, gotAwayNick string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && (gotAwayReason == "" || gotAwayNick == "") {
		for _, m := range roundtrip(t, uc) {
			if m.Command == "AWAY" && len(m.Params) == 1 {
				gotAwayReason = m.Params[0]
			}
			if m.Command == "NICK" && len(m.Params) == 1 {
				gotAwayNick = m.Params[0]
			}
		}
		if gotAwayReason == "" || gotAwayNick == "" {
			time.Sleep(25 * time.Millisecond)
		}
	}
	wantNick := testUsername + "_afk"
	if gotAwayReason != "Out for coffee" || gotAwayNick != wantNick {
		t.Fatalf("away=(%q, %q), want (%q, %q)", gotAwayReason, gotAwayNick, "Out for coffee", wantNick)
	}

	// Upstream acknowledges the away nick change.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: testUsername, User: testUsername, Host: "host"},
		Command: "NICK",
		Params:  []string{wantNick},
	})
	roundtrip(t, uc)

	// Reconnect client -> expect AWAY (un-away, 0 params) and NICK <original>.
	dc3 := createTestDownstream(t, srv)
	defer dc3.Close()
	registerDownstreamConn(t, dc3, netRec)
	roundtrip(t, dc3)

	var gotUnaway bool
	var gotRestoredNick string
	for _, m := range roundtrip(t, uc) {
		if m.Command == "AWAY" && len(m.Params) == 0 {
			gotUnaway = true
		}
		if m.Command == "NICK" && len(m.Params) == 1 {
			gotRestoredNick = m.Params[0]
		}
	}
	if !gotUnaway || gotRestoredNick != testUsername {
		t.Fatalf("return from away: unaway=%v nick=%q, want true & %q", gotUnaway, gotRestoredNick, testUsername)
	}

	// Test BouncerServ user update & network update away flags.
	sendSvc := func(cmd string) string {
		dc3.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{serviceNick, cmd}})
		var lines []string
		for _, m := range roundtrip(t, dc3) {
			if m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 {
				lines = append(lines, m.Params[1])
			}
		}
		return strings.Join(lines, "\n")
	}
	out := sendSvc(`user update -away-message "Back soon" -away-delay 1m -away-nick "%nick%|away"`)
	if !strings.Contains(out, "updated user") {
		t.Fatalf("user update output = %q", out)
	}
	gotU, err := db.GetUser(context.Background(), testUsername)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if gotU.AwayMessage != "Back soon" || gotU.AwayDelay != 60 || gotU.AwayNick != "%nick%|away" {
		t.Fatalf("persisted user away = (%q, %d, %q)", gotU.AwayMessage, gotU.AwayDelay, gotU.AwayNick)
	}
}

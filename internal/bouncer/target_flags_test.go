package bouncer

import (
	"context"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
)

// TestTargetFlagsBlockWhileMessagesFlow blocks and unblocks a sender with
// METADATA while the sender keeps talking, checking that the cached state
// follows each change.
func TestTargetFlagsBlockWhileMessagesFlow(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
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
	roundtrip(t, dc)

	// send has the upstream send a PRIVMSG from spammer and reports
	// whether the downstream got it.
	send := func(text string) bool {
		t.Helper()
		uc.WriteMessage(&irc.Message{
			Prefix:  &irc.Prefix{Name: "spammer", User: "s", Host: "h"},
			Command: "PRIVMSG",
			Params:  []string{testUsername, text},
		})
		roundtrip(t, uc)
		for _, msg := range roundtrip(t, dc) {
			if msg.Command == "PRIVMSG" && msg.Params[1] == text {
				return true
			}
		}
		return false
	}
	setMetadata := func(params ...string) {
		t.Helper()
		dc.WriteMessage(&irc.Message{Command: "METADATA", Params: params})
		for _, msg := range roundtrip(t, dc) {
			if msg.Command == "FAIL" {
				t.Fatalf("METADATA %v: %v", params, msg)
			}
		}
	}

	steps := []struct {
		metadata []string
		relayed  bool
	}{
		{nil, true},
		{[]string{"spammer", "SET", "soju.im/muted", "1"}, true},
		{[]string{"spammer", "SET", "soju.im/blocked", "1"}, false},
		{nil, false},
		{[]string{"SPAMMER", "SET", "soju.im/blocked", "0"}, true},
		{[]string{"spammer", "SET", "soju.im/blocked", "1"}, false},
		{[]string{"spammer", "CLEAR"}, true},
	}
	for i, step := range steps {
		if step.metadata != nil {
			setMetadata(step.metadata...)
		}
		if got := send("hello"); got != step.relayed {
			t.Fatalf("step %d (%v): relayed = %v, want %v", i, step.metadata, got, step.relayed)
		}
	}
}

// TestTargetFlagsCache checks loading, updating and forgetting cached state
// against the database.
func TestTargetFlagsCache(t *testing.T) {
	ctx := context.Background()
	db := createTempSqliteDB(t)
	record := createTestUser(t, db)
	netRecord, ln := createTestUpstream(t, db, record)
	ln.Close()

	network := &network{
		Network: *netRecord,
		user:    &user{srv: &Server{db: db}},
	}

	get := func(target string) targetFlags {
		t.Helper()
		f, err := network.targetFlags(ctx, target)
		if err != nil {
			t.Fatalf("targetFlags(%q): %v", target, err)
		}
		return f
	}

	// Stored before the cache saw it.
	if err := db.StoreMessageTarget(ctx, network.ID, &database.MessageTarget{Target: "a", Muted: true}); err != nil {
		t.Fatal(err)
	}
	if f := get("a"); f != (targetFlags{muted: true}) {
		t.Fatalf("a = %+v, want muted", f)
	}
	if f := get("b"); f != (targetFlags{}) {
		t.Fatalf("b = %+v, want zero", f)
	}

	// Updates through the network are cached and saved.
	mt, err := db.GetMessageTarget(ctx, network.ID, "b")
	if err != nil {
		t.Fatal(err)
	}
	mt.Blocked = true
	if err := network.storeMessageTarget(ctx, "b", mt); err != nil {
		t.Fatal(err)
	}
	if f := get("b"); f != (targetFlags{blocked: true}) {
		t.Fatalf("b = %+v, want blocked", f)
	}
	if mt, err := db.GetMessageTarget(ctx, network.ID, "b"); err != nil || !mt.Blocked {
		t.Fatalf("stored b = %+v, %v", mt, err)
	}

	// A rename in the database is picked up once forgotten.
	if err := db.RenameMessageTarget(ctx, network.ID, "a", "c"); err != nil {
		t.Fatal(err)
	}
	network.forgetTargetFlags("a", "c")
	if f := get("a"); f != (targetFlags{}) {
		t.Fatalf("a after rename = %+v, want zero", f)
	}
	if f := get("c"); f != (targetFlags{muted: true}) {
		t.Fatalf("c after rename = %+v, want muted", f)
	}

	// The cache is bounded.
	for i := 0; i < maxTargetFlagsCache+10; i++ {
		network.setTargetFlags(string(rune('A'+i%26))+string(rune(i)), targetFlags{})
	}
	if n := len(network.targetFlagsCache.m); n > maxTargetFlagsCache {
		t.Fatalf("cache holds %d entries, want at most %d", n, maxTargetFlagsCache)
	}
}

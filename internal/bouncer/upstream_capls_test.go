package bouncer

import (
	"testing"

	"gopkg.in/irc.v4"
)

// A multi-line CAP LS addressed to the client's nick (not "*") must not be
// treated as complete after its first line: CAP END must wait for the last.
func TestUpstreamCapLSContinuationWithNickTarget(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	_, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()

	expectMessage(t, uc, "CAP")
	expectMessage(t, uc, "NICK")
	expectMessage(t, uc, "USER")

	uc.WriteMessage(&irc.Message{
		Prefix:  testServerPrefix,
		Command: "CAP",
		Params:  []string{testUsername, "LS", "*", "foo bar"},
	})
	for _, msg := range roundtrip(t, uc) {
		if msg.Command == "CAP" {
			t.Fatalf("CAP sent before the last CAP LS line: %v", msg)
		}
	}

	uc.WriteMessage(&irc.Message{
		Prefix:  testServerPrefix,
		Command: "CAP",
		Params:  []string{testUsername, "LS", "baz"},
	})
	msg := expectMessage(t, uc, "CAP")
	if msg.Params[0] != "END" {
		t.Fatalf("want CAP END after the last CAP LS line, got: %v", msg)
	}
}

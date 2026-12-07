package bouncer

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/logging"
)

func assertSplit(t *testing.T, input string, expected []string) {
	actual, err := splitWords(input)
	if err != nil {
		t.Errorf("%q: %v", input, err)
		return
	}
	if len(actual) != len(expected) {
		t.Errorf("%q: expected %d words, got %d\nexpected: %v\ngot: %v", input, len(expected), len(actual), expected, actual)
		return
	}
	for i := 0; i < len(actual); i++ {
		if actual[i] != expected[i] {
			t.Errorf("%q: expected word #%d to be %q, got %q\nexpected: %v\ngot: %v", input, i, expected[i], actual[i], expected, actual)
		}
	}
}

func TestSplit(t *testing.T) {
	assertSplit(t, "  ch 'up' #soju    'relay'-det\"ache\"d  message  ", []string{
		"ch",
		"up",
		"#soju",
		"relay-detached",
		"message",
	})
	assertSplit(t, "net update \\\"free\\\"node -pass 'political \"stance\" desu!' -realname '' -nick lee", []string{
		"net",
		"update",
		"\"free\"node",
		"-pass",
		"political \"stance\" desu!",
		"-realname",
		"",
		"-nick",
		"lee",
	})
	assertSplit(t, "Omedeto,\\ Yui! ''", []string{
		"Omedeto, Yui!",
		"",
	})

	if _, err := splitWords("end of 'file"); err == nil {
		t.Errorf("expected error on unterminated single quote")
	}
	if _, err := splitWords("end of backquote \\"); err == nil {
		t.Errorf("expected error on unterminated backquote sequence")
	}
}

func TestServiceServerDebug(t *testing.T) {
	logs, err := logging.New(logging.Options{Writer: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	db := createTempSqliteDB(t)
	for _, name := range []string{"alice", "bob"} {
		if err := db.StoreUser(context.Background(), &database.User{Username: name, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	srv := NewServer(db)
	srv.SetLogging(logs)

	var out []string
	run := func(params ...string) error {
		out = nil
		return handleServiceServerDebug(&serviceContext{
			Context: context.Background(),
			srv:     srv,
			admin:   true,
			print:   func(s string) { out = append(out, s) },
		}, params)
	}

	if err := run("on"); err != nil || logs.Level() != slog.LevelDebug {
		t.Fatalf("server debug on: err=%v level=%v", err, logs.Level())
	}
	if err := run("off"); err != nil || logs.Level() != slog.LevelInfo {
		t.Fatalf("server debug off: err=%v level=%v", err, logs.Level())
	}
	if err := run("on", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := run("on", "bob", "libera"); err != nil {
		t.Fatal(err)
	}
	if got := logs.DebugTargets(); len(got) != 2 || got[1] != (logging.DebugTarget{User: "bob", Network: "libera"}) {
		t.Errorf("targets = %v", got)
	}
	if err := run("status"); err != nil || len(out) != 3 {
		t.Errorf("status: err=%v out=%q", err, out)
	}
	if err := run("off", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := run("off", "alice"); err == nil {
		t.Errorf("disabling a missing target should fail")
	}
	if err := run("maybe"); err == nil {
		t.Errorf("invalid argument should fail")
	}
	if err := run("on", "nobody"); err == nil {
		t.Errorf("unknown user should fail")
	}

	// Targets survive a restart: a fresh server on the same DB restores them.
	logs2, err := logging.New(logging.Options{Writer: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv2 := NewServer(db)
	srv2.SetLogging(logs2)
	if err := srv2.loadDebugTargets(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := logs2.DebugTargets(); len(got) != 1 || got[0] != (logging.DebugTarget{User: "bob", Network: "libera"}) {
		t.Errorf("restored targets = %v", got)
	}
}

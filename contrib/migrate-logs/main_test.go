package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klppl/nubbe/database"
)

func TestMigrateLogEntryErrorAndSuccess(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := t.Context()
	user := database.NewUser("alice")
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	net := database.NewNetwork("ircs://irc.example.org:6697")
	net.Name = "libera"
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	ref := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	badPath := filepath.Join(dir, "bad.log")
	if err := os.WriteFile(badPath, []byte("not a valid log line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLogEntry(ctx, db, user, net, "#test", badPath, ref); err == nil {
		t.Fatal("expected parse error for malformed log line")
	}

	goodPath := filepath.Join(dir, "good.log")
	if err := os.WriteFile(goodPath, []byte("[12:34:56] <bob> hello world\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLogEntry(ctx, db, user, net, "#test", goodPath, ref); err != nil {
		t.Fatalf("migrateLogEntry valid: %v", err)
	}
}

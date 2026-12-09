package database

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"testing"

	"gopkg.in/irc.v4"
)

func TestIndexedMessageTagMigration(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		d, err := OpenTempSqliteDB()
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		db := d.(*SqliteDB)
		index := slices.Index(sqliteMigrations, sqliteIndexedMsgIDMigration)
		version := fmt.Sprintf("PRAGMA user_version = %d", index)
		testMessageTagUpgrade(t, db, db.db, version, sqliteMigrations[index:], db.upgrade)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		source := os.Getenv("NUBBE_TEST_POSTGRES")
		if source == "" {
			t.Skip("set NUBBE_TEST_POSTGRES to run PostgreSQL tests")
		}
		sqlDB, err := openTempPostgresDB(source)
		if err != nil {
			t.Fatal(err)
		}
		db := &PostgresDB{db: sqlDB, temp: true}
		defer db.Close()
		if err := db.upgrade(); err != nil {
			t.Fatal(err)
		}
		index := slices.Index(postgresMigrations, postgresIndexedMsgIDMigration)
		version := fmt.Sprintf(`UPDATE "Config" SET version = %d`, index)
		testMessageTagUpgrade(t, db, sqlDB, version, postgresMigrations[index:], db.upgrade)
	})
}

func testMessageTagUpgrade(t *testing.T, db Database, sqlDB *sql.DB, version string, migrations []string, upgrade func() error) {
	t.Helper()
	ctx := context.Background()
	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	network := NewNetwork("ircs://example.org")
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatal(err)
	}
	const id = "a b;c"
	message := &irc.Message{
		Tags:    irc.Tags{"msgid": id},
		Prefix:  &irc.Prefix{Name: "bob"},
		Command: "PRIVMSG",
		Params:  []string{"#history", "old message"},
	}
	decoy := &irc.Message{
		Prefix:  message.Prefix,
		Command: "PRIVMSG",
		Params:  []string{"#history", `text ;msgid=a\sb\:c; other text`},
	}
	if _, err := db.StoreMessages(ctx, network.ID, "#history", []*irc.Message{message, decoy}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.StoreMessages(ctx, network.ID, "#different", []*irc.Message{message}); err != nil {
		t.Fatal(err)
	}
	for i := len(migrations) - 1; i >= 0; i-- {
		for _, query := range undoMigration(t, migrations[i]) {
			if _, err := sqlDB.ExecContext(ctx, query); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := sqlDB.ExecContext(ctx, version); err != nil {
		t.Fatal(err)
	}
	if err := upgrade(); err != nil {
		t.Fatal(err)
	}
	msg := *message
	msg.Params = []string{"#history", "new message"}
	if _, err := db.StoreMessages(ctx, network.ID, "#history", []*irc.Message{&msg}); err != nil {
		t.Fatal(err)
	}
	results, err := db.ListMessages(ctx, network.ID, "#history", &MessageOptions{MsgID: id, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Tags["msgid"] != id || results[1].Tags["msgid"] != id {
		t.Fatalf("want two exact matches, got %v", results)
	}
}

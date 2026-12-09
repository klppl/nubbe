//go:build !nosqlite

package database

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"
)

// SQLite version 0 schema. DO NOT EDIT.
const sqliteV0Schema = `
CREATE TABLE User (
	username VARCHAR(255) NOT NULL UNIQUE,
	password VARCHAR(255)
);

CREATE TABLE Network (
	id INTEGER PRIMARY KEY,
	name VARCHAR(255),
	user VARCHAR(255) NOT NULL,
	addr VARCHAR(255) NOT NULL,
	nick VARCHAR(255) NOT NULL,
	username VARCHAR(255),
	realname VARCHAR(255),
	pass VARCHAR(255),
	sasl_mechanism VARCHAR(255),
	sasl_plain_username VARCHAR(255),
	sasl_plain_password VARCHAR(255),
	UNIQUE(user, addr, nick),
	UNIQUE(user, name)
);

CREATE TABLE Channel (
	id INTEGER PRIMARY KEY,
	network INTEGER NOT NULL,
	name VARCHAR(255) NOT NULL,
	key VARCHAR(255),
	FOREIGN KEY(network) REFERENCES Network(id),
	UNIQUE(network, name)
);

PRAGMA user_version = 1;
`

func TestSqliteMigrations(t *testing.T) {
	sqlDB, err := sql.Open(sqliteDriver, ":memory:")
	if err != nil {
		t.Fatalf("failed to create temporary SQLite database: %v", err)
	}

	if _, err := sqlDB.Exec(sqliteV0Schema); err != nil {
		t.Fatalf("DB.Exec() failed for v0 schema: %v", err)
	}

	db := &SqliteDB{db: sqlDB}
	defer db.Close()

	if err := db.upgrade(); err != nil {
		t.Fatalf("SqliteDB.Upgrade() failed: %v", err)
	}

	// The migrated schema must support the latest columns.
	testServerOptionsRoundTrip(t, db)
	testNetworkTLSInsecureSkipVerifyRoundTrip(t, db)
	testNetworkProxyRoundTrip(t, db)
	testAwayFieldsRoundTrip(t, db)
	testBuffextrasRoundTrip(t, db)
	testPendingNetworkCertRoundTrip(t, db)
	testNetworkSTSRoundTrip(t, db)
}

func TestSqliteMessageIDsAfterRetention(t *testing.T) {
	for _, mode := range []string{"new", "delivery receipt", "detached channel"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			sqlDB, err := sql.Open(sqliteDriver, ":memory:?"+sqliteOptions)
			if err != nil {
				t.Fatal(err)
			}
			sqlDB.SetMaxOpenConns(1)
			db := &SqliteDB{db: sqlDB}
			defer db.Close()
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := sqlDB.Exec(query, args...); err != nil {
					t.Fatal(err)
				}
			}
			upgrade := func() {
				t.Helper()
				if err := db.upgrade(); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "new" {
				upgrade()
			} else {
				// The schema just before the message ID migration: the
				// latest one, without what later migrations added.
				exec(strings.Replace(sqliteSchema, "INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER PRIMARY KEY", 1))
				version := slices.Index(sqliteMigrations, sqliteMessageIDMigration)
				for i := len(sqliteMigrations) - 1; i > version; i-- {
					for _, stmt := range undoMigration(t, sqliteMigrations[i]) {
						exec(stmt)
					}
				}
				exec(fmt.Sprintf("PRAGMA user_version = %d", version))
			}

			now := time.Now().UTC()
			exec("INSERT INTO User(id, username, created_at) VALUES (1, 'alice', ?)", sqliteTime{now})
			exec("INSERT INTO Network(id, user, addr) VALUES (1, 1, 'ircs://example.org')")
			exec("INSERT INTO MessageTarget(id, network, target) VALUES (1, 1, '#test')")
			exec(`INSERT INTO Message(id, target, raw, time, sender, text)
				VALUES (25, 1, ':nick PRIVMSG #test :needle', ?, 'nick', 'needle')`, sqliteTime{now})
			minimumID := int64(25)
			if mode != "new" {
				// Version 0, network 1, target #test, DB store, old message ID 90.
				cursor := base64.RawURLEncoding.EncodeToString([]byte{0, 2, 5, '#', 't', 'e', 's', 't', 3, 90})
				if mode == "delivery receipt" {
					exec("INSERT INTO DeliveryReceipt(network, target, internal_msgid) VALUES (1, '#test', ?)", cursor)
				} else {
					exec("INSERT INTO Channel(network, name, detached_internal_msgid) VALUES (1, '#test', ?)", cursor)
				}
				minimumID = 90
				upgrade()
			}

			last, err := db.GetMessageLastID(ctx, 1, "#test")
			if err != nil || last != 25 {
				t.Fatalf("retained ID = %d, err = %v", last, err)
			}
			msgs, err := db.ListMessages(ctx, 1, "#test", &MessageOptions{Text: "needle", Limit: 5})
			if err != nil || len(msgs) != 1 {
				t.Fatalf("search after upgrade: %v, %v", msgs, err)
			}
			if err := db.DeleteMessagesBefore(ctx, now.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			ids, err := db.StoreMessages(ctx, 1, "#test", []*irc.Message{{
				Prefix:  &irc.Prefix{Name: "nick"},
				Command: "PRIVMSG",
				Params:  []string{"#test", "fresh needle"},
			}})
			if err != nil || len(ids) != 1 || ids[0] <= minimumID {
				t.Fatalf("new IDs = %v, must exceed %d, err = %v", ids, minimumID, err)
			}
			msgs, err = db.ListMessages(ctx, 1, "#test", &MessageOptions{AfterID: minimumID, Text: "needle", Limit: 5})
			if err != nil || len(msgs) != 1 || msgs[0].Params[1] != "fresh needle" {
				t.Fatalf("replay and search after retention: %v, %v", msgs, err)
			}
		})
	}
}

func TestSqliteNetworkTLSInsecureSkipVerify(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	testNetworkTLSInsecureSkipVerifyRoundTrip(t, db)
}

func TestSqliteNetworkProxy(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	testNetworkProxyRoundTrip(t, db)
}

func TestSqliteAwayFieldsRoundTrip(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	testAwayFieldsRoundTrip(t, db)
}

func TestSqliteBuffextrasRoundTrip(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	testBuffextrasRoundTrip(t, db)
}

func TestSqliteUserCreatedAt(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	testUserCreatedAt(t, db)
}

func TestSqliteDebugTargets(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	testDebugTargets(t, db)
}

func TestSqliteServerOptions(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testServerOptionsRoundTrip(t, db)
}

// A stored line without a command must not panic the history reader.
func TestSqliteListMessagesTagOnly(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	network := NewNetwork("irc+insecure://localhost")
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatal(err)
	}
	msg := &irc.Message{
		Tags:   irc.Tags{"time": "2026-01-01T00:00:00.000Z"},
		Prefix: &irc.Prefix{},
	}
	if _, err := db.StoreMessages(ctx, network.ID, "#c", []*irc.Message{msg}); err != nil {
		t.Fatal(err)
	}
	_, err = db.ListMessages(ctx, network.ID, "#c", &MessageOptions{Events: true, Limit: 10})
	if err == nil {
		t.Fatal("ListMessages() of a tag-only line: want an error")
	}
}

func TestSqliteListMessagesMsgID(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	network := NewNetwork("irc+insecure://localhost")
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatal(err)
	}
	var msgs []*irc.Message
	for i, id := range []string{"ab", "abc", "a b;c", "x"} {
		msgs = append(msgs, &irc.Message{
			Tags:    irc.Tags{"time": fmt.Sprintf("2026-01-01T00:00:0%d.000Z", i), "msgid": id},
			Prefix:  &irc.Prefix{Name: "bob"},
			Command: "PRIVMSG",
			Params:  []string{"#c", "text " + id},
		})
	}
	if _, err := db.StoreMessages(ctx, network.ID, "#c", msgs); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ab", "abc", "a b;c"} {
		l, err := db.ListMessages(ctx, network.ID, "#c", &MessageOptions{MsgID: id, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(l) != 1 || l[0].Tags["msgid"] != id {
			t.Errorf("ListMessages(MsgID: %q) = %v", id, l)
		}
	}
	l, err := db.ListMessages(ctx, network.ID, "#c", &MessageOptions{MsgID: "a", Limit: 10})
	if err != nil || len(l) != 0 {
		t.Errorf("ListMessages(MsgID: \"a\") = %v, %v; want nothing", l, err)
	}
}

// undoMigration returns statements reverting a migration made of ADD
// COLUMN, CREATE TABLE, CREATE INDEX and UPDATE statements.
func undoMigration(t *testing.T, migration string) []string {
	t.Helper()
	stmts := strings.Split(migration, ";")
	var undo []string
	for i := len(stmts) - 1; i >= 0; i-- {
		f := strings.Fields(stmts[i])
		switch {
		case len(f) == 0:
		case strings.EqualFold(f[0], "UPDATE"):
		case len(f) >= 6 && strings.EqualFold(f[0]+" "+f[1], "ALTER TABLE") && strings.EqualFold(f[3]+" "+f[4], "ADD COLUMN"):
			undo = append(undo, fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", f[2], f[5]))
		case len(f) >= 3 && strings.EqualFold(f[0]+" "+f[1], "CREATE TABLE"):
			undo = append(undo, "DROP TABLE "+strings.TrimSuffix(f[2], "("))
		case len(f) >= 3 && strings.EqualFold(f[0], "CREATE") && strings.EqualFold(f[1], "INDEX"):
			undo = append(undo, "DROP INDEX "+f[2])
		case len(f) >= 4 && strings.EqualFold(f[0]+" "+f[1]+" "+f[2], "CREATE UNIQUE INDEX"):
			undo = append(undo, "DROP INDEX "+f[3])
		default:
			t.Fatalf("cannot undo migration statement %q", stmts[i])
		}
	}
	return undo
}

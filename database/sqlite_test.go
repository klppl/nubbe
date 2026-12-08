//go:build !nosqlite

package database

import (
	"context"
	"database/sql"
	"testing"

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
}

func TestSqliteNetworkTLSInsecureSkipVerify(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()

	testNetworkTLSInsecureSkipVerifyRoundTrip(t, db)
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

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
	assertSqliteMessageIndexes(t, db.db)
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
		case len(f) >= 3 && strings.EqualFold(f[0]+" "+f[1], "DROP INDEX"):
			// Recreated by earlier migrations when re-upgrading.
		default:
			t.Fatalf("cannot undo migration statement %q", stmts[i])
		}
	}
	return undo
}

func assertSqliteMessageIndexes(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	hasIndex := func(name string) bool {
		var count int
		if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&count); err != nil {
			t.Fatalf("query sqlite_master for %s: %v", name, err)
		}
		return count == 1
	}
	if !hasIndex("MessageTimeIndex") {
		t.Fatalf("expected MessageTimeIndex to exist")
	}
	if hasIndex("Message_target_index") {
		t.Fatalf("expected redundant Message_target_index to be dropped")
	}
	if !hasIndex("MessageIndex") {
		t.Fatalf("expected MessageIndex to exist")
	}

	// Verify the retention query plan uses MessageTimeIndex.
	rows, err := sqlDB.Query(`EXPLAIN QUERY PLAN SELECT id FROM Message WHERE time < ? LIMIT ?`, "2026-01-01T00:00:00.000Z", 5000)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query plan rows: %v", err)
	}
	if !strings.Contains(plan.String(), "MessageTimeIndex") {
		t.Fatalf("expected query plan to use MessageTimeIndex, got:\n%s", plan.String())
	}
}

func TestSqliteMessageIndexesFreshAndUpgraded(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		db, err := OpenTempSqliteDB()
		if err != nil {
			t.Fatalf("OpenTempSqliteDB: %v", err)
		}
		defer db.Close()
		assertSqliteMessageIndexes(t, db.(*SqliteDB).db)
	})

	t.Run("upgraded_from_previous", func(t *testing.T) {
		sqlDB, err := sql.Open(sqliteDriver, ":memory:?"+sqliteOptions)
		if err != nil {
			t.Fatal(err)
		}
		sqlDB.SetMaxOpenConns(1)
		db := &SqliteDB{db: sqlDB}
		defer db.Close()

		// Simulate a DB at the version just before adding MessageTimeIndex / dropping Message_target_index.
		prevSchema := strings.Replace(sqliteSchema, "CREATE INDEX MessageTimeIndex ON Message(time);", "CREATE INDEX Message_target_index ON Message(target);", 1)
		if _, err := sqlDB.Exec(prevSchema); err != nil {
			t.Fatal(err)
		}
		if _, err := sqlDB.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(sqliteMigrations)-1)); err != nil {
			t.Fatal(err)
		}
		if err := db.upgrade(); err != nil {
			t.Fatalf("upgrade: %v", err)
		}
		assertSqliteMessageIndexes(t, sqlDB)
	})
}

func TestSqliteDeleteMessagesBeforeBatched(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sdb := db.(*SqliteDB)

	ctx := context.Background()
	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	network := NewNetwork("irc+insecure://localhost")
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	msgs := make([]*irc.Message, 25)
	for i := range msgs {
		msgs[i] = &irc.Message{
			Tags:    irc.Tags{"time": base.Add(time.Duration(i) * time.Minute).Format(sqliteTimeLayout)},
			Prefix:  &irc.Prefix{Name: "bob"},
			Command: "PRIVMSG",
			Params:  []string{"#c", fmt.Sprintf("msg-%02d needle", i)},
		}
	}
	if _, err := db.StoreMessages(ctx, network.ID, "#c", msgs); err != nil {
		t.Fatal(err)
	}

	// Delete first 20 messages in batches of 7 (3 batches: 7, 7, 6).
	cutoff := base.Add(20 * time.Minute)
	if err := sdb.deleteMessagesBefore(ctx, cutoff, 7); err != nil {
		t.Fatalf("deleteMessagesBefore: %v", err)
	}

	got, err := db.ListMessages(ctx, network.ID, "#c", &MessageOptions{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("remaining messages = %d, want 5", len(got))
	}
	if got[0].Params[1] != "msg-20 needle" || got[4].Params[1] != "msg-24 needle" {
		t.Fatalf("unexpected remaining messages: first=%q last=%q", got[0].Params[1], got[4].Params[1])
	}

	// FTS index must also reflect the batched deletes.
	found, err := db.ListMessages(ctx, network.ID, "#c", &MessageOptions{Text: "needle", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 5 {
		t.Fatalf("FTS remaining messages = %d, want 5", len(found))
	}

	// Canceled context returns error without deleting remaining rows.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := sdb.deleteMessagesBefore(cancelCtx, base.Add(time.Hour), 7); err == nil {
		t.Fatal("expected error for canceled context")
	}
	got, err = db.ListMessages(ctx, network.ID, "#c", &MessageOptions{Limit: 100})
	if err != nil || len(got) != 5 {
		t.Fatalf("after canceled delete: len=%d err=%v, want 5", len(got), err)
	}
}

func TestSqliteTargetCacheInvalidationAndConcurrency(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sdb := db.(*SqliteDB)

	ctx := context.Background()
	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	net1 := NewNetwork("irc+insecure://one.example")
	if err := db.StoreNetwork(ctx, user.ID, net1); err != nil {
		t.Fatal(err)
	}
	net2 := NewNetwork("irc+insecure://two.example")
	if err := db.StoreNetwork(ctx, user.ID, net2); err != nil {
		t.Fatal(err)
	}

	makeMsg := func(target, text string) *irc.Message {
		return &irc.Message{
			Tags:    irc.Tags{"time": "2026-01-01T00:00:00.000Z"},
			Prefix:  &irc.Prefix{Name: "bob"},
			Command: "PRIVMSG",
			Params:  []string{target, text},
		}
	}

	// Single and batch inserts populate the cache.
	if _, err := db.StoreMessages(ctx, net1.ID, "#a", []*irc.Message{makeMsg("#a", "one")}); err != nil {
		t.Fatal(err)
	}
	idA, ok := sdb.lookupCachedTarget(net1.ID, "#a")
	if !ok || idA <= 0 {
		t.Fatalf("expected #a to be cached, got id=%d ok=%v", idA, ok)
	}

	// Rename invalidates both old and new names; inserting again creates a fresh target for #a.
	if err := db.RenameMessageTarget(ctx, net1.ID, "#a", "#b"); err != nil {
		t.Fatal(err)
	}
	if _, ok := sdb.lookupCachedTarget(net1.ID, "#a"); ok {
		t.Fatal("expected #a to be invalidated after rename")
	}
	if _, err := db.StoreMessages(ctx, net1.ID, "#a", []*irc.Message{makeMsg("#a", "new-a")}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.StoreMessages(ctx, net1.ID, "#b", []*irc.Message{makeMsg("#b", "two"), makeMsg("#b", "three")}); err != nil {
		t.Fatal(err)
	}
	msgsA, err := db.ListMessages(ctx, net1.ID, "#a", &MessageOptions{Limit: 10})
	if err != nil || len(msgsA) != 1 || msgsA[0].Params[1] != "new-a" {
		t.Fatalf("messages in #a = %v, err=%v", msgsA, err)
	}
	msgsB, err := db.ListMessages(ctx, net1.ID, "#b", &MessageOptions{Limit: 10})
	if err != nil || len(msgsB) != 3 {
		t.Fatalf("messages in #b = %d, err=%v; want 3", len(msgsB), err)
	}

	// DeleteNetwork invalidates only that network's cached targets.
	if _, err := db.StoreMessages(ctx, net2.ID, "#keep", []*irc.Message{makeMsg("#keep", "stay")}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteNetwork(ctx, net1.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := sdb.lookupCachedTarget(net1.ID, "#a"); ok {
		t.Fatal("expected net1 #a to be invalidated after DeleteNetwork")
	}
	if _, ok := sdb.lookupCachedTarget(net2.ID, "#keep"); !ok {
		t.Fatal("expected net2 #keep to stay cached after DeleteNetwork(net1)")
	}

	// Bounded cache check.
	for i := 0; i < sqliteTargetCacheMax+10; i++ {
		sdb.cacheTarget(net2.ID, fmt.Sprintf("#chan-%d", i), int64(i+100))
	}
	sdb.targetCacheMu.RLock()
	cacheLen := len(sdb.targetCache)
	sdb.targetCacheMu.RUnlock()
	if cacheLen > sqliteTargetCacheMax {
		t.Fatalf("cache length = %d, exceeds cap %d", cacheLen, sqliteTargetCacheMax)
	}

	// DeleteUser clears the cache.
	if err := db.DeleteUser(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	sdb.targetCacheMu.RLock()
	cacheLen = len(sdb.targetCache)
	sdb.targetCacheMu.RUnlock()
	if cacheLen != 0 {
		t.Fatalf("cache length after DeleteUser = %d, want 0", cacheLen)
	}

	// Concurrent reads/writes/invalidations under -race.
	user2 := &User{Username: "carol"}
	if err := db.StoreUser(ctx, user2); err != nil {
		t.Fatal(err)
	}
	net3 := NewNetwork("irc+insecure://three.example")
	if err := db.StoreNetwork(ctx, user2.ID, net3); err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 4)
	for g := 0; g < 4; g++ {
		g := g
		go func() {
			target := fmt.Sprintf("#race-%d", g)
			for i := 0; i < 25; i++ {
				if _, err := db.StoreMessages(ctx, net3.ID, target, []*irc.Message{makeMsg(target, fmt.Sprintf("m-%d", i))}); err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}()
	}
	for g := 0; g < 4; g++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent StoreMessages: %v", err)
		}
	}
}

func TestSqliteListMessageLastPerTargetMatchesLegacy(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sdb := db.(*SqliteDB)

	ctx := context.Background()
	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	net1 := NewNetwork("irc+insecure://one.example")
	if err := db.StoreNetwork(ctx, user.ID, net1); err != nil {
		t.Fatal(err)
	}
	net2 := NewNetwork("irc+insecure://two.example")
	if err := db.StoreNetwork(ctx, user.ID, net2); err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	ts := func(min int) string {
		return base.Add(time.Duration(min) * time.Minute).Format(sqliteTimeLayout)
	}

	// Empty target (no messages at all).
	if err := db.StoreMessageTarget(ctx, net1.ID, &MessageTarget{Target: "#empty", Pinned: true}); err != nil {
		t.Fatal(err)
	}
	// Event-only target (JOIN, text IS NULL).
	if _, err := db.StoreMessages(ctx, net1.ID, "#events-only", []*irc.Message{{
		Tags:    irc.Tags{"time": ts(5)},
		Prefix:  &irc.Prefix{Name: "bob"},
		Command: "JOIN",
		Params:  []string{"#events-only"},
	}}); err != nil {
		t.Fatal(err)
	}
	// Target with PRIVMSG followed by later JOIN event, plus out-of-order older PRIVMSG.
	if _, err := db.StoreMessages(ctx, net1.ID, "#mixed", []*irc.Message{
		{
			Tags:    irc.Tags{"time": ts(20)},
			Prefix:  &irc.Prefix{Name: "bob"},
			Command: "PRIVMSG",
			Params:  []string{"#mixed", "latest privmsg"},
		},
		{
			Tags:    irc.Tags{"time": ts(10)}, // out-of-order older time with higher id
			Prefix:  &irc.Prefix{Name: "bob"},
			Command: "PRIVMSG",
			Params:  []string{"#mixed", "older privmsg"},
		},
		{
			Tags:    irc.Tags{"time": ts(30)},
			Prefix:  &irc.Prefix{Name: "bob"},
			Command: "JOIN",
			Params:  []string{"#mixed"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Normal targets with distinct latest times.
	if _, err := db.StoreMessages(ctx, net1.ID, "#early", []*irc.Message{{
		Tags:    irc.Tags{"time": ts(1)},
		Prefix:  &irc.Prefix{Name: "bob"},
		Command: "PRIVMSG",
		Params:  []string{"#early", "hi"},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.StoreMessages(ctx, net1.ID, "#late", []*irc.Message{{
		Tags:    irc.Tags{"time": ts(40)},
		Prefix:  &irc.Prefix{Name: "bob"},
		Command: "PRIVMSG",
		Params:  []string{"#late", "latest"},
	}}); err != nil {
		t.Fatal(err)
	}
	// Another network (must not leak into net1).
	if _, err := db.StoreMessages(ctx, net2.ID, "#other", []*irc.Message{{
		Tags:    irc.Tags{"time": ts(50)},
		Prefix:  &irc.Prefix{Name: "bob"},
		Command: "PRIVMSG",
		Params:  []string{"#other", "other"},
	}}); err != nil {
		t.Fatal(err)
	}

	// Run the legacy correlated subquery directly for comparison.
	runLegacy := func(opts *MessageOptions) []MessageTargetLast {
		t.Helper()
		inner := `SELECT time FROM Message WHERE target = MessageTarget.id `
		if !opts.Events {
			inner += `AND text IS NOT NULL `
		}
		inner += `ORDER BY time DESC LIMIT 1`
		q := `SELECT target, (` + inner + `) latest FROM MessageTarget WHERE network = :network `
		if !opts.AfterTime.IsZero() {
			q += `AND latest > :after `
		}
		if !opts.BeforeTime.IsZero() {
			q += `AND latest < :before `
		}
		if opts.TakeLast {
			q += `ORDER BY latest DESC `
		} else {
			q += `ORDER BY latest ASC `
		}
		q += `LIMIT :limit`
		rows, err := sdb.db.QueryContext(ctx, q,
			sql.Named("network", net1.ID),
			sql.Named("after", sqliteTime{opts.AfterTime}),
			sql.Named("before", sqliteTime{opts.BeforeTime}),
			sql.Named("limit", opts.Limit),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []MessageTargetLast
		for rows.Next() {
			var mt MessageTargetLast
			var tm sqliteTime
			if err := rows.Scan(&mt.Name, &tm); err != nil {
				t.Fatal(err)
			}
			mt.LatestMessage = tm.Time
			out = append(out, mt)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if opts.TakeLast {
			for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
				out[i], out[j] = out[j], out[i]
			}
		}
		return out
	}

	cases := []struct {
		name string
		opts MessageOptions
	}{
		{"all_asc_no_events", MessageOptions{Limit: 10, Events: false}},
		{"all_desc_no_events", MessageOptions{Limit: 10, Events: false, TakeLast: true}},
		{"all_asc_events", MessageOptions{Limit: 10, Events: true}},
		{"all_desc_events", MessageOptions{Limit: 10, Events: true, TakeLast: true}},
		{"after_no_events", MessageOptions{AfterTime: base.Add(2 * time.Minute), Limit: 10}},
		{"after_events", MessageOptions{AfterTime: base.Add(2 * time.Minute), Limit: 10, Events: true}},
		{"before_no_events", MessageOptions{BeforeTime: base.Add(35 * time.Minute), Limit: 10}},
		{"before_events", MessageOptions{BeforeTime: base.Add(35 * time.Minute), Limit: 10, Events: true}},
		{"window_take_last_limit2", MessageOptions{AfterTime: base, BeforeTime: base.Add(45 * time.Minute), Limit: 2, TakeLast: true}},
		{"window_asc_limit2_events", MessageOptions{AfterTime: base, BeforeTime: base.Add(45 * time.Minute), Limit: 2, Events: true}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := runLegacy(&tc.opts)
			got, err := db.ListMessageLastPerTarget(ctx, net1.ID, &tc.opts)
			if err != nil {
				t.Fatalf("ListMessageLastPerTarget: %v", err)
			}
			// Compare exact count, timestamps, and names (for equal NULL timestamps, compare sets).
			if len(got) != len(want) {
				t.Fatalf("len = %d, want %d\ngot:  %+v\nwant: %+v", len(got), len(want), got, want)
			}
			for i := range got {
				if !got[i].LatestMessage.Equal(want[i].LatestMessage) {
					t.Fatalf("idx %d time = %v, want %v\ngot:  %+v\nwant: %+v", i, got[i].LatestMessage, want[i].LatestMessage, got, want)
				}
				if !got[i].LatestMessage.IsZero() && got[i].Name != want[i].Name {
					t.Fatalf("idx %d name = %q, want %q\ngot:  %+v\nwant: %+v", i, got[i].Name, want[i].Name, got, want)
				}
			}
			// Also verify exact name set match (covers zero-time ties).
			gotNames := make(map[string]int, len(got))
			wantNames := make(map[string]int, len(want))
			for i := range got {
				gotNames[got[i].Name]++
				wantNames[want[i].Name]++
			}
			if fmt.Sprint(gotNames) != fmt.Sprint(wantNames) {
				t.Fatalf("name sets differ: got=%v want=%v", gotNames, wantNames)
			}
		})
	}
}

func TestWithTimeoutHelpers(t *testing.T) {
	err := withTimeout(context.Background(), 50*time.Millisecond, func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 0 {
			t.Fatalf("expected active deadline, got ok=%v deadline=%v", ok, deadline)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withTimeout: %v", err)
	}

	got, err := withTimeoutValue(context.Background(), 50*time.Millisecond, func(ctx context.Context) (int, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("expected deadline on context")
		}
		return 42, nil
	})
	if err != nil || got != 42 {
		t.Fatalf("withTimeoutValue = %d, %v; want 42, nil", got, err)
	}
}

func TestSqliteConnectionCapAndUserNetworkScanners(t *testing.T) {
	path := t.TempDir() + "/cap.db"
	db, err := OpenSqliteDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if maxConns := db.(*SqliteDB).db.Stats().MaxOpenConnections; maxConns != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", maxConns)
	}

	ctx := context.Background()
	u := &User{
		Username:    "alice",
		Password:    "hash",
		Admin:       true,
		Nick:        "ali",
		Realname:    "Alice",
		Enabled:     true,
		MaxNetworks: 5,
		AwayMessage: "brb",
		AwayDelay:   60,
		AwayNick:    "ali_away",
		Buffextras:  true,
	}
	if err := db.StoreUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	gotUser, err := db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	users, err := db.ListUsers(ctx)
	if err != nil || len(users) != 1 {
		t.Fatalf("ListUsers = %+v, %v", users, err)
	}
	if gotUser.Username != users[0].Username || gotUser.AwayNick != "ali_away" || gotUser.MaxNetworks != 5 || !gotUser.Buffextras {
		t.Fatalf("GetUser/ListUsers mismatch: got=%+v list=%+v", gotUser, users[0])
	}

	buff := true
	net := NewNetwork("ircs://irc.example.org")
	net.Name = "example"
	net.ConnectCommands = []string{"JOIN #a", "JOIN #b"}
	net.Buffextras = &buff
	if err := db.StoreNetwork(ctx, u.ID, net); err != nil {
		t.Fatal(err)
	}
	nets, err := db.ListNetworks(ctx, u.ID)
	if err != nil || len(nets) != 1 {
		t.Fatalf("ListNetworks = %+v, %v", nets, err)
	}
	if nets[0].Name != "example" || len(nets[0].ConnectCommands) != 2 || nets[0].Buffextras == nil || !*nets[0].Buffextras {
		t.Fatalf("scanned network mismatch: %+v", nets[0])
	}
}

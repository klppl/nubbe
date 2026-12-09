package database

import (
	"context"
	"os"
	"testing"
	"time"

	"gopkg.in/irc.v4"
)

func testRenameMessageTarget(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()
	user := &User{Username: "renametarget"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	net := NewNetwork("ircs://irc.example.org")
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	store := func(target, text string, at time.Time) {
		t.Helper()
		msg := &irc.Message{
			Tags:    irc.Tags{"time": at.Format("2006-01-02T15:04:05.000Z")},
			Prefix:  &irc.Prefix{Name: "carol"},
			Command: "PRIVMSG",
			Params:  []string{target, text},
		}
		if _, err := db.StoreMessages(ctx, net.ID, target, []*irc.Message{msg}); err != nil {
			t.Fatal(err)
		}
	}
	texts := func(target string) []string {
		t.Helper()
		msgs, err := db.ListMessages(ctx, net.ID, target, &MessageOptions{Limit: 100, AfterTime: now.Add(-time.Hour), BeforeTime: now.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range msgs {
			out = append(out, m.Params[1])
		}
		return out
	}

	store("#a", "a1", now.Add(-3*time.Minute))
	if err := db.StoreReadReceipt(ctx, net.ID, &ReadReceipt{Target: "#a", Timestamp: now}); err != nil {
		t.Fatal(err)
	}
	if err := db.StoreClientDeliveryReceipts(ctx, net.ID, "phone", []DeliveryReceipt{{Target: "#a", InternalMsgID: "x"}}); err != nil {
		t.Fatal(err)
	}

	// Plain rename.
	if err := db.RenameMessageTarget(ctx, net.ID, "#a", "#b"); err != nil {
		t.Fatal(err)
	}
	if got := texts("#b"); len(got) != 1 || got[0] != "a1" || len(texts("#a")) != 0 {
		t.Fatalf("after rename: #b=%v #a=%v", got, texts("#a"))
	}
	if r, err := db.GetReadReceipt(ctx, net.ID, "#b"); err != nil || r == nil {
		t.Fatalf("read receipt not moved: %v, %v", r, err)
	}
	receipts, err := db.ListDeliveryReceipts(ctx, net.ID)
	if err != nil || len(receipts) != 1 || receipts[0].Target != "#b" {
		t.Fatalf("delivery receipts = %+v, %v", receipts, err)
	}

	// Merge into a target that has history and receipts.
	store("#c", "c1", now.Add(-time.Minute))
	store("#b", "b2", now.Add(-2*time.Minute))
	if err := db.StoreReadReceipt(ctx, net.ID, &ReadReceipt{Target: "#c", Timestamp: now}); err != nil {
		t.Fatal(err)
	}
	if err := db.RenameMessageTarget(ctx, net.ID, "#b", "#c"); err != nil {
		t.Fatal(err)
	}
	if got := texts("#c"); len(got) != 3 || got[0] != "a1" || got[1] != "b2" || got[2] != "c1" {
		t.Fatalf("after merge: #c=%v", got)
	}
	if r, err := db.GetReadReceipt(ctx, net.ID, "#b"); err != nil || r != nil {
		t.Fatalf("old read receipt kept: %v, %v", r, err)
	}
	targets, err := db.ListMessageTargets(ctx, net.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mt := range targets {
		if mt.Target == "#b" {
			t.Fatalf("old message target kept: %+v", targets)
		}
	}
	// Unknown target: nothing to do.
	if err := db.RenameMessageTarget(ctx, net.ID, "#nope", "#c"); err != nil {
		t.Fatal(err)
	}
}

func TestSqliteRenameMessageTarget(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testRenameMessageTarget(t, db)
}

func TestPostgresRenameMessageTarget(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}
	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testRenameMessageTarget(t, db)
}

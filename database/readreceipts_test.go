package database

import (
	"context"
	"os"
	"testing"
	"time"
)

func testListReadReceipts(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()
	user := &User{Username: "readreceipts"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	var nets [2]*Network
	for i := range nets {
		nets[i] = NewNetwork("ircs://irc.example.org")
		nets[i].Name = []string{"a", "b"}[i]
		if err := db.StoreNetwork(ctx, user.ID, nets[i]); err != nil {
			t.Fatal(err)
		}
	}

	if l, err := db.ListReadReceipts(ctx, nets[0].ID); err != nil || len(l) != 0 {
		t.Fatalf("empty network: %+v, %v", l, err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	want := map[string]time.Time{"#a": now, "bob": now.Add(-time.Minute)}
	for target, ts := range want {
		if err := db.StoreReadReceipt(ctx, nets[0].ID, &ReadReceipt{Target: target, Timestamp: ts}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.StoreReadReceipt(ctx, nets[1].ID, &ReadReceipt{Target: "#other", Timestamp: now}); err != nil {
		t.Fatal(err)
	}

	l, err := db.ListReadReceipts(ctx, nets[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != len(want) {
		t.Fatalf("got %d receipts, want %d: %+v", len(l), len(want), l)
	}
	for _, r := range l {
		ts, ok := want[r.Target]
		if !ok || !r.Timestamp.Equal(ts) || r.ID == 0 {
			t.Errorf("unexpected receipt %+v", r)
		}
		single, err := db.GetReadReceipt(ctx, nets[0].ID, r.Target)
		if err != nil || single == nil || single.ID != r.ID || !single.Timestamp.Equal(r.Timestamp) {
			t.Errorf("GetReadReceipt(%q) = %+v, %v; ListReadReceipts has %+v", r.Target, single, err, r)
		}
	}
}

func TestSqliteListReadReceipts(t *testing.T) {
	if !SqliteEnabled {
		t.Skip("SQLite support is disabled")
	}
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testListReadReceipts(t, db)
}

func TestPostgresListReadReceipts(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}
	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testListReadReceipts(t, db)
}

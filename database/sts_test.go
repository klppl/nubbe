package database

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"
)

// testNetworkSTSRoundTrip checks that an STS policy is stored, read back and
// cleared.
func testNetworkSTSRoundTrip(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()
	user := &User{Username: "stsuser"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	net := NewNetwork("irc+insecure://irc.example.org")
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetNetworkSTS(ctx, net.ID); err != nil || p != nil {
		t.Fatalf("new network policy = %+v, %v", p, err)
	}
	want := &STSPolicy{Host: "irc.example.org", Port: 6697, ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Millisecond)}
	if err := db.StoreNetworkSTS(ctx, net.ID, want); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetNetworkSTS(ctx, net.ID)
	if err != nil || got == nil || got.Host != want.Host || got.Port != want.Port || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Fatalf("policy = %+v, %v; want %+v", got, err, want)
	}
	if !got.Active("irc.example.org", time.Now()) || got.Active("other.example.org", time.Now()) || got.Active("irc.example.org", want.ExpiresAt) {
		t.Fatal("Active is wrong")
	}
	// Storing the network keeps the policy.
	net.Nick = "renamed"
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetNetworkSTS(ctx, net.ID); err != nil || got == nil {
		t.Fatalf("policy lost on StoreNetwork: %+v, %v", got, err)
	}
	if err := db.StoreNetworkSTS(ctx, net.ID, nil); err != nil {
		t.Fatal(err)
	}
	if p, err := db.GetNetworkSTS(ctx, net.ID); err != nil || p != nil {
		t.Fatalf("cleared policy = %+v, %v", p, err)
	}
	if err := db.StoreNetworkSTS(ctx, net.ID+1000, want); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown network: %v", err)
	}
}

func TestSqliteNetworkSTS(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testNetworkSTSRoundTrip(t, db)
}

func TestPostgresNetworkSTS(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}
	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testNetworkSTSRoundTrip(t, db)
}

package database

import (
	"bytes"
	"context"
	"os"
	"testing"
)

// testPendingNetworkCertRoundTrip checks that a staged certificate is
// stored, read and cleared without touching the active one.
func testPendingNetworkCertRoundTrip(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()
	user := &User{Username: "pendingcert"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatalf("StoreUser() failed: %v", err)
	}
	net := NewNetwork("ircs://irc.example.org")
	net.SASL.Mechanism = "EXTERNAL"
	net.SASL.External.CertBlob = []byte("active-cert")
	net.SASL.External.PrivKeyBlob = []byte("active-key")
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		t.Fatalf("StoreNetwork() failed: %v", err)
	}
	if cert, key, err := db.GetPendingNetworkCert(ctx, net.ID); err != nil || cert != nil || key != nil {
		t.Fatalf("GetPendingNetworkCert() on a new network = %q, %q, %v", cert, key, err)
	}
	if err := db.StorePendingNetworkCert(ctx, net.ID, []byte("new-cert"), []byte("new-key")); err != nil {
		t.Fatalf("StorePendingNetworkCert() failed: %v", err)
	}
	// StoreNetwork must not clear the staged certificate.
	net.Nick = "changed"
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		t.Fatalf("StoreNetwork() failed: %v", err)
	}
	cert, key, err := db.GetPendingNetworkCert(ctx, net.ID)
	if err != nil || !bytes.Equal(cert, []byte("new-cert")) || !bytes.Equal(key, []byte("new-key")) {
		t.Fatalf("GetPendingNetworkCert() = %q, %q, %v", cert, key, err)
	}
	nets, err := db.ListNetworks(ctx, user.ID)
	if err != nil || len(nets) != 1 || !bytes.Equal(nets[0].SASL.External.CertBlob, []byte("active-cert")) {
		t.Fatalf("active certificate changed: %+v, %v", nets, err)
	}
	if err := db.StorePendingNetworkCert(ctx, net.ID, nil, nil); err != nil {
		t.Fatalf("clearing failed: %v", err)
	}
	if cert, _, err := db.GetPendingNetworkCert(ctx, net.ID); err != nil || cert != nil {
		t.Fatalf("after clearing = %q, %v", cert, err)
	}
	if err := db.StorePendingNetworkCert(ctx, 99999, nil, nil); err == nil {
		t.Fatalf("StorePendingNetworkCert() on an unknown network succeeded")
	}
}

func TestSqlitePendingNetworkCert(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatalf("OpenTempSqliteDB() failed: %v", err)
	}
	defer db.Close()
	testPendingNetworkCertRoundTrip(t, db)
}

func TestPostgresPendingNetworkCert(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}
	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatalf("OpenTempPostgresDB() failed: %v", err)
	}
	defer db.Close()
	testPendingNetworkCertRoundTrip(t, db)
}

package database

import (
	"context"
	"testing"
)

// testNetworkTLSInsecureSkipVerifyRoundTrip checks that the
// TLSInsecureSkipVerify flag survives insert, update and list.
func testNetworkTLSInsecureSkipVerifyRoundTrip(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()

	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatalf("StoreUser() failed: %v", err)
	}

	defaultNet := NewNetwork("ircs://irc.example.org")
	defaultNet.Name = "default"
	if err := db.StoreNetwork(ctx, user.ID, defaultNet); err != nil {
		t.Fatalf("StoreNetwork() failed: %v", err)
	}

	insecureNet := NewNetwork("ircs://self-signed.example.org")
	insecureNet.Name = "insecure"
	insecureNet.TLSInsecureSkipVerify = true
	if err := db.StoreNetwork(ctx, user.ID, insecureNet); err != nil {
		t.Fatalf("StoreNetwork() failed: %v", err)
	}

	check := func(want map[string]bool) {
		t.Helper()
		nets, err := db.ListNetworks(ctx, user.ID)
		if err != nil {
			t.Fatalf("ListNetworks() failed: %v", err)
		}
		if len(nets) != len(want) {
			t.Fatalf("ListNetworks() returned %d networks, want %d", len(nets), len(want))
		}
		for _, net := range nets {
			if got := net.TLSInsecureSkipVerify; got != want[net.Name] {
				t.Errorf("network %q: TLSInsecureSkipVerify = %v, want %v", net.Name, got, want[net.Name])
			}
		}
	}

	check(map[string]bool{"default": false, "insecure": true})

	// Update path: flip both.
	defaultNet.TLSInsecureSkipVerify = true
	if err := db.StoreNetwork(ctx, user.ID, defaultNet); err != nil {
		t.Fatalf("StoreNetwork() (update) failed: %v", err)
	}
	insecureNet.TLSInsecureSkipVerify = false
	if err := db.StoreNetwork(ctx, user.ID, insecureNet); err != nil {
		t.Fatalf("StoreNetwork() (update) failed: %v", err)
	}

	check(map[string]bool{"default": true, "insecure": false})
}

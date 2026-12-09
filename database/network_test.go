package database

import (
	"context"
	"fmt"
	"testing"
	"time"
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

// testUserCreatedAt checks that the creation time is set on insert, returned
// by GetUser and ListUsers, and left alone by updates.
func testUserCreatedAt(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()

	before := time.Now().Add(-time.Minute)
	user := &User{Username: "carol", Enabled: true}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatalf("StoreUser() failed: %v", err)
	}
	if user.CreatedAt.Before(before) {
		t.Fatalf("CreatedAt not set on insert: %v", user.CreatedAt)
	}

	got, err := db.GetUser(ctx, "carol")
	if err != nil {
		t.Fatalf("GetUser() failed: %v", err)
	}
	if d := got.CreatedAt.Sub(user.CreatedAt); d < -time.Second || d > time.Second {
		t.Errorf("GetUser() CreatedAt = %v, want ~%v", got.CreatedAt, user.CreatedAt)
	}

	got.Realname = "Carol"
	if err := db.StoreUser(ctx, got); err != nil {
		t.Fatalf("StoreUser() update failed: %v", err)
	}
	users, err := db.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers() failed: %v", err)
	}
	if len(users) != 1 || !users[0].CreatedAt.Equal(got.CreatedAt) {
		t.Errorf("ListUsers() CreatedAt changed after update: %+v", users)
	}
}

// testDebugTargets checks storing, listing, deleting and cascading removal
// of debug targets.
func testDebugTargets(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()

	alice := &User{Username: "alice"}
	bob := &User{Username: "bob"}
	for _, u := range []*User{alice, bob} {
		if err := db.StoreUser(ctx, u); err != nil {
			t.Fatalf("StoreUser() failed: %v", err)
		}
	}
	network := NewNetwork("ircs://irc.example.invalid")
	network.Name = "libera"
	if err := db.StoreNetwork(ctx, bob.ID, network); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		id      int64
		network string
	}{{alice.ID, ""}, {alice.ID, ""}, {bob.ID, "libera"}, {bob.ID, ""}} {
		if err := db.StoreDebugTarget(ctx, tc.id, tc.network); err != nil {
			t.Fatalf("StoreDebugTarget() failed: %v", err)
		}
	}

	want := []DebugTarget{{"alice", ""}, {"bob", ""}, {"bob", "libera"}}
	got, err := db.ListDebugTargets(ctx)
	if err != nil {
		t.Fatalf("ListDebugTargets() failed: %v", err)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ListDebugTargets() = %v, want %v", got, want)
	}

	if err := db.DeleteDebugTarget(ctx, bob.ID, ""); err != nil {
		t.Fatalf("DeleteDebugTarget() failed: %v", err)
	}
	if err := db.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatalf("DeleteUser() failed: %v", err)
	}
	got, err = db.ListDebugTargets(ctx)
	if err != nil {
		t.Fatalf("ListDebugTargets() failed: %v", err)
	}
	if want := []DebugTarget{{"bob", "libera"}}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("after delete: ListDebugTargets() = %v, want %v", got, want)
	}
	if err := db.DeleteNetwork(ctx, network.ID); err != nil {
		t.Fatal(err)
	}
	got, err = db.ListDebugTargets(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("network target survived deletion: %v, %v", got, err)
	}

}

// testNetworkProxyRoundTrip checks that the Proxy URL survives insert,
// update (including clearing) and list.
func testNetworkProxyRoundTrip(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()

	user := &User{Username: "proxyuser"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatalf("StoreUser() failed: %v", err)
	}
	network := NewNetwork("ircs://example.onion")
	network.Name = "onion"
	network.Proxy = "socks5://u:p@127.0.0.1:9050"
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatalf("StoreNetwork() failed: %v", err)
	}

	check := func(want string) {
		t.Helper()
		nets, err := db.ListNetworks(ctx, user.ID)
		if err != nil {
			t.Fatalf("ListNetworks() failed: %v", err)
		}
		if len(nets) != 1 || nets[0].Proxy != want {
			t.Fatalf("ListNetworks() = %+v, want proxy %q", nets, want)
		}
	}
	check(network.Proxy)

	network.Proxy = "socks5://127.0.0.1:1080"
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatalf("StoreNetwork() (update) failed: %v", err)
	}
	check(network.Proxy)

	network.Proxy = ""
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatalf("StoreNetwork() (clear) failed: %v", err)
	}
	check("")
}

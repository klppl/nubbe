//go:build !nosqlite

package database

import (
	"context"
	"testing"
)

func TestSqliteBuffextrasRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, err := OpenSqliteDB(":memory:")
	if err != nil {
		t.Fatalf("OpenSqliteDB: %v", err)
	}
	defer db.Close()

	u := NewUser("alice")
	if err := db.StoreUser(ctx, u); err != nil {
		t.Fatalf("StoreUser: %v", err)
	}
	gotU, err := db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if gotU.Buffextras {
		t.Fatal("default user Buffextras = true, want false (opt-in)")
	}

	on := true
	if err := db.UpdateUser(ctx, gotU.ID, UserUpdate{Buffextras: &on}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	gotU, err = db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUser after update: %v", err)
	}
	if !gotU.Buffextras {
		t.Fatal("updated user Buffextras = false, want true")
	}

	netInherit := NewNetwork("ircs://irc.libera.chat")
	netInherit.Name = "libera"
	if err := db.StoreNetwork(ctx, gotU.ID, netInherit); err != nil {
		t.Fatalf("StoreNetwork inherit: %v", err)
	}

	off := false
	netOff := NewNetwork("ircs://irc.oftc.net")
	netOff.Name = "oftc"
	netOff.Buffextras = &off
	if err := db.StoreNetwork(ctx, gotU.ID, netOff); err != nil {
		t.Fatalf("StoreNetwork off: %v", err)
	}

	nets, err := db.ListNetworks(ctx, gotU.ID)
	if err != nil || len(nets) != 2 {
		t.Fatalf("ListNetworks: len=%d err=%v", len(nets), err)
	}
	for _, n := range nets {
		switch n.Name {
		case "libera":
			if n.Buffextras != nil || !GetBuffextras(gotU, &n) {
				t.Fatalf("libera inherit failed: ptr=%v effective=%v", n.Buffextras, GetBuffextras(gotU, &n))
			}
		case "oftc":
			if n.Buffextras == nil || *n.Buffextras || GetBuffextras(gotU, &n) {
				t.Fatalf("oftc override failed: ptr=%v effective=%v", n.Buffextras, GetBuffextras(gotU, &n))
			}
		}
	}
}

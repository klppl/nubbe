//go:build !nosqlite

package database

import (
	"context"
	"testing"
)

func TestSqliteAwayFieldsRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, err := OpenSqliteDB(":memory:")
	if err != nil {
		t.Fatalf("OpenSqliteDB: %v", err)
	}
	defer db.Close()

	u := NewUser("alice")
	u.AwayMessage = "Gone fishing"
	u.AwayDelay = 120
	u.AwayNick = "%nick%_away"
	if err := db.StoreUser(ctx, u); err != nil {
		t.Fatalf("StoreUser: %v", err)
	}

	gotU, err := db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if gotU.AwayMessage != "Gone fishing" || gotU.AwayDelay != 120 || gotU.AwayNick != "%nick%_away" {
		t.Fatalf("GetUser away = (%q, %d, %q)", gotU.AwayMessage, gotU.AwayDelay, gotU.AwayNick)
	}

	// Partial UpdateUser updates away fields without clobbering others.
	newMsg := "Be right back"
	newDelay := 60
	if err := db.UpdateUser(ctx, gotU.ID, UserUpdate{AwayMessage: &newMsg, AwayDelay: &newDelay}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	gotU, err = db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUser after update: %v", err)
	}
	if gotU.AwayMessage != "Be right back" || gotU.AwayDelay != 60 || gotU.AwayNick != "%nick%_away" {
		t.Fatalf("after UpdateUser = (%q, %d, %q)", gotU.AwayMessage, gotU.AwayDelay, gotU.AwayNick)
	}

	// Network inheriting user away defaults (-1 delay, empty msg/nick).
	net1 := NewNetwork("ircs://irc.libera.chat")
	net1.Name = "libera"
	if err := db.StoreNetwork(ctx, gotU.ID, net1); err != nil {
		t.Fatalf("StoreNetwork net1: %v", err)
	}

	// Network overriding away fields (including 0 = immediate override).
	net2 := NewNetwork("ircs://irc.oftc.net")
	net2.Name = "oftc"
	net2.AwayMessage = "AFK on OFTC"
	net2.AwayDelay = 0
	net2.AwayNick = "alice_oftc_afk"
	if err := db.StoreNetwork(ctx, gotU.ID, net2); err != nil {
		t.Fatalf("StoreNetwork net2: %v", err)
	}

	nets, err := db.ListNetworks(ctx, gotU.ID)
	if err != nil || len(nets) != 2 {
		t.Fatalf("ListNetworks: len=%d err=%v", len(nets), err)
	}

	var got1, got2 Network
	for _, n := range nets {
		if n.Name == "libera" {
			got1 = n
		} else {
			got2 = n
		}
	}

	if got1.AwayDelay != -1 || GetAwayMessage(gotU, &got1) != "Be right back" || GetAwayDelay(gotU, &got1) != 60 || GetAwayNick(gotU, &got1) != "%nick%_away" {
		t.Fatalf("net1 inheritance failed: %+v", got1)
	}
	if got2.AwayDelay != 0 || GetAwayMessage(gotU, &got2) != "AFK on OFTC" || GetAwayDelay(gotU, &got2) != 0 || GetAwayNick(gotU, &got2) != "alice_oftc_afk" {
		t.Fatalf("net2 override failed: %+v", got2)
	}
}

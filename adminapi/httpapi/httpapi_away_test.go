package httpapi_test

import (
	"context"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestAwayFieldsHTTP(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	uDelay := 90
	u, err := client.CreateUser(ctx, "alice", adminapi.UserParams{
		Password:    strPtr("secret123"),
		AwayMessage: strPtr("Stepped out"),
		AwayDelay:   &uDelay,
		AwayNick:    strPtr("%nick%_away"),
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if u.AwayMessage != "Stepped out" || u.AwayDelay != 90 || u.AwayNick != "%nick%_away" {
		t.Fatalf("CreateUser away = (%q, %d, %q)", u.AwayMessage, u.AwayDelay, u.AwayNick)
	}

	nDelay := 0
	net, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Addr:        strPtr("ircs://irc.libera.chat"),
		Name:        strPtr("libera"),
		AwayMessage: strPtr("AFK on libera"),
		AwayDelay:   &nDelay,
		AwayNick:    strPtr("alice_afk"),
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	if net.AwayMessage != "AFK on libera" || net.AwayDelay != 0 || net.AwayNick != "alice_afk" {
		t.Fatalf("CreateNetwork away = (%q, %d, %q)", net.AwayMessage, net.AwayDelay, net.AwayNick)
	}

	// Reset network delay back to inherit (-1).
	inherit := -1
	if err := client.UpdateNetwork(ctx, "alice", net.ID, adminapi.NetworkParams{AwayDelay: &inherit}); err != nil {
		t.Fatalf("UpdateNetwork: %v", err)
	}
	gotNet, err := client.GetNetwork(ctx, "alice", net.ID)
	if err != nil {
		t.Fatalf("GetNetwork: %v", err)
	}
	if gotNet.AwayDelay != -1 {
		t.Fatalf("gotNet.AwayDelay = %d, want -1", gotNet.AwayDelay)
	}
}

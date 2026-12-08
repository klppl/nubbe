package httpapi_test

import (
	"context"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestBuffextrasHTTP(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	on := true
	u, err := client.CreateUser(ctx, "alice", adminapi.UserParams{
		Password:   strPtr("secret123"),
		Buffextras: &on,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if !u.Buffextras {
		t.Fatal("CreateUser Buffextras = false, want true")
	}

	off := false
	net, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Addr:       strPtr("ircs://irc.libera.chat"),
		Name:       strPtr("libera"),
		Buffextras: &off,
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	if net.Buffextras == nil || *net.Buffextras {
		t.Fatalf("CreateNetwork Buffextras = %v, want false", net.Buffextras)
	}

	// Clear network override back to inherit (nil).
	if err := client.UpdateNetwork(ctx, "alice", net.ID, adminapi.NetworkParams{ClearBuffextras: true}); err != nil {
		t.Fatalf("UpdateNetwork ClearBuffextras: %v", err)
	}
	got, err := client.GetNetwork(ctx, "alice", net.ID)
	if err != nil {
		t.Fatalf("GetNetwork: %v", err)
	}
	if got.Buffextras != nil {
		t.Fatalf("after ClearBuffextras got %v, want nil", *got.Buffextras)
	}
}

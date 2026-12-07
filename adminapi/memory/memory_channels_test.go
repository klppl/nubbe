package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
)

func TestChannelCRUD(t *testing.T) {
	ctx := context.Background()
	svc := New(Options{BcryptCost: bcrypt.MinCost})
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("pw")}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org")})
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.CreateChannel(ctx, "alice", n.ID, "#Go", adminapi.ChannelParams{Key: strPtr("k")}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateChannel(ctx, "alice", n.ID, "#go", adminapi.ChannelParams{}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("duplicate: want ErrInvalid, got %v", err)
	}
	for _, name := range []string{"", "go", "#a b"} {
		if err := svc.CreateChannel(ctx, "alice", n.ID, name, adminapi.ChannelParams{}); !errors.Is(err, adminapi.ErrInvalid) {
			t.Errorf("CreateChannel(%q): want ErrInvalid, got %v", name, err)
		}
	}
	if err := svc.CreateChannel(ctx, "alice", n.ID, "#x", adminapi.ChannelParams{DetachOn: strPtr("bad")}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("bad filter: want ErrInvalid, got %v", err)
	}
	if err := svc.CreateChannel(ctx, "alice", n.ID+1, "#x", adminapi.ChannelParams{}); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("unknown network: want ErrNotFound, got %v", err)
	}

	ch, err := svc.GetChannel(ctx, "alice", n.ID, "#GO")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Name != "#Go" || ch.Key != "k" || ch.RelayDetached != "default" || ch.Detached {
		t.Errorf("GetChannel: %+v", ch)
	}

	if err := svc.UpdateChannel(ctx, "alice", n.ID, "#go", adminapi.ChannelParams{
		Detached:    boolPtr(true),
		ReattachOn:  strPtr("message"),
		DetachAfter: func() *time.Duration { d := time.Minute; return &d }(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetChannelState("alice", n.ID, "#go", true, "topic", 42); err != nil {
		t.Fatal(err)
	}
	l, err := svc.ListChannels(ctx, "alice", n.ID)
	if err != nil || len(l) != 1 {
		t.Fatalf("ListChannels: %+v, %v", l, err)
	}
	if c := l[0]; !c.Detached || c.ReattachOn != "message" || c.DetachAfter != time.Minute || !c.Joined || c.Members != 42 || c.Topic != "topic" {
		t.Errorf("after update: %+v", c)
	}

	// Returned values are copies.
	l[0].Name = "#changed"
	if ch, _ := svc.GetChannel(ctx, "alice", n.ID, "#go"); ch == nil || ch.Name != "#Go" {
		t.Errorf("ListChannels returned shared state")
	}

	if err := svc.DeleteChannel(ctx, "alice", n.ID, "#go"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetChannel(ctx, "alice", n.ID, "#go"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("after delete: want ErrNotFound, got %v", err)
	}
	if err := svc.DeleteChannel(ctx, "alice", n.ID, "#go"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("delete twice: want ErrNotFound, got %v", err)
	}

	// Channels go away with their network.
	if err := svc.CreateChannel(ctx, "alice", n.ID, "#y", adminapi.ChannelParams{}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteNetwork(ctx, "alice", n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListChannels(ctx, "alice", n.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("deleted network: want ErrNotFound, got %v", err)
	}
}

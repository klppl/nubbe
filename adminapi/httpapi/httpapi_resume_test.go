package httpapi_test

import (
	"context"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestLastConnectHTTP(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()
	if _, err := client.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("secret123")}); err != nil {
		t.Fatal(err)
	}
	net, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org")})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := client.GetNetwork(ctx, "alice", net.ID); err != nil || got.LastConnect != nil {
		t.Fatalf("GetNetwork before connecting = %+v, %v", got, err)
	}

	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	want := adminapi.ConnectInfo{At: at, Engine: true, Resumed: true, Replayed: 7, DetachedAt: at.Add(-time.Minute)}
	if err := svc.SetNetworkLastConnect("alice", net.ID, &want); err != nil {
		t.Fatal(err)
	}
	got, err := client.GetNetwork(ctx, "alice", net.ID)
	if err != nil || got.LastConnect == nil || *got.LastConnect != want {
		t.Fatalf("GetNetwork LastConnect = %+v, %v; want %+v", got.LastConnect, err, want)
	}

	dto := httpapi.FromNetworkStatus(*got)
	if dto.LastConnect == nil || dto.LastConnect.Summary != want.Summary() || dto.LastConnect.DetachedAt == nil {
		t.Fatalf("DTO LastConnect = %+v", dto.LastConnect)
	}
}

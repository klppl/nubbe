package memory_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestOps(t *testing.T) {
	ctx := context.Background()
	svc := memory.New(memory.Options{
		Hostname:   "ops.example.test",
		BcryptCost: bcrypt.MinCost,
	})

	// Default ServerInfo.
	info, err := svc.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo default: %v", err)
	}
	if info.Hostname != "ops.example.test" || info.DatabaseDriver != "memory" || info.MessageStore != "memory" || info.Engine != nil {
		t.Fatalf("unexpected default ServerInfo: %+v", info)
	}

	// Custom ServerInfo and copy isolation.
	connSince := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	svc.SetServerInfo(adminapi.ServerInfo{
		Hostname:          "custom.example.test",
		Title:             "Custom",
		Listeners:         []string{"ircs://:6697"},
		MaxUserNetworks:   4,
		MOTD:              "Hello",
		UpstreamTLSPolicy: "deny",
		DatabaseDriver:    "postgres",
		MessageStore:      "db",
		Engine: &adminapi.EngineInfo{
			Socket:    "/run/nubbe-engine/engine.sock",
			Reachable: true,
			Sessions: []adminapi.EngineSession{
				{
					Session:        "u1/n1",
					Username:       "alice",
					NetworkID:      1,
					NetworkName:    "Libera",
					Addr:           "irc.libera.chat:6697",
					Nick:           "alice",
					Attached:       true,
					ConnectedSince: connSince,
					Channels:       3,
				},
			},
		},
	})
	info, err = svc.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo custom: %v", err)
	}
	if info.Hostname != "custom.example.test" || info.Title != "Custom" || info.MaxUserNetworks != 4 || info.UpstreamTLSPolicy != "deny" {
		t.Fatalf("unexpected custom ServerInfo: %+v", info)
	}
	if info.Engine == nil || !info.Engine.Reachable || len(info.Engine.Sessions) != 1 || info.Engine.Sessions[0].Nick != "alice" {
		t.Fatalf("unexpected ServerInfo.Engine: %+v", info.Engine)
	}
	info.Listeners[0] = "mutated"
	info.Engine.Socket = "mutated"
	info.Engine.Sessions[0].Nick = "mutated"
	info2, _ := svc.ServerInfo(ctx)
	if info2.Listeners[0] != "ircs://:6697" {
		t.Fatalf("ServerInfo.Listeners was not cloned")
	}
	if info2.Engine.Socket != "/run/nubbe-engine/engine.sock" || info2.Engine.Sessions[0].Nick != "alice" {
		t.Fatalf("ServerInfo.Engine was not cloned: %+v", info2.Engine)
	}

	// Plugins.
	plugins, err := svc.ListPlugins(ctx)
	if err != nil || len(plugins) != 0 {
		t.Fatalf("empty ListPlugins: %+v, %v", plugins, err)
	}
	svc.SetPlugins([]adminapi.PluginInfo{
		{Name: "highlight", Hooks: []string{"upstream-message"}, Commands: []string{"highlight list"}, Disabled: false},
		{Name: "broken", Hooks: []string{"connection"}, Disabled: true},
	})
	plugins, err = svc.ListPlugins(ctx)
	if err != nil || len(plugins) != 2 {
		t.Fatalf("ListPlugins: %+v, %v", plugins, err)
	}
	if plugins[0].Name != "highlight" || !plugins[1].Disabled {
		t.Fatalf("unexpected plugins: %+v", plugins)
	}

	// Traffic.
	pw := "secret"
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: &pw}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, "bob", adminapi.UserParams{Password: &pw}); err != nil {
		t.Fatal(err)
	}
	addr := "ircs://irc.libera.chat:6697"
	name := "Libera"
	n1, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Name: &name, Addr: &addr})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := svc.CreateNetwork(ctx, "bob", adminapi.NetworkParams{Addr: &addr})
	if err != nil {
		t.Fatal(err)
	}

	since := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if err := svc.SetNetworkTraffic("alice", n1.ID, 1024, 512, 10, 5, since); err != nil {
		t.Fatalf("SetNetworkTraffic: %v", err)
	}
	all, err := svc.Traffic(ctx, "")
	if err != nil || len(all) != 2 {
		t.Fatalf("Traffic all: %+v, %v", all, err)
	}
	if all[0].Username != "alice" || all[0].BytesIn != 1024 || all[0].BytesOut != 512 || !all[0].Since.Equal(since) {
		t.Fatalf("unexpected alice traffic: %+v", all[0])
	}
	if all[1].Username != "bob" || all[1].NetworkID != n2.ID || all[1].NetworkName != addr {
		t.Fatalf("unexpected bob traffic: %+v", all[1])
	}

	onlyAlice, err := svc.Traffic(ctx, "alice")
	if err != nil || len(onlyAlice) != 1 || onlyAlice[0].Username != "alice" {
		t.Fatalf("Traffic alice: %+v, %v", onlyAlice, err)
	}
	if _, err := svc.Traffic(ctx, "unknown"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("Traffic unknown: want ErrNotFound, got %v", err)
	}

	// Broadcast.
	if err := svc.Broadcast(ctx, "   "); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("empty Broadcast: want ErrInvalid, got %v", err)
	}
	if err := svc.Broadcast(ctx, "bad\x00text"); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("NUL Broadcast: want ErrInvalid, got %v", err)
	}
	if err := svc.Broadcast(ctx, "Server restart soon"); err != nil {
		t.Fatalf("Broadcast: %v", err)
	}
	if got := svc.Broadcasts(); !slices.Equal(got, []string{"Server restart soon"}) {
		t.Fatalf("Broadcasts() = %v, want [Server restart soon]", got)
	}
}

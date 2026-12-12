package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestAPIServerOpsCommands(t *testing.T) {
	svc := memory.New(memory.Options{
		Hostname:   "irc.example.org",
		Version:    "1.0.0",
		BcryptCost: bcrypt.MinCost,
	})
	svc.SetServerInfo(adminapi.ServerInfo{
		Hostname:          "irc.example.org",
		Title:             "Example IRC",
		Listeners:         []string{"ircs://:6697"},
		MaxUserNetworks:   5,
		MOTD:              "Hello world",
		UpstreamTLSPolicy: "admin-only",
		DatabaseDriver:    "sqlite3",
		MessageStore:      "db",
	})
	svc.SetPlugins([]adminapi.PluginInfo{
		{
			Name:     "highlight",
			Hooks:    []string{"upstream-message"},
			Commands: []string{"highlight add"},
			Disabled: false,
		},
	})
	ctx := context.Background()
	pw := "secret"
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: &pw}); err != nil {
		t.Fatal(err)
	}
	name := "Libera"
	addr := "ircs://irc.libera.chat:6697"
	net, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Name: &name, Addr: &addr})
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	if err := svc.SetNetworkTraffic("alice", net.ID, 2048, 1024, 15, 7, since); err != nil {
		t.Fatal(err)
	}

	sock := startTestAPIServer(t, svc)

	// server info (text & json)
	out, _, err := runCLI(t, sock, "", "server", "info")
	if err != nil {
		t.Fatalf("server info text: %v", err)
	}
	for _, want := range []string{"irc.example.org", "Example IRC", "ircs://:6697", "admin-only", "sqlite3"} {
		if !strings.Contains(out, want) {
			t.Errorf("server info text missing %q:\n%s", want, out)
		}
	}

	out, _, err = runCLI(t, sock, "", "server", "info", "-o", "json")
	if err != nil {
		t.Fatalf("server info json: %v", err)
	}
	var infoDTO httpapi.ServerInfo
	if err := json.Unmarshal([]byte(out), &infoDTO); err != nil {
		t.Fatalf("unmarshal info json: %v\n%s", err, out)
	}
	if infoDTO.Hostname != "irc.example.org" || infoDTO.DatabaseDriver != "sqlite3" || infoDTO.Engine != nil {
		t.Fatalf("unexpected info json: %+v", infoDTO)
	}

	// server info with reachable engine (text & json)
	connSince := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	detachSince := time.Date(2026, 6, 1, 9, 45, 0, 0, time.UTC)
	svc.SetServerInfo(adminapi.ServerInfo{
		Hostname: "irc.example.org",
		Version:  "0.7.0",
		Engine: &adminapi.EngineInfo{
			Version:     "0.6.1",
			VersionNote: "Update it at your next planned engine restart.",
			Socket:      "/run/nubbe-engine/engine.sock",
			Reachable:   true,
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
				{
					Session:        "u1/n2",
					Username:       "alice",
					NetworkID:      2,
					NetworkName:    "OFTC",
					Addr:           "irc.oftc.net:6697",
					Nick:           "alice_",
					Attached:       false,
					ConnectedSince: connSince,
					DetachedSince:  detachSince,
					Channels:       1,
					Buffered:       25,
					Gap:            true,
				},
			},
		},
	})

	out, _, err = runCLI(t, sock, "", "server", "info")
	if err != nil {
		t.Fatalf("server info with engine text: %v", err)
	}
	for _, want := range []string{
		"nubbed version:", "0.7.0", "nubbe-engine version:", "0.6.1", "Update it at your next planned engine restart.",
		"Engine:", "/run/nubbe-engine/engine.sock", "reachable, 2 sessions",
		"alice/Libera (#1)", "attached", "alice/OFTC (#2)", "detached", "25 (gap)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("server info engine text missing %q:\n%s", want, out)
		}
	}

	out, _, err = runCLI(t, sock, "", "server", "info", "-o", "json")
	if err != nil {
		t.Fatalf("server info with engine json: %v", err)
	}
	var engDTO httpapi.ServerInfo
	if err := json.Unmarshal([]byte(out), &engDTO); err != nil {
		t.Fatalf("unmarshal engine info json: %v\n%s", err, out)
	}
	if engDTO.Version != "0.7.0" || engDTO.Engine == nil || engDTO.Engine.Version != "0.6.1" || engDTO.Engine.VersionNote == "" || !engDTO.Engine.Reachable || len(engDTO.Engine.Sessions) != 2 || !engDTO.Engine.Sessions[1].Gap {
		t.Fatalf("unexpected engine info json: %+v", engDTO.Engine)
	}

	// server info with unreachable engine
	svc.SetServerInfo(adminapi.ServerInfo{
		Hostname: "irc.example.org",
		Engine: &adminapi.EngineInfo{
			Socket:    "/run/nubbe-engine/engine.sock",
			Reachable: false,
			Error:     "connection refused",
		},
	})
	out, _, err = runCLI(t, sock, "", "server", "info")
	if err != nil {
		t.Fatalf("server info unreachable engine text: %v", err)
	}
	if !strings.Contains(out, "unreachable: connection refused") {
		t.Errorf("expected unreachable engine status:\n%s", out)
	}

	// server plugins (text & json)
	out, _, err = runCLI(t, sock, "", "server", "plugins")
	if err != nil {
		t.Fatalf("server plugins text: %v", err)
	}
	if !strings.Contains(out, "highlight") || !strings.Contains(out, "upstream-message") {
		t.Errorf("unexpected plugins text:\n%s", out)
	}

	out, _, err = runCLI(t, sock, "", "server", "plugins", "-o", "json")
	if err != nil {
		t.Fatalf("server plugins json: %v", err)
	}
	var pluginDTOs []httpapi.PluginInfo
	if err := json.Unmarshal([]byte(out), &pluginDTOs); err != nil {
		t.Fatalf("unmarshal plugins json: %v\n%s", err, out)
	}
	if len(pluginDTOs) != 1 || pluginDTOs[0].Name != "highlight" {
		t.Fatalf("unexpected plugins json: %+v", pluginDTOs)
	}

	// server traffic (text & json, with -user)
	out, _, err = runCLI(t, sock, "", "server", "traffic")
	if err != nil {
		t.Fatalf("server traffic text: %v", err)
	}
	if !strings.Contains(out, "alice") || !strings.Contains(out, "2.0 KiB") {
		t.Errorf("unexpected traffic text:\n%s", out)
	}

	out, _, err = runCLI(t, sock, "", "server", "traffic", "-user", "alice", "-o", "json")
	if err != nil {
		t.Fatalf("server traffic json: %v", err)
	}
	var trafficDTOs []httpapi.TrafficStats
	if err := json.Unmarshal([]byte(out), &trafficDTOs); err != nil {
		t.Fatalf("unmarshal traffic json: %v\n%s", err, out)
	}
	if len(trafficDTOs) != 1 || trafficDTOs[0].BytesIn != 2048 || trafficDTOs[0].BytesOut != 1024 {
		t.Fatalf("unexpected traffic json: %+v", trafficDTOs)
	}

	// server broadcast (text & json & missing arg error)
	if _, _, err := runCLI(t, sock, "", "server", "broadcast"); err == nil {
		t.Errorf("expected usage error when broadcast message missing")
	}

	out, _, err = runCLI(t, sock, "", "server", "broadcast", "Maintenance", "in", "5m")
	if err != nil {
		t.Fatalf("server broadcast text: %v", err)
	}
	if !strings.Contains(out, "broadcast sent") {
		t.Errorf("unexpected broadcast text: %q", out)
	}

	out, _, err = runCLI(t, sock, "", "server", "broadcast", "-o", "json", "All clear")
	if err != nil {
		t.Fatalf("server broadcast json: %v", err)
	}
	var bcResp map[string]any
	if err := json.Unmarshal([]byte(out), &bcResp); err != nil {
		t.Fatalf("unmarshal broadcast json: %v\n%s", err, out)
	}
	if bcResp["broadcast"] != true || bcResp["text"] != "All clear" {
		t.Fatalf("unexpected broadcast json: %+v", bcResp)
	}

	if got := svc.Broadcasts(); !slices.Equal(got, []string{"Maintenance in 5m", "All clear"}) {
		t.Fatalf("Broadcasts() = %v", got)
	}
}

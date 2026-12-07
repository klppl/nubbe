package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestOpsRoundTrip(t *testing.T) {
	svc := memory.New(memory.Options{
		Hostname:   "ops.example.org",
		BcryptCost: bcrypt.MinCost,
	})
	connSince := time.Date(2026, 5, 1, 8, 0, 0, 0, time.UTC)
	detachSince := time.Date(2026, 5, 1, 9, 55, 0, 0, time.UTC)
	svc.SetServerInfo(adminapi.ServerInfo{
		Hostname:          "ops.example.org",
		Title:             "Ops Bouncer",
		Listeners:         []string{"ircs://:6697", "unix+adminapi:///run/nubbe/adminapi"},
		MaxUserNetworks:   12,
		MOTD:              "Hello ops",
		UpstreamTLSPolicy: "deny",
		DatabaseDriver:    "sqlite3",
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
					Channels:       4,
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
					Channels:       2,
					Buffered:       128,
					Gap:            true,
				},
			},
		},
	})
	svc.SetPlugins([]adminapi.PluginInfo{
		{
			Name:     "highlight",
			Hooks:    []string{"upstream-message"},
			Commands: []string{"highlight add", "highlight list"},
			Disabled: false,
		},
		{
			Name:     "panicky",
			Hooks:    []string{"connection"},
			Commands: nil,
			Disabled: true,
		},
	})

	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("secret")}); err != nil {
		t.Fatal(err)
	}
	net, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name: strPtr("Libera"),
		Addr: strPtr("ircs://irc.libera.chat:6697"),
	})
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	if err := svc.SetNetworkTraffic("alice", net.ID, 4096, 2048, 42, 21, since); err != nil {
		t.Fatal(err)
	}

	_, client := startUnixServer(t, svc, nil)

	// GET /v1/server/info
	info, err := client.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo: %v", err)
	}
	if info.Hostname != "ops.example.org" || info.Title != "Ops Bouncer" || info.MaxUserNetworks != 12 ||
		info.MOTD != "Hello ops" || info.UpstreamTLSPolicy != "deny" || info.DatabaseDriver != "sqlite3" ||
		info.MessageStore != "db" || !slices.Equal(info.Listeners, []string{"ircs://:6697", "unix+adminapi:///run/nubbe/adminapi"}) {
		t.Fatalf("unexpected ServerInfo: %+v", info)
	}
	if info.Engine == nil || info.Engine.Socket != "/run/nubbe-engine/engine.sock" || !info.Engine.Reachable || len(info.Engine.Sessions) != 2 {
		t.Fatalf("unexpected ServerInfo.Engine: %+v", info.Engine)
	}
	s0, s1 := info.Engine.Sessions[0], info.Engine.Sessions[1]
	if s0.Session != "u1/n1" || s0.Username != "alice" || s0.NetworkID != 1 || s0.NetworkName != "Libera" ||
		!s0.Attached || !s0.ConnectedSince.Equal(connSince) || !s0.DetachedSince.IsZero() || s0.Channels != 4 || s0.Gap {
		t.Fatalf("unexpected session 0: %+v", s0)
	}
	if s1.Session != "u1/n2" || s1.Attached || !s1.DetachedSince.Equal(detachSince) || s1.Buffered != 128 || !s1.Gap {
		t.Fatalf("unexpected session 1: %+v", s1)
	}

	// Unreachable engine round-trip.
	svc.SetServerInfo(adminapi.ServerInfo{
		Hostname: "ops.example.org",
		Engine: &adminapi.EngineInfo{
			Socket:    "/run/nubbe-engine/engine.sock",
			Reachable: false,
			Error:     "dial unix: no such file or directory",
		},
	})
	unreachInfo, err := client.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo unreachable engine: %v", err)
	}
	if unreachInfo.Engine == nil || unreachInfo.Engine.Reachable || unreachInfo.Engine.Error != "dial unix: no such file or directory" {
		t.Fatalf("unexpected unreachable engine: %+v", unreachInfo.Engine)
	}

	// GET /v1/server/plugins
	plugins, err := client.ListPlugins(ctx)
	if err != nil {
		t.Fatalf("ListPlugins: %v", err)
	}
	if len(plugins) != 2 || plugins[0].Name != "highlight" || !plugins[1].Disabled {
		t.Fatalf("unexpected ListPlugins: %+v", plugins)
	}

	// GET /v1/server/traffic (all & filtered & unknown)
	stats, err := client.Traffic(ctx, "")
	if err != nil {
		t.Fatalf("Traffic all: %v", err)
	}
	if len(stats) != 1 || stats[0].Username != "alice" || stats[0].BytesIn != 4096 || stats[0].BytesOut != 2048 ||
		stats[0].MessagesIn != 42 || stats[0].MessagesOut != 21 || !stats[0].Since.Equal(since) {
		t.Fatalf("unexpected Traffic: %+v", stats)
	}

	filtered, err := client.Traffic(ctx, "alice")
	if err != nil || len(filtered) != 1 {
		t.Fatalf("Traffic alice: %+v, %v", filtered, err)
	}

	if _, err := client.Traffic(ctx, "missing"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("Traffic missing: want ErrNotFound, got %v", err)
	}

	// POST /v1/server/broadcast
	if err := client.Broadcast(ctx, "   "); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("empty Broadcast: want ErrInvalid, got %v", err)
	}
	if err := client.Broadcast(ctx, "Scheduled maintenance in 5m"); err != nil {
		t.Fatalf("Broadcast: %v", err)
	}
	if got := svc.Broadcasts(); !slices.Equal(got, []string{"Scheduled maintenance in 5m"}) {
		t.Fatalf("Broadcasts() = %v", got)
	}
}

func TestOpsHTTPMethodsAndErrors(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	h := httpapi.NewHandler(svc, nil)

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPost, "/v1/server/info", http.StatusMethodNotAllowed},
		{http.MethodPatch, "/v1/server/plugins", http.StatusMethodNotAllowed},
		{http.MethodPost, "/v1/server/traffic", http.StatusMethodNotAllowed},
		{http.MethodGet, "/v1/server/broadcast", http.StatusMethodNotAllowed},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}

	// Broadcast with invalid JSON returns 400.
	req := httptest.NewRequest(http.MethodPost, "/v1/server/broadcast", bytes.NewBufferString(`{"unknown":1}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST /v1/server/broadcast unknown field = %d, want 400", rec.Code)
	}
}

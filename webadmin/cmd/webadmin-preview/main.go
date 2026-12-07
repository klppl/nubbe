// Command webadmin-preview runs the Nubbe web administration interface backed
// by an in-memory adminapi.Service seeded with sample users, networks, and logs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/webadmin"
)

func strPtr(s string) *string    { return &s }
func boolPtr(b bool) *bool       { return &b }
func intPtr(i int) *int          { return &i }
func slPtr(s []string) *[]string { return &s }

func main() {
	listenAddr := flag.String("listen", "127.0.0.1:8099", "address to listen on")
	password := flag.String("password", "", "password for the seeded admin user (required)")
	basePath := flag.String("base-path", "/", "URL base path for the web admin UI")
	flag.Parse()

	if *password == "" {
		fmt.Fprintln(os.Stderr, "error: -password is required")
		flag.Usage()
		os.Exit(2)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	svc := memory.New(memory.Options{
		Hostname:    "nubbe-preview.local",
		Version:     "preview-dev",
		StartedAt:   time.Now().UTC().Add(-3*time.Hour - 14*time.Minute),
		UserPlugins: previewUserPlugins,
	})

	if err := seed(context.Background(), svc, *password); err != nil {
		logger.Error("seed preview data", "err", err)
		os.Exit(1)
	}

	handler, err := webadmin.New(svc, webadmin.Options{
		Logger:   logger,
		BasePath: *basePath,
	})
	if err != nil {
		logger.Error("initialize webadmin", "err", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              *listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	logger.Info("webadmin preview listening", "addr", *listenAddr, "base_path", *basePath, "admin_user", "admin")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server error", "err", err)
		os.Exit(1)
	}
}

func seed(ctx context.Context, svc *memory.Service, adminPassword string) error {
	now := time.Now().UTC()

	if _, err := svc.CreateUser(ctx, "admin", adminapi.UserParams{
		Password: strPtr(adminPassword),
		Admin:    boolPtr(true),
		Enabled:  boolPtr(true),
		Nick:     strPtr("admin"),
		Realname: strPtr("Nubbe Administrator"),
	}); err != nil {
		return err
	}
	adminNet, err := svc.CreateNetwork(ctx, "admin", adminapi.NetworkParams{
		Name:            strPtr("Libera.Chat"),
		Addr:            strPtr("ircs://irc.libera.chat:6697"),
		Nick:            strPtr("nubbe_admin"),
		Username:        strPtr("admin"),
		Realname:        strPtr("Nubbe Administrator"),
		ConnectCommands: slPtr([]string{"JOIN #nubbe", "JOIN #ircv3"}),
		AutoAway:        boolPtr(true),
		Enabled:         boolPtr(true),
	})
	if err != nil {
		return err
	}
	_ = svc.SetNetworkState("admin", adminNet.ID, adminapi.Connected, "", 5, now.Add(-2*time.Hour))
	_ = svc.SetDownstreamCount("admin", 2)

	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{
		Password:    strPtr("alice-preview"),
		Admin:       boolPtr(false),
		Enabled:     boolPtr(true),
		Nick:        strPtr("alice"),
		Realname:    strPtr("Alice Example"),
		MaxNetworks: intPtr(5),
	}); err != nil {
		return err
	}
	aliceLibera, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name:     strPtr("Libera.Chat"),
		Addr:     strPtr("ircs://irc.libera.chat:6697"),
		Nick:     strPtr("alice_"),
		AutoAway: boolPtr(true),
		Enabled:  boolPtr(true),
	})
	if err != nil {
		return err
	}
	_ = svc.SetNetworkState("alice", aliceLibera.ID, adminapi.Connected, "", 3, now.Add(-45*time.Minute))
	if err := svc.SetNetworkSASLPlain(ctx, "alice", aliceLibera.ID, "alice", "preview-sasl"); err != nil {
		return err
	}
	if err := svc.SetDeviceCertificates("alice", []adminapi.DeviceCertificate{{
		ID: 1, Label: "Laptop", Fingerprint: strings.Repeat("3f", 64),
		LastUsed: now.Add(-45 * time.Minute), LastIP: "192.0.2.10",
	}}); err != nil {
		return err
	}
	seedChannels(ctx, svc, "alice", aliceLibera.ID)
	seedUserPlugins(svc, "alice", aliceLibera.ID)
	seedPluginUI(svc)

	aliceOFTC, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name:    strPtr("OFTC"),
		Addr:    strPtr("ircs://irc.oftc.net:6697"),
		Nick:    strPtr("alice"),
		Enabled: boolPtr(true),
	})
	if err != nil {
		return err
	}
	_ = svc.SetNetworkState("alice", aliceOFTC.ID, adminapi.Disconnected, "dial tcp: i/o timeout", 0, time.Time{})
	_ = svc.SetDownstreamCount("alice", 1)

	if _, err := svc.CreateUser(ctx, "bob", adminapi.UserParams{
		Password:    strPtr("bob-preview"),
		Admin:       boolPtr(false),
		Enabled:     boolPtr(true),
		Nick:        strPtr("bob"),
		Realname:    strPtr("Bob Example"),
		MaxNetworks: intPtr(3),
	}); err != nil {
		return err
	}
	bobNet, err := svc.CreateNetwork(ctx, "bob", adminapi.NetworkParams{
		Name:    strPtr("LocalTest"),
		Addr:    strPtr("ircs://127.0.0.1:6697"),
		Nick:    strPtr("bob"),
		Enabled: boolPtr(false),
	})
	if err != nil {
		return err
	}
	_ = svc.SetNetworkState("bob", bobNet.ID, adminapi.Disabled, "", 0, time.Time{})

	svc.AppendLog(adminapi.LogRecord{
		Time:    now.Add(-20 * time.Minute),
		Level:   slog.LevelInfo,
		Message: "bouncer started",
		Attrs:   map[string]string{"hostname": "nubbe-preview.local"},
	})
	svc.AppendLog(adminapi.LogRecord{
		Time:    now.Add(-12 * time.Minute),
		Level:   slog.LevelDebug,
		Message: "downstream client attached",
		Attrs:   map[string]string{"user": "alice", "client": "halloy"},
	})
	svc.AppendLog(adminapi.LogRecord{
		Time:    now.Add(-5 * time.Minute),
		Level:   slog.LevelWarn,
		Message: "upstream reconnect scheduled",
		Attrs:   map[string]string{"user": "alice", "network": "OFTC"},
	})
	svc.AppendLog(adminapi.LogRecord{
		Time:    now.Add(-1 * time.Minute),
		Level:   slog.LevelError,
		Message: "upstream dial failed",
		Attrs:   map[string]string{"user": "alice", "network": "OFTC", "err": "i/o timeout"},
	})

	svc.SetServerInfo(adminapi.ServerInfo{
		Hostname: "nubbe-preview.local",
		Title:    "Nubbe Preview Bouncer",
		Listeners: []string{
			"ircs://:6697",
			"http+admin://127.0.0.1:8099",
			"unix+adminapi:///run/nubbe/adminapi",
		},
		MaxUserNetworks:   10,
		MOTD:              "Welcome to the Nubbe preview bouncer.\nScheduled maintenance Sundays 03:00 UTC.",
		UpstreamTLSPolicy: "admin-only",
		DatabaseDriver:    "sqlite3",
		MessageStore:      "db",
		Engine: &adminapi.EngineInfo{
			Socket:    "/run/nubbe-engine/engine.sock",
			Reachable: true,
			Sessions: []adminapi.EngineSession{
				{
					Session:        "u1/n1",
					Username:       "admin",
					NetworkID:      adminNet.ID,
					NetworkName:    "Libera.Chat",
					Addr:           "irc.libera.chat:6697",
					Nick:           "nubbe_admin",
					Attached:       true,
					ConnectedSince: now.Add(-2 * time.Hour),
					Channels:       5,
				},
				{
					Session:        "u2/n2",
					Username:       "alice",
					NetworkID:      aliceLibera.ID,
					NetworkName:    "Libera.Chat",
					Addr:           "irc.libera.chat:6697",
					Nick:           "alice_",
					Attached:       true,
					ConnectedSince: now.Add(-45 * time.Minute),
					Channels:       3,
				},
				{
					Session:        "u2/n3",
					Username:       "alice",
					NetworkID:      aliceOFTC.ID,
					NetworkName:    "OFTC",
					Addr:           "irc.oftc.net:6697",
					Nick:           "alice",
					Attached:       false,
					ConnectedSince: now.Add(-6 * time.Hour),
					DetachedSince:  now.Add(-4 * time.Minute),
					Channels:       2,
					Buffered:       14,
				},
			},
		},
	})
	svc.SetPlugins([]adminapi.PluginInfo{
		{
			Name:     "highlight",
			Hooks:    []string{"upstream-message"},
			Commands: []string{"highlight add", "highlight list", "highlight remove"},
			Disabled: false,
		},
		{
			Name:     "sample-guard",
			Hooks:    []string{"upstream-send", "connection"},
			Commands: []string{"guard status"},
			Disabled: true,
		},
	})
	_ = svc.SetNetworkTraffic("admin", adminNet.ID, 4_812_390, 912_450, 18420, 3190, now.Add(-2*time.Hour))
	_ = svc.SetNetworkTraffic("alice", aliceLibera.ID, 1_248_900, 204_800, 5120, 840, now.Add(-45*time.Minute))
	return nil
}

// seedChannels adds sample saved channels with live state to a network.
func seedChannels(ctx context.Context, svc *memory.Service, username string, networkID int64) {
	detachAfter := 2 * time.Hour
	for _, ch := range []struct {
		name    string
		p       adminapi.ChannelParams
		topic   string
		members int
	}{
		{"#nubbe", adminapi.ChannelParams{}, "Nubbe IRC bouncer | https://github.com/klppl/nubbe", 42},
		{"#go-nuts", adminapi.ChannelParams{DetachAfter: &detachAfter, RelayDetached: strPtr("highlight")}, "The Go programming language", 1204},
		{"#libera", adminapi.ChannelParams{Detached: boolPtr(true), ReattachOn: strPtr("message")}, "Welcome to Libera.Chat", 3150},
		{"#private", adminapi.ChannelParams{Key: strPtr("preview-key")}, "", 0},
	} {
		if err := svc.CreateChannel(ctx, username, networkID, ch.name, ch.p); err != nil {
			fmt.Fprintf(os.Stderr, "error: seed channel %s: %v\n", ch.name, err)
			os.Exit(1)
		}
		_ = svc.SetChannelState(username, networkID, ch.name, ch.members > 0, ch.topic, ch.members)
	}
}

// previewUserPlugins are fake plugin declarations for the plugin pages.
var previewUserPlugins = []memory.PluginDecl{
	{
		Name:        "ignore",
		Description: "Drops messages from ignored senders before they reach clients or chat history.",
		Settings: []adminapi.PluginSetting{
			{Key: "masks", Label: "Ignored masks", Help: "nick or nick!user@host globs.", Type: "list", Scope: "network"},
			{Key: "global-masks", Label: "Ignored on all networks", Help: "nick!user@host globs applied to every network.", Type: "list", Scope: "user"},
		},
	},
	{
		Name:        "nickserv",
		Description: "Identifies with NickServ when connecting.",
		OptIn:       true,
		Settings: []adminapi.PluginSetting{
			{Key: "account", Label: "Account", Type: "text", Scope: "network"},
			{Key: "password", Label: "Password", Type: "secret", Scope: "network"},
			{Key: "hold-joins", Label: "Wait for identification before joining channels", Type: "bool", Scope: "network", Default: "true"},
		},
	},
	{
		Name:        "away",
		Description: "Sets you away when no client is attached.",
		Settings: []adminapi.PluginSetting{
			{Key: "message", Label: "Away message", Type: "text", Scope: "user", Default: "Detached"},
			{Key: "delay", Label: "Delay (seconds)", Type: "number", Scope: "user", Default: "30"},
			{Key: "mode", Label: "Mode", Type: "select", Scope: "user", Options: []string{"away", "nick-suffix"}, Default: "away"},
		},
	},
}

// seedPluginUI declares sample plugin panels and actions (ZNC module pages).
func seedPluginUI(svc *memory.Service) {
	svc.SetPluginUI(memory.PluginUIDecl{
		Plugin: "ignore",
		Scope:  "network",
		Panels: []adminapi.PluginPanel{{
			Key: "masks", Title: "Ignored masks", Columns: []string{"Mask", "Matches"},
			Rows: []adminapi.PluginPanelRow{
				{Cells: []string{"spammer", "12"}, Actions: []adminapi.PluginRowAction{{Action: "remove", Values: map[string]string{"mask": "spammer"}}}},
				{Cells: []string{"*!*@*.example.net", "3"}, Actions: []adminapi.PluginRowAction{{Action: "remove", Values: map[string]string{"mask": "*!*@*.example.net"}}}},
			},
			Empty: "Nobody is ignored on this network.",
		}},
		Actions: []adminapi.PluginAction{
			{Key: "add", Label: "Ignore", Help: "Ignore a nick or nick!user@host glob.", Fields: []adminapi.PluginSetting{{Key: "mask", Label: "Mask"}}},
			{Key: "remove", Label: "Remove", Fields: []adminapi.PluginSetting{{Key: "mask", Label: "Mask"}}},
		},
	})
	svc.SetPluginUI(memory.PluginUIDecl{
		Plugin: "nickserv",
		Scope:  "network",
		Actions: []adminapi.PluginAction{{
			Key: "identify", Label: "Identify now", Help: "Sends IDENTIFY to NickServ with the stored credentials.",
		}},
		Run: func(username string, networkID int64, action string, values map[string]string) (string, error) {
			return "Sent IDENTIFY to NickServ.", nil
		},
	})
	svc.SetPluginUI(memory.PluginUIDecl{
		Plugin: "fail2ban",
		Scope:  "server",
		Panels: []adminapi.PluginPanel{{
			Key: "bans", Title: "Banned addresses", Columns: []string{"Address", "Failures", "Expires"},
			Rows: []adminapi.PluginPanelRow{{
				Cells:   []string{"198.51.100.23", "5", "in 14 min"},
				Actions: []adminapi.PluginRowAction{{Action: "unban", Values: map[string]string{"ip": "198.51.100.23"}}},
			}},
			Empty: "No address is banned.",
		}},
		Actions: []adminapi.PluginAction{
			{Key: "unban", Label: "Unban", Fields: []adminapi.PluginSetting{{Key: "ip", Label: "Address"}}},
			{Key: "flush", Label: "Unban everyone", Confirm: "Remove every ban now?", Danger: true},
		},
	})
}

func seedUserPlugins(svc *memory.Service, username string, networkID int64) {
	svc.SetUserPluginValue(username, networkID, "ignore", "masks", "spammer\n*!*@*.example.net")
	svc.SetUserPluginValue(username, networkID, "nickserv", "enabled", "true")
	svc.SetUserPluginValue(username, networkID, "nickserv", "account", username)
	svc.SetUserPluginValue(username, networkID, "nickserv", "password", "preview-password")
	svc.SetUserPluginValue(username, 0, "away", "delay", "120")
}

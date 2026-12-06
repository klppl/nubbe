package memory

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
)

func strPtr(s string) *string    { return &s }
func boolPtr(b bool) *bool       { return &b }
func intPtr(i int) *int          { return &i }
func slPtr(s []string) *[]string { return &s }

func TestUserCRUDAndAuth(t *testing.T) {
	ctx := context.Background()
	svc := New(Options{Hostname: "irc.test", Version: "0.1.0", BcryptCost: bcrypt.MinCost})

	// Missing password rejected.
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for missing password, got %v", err)
	}

	// Password > 72 bytes rejected.
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr(strings.Repeat("a", 73))}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for >72-byte password, got %v", err)
	}

	// Create user.
	u, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{
		Password: strPtr("secret123"),
		Admin:    boolPtr(true),
		Nick:     strPtr("ali"),
		Realname: strPtr("Alice"),
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if u.Username != "alice" || !u.Admin || !u.Enabled || u.MaxNetworks != -1 || u.Nick != "ali" {
		t.Fatalf("unexpected user: %+v", u)
	}

	// Duplicate username rejected.
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("other")}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for duplicate user, got %v", err)
	}

	// Auth success / failure / unknown user.
	authed, err := svc.Authenticate(ctx, "alice", "secret123")
	if err != nil || authed.Username != "alice" {
		t.Fatalf("Authenticate valid: user=%+v err=%v", authed, err)
	}
	if _, err := svc.Authenticate(ctx, "alice", "wrong"); !errors.Is(err, adminapi.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for wrong password, got %v", err)
	}
	if _, err := svc.Authenticate(ctx, "ghost", "secret123"); !errors.Is(err, adminapi.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for unknown user, got %v", err)
	}

	// Partial update: change password and disable.
	if err := svc.UpdateUser(ctx, "alice", adminapi.UserParams{
		Password: strPtr("newpass"),
		Enabled:  boolPtr(false),
	}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if _, err := svc.Authenticate(ctx, "alice", "newpass"); !errors.Is(err, adminapi.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for disabled user, got %v", err)
	}

	// Re-enable and verify new password works while nick was preserved.
	if err := svc.UpdateUser(ctx, "alice", adminapi.UserParams{Enabled: boolPtr(true)}); err != nil {
		t.Fatalf("UpdateUser re-enable: %v", err)
	}
	authed, err = svc.Authenticate(ctx, "alice", "newpass")
	if err != nil || authed.Nick != "ali" {
		t.Fatalf("Authenticate after re-enable: user=%+v err=%v", authed, err)
	}

	// Delete user.
	if err := svc.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := svc.GetUser(ctx, "alice"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestNetworksStatusAndLogs(t *testing.T) {
	ctx := context.Background()
	svc := New(Options{Hostname: "irc.test", Version: "0.1.0", BcryptCost: bcrypt.MinCost, MaxLogs: 3})

	if _, err := svc.CreateUser(ctx, "bob", adminapi.UserParams{
		Password:    strPtr("pw"),
		MaxNetworks: intPtr(1),
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	net, err := svc.CreateNetwork(ctx, "bob", adminapi.NetworkParams{
		Name:                  strPtr("libera"),
		Addr:                  strPtr("ircs://irc.libera.chat:6697"),
		Nick:                  strPtr("bob_"),
		ConnectCommands:       slPtr([]string{"JOIN #nubbe"}),
		TLSInsecureSkipVerify: boolPtr(false),
		AutoAway:              boolPtr(true),
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}

	// MaxNetworks enforcement.
	if _, err := svc.CreateNetwork(ctx, "bob", adminapi.NetworkParams{
		Addr: strPtr("ircs://irc.oftc.net:6697"),
	}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on MaxNetworks exceeded, got %v", err)
	}

	// Live state and ServerStatus aggregation.
	since := time.Now().UTC().Add(-time.Hour)
	if err := svc.SetNetworkState("bob", net.ID, adminapi.Connected, "", 4, since); err != nil {
		t.Fatalf("SetNetworkState: %v", err)
	}
	if err := svc.SetDownstreamCount("bob", 2); err != nil {
		t.Fatalf("SetDownstreamCount: %v", err)
	}

	st, err := svc.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	if st.Users != 1 || st.Downstreams != 2 || st.Upstreams != 1 {
		t.Fatalf("unexpected ServerStatus: %+v", st)
	}

	// Disabling network transitions state to Disabled.
	if err := svc.UpdateNetwork(ctx, "bob", net.ID, adminapi.NetworkParams{Enabled: boolPtr(false)}); err != nil {
		t.Fatalf("UpdateNetwork disable: %v", err)
	}
	ns, err := svc.GetNetwork(ctx, "bob", net.ID)
	if err != nil {
		t.Fatalf("GetNetwork: %v", err)
	}
	if ns.State != adminapi.Disabled || ns.Enabled {
		t.Fatalf("expected Disabled state, got %+v", ns)
	}

	// Logs ring buffer and level filter.
	svc.AppendLog(adminapi.LogRecord{Level: slog.LevelDebug, Message: "d1"})
	svc.AppendLog(adminapi.LogRecord{Level: slog.LevelInfo, Message: "i1"})
	svc.AppendLog(adminapi.LogRecord{Level: slog.LevelWarn, Message: "w1"})
	svc.AppendLog(adminapi.LogRecord{Level: slog.LevelError, Message: "e1", Attrs: map[string]string{"user": "bob"}})

	logs, err := svc.RecentLogs(ctx, 10, slog.LevelWarn)
	if err != nil {
		t.Fatalf("RecentLogs: %v", err)
	}
	if len(logs) != 2 || logs[0].Message != "e1" || logs[1].Message != "w1" {
		t.Fatalf("unexpected logs: %+v", logs)
	}
}

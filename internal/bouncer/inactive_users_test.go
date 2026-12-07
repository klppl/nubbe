package bouncer

import (
	"context"
	"testing"
	"time"

	"github.com/klppl/nubbe/database"
)

func TestDisableInactiveUsers(t *testing.T) {
	db := createTempSqliteDB(t)
	ctx := context.Background()

	old := time.Now().Add(-48 * time.Hour)
	for _, u := range []*database.User{
		{Username: "root", Admin: true, Enabled: true, DownstreamInteractedAt: old},
		{Username: "idle", Enabled: true, DownstreamInteractedAt: old},
		{Username: "active", Enabled: true, DownstreamInteractedAt: time.Now()},
	} {
		if err := db.StoreUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := *srv.Config()
	cfg.DisableInactiveUsersDelay = time.Hour
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	if err := srv.disableInactiveUsers(ctx); err != nil {
		t.Fatalf("disableInactiveUsers: %v", err)
	}

	for name, wantEnabled := range map[string]bool{
		"idle":   false,
		"active": true,
		// The only admin is kept enabled even though it is inactive.
		"root": true,
	} {
		u, err := db.GetUser(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if u.Enabled != wantEnabled {
			t.Errorf("%v: enabled = %v, want %v", name, u.Enabled, wantEnabled)
		}
	}
}

package bouncer

import (
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/logging"
)

func TestDebugTargetFollowsRenameAndDelete(t *testing.T) {
	db := createTempSqliteDB(t)
	logs, err := logging.New(logging.Options{Writer: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db)
	srv.SetLogging(logs)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	svc := srv.AdminService()
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: ptr("secret")}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name:    ptr("old"),
		Addr:    ptr("ircs://irc.example.invalid"),
		Enabled: ptr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.setDebugTarget(ctx, "alice", "old", true); err != nil {
		t.Fatal(err)
	}

	if err := svc.UpdateNetwork(ctx, "alice", n.ID, adminapi.NetworkParams{Name: ptr("new")}); err != nil {
		t.Fatal(err)
	}
	want := "[{alice new}]"
	if got := fmt.Sprint(logs.DebugTargets()); got != want {
		t.Errorf("in-memory targets after rename = %v, want %v", got, want)
	}
	stored, err := db.ListDebugTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(stored); got != want {
		t.Errorf("stored targets after rename = %v, want %v", got, want)
	}

	if err := svc.DeleteUser(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if got := logs.DebugTargets(); len(got) != 0 {
		t.Errorf("in-memory targets after user delete = %v, want none", got)
	}
}

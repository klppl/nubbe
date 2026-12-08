package bouncer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore"
)

func startFSHistoryTest(t *testing.T) (*Server, string) {
	t.Helper()
	srv := NewServer(createTempSqliteDB(t))
	srv.Logger = newDebugLogger(t)
	root := t.TempDir()
	cfg := *srv.Config()
	cfg.MsgStore = config.MsgStore{Driver: msgstore.DriverFS, Source: root}
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	if _, err := srv.AdminService().CreateUser(t.Context(), "alice", adminapi.UserParams{Password: ptr("secret")}); err != nil {
		t.Fatal(err)
	}
	return srv, root
}

func writeHistoryFixture(t *testing.T, root, account, network string) string {
	t.Helper()
	path := filepath.Join(root, account, network, "channel", "2026-01-01.log")
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(network), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFSHistoryMigrationAndNetworkRename(t *testing.T) {
	ctx := t.Context()
	db := createTempSqliteDB(t)
	account := database.NewUser("alice")
	if err := db.StoreUser(ctx, account); err != nil {
		t.Fatal(err)
	}
	network := database.NewNetwork("ircs://upstream.invalid")
	network.Name, network.Enabled = "old", false
	if err := db.StoreNetwork(ctx, account.ID, network); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	legacy := writeHistoryFixture(t, root, account.Username, network.Name)
	orphan := writeHistoryFixture(t, root, account.Username, "orphan")
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := *srv.Config()
	cfg.MsgStore = config.MsgStore{Driver: msgstore.DriverFS, Source: root}
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy history still present: %v", err)
	}
	active := filepath.Join(msgstore.FSHistoryRoot(root), account.HistoryID, network.HistoryID, "channel", "2026-01-01.log")
	if err := srv.AdminService().UpdateNetwork(ctx, account.Username, network.ID, adminapi.NetworkParams{Name: ptr("orphan")}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{active: "old", orphan: "orphan"} {
		content, err := os.ReadFile(path)
		if err != nil || string(content) != want {
			t.Fatalf("%s = %q, %v", path, content, err)
		}
	}
	if err := srv.AdminService().DeleteNetwork(ctx, account.Username, network.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.AdminService().CreateNetwork(ctx, account.Username, adminapi.NetworkParams{Name: ptr("orphan"), Addr: ptr(network.Addr), Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	networks, err := db.ListNetworks(ctx, account.ID)
	if err != nil || len(networks) != 1 || networks[0].HistoryID == network.HistoryID {
		t.Fatalf("recreated network retained its history ID: %+v, %v", networks, err)
	}
}

func TestDeletingUserQuarantinesFilesystemHistory(t *testing.T) {
	srv, root := startFSHistoryTest(t)
	svc := srv.AdminService()
	user, err := srv.db.GetUser(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	original := writeHistoryFixture(t, msgstore.FSHistoryRoot(root), user.HistoryID, "old")
	if err := svc.DeleteUser(t.Context(), "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(t.Context(), "alice", adminapi.UserParams{Password: ptr("replacement")}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(original); !os.IsNotExist(err) {
		t.Fatalf("history still active: %v", err)
	}
	archives, err := filepath.Glob(filepath.Join(root, ".nubbe-deleted@*", "history", "old", "channel", "2026-01-01.log"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("expected one archive, got %v, %v", archives, err)
	}
	if content, err := os.ReadFile(archives[0]); err != nil || string(content) != "old" {
		t.Fatalf("history not preserved: %q, %v", content, err)
	}
}

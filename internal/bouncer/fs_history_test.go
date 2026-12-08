package bouncer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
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

func writeHistoryFixture(t *testing.T, root, network string) string {
	t.Helper()
	path := filepath.Join(root, "alice", network, "channel", "2026-01-01.log")
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(network), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFSNetworkRenameKeepsMappingOnHistoryConflict(t *testing.T) {
	srv, root := startFSHistoryTest(t)
	svc := srv.AdminService()
	ctx := t.Context()
	n, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Name: ptr("old"), Addr: ptr("ircs://upstream.invalid"), Enabled: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	oldPath := writeHistoryFixture(t, root, "old")
	destination := writeHistoryFixture(t, root, "conflict")
	if err := svc.UpdateNetwork(ctx, "alice", n.ID, adminapi.NetworkParams{Name: ptr("conflict")}); err == nil {
		t.Fatal("rename accepted an occupied history destination")
	}
	got, err := svc.ListNetworks(ctx, "alice")
	if err != nil || len(got) != 1 || got[0].Name != "old" {
		t.Fatalf("network mapping changed: %+v, %v", got, err)
	}
	for path, want := range map[string]string{oldPath: "old", destination: "conflict"} {
		content, err := os.ReadFile(path)
		if err != nil || string(content) != want {
			t.Fatalf("%s changed: %q, %v", path, content, err)
		}
	}
	if err := svc.UpdateNetwork(ctx, "alice", n.ID, adminapi.NetworkParams{Name: ptr("new")}); err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(filepath.Join(root, "alice", "new", "channel", "2026-01-01.log")); err != nil || string(content) != "old" {
		t.Fatalf("history did not follow rename: %q, %v", content, err)
	}
}

func TestDeletingUserQuarantinesFilesystemHistory(t *testing.T) {
	srv, root := startFSHistoryTest(t)
	svc := srv.AdminService()
	original := writeHistoryFixture(t, root, "old")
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

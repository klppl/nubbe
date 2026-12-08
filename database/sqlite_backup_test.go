//go:build !nosqlite

package database

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSQLiteBackupRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.db")
	snapshot := filepath.Join(dir, "snapshot.db")
	db, err := OpenSqliteDB(source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	user := NewUser("backup-user")
	user.Admin = true
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	network := NewNetwork("ircs://example.test")
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		"history/account/network/channel/2026-01-01.log": "saved history",
		"uploads/accounts/account/attachment.txt":        "saved attachment",
		"config": "db sqlite3 /var/lib/nubbe/main.db\n",
	}
	sourceFiles := filepath.Join(dir, "source-files")
	for name, content := range files {
		full := filepath.Join(sourceFiles, name)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := sql.Open(sqliteDriver, source)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", snapshot); err != nil {
		t.Fatal(err)
	}
	snapshotFiles := filepath.Join(dir, "snapshot-files")
	if err := os.CopyFS(snapshotFiles, os.DirFS(sourceFiles)); err != nil {
		t.Fatal(err)
	}
	// Change live storage after completing the snapshot.
	if err := db.DeleteUser(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceFiles, "config"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dir, "restored.db")
	if err := os.WriteFile(destination, data, 0600); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenSqliteDB(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	account, err := restored.GetUser(ctx, user.Username)
	if err != nil {
		t.Fatal(err)
	}
	if account.ID != user.ID || !account.Admin {
		t.Fatalf("restored account ID = %d, administrator = %t", account.ID, account.Admin)
	}
	networks, err := restored.ListNetworks(ctx, user.ID)
	if err != nil || len(networks) != 1 || networks[0].ID != network.ID {
		t.Fatalf("restored networks = %+v, %v", networks, err)
	}

	destinationFiles := filepath.Join(dir, "restored-files")
	if err := os.CopyFS(destinationFiles, os.DirFS(snapshotFiles)); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(destinationFiles, name))
		if err != nil || string(got) != want {
			t.Fatalf("restored %s = %q, %v", name, got, err)
		}
	}
}

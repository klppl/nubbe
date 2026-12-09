package msgstore

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/klppl/nubbe/database"
)

func TestMigrateFSNetworksRetryAndAmbiguity(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "legacy")
	destination := filepath.Join(root, "active")
	for _, name := range []string{"matched", "case", "orphan"} {
		if err := os.MkdirAll(filepath.Join(source, name), 0750); err != nil {
			t.Fatal(err)
		}
	}
	networks := []database.Network{
		{Name: "matched", HistoryID: "1"},
		{Name: "case", HistoryID: "2"},
		{Name: "Case", HistoryID: "3"},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for range 2 {
		if err := migrateFSNetworks(source, destination, networks, logger); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{filepath.Join(destination, "1"), filepath.Join(source, "case"), filepath.Join(source, "orphan")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, path := range []string{filepath.Join(source, "matched"), filepath.Join(destination, "2"), filepath.Join(destination, "3")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s: expected no directory, got %v", path, err)
		}
	}
}

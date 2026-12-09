package msgstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/klppl/nubbe/database"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const fsHistoryDir = ".nubbe-history@v2"

func FSHistoryRoot(root string) string {
	return filepath.Join(root, fsHistoryDir)
}

func historyNameKey(name string) string {
	return cases.Fold().String(norm.NFKC.String(name))
}

type legacyHistory struct {
	names map[string]int
	exact map[string]bool
}

func readLegacyHistory(dir string) (legacyHistory, error) {
	list := legacyHistory{names: make(map[string]int), exact: make(map[string]bool)}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return list, nil
	}
	if err != nil {
		return list, err
	}
	for _, entry := range entries {
		list.names[historyNameKey(entry.Name())]++
		if entry.IsDir() {
			list.exact[entry.Name()] = true
		}
	}
	return list, nil
}

// MigrateFSHistory runs before any user opens the message store. A directory
// rename is the unit of progress: if interrupted, the original directory is
// either still in place or already at its permanent destination.
func MigrateFSHistory(ctx context.Context, root string, db database.Database, users []database.User, logger *slog.Logger) error {
	active := FSHistoryRoot(root)
	marker := filepath.Join(active, "migration-complete")
	if info, err := os.Lstat(active); err == nil && !info.IsDir() {
		return fmt.Errorf("history directory %q is not a directory", active)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info, err := os.Lstat(marker); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("history migration marker %q is not a regular file", marker)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	legacy, err := readLegacyHistory(root)
	if err != nil {
		return err
	}
	userNames := make(map[string]int)
	for _, user := range users {
		userNames[historyNameKey(EscapeFilename(user.Username))]++
	}
	for _, user := range users {
		name := EscapeFilename(user.Username)
		if name == fsHistoryDir || !legacy.exact[name] || legacy.names[historyNameKey(name)] != 1 || userNames[historyNameKey(name)] != 1 {
			continue
		}
		source := filepath.Join(root, name)
		networks, err := db.ListNetworks(ctx, user.ID)
		if err != nil {
			return err
		}
		if err := migrateFSNetworks(source, filepath.Join(active, user.HistoryID), networks, logger); err != nil {
			return err
		}
		delete(legacy.exact, name)
		// Remove only empty legacy account directories.
		remaining, err := os.ReadDir(source)
		if err != nil {
			return err
		}
		if len(remaining) == 0 {
			if err := os.Remove(source); err != nil {
				return err
			}
		}
	}
	for name := range legacy.exact {
		if name != fsHistoryDir && !isHistoryArchive(name) {
			logger.Warn("legacy history left untouched; review ownership manually", "path", filepath.Join(root, name))
		}
	}
	if err := os.MkdirAll(active, 0750); err != nil {
		return err
	}
	return os.WriteFile(marker, nil, 0600)
}

func migrateFSNetworks(source, destination string, networks []database.Network, logger *slog.Logger) error {
	legacy, err := readLegacyHistory(source)
	if err != nil {
		return err
	}
	names := make(map[string]int)
	for _, network := range networks {
		names[historyNameKey(EscapeFilename(network.GetName()))]++
	}
	for _, network := range networks {
		name := EscapeFilename(network.GetName())
		key := historyNameKey(name)
		if !legacy.exact[name] || legacy.names[key] != 1 || names[key] != 1 {
			continue
		}
		from := filepath.Join(source, name)
		to := filepath.Join(destination, network.HistoryID)
		if _, err := os.Lstat(to); err == nil {
			logger.Warn("legacy network history destination already exists", "source", from, "destination", to)
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(destination, 0750); err != nil {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
		delete(legacy.exact, name)
	}
	for name := range legacy.exact {
		logger.Warn("legacy network history left untouched; review ownership manually", "path", filepath.Join(source, name))
	}
	return nil
}

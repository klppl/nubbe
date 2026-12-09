package msgstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/klppl/nubbe/database"
)

// TargetRenamer is a message store that can move a target's history to a
// new name, for IRC channel renames.
type TargetRenamer interface {
	RenameTarget(ctx context.Context, network *database.Network, oldEntity, newEntity string) error
}

var (
	_ TargetRenamer = (*dbMessageStore)(nil)
	_ TargetRenamer = (*fsMessageStore)(nil)
)

func (ms *dbMessageStore) RenameTarget(ctx context.Context, network *database.Network, oldEntity, newEntity string) error {
	return ms.db.RenameMessageTarget(ctx, network.ID, oldEntity, newEntity)
}

// RenameTarget moves the old target's log directory. When the new target
// already has logs, the old day files are moved next to them, and a day
// that has a file in both is left in the old directory.
func (ms *fsMessageStore) RenameTarget(ctx context.Context, network *database.Network, oldEntity, newEntity string) error {
	if oldEntity == newEntity {
		return nil
	}
	for _, entity := range []string{oldEntity, newEntity} {
		if f := ms.files[entity]; f != nil {
			f.Close()
			delete(ms.files, entity)
		}
	}
	base := filepath.Join(ms.root, network.HistoryID)
	src := filepath.Join(base, EscapeFilename(oldEntity))
	dst := filepath.Join(base, EscapeFilename(newEntity))
	if _, err := os.Lstat(src); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return os.Rename(src, dst)
	} else if err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	var conflicts int
	for _, e := range entries {
		to := filepath.Join(dst, e.Name())
		if _, err := os.Lstat(to); err == nil {
			conflicts++
			continue
		}
		if err := os.Rename(filepath.Join(src, e.Name()), to); err != nil {
			return err
		}
	}
	if conflicts > 0 {
		return fmt.Errorf("%d day file(s) of %q kept: %q already has logs for those days", conflicts, oldEntity, newEntity)
	}
	return os.Remove(src)
}

package fileupload

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

const stagingDir = ".nubbe-upload@staging"

// Reservations are shared by uploader instances for the same directory so a
// configuration reload cannot forget uploads that are already streaming.
var reservations struct {
	sync.Mutex
	byRoot map[string]*pendingUploads
}

type pendingUploads struct {
	total int64
	users map[string]int64
	count int
}

type uploadReservation struct {
	key, account string
	bytes        int64
	pending      *pendingUploads
}

func quotaError() error {
	return &httpError{Code: http.StatusInsufficientStorage, Body: strings.NewReader("upload storage quota exceeded")}
}

func (u *fileuploadFS) reserve(ctx context.Context, root *os.Root, account string, size int64) (*uploadReservation, error) {
	key, err := filepath.EvalSymlinks(u.dir)
	if err != nil {
		return nil, err
	}
	reservations.Lock()
	defer reservations.Unlock()
	pending := reservations.byRoot[key]
	if pending == nil {
		// Incomplete files left by a previous process were never published.
		if err := root.RemoveAll(stagingDir); err != nil {
			return nil, err
		}
		pending = &pendingUploads{users: make(map[string]int64)}
	}

	capacity := int64(maxSize)
	if u.limits.UserBytes > 0 || u.limits.GlobalBytes > 0 {
		var userUsed, totalUsed int64
		err := walkUploads(ctx, root, func(name string, info fs.FileInfo) error {
			totalUsed += info.Size()
			if path.Dir(name) == account {
				userUsed += info.Size()
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if u.limits.UserBytes > 0 {
			capacity = min(capacity, u.limits.UserBytes-userUsed-pending.users[account])
		}
		if u.limits.GlobalBytes > 0 {
			capacity = min(capacity, u.limits.GlobalBytes-totalUsed-pending.total)
		}
	}
	if capacity < 0 || size > capacity || (size < 0 && capacity == 0) {
		return nil, quotaError()
	}
	if size >= 0 {
		capacity = size
	}
	if reservations.byRoot == nil {
		reservations.byRoot = make(map[string]*pendingUploads)
	}
	reservations.byRoot[key] = pending
	pending.total += capacity
	pending.users[account] += capacity
	pending.count++
	return &uploadReservation{key: key, account: account, bytes: capacity, pending: pending}, nil
}

func (r *uploadReservation) releaseLocked() {
	if r.pending == nil {
		return
	}
	r.pending.total -= r.bytes
	r.pending.users[r.account] -= r.bytes
	r.pending.count--
	if r.pending.count == 0 {
		delete(reservations.byRoot, r.key)
	}
	r.pending = nil
}

func (r *uploadReservation) release() {
	reservations.Lock()
	defer reservations.Unlock()
	r.releaseLocked()
}

func walkUploads(ctx context.Context, root *os.Root, visit func(string, fs.FileInfo) error) error {
	return fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == stagingDir {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("stat upload %q: %w", name, err)
		}
		return visit(name, info)
	})
}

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

// Reservations and incremental disk usage are shared by uploader instances for
// the same directory so a configuration reload cannot forget in-flight uploads
// or rescan the entire upload tree on every quota check. The global mutex only
// protects the directory map; all I/O and accounting happen under the per-root
// lock.
var reservations struct {
	sync.Mutex
	byRoot map[string]*rootUploads
}

type rootUploads struct {
	mu             sync.Mutex
	stagingCleaned bool

	pendingTotal int64
	pendingUsers map[string]int64
	pendingCount int

	totalLoaded bool
	diskTotal   int64
	diskUsers   map[string]int64
	userLoaded  map[string]bool
}

type uploadReservation struct {
	st      *rootUploads
	account string
	bytes   int64
	active  bool
}

func getRootUploads(key string) *rootUploads {
	reservations.Lock()
	defer reservations.Unlock()
	if reservations.byRoot == nil {
		reservations.byRoot = make(map[string]*rootUploads)
	}
	st := reservations.byRoot[key]
	if st == nil {
		st = &rootUploads{
			pendingUsers: make(map[string]int64),
			diskUsers:    make(map[string]int64),
			userLoaded:   make(map[string]bool),
		}
		reservations.byRoot[key] = st
	}
	return st
}

func quotaError() error {
	return &httpError{Code: http.StatusInsufficientStorage, Body: strings.NewReader("upload storage quota exceeded")}
}

func (st *rootUploads) ensureGlobalUsageLocked(ctx context.Context, root *os.Root) error {
	if st.totalLoaded {
		return nil
	}
	var total int64
	users := make(map[string]int64)
	err := walkUploads(ctx, root, func(name string, info fs.FileInfo) error {
		sz := info.Size()
		total += sz
		users[path.Dir(name)] += sz
		return nil
	})
	if err != nil {
		return err
	}
	st.diskTotal = total
	st.diskUsers = users
	st.totalLoaded = true
	return nil
}

func (st *rootUploads) ensureUserUsageLocked(ctx context.Context, root *os.Root, account string) error {
	if st.totalLoaded || st.userLoaded[account] {
		return nil
	}
	var used int64
	err := walkUploadsIn(ctx, root, account, func(name string, info fs.FileInfo) error {
		if path.Dir(name) == account {
			used += info.Size()
		}
		return nil
	})
	if err != nil {
		return err
	}
	st.diskUsers[account] = used
	st.userLoaded[account] = true
	return nil
}

func (st *rootUploads) recordDeleteLocked(account string, bytes int64) {
	if st.totalLoaded {
		st.diskTotal = max(0, st.diskTotal-bytes)
	}
	if st.totalLoaded || st.userLoaded[account] {
		st.diskUsers[account] = max(0, st.diskUsers[account]-bytes)
	}
}

func (u *fileuploadFS) reserve(ctx context.Context, root *os.Root, account string, size int64) (*uploadReservation, error) {
	key, err := filepath.EvalSymlinks(u.dir)
	if err != nil {
		return nil, err
	}
	st := getRootUploads(key)
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.stagingCleaned && st.pendingCount == 0 {
		// Incomplete files left by a previous process were never published.
		if err := root.RemoveAll(stagingDir); err != nil {
			return nil, err
		}
		st.stagingCleaned = true
	}

	capacity := int64(maxSize)
	if u.limits.GlobalBytes > 0 {
		if err := st.ensureGlobalUsageLocked(ctx, root); err != nil {
			return nil, err
		}
		capacity = min(capacity, u.limits.GlobalBytes-st.diskTotal-st.pendingTotal)
		if u.limits.UserBytes > 0 {
			capacity = min(capacity, u.limits.UserBytes-st.diskUsers[account]-st.pendingUsers[account])
		}
	} else if u.limits.UserBytes > 0 {
		if err := st.ensureUserUsageLocked(ctx, root, account); err != nil {
			return nil, err
		}
		capacity = min(capacity, u.limits.UserBytes-st.diskUsers[account]-st.pendingUsers[account])
	}
	if capacity < 0 || size > capacity || (size < 0 && capacity == 0) {
		return nil, quotaError()
	}
	if size >= 0 {
		capacity = size
	}
	st.pendingTotal += capacity
	st.pendingUsers[account] += capacity
	st.pendingCount++
	return &uploadReservation{st: st, account: account, bytes: capacity, active: true}, nil
}

func (r *uploadReservation) commitLocked(written int64) {
	if !r.active {
		return
	}
	if r.st.totalLoaded {
		r.st.diskTotal += written
	}
	if r.st.totalLoaded || r.st.userLoaded[r.account] {
		r.st.diskUsers[r.account] += written
	}
	r.releaseLocked()
}

func (r *uploadReservation) releaseLocked() {
	if !r.active {
		return
	}
	r.st.pendingTotal -= r.bytes
	r.st.pendingUsers[r.account] -= r.bytes
	if r.st.pendingUsers[r.account] == 0 {
		delete(r.st.pendingUsers, r.account)
	}
	r.st.pendingCount--
	r.active = false
}

func (r *uploadReservation) release() {
	if r.st == nil {
		return
	}
	r.st.mu.Lock()
	defer r.st.mu.Unlock()
	r.releaseLocked()
}

func walkUploads(ctx context.Context, root *os.Root, visit func(string, fs.FileInfo) error) error {
	return walkUploadsIn(ctx, root, ".", visit)
}

func walkUploadsIn(ctx context.Context, root *os.Root, dir string, visit func(string, fs.FileInfo) error) error {
	if dir != "." {
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) || (err == nil && !info.IsDir()) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return fs.WalkDir(root.FS(), dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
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

package fileupload

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
)

// Manager is implemented by the local filesystem uploader.
type Manager interface {
	Usage(context.Context, *database.User) (adminapi.UploadUsage, error)
	Delete(context.Context, *database.User, string) error
	Prune(context.Context, time.Time) error
}

var uploadBasename = regexp.MustCompile(`^(?:[0-9a-f]{32}|[0-9a-f]{16}|[0-9a-f]{8})(?:[.-].*)?$`)
var uploadAccount = regexp.MustCompile(`^[0-9a-f]{64}$`)

func isManagedUpload(name string) bool {
	parts := strings.Split(name, "/")
	if !uploadBasename.MatchString(parts[len(parts)-1]) {
		return false
	}
	return len(parts) == 2 || (len(parts) == 3 && parts[0] == "accounts" && uploadAccount.MatchString(parts[1]))
}

func (u *fileuploadFS) expired(updated, now time.Time) bool {
	return u.limits.Expiry > 0 && !updated.Add(u.limits.Expiry).After(now)
}

func (u *fileuploadFS) Usage(ctx context.Context, user *database.User) (adminapi.UploadUsage, error) {
	usage := adminapi.UploadUsage{QuotaBytes: u.limits.GlobalBytes}
	account := ""
	walkDir := "."
	if user != nil {
		account = uploadAccountDir(user)
		walkDir = account
		usage.QuotaBytes = u.limits.UserBytes
	}
	root, err := os.OpenRoot(u.dir)
	if errors.Is(err, os.ErrNotExist) {
		return usage, nil
	}
	if err != nil {
		return usage, err
	}
	defer root.Close()
	err = walkUploadsIn(ctx, root, walkDir, func(name string, info fs.FileInfo) error {
		if user != nil && path.Dir(name) != account {
			return nil
		}
		usage.Bytes += info.Size()
		usage.Count++
		if user != nil && isManagedUpload(name) {
			id := path.Base(name)
			displayName := id
			if _, original, exists := strings.Cut(id, "-"); exists {
				displayName = original
			}
			link := url.URL{Path: "/uploads/" + name}
			usage.Files = append(usage.Files, adminapi.Upload{
				ID: id, Name: displayName, Path: link.EscapedPath(), Bytes: info.Size(), UpdatedAt: info.ModTime(),
			})
		}
		return nil
	})
	return usage, err
}

func (u *fileuploadFS) Delete(ctx context.Context, user *database.User, id string) error {
	if id != path.Base(id) || strings.ContainsAny(id, "\\\x00") || !uploadBasename.MatchString(id) {
		return adminapi.InvalidError("invalid upload ID")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := filepath.EvalSymlinks(u.dir)
	if errors.Is(err, os.ErrNotExist) {
		return adminapi.ErrNotFound
	}
	if err != nil {
		return err
	}
	st := getRootUploads(key)
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := os.OpenRoot(u.dir)
	if errors.Is(err, os.ErrNotExist) {
		return adminapi.ErrNotFound
	}
	if err != nil {
		return err
	}
	defer root.Close()
	account := uploadAccountDir(user)
	for _, directory := range []string{"accounts", account} {
		info, err := root.Lstat(directory)
		if errors.Is(err, os.ErrNotExist) || (err == nil && !info.IsDir()) {
			return adminapi.ErrNotFound
		}
		if err != nil {
			return err
		}
	}
	name := path.Join(account, id)
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return adminapi.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := root.Remove(name); err != nil {
		return err
	}
	st.recordDeleteLocked(account, info.Size())
	return nil
}

func (u *fileuploadFS) Prune(ctx context.Context, now time.Time) error {
	if u.limits.Expiry == 0 {
		return nil
	}
	key, err := filepath.EvalSymlinks(u.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	st := getRootUploads(key)
	st.mu.Lock()
	defer st.mu.Unlock()
	root, err := os.OpenRoot(u.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	var survivingTotal int64
	survivingUsers := make(map[string]int64)
	err = walkUploads(ctx, root, func(name string, info fs.FileInfo) error {
		if isManagedUpload(name) && u.expired(info.ModTime(), now) {
			return root.Remove(name)
		}
		sz := info.Size()
		survivingTotal += sz
		survivingUsers[path.Dir(name)] += sz
		return nil
	})
	if err != nil {
		return err
	}
	st.diskTotal = survivingTotal
	st.diskUsers = survivingUsers
	st.totalLoaded = true
	return nil
}

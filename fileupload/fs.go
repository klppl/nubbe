package fileupload

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klppl/nubbe/database"
)

type fileuploadFS struct {
	dir    string
	limits Limits
}

var _ Uploader = (*fileuploadFS)(nil)

func (u *fileuploadFS) load(ctx context.Context, filename string) (basename string, modTime time.Time, content io.ReadSeekCloser, err error) {
	if strings.EqualFold(strings.SplitN(filename, "/", 2)[0], stagingDir) {
		return "", time.Time{}, nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(u.dir)
	var f *os.File
	if err == nil {
		defer root.Close()
		f, err = root.Open(filepath.FromSlash(filename))
	}
	if err != nil {
		return "", time.Time{}, nil, &httpError{
			Code: http.StatusNotFound,
			Body: strings.NewReader("file not found"),
		}
	}

	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return "", time.Time{}, nil, err
	} else if !fi.Mode().IsRegular() {
		f.Close()
		return "", time.Time{}, nil, fmt.Errorf("upload is not a regular file")
	}

	if isManagedUpload(filename) && u.expired(fi.ModTime(), time.Now()) {
		f.Close()
		return "", time.Time{}, nil, os.ErrNotExist
	}
	basename = filepath.Base(filename)
	if i := strings.IndexByte(basename, '-'); i >= 0 {
		basename = basename[i+1:]
	}

	return basename, fi.ModTime(), f, nil
}

func uploadAccountDir(user *database.User) string {
	key := sha256.Sum256(fmt.Appendf(nil, "%d:%d", user.ID, user.CreatedAt.UnixNano()))
	return fmt.Sprintf("accounts/%x", key)
}

func (u *fileuploadFS) store(ctx context.Context, r io.Reader, user *database.User, mimeType, origBasename string, size int64) (string, error) {
	return u.storeFile(ctx, r, uploadAccountDir(user), mimeType, origBasename, size)
}

func (u *fileuploadFS) storeFile(ctx context.Context, r io.Reader, accountDir, mimeType, origBasename string, size int64) (string, error) {
	var suffix string
	if filepath.Ext(origBasename) == "" && mimeType != "" {
		if ext, ok := primaryExts[mimeType]; ok {
			suffix = "." + ext
		} else if exts, _ := mime.ExtensionsByType(mimeType); len(exts) == 1 {
			suffix = exts[0]
		}
	}

	if !filepath.IsLocal(accountDir) || accountDir == "." || strings.ContainsAny(accountDir, "\\\x00") {
		return "", &httpError{
			Code: http.StatusForbidden,
			Body: strings.NewReader("invalid upload account name"),
		}
	}
	if origBasename != "" && filepath.Base(origBasename) != origBasename {
		return "", &httpError{
			Code: http.StatusBadRequest,
			Body: strings.NewReader("invalid upload filename"),
		}
	}

	if err := os.MkdirAll(u.dir, 0700); err != nil {
		return "", fmt.Errorf("failed to create upload directory: %w", err)
	}
	root, err := os.OpenRoot(u.dir)
	if err != nil {
		return "", fmt.Errorf("failed to open upload directory: %w", err)
	}
	defer root.Close()
	if err := root.MkdirAll(accountDir, 0700); err != nil {
		return "", fmt.Errorf("failed to create user upload directory: %w", err)
	}
	for _, directory := range []string{filepath.Dir(accountDir), accountDir} {
		info, err := root.Lstat(directory)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("upload directory %q is not a directory", directory)
		}
	}

	reservation, err := u.reserve(ctx, root, accountDir, size)
	if err != nil {
		return "", err
	}
	defer reservation.release()
	if err := root.MkdirAll(stagingDir, 0700); err != nil {
		return "", err
	}
	token, err := generateToken(16)
	if err != nil {
		return "", err
	}
	temp := filepath.Join(stagingDir, token)
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer root.Remove(temp)
	defer f.Close()

	written, err := io.CopyN(f, r, reservation.bytes)
	if err != nil && (!errors.Is(err, io.EOF) || size >= 0) {
		return "", fmt.Errorf("write upload: %w", err)
	} else if err == nil {
		var extra [1]byte
		if _, err := io.ReadFull(r, extra[:]); err == nil {
			return "", quotaError()
		} else if !errors.Is(err, io.EOF) {
			return "", err
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	basename := token
	if origBasename != "" {
		basename += "-" + origBasename
	}
	filename := filepath.Join(accountDir, basename+suffix)
	reservation.st.mu.Lock()
	defer reservation.st.mu.Unlock()
	// Link publishes the completed file without replacing an existing upload.
	if err := root.Link(temp, filename); err != nil {
		return "", err
	}
	// Remove the staged name before committing the quota reservation.
	root.Remove(temp)
	reservation.commitLocked(written)
	link := url.URL{Path: filepath.ToSlash(filename)}
	return link.EscapedPath(), nil
}

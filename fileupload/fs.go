package fileupload

import (
	"context"
	"crypto/sha256"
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
	dir string
}

var _ Uploader = (*fileuploadFS)(nil)

func (fs *fileuploadFS) load(ctx context.Context, filename string) (basename string, modTime time.Time, content io.ReadSeekCloser, err error) {
	root, err := os.OpenRoot(fs.dir)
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
	} else if fi.IsDir() {
		f.Close()
		return "", time.Time{}, nil, fmt.Errorf("file is a directory")
	}

	basename = filepath.Base(filename)
	if i := strings.IndexByte(basename, '-'); i >= 0 {
		basename = basename[i+1:]
	}

	return basename, fi.ModTime(), f, nil
}

func (fs *fileuploadFS) store(ctx context.Context, r io.Reader, user *database.User, mimeType, origBasename string) (string, error) {
	key := sha256.Sum256(fmt.Appendf(nil, "%d:%d", user.ID, user.CreatedAt.UnixNano()))
	return fs.storeFile(r, fmt.Sprintf("accounts/%x", key), mimeType, origBasename)
}

func (fs *fileuploadFS) storeFile(r io.Reader, accountDir, mimeType, origBasename string) (out string, err error) {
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

	if err := os.MkdirAll(fs.dir, 0700); err != nil {
		return "", fmt.Errorf("failed to create upload directory: %w", err)
	}
	root, err := os.OpenRoot(fs.dir)
	if err != nil {
		return "", fmt.Errorf("failed to open upload directory: %w", err)
	}
	defer root.Close()
	if err := root.MkdirAll(accountDir, 0700); err != nil {
		return "", fmt.Errorf("failed to create user upload directory: %w", err)
	}

	var f *os.File
	var filename string
	for i := 0; i < 100; i++ {
		tokenLen := 8
		if origBasename != "" && i == 0 {
			tokenLen = 4
		}
		prefix, err := generateToken(tokenLen)
		if err != nil {
			return "", fmt.Errorf("failed to generate file base: %w", err)
		}

		basename := prefix
		if origBasename != "" {
			basename += "-" + origBasename
		}
		basename += suffix

		filename = accountDir + string(filepath.Separator) + basename
		f, err = root.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			break
		} else if !os.IsExist(err) {
			return "", fmt.Errorf("failed to open file: %w", err)
		}
	}
	if f == nil {
		return "", fmt.Errorf("failed to pick filename")
	}
	defer f.Close()

	if _, err := io.Copy(f, r); err != nil {
		root.Remove(filename)
		return "", fmt.Errorf("failed to write file: %w", err)
	}
	if err := f.Close(); err != nil {
		root.Remove(filename)
		return "", fmt.Errorf("failed to close file: %w", err)
	}

	link := url.URL{Path: filepath.ToSlash(filename)}
	return link.EscapedPath(), nil
}

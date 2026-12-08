package fileupload

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
)

func TestUploadQuotasIncludeInflightAndLegacyFiles(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "legacy", "abcd0123.txt")
	if err := os.Mkdir(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	u := &fileuploadFS{dir: dir, limits: Limits{UserBytes: 6, GlobalBytes: 10}}
	alice := &database.User{ID: 1}
	bob := &database.User{ID: 2}
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := u.store(t.Context(), notifyingReader{reader, started}, alice, "", "test.txt", 5)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not reserve storage")
	}
	checkQuota := func(err error) {
		t.Helper()
		var httpErr *httpError
		if !errors.As(err, &httpErr) || httpErr.Code != http.StatusInsufficientStorage {
			t.Fatalf("expected quota error, got %v", err)
		}
	}
	// A replacement uploader must share the in-flight reservation.
	reloaded := &fileuploadFS{dir: dir, limits: u.limits}
	_, err := reloaded.store(t.Context(), strings.NewReader("12"), alice, "", "", 2)
	checkQuota(err)
	_, err = reloaded.store(t.Context(), strings.NewReader("123"), bob, "", "", 3)
	checkQuota(err)
	if _, err := io.WriteString(writer, "12345"); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_, err = u.store(t.Context(), strings.NewReader("123"), bob, "", "", -1)
	checkQuota(err)
	if _, err := u.store(t.Context(), strings.NewReader("ok"), bob, "", "", -1); err != nil {
		t.Fatalf("rejected upload leaked a reservation: %v", err)
	}
	if usage, err := u.Usage(t.Context(), nil); usage.Bytes != 10 || usage.Count != 3 || err != nil {
		t.Fatalf("global usage = %+v, %v", usage, err)
	}
}

type notifyingReader struct {
	reader io.Reader
	ready  chan struct{}
}

func (r notifyingReader) Read(p []byte) (int, error) {
	select {
	case <-r.ready:
	default:
		close(r.ready)
	}
	return r.reader.Read(p)
}

func TestUploadOwnershipAndExpiry(t *testing.T) {
	u := &fileuploadFS{dir: t.TempDir(), limits: Limits{Expiry: time.Hour}}
	ctx := t.Context()
	alice := &database.User{ID: 1, CreatedAt: time.Unix(1, 0)}
	replacement := &database.User{ID: alice.ID, CreatedAt: time.Unix(2, 0)}
	link, err := u.store(ctx, strings.NewReader("data"), alice, "", "with spaces.txt", 4)
	if err != nil {
		t.Fatal(err)
	}
	name, err := url.PathUnescape(link)
	if err != nil {
		t.Fatal(err)
	}
	usage, err := u.Usage(ctx, alice)
	if err != nil || usage.Bytes != 4 || len(usage.Files) != 1 || usage.Files[0].Name != "with spaces.txt" {
		t.Fatalf("owner usage = %+v, %v", usage, err)
	}
	if usage, err := u.Usage(ctx, replacement); err != nil || len(usage.Files) != 0 {
		t.Fatalf("replacement usage = %+v, %v", usage, err)
	}
	if err := u.Delete(ctx, replacement, usage.Files[0].ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("replacement deleted old account upload: %v", err)
	}
	if err := u.Delete(ctx, alice, "../"+usage.Files[0].ID); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid upload ID accepted: %v", err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(u.dir, name), old, old); err != nil {
		t.Fatal(err)
	}
	if _, _, file, err := u.load(ctx, name); err == nil {
		file.Close()
		t.Fatal("expired file was served")
	}
	if err := u.Prune(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if usage, err := u.Usage(ctx, nil); err != nil || usage.Bytes != 0 {
		t.Fatalf("usage after expiry = %+v, %v", usage, err)
	}
}

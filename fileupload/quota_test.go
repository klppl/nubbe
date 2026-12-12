package fileupload

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestUploadIncrementalQuotaAndPerUserWalk(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	alice := &database.User{ID: 1, CreatedAt: time.Unix(10, 0)}
	bob := &database.User{ID: 2, CreatedAt: time.Unix(20, 0)}

	// UserBytes-only uploader should only inspect the target user's directory,
	// and Usage(ctx, alice) should only walk alice's directory.
	u := &fileuploadFS{dir: dir, limits: Limits{UserBytes: 6, Expiry: time.Hour}}
	bobDir := filepath.Join(dir, uploadAccountDir(bob))
	if err := os.MkdirAll(bobDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bobDir, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bobDir, 0700) })

	if _, err := u.store(ctx, strings.NewReader("abcd"), alice, "", "a.txt", 4); err != nil {
		t.Fatalf("alice store failed despite unreadable bob dir: %v", err)
	}
	if _, err := u.store(ctx, strings.NewReader("123"), alice, "", "b.txt", 3); err == nil {
		t.Fatalf("expected user quota error for alice")
	}
	usage, err := u.Usage(ctx, alice)
	if err != nil || usage.Bytes != 4 || usage.Count != 1 {
		t.Fatalf("alice usage = %+v, %v", usage, err)
	}

	// Deleting alice's upload must update the cached user usage so she can upload again.
	if err := u.Delete(ctx, alice, usage.Files[0].ID); err != nil {
		t.Fatalf("delete alice upload: %v", err)
	}
	link, err := u.store(ctx, strings.NewReader("123456"), alice, "", "c.txt", 6)
	if err != nil {
		t.Fatalf("alice store after delete failed: %v", err)
	}

	// Restore bobDir permissions so Prune can walk the whole root and reclaim alice's expired file.
	if err := os.Chmod(bobDir, 0700); err != nil {
		t.Fatal(err)
	}
	name, err := url.PathUnescape(link)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
		t.Fatal(err)
	}
	if err := u.Prune(ctx, time.Now()); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if _, err := u.store(ctx, strings.NewReader("123456"), alice, "", "d.txt", 6); err != nil {
		t.Fatalf("alice store after prune failed: %v", err)
	}
}

func TestUploadQuotaConcurrentRace(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	u := &fileuploadFS{dir: dir, limits: Limits{UserBytes: 20, GlobalBytes: 30}}
	users := []*database.User{
		{ID: 1, CreatedAt: time.Unix(1, 0)},
		{ID: 2, CreatedAt: time.Unix(2, 0)},
		{ID: 3, CreatedAt: time.Unix(3, 0)},
	}

	var wg sync.WaitGroup
	for _, usr := range users {
		for range 8 {
			wg.Add(1)
			go func(user *database.User) {
				defer wg.Done()
				_, _ = u.store(ctx, strings.NewReader("12345"), user, "", "f.txt", 5)
				_, _ = u.Usage(ctx, user)
			}(usr)
		}
	}
	wg.Wait()

	total, err := u.Usage(ctx, nil)
	if err != nil {
		t.Fatalf("Usage(nil): %v", err)
	}
	if total.Bytes > 30 {
		t.Fatalf("global quota exceeded under concurrency: %d > 30", total.Bytes)
	}
	for _, usr := range users {
		uu, err := u.Usage(ctx, usr)
		if err != nil {
			t.Fatalf("Usage(user %d): %v", usr.ID, err)
		}
		if uu.Bytes > 20 {
			t.Fatalf("user %d quota exceeded under concurrency: %d > 20", usr.ID, uu.Bytes)
		}
	}
}

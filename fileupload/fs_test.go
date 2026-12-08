package fileupload

import (
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFSUploadAccountComponent(t *testing.T) {
	fs := fileuploadFS{dir: t.TempDir()}
	for _, name := range []string{"", ".", "..", `nested\account`, "invalid\x00name"} {
		if _, err := fs.storeFile(t.Context(), strings.NewReader("upload"), name, "", "test.txt", -1); err == nil {
			t.Errorf("accepted invalid account name %q", name)
		}
	}
	link, err := fs.storeFile(t.Context(), strings.NewReader("upload"), "test.user", "", "test.txt", -1)
	if err != nil {
		t.Fatal(err)
	}
	filename, err := url.PathUnescape(link)
	if err != nil || !strings.HasPrefix(filename, "test.user/") {
		t.Fatalf("unexpected upload path: %q, %v", link, err)
	}
	name, _, r, err := fs.load(t.Context(), filename)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	body, err := io.ReadAll(r)
	if name != "test.txt" || string(body) != "upload" || err != nil {
		t.Fatalf("unexpected upload: %q, %q, %v", name, body, err)
	}
}

func TestFSUploadRootContainment(t *testing.T) {
	fs := fileuploadFS{dir: t.TempDir()}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "fixture.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(fs.dir, "account")); err != nil {
		t.Fatal(err)
	}
	if _, _, r, err := fs.load(t.Context(), "account/fixture.txt"); err == nil {
		r.Close()
		t.Error("read accepted an out-of-root symlink")
	}
	if _, err := fs.storeFile(t.Context(), strings.NewReader("upload"), "account", "", "test.txt", -1); err == nil {
		t.Error("write accepted an out-of-root symlink")
	}
}

package fileupload

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klppl/nubbe/auth"
	"github.com/klppl/nubbe/database"
)

type testBearer struct{}

func (testBearer) AuthOAuthBearer(_ context.Context, _ database.Database, username string) (string, error) {
	return username, nil
}

func TestUploadRequiresEnabledLocalAccount(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	alice := database.NewUser("alice")
	disabled := database.NewUser("disabled")
	disabled.Enabled = false
	for _, user := range []*database.User{alice, disabled} {
		if err := db.StoreUser(t.Context(), user); err != nil {
			t.Fatal(err)
		}
	}
	h := Handler{DB: db, Auth: &auth.Authenticator{OAuthBearer: testBearer{}}, Uploader: &fileuploadFS{dir: t.TempDir()}}
	for _, tc := range []struct {
		username string
		status   int
	}{{"missing", 403}, {"disabled", 403}, {"alice", 201}} {
		req := httptest.NewRequest(http.MethodPost, "/uploads", strings.NewReader("file"))
		req.Header.Set("Authorization", "Bearer "+tc.username)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != tc.status {
			t.Errorf("%s: got %d, want %d", tc.username, rr.Code, tc.status)
		}
		if rr.Code == 201 {
			location := rr.Header().Get("Location")
			if !strings.HasPrefix(location, "/uploads/accounts/") {
				t.Fatalf("unexpected upload location %q", location)
			}
			out := httptest.NewRecorder()
			h.ServeHTTP(out, httptest.NewRequest(http.MethodGet, location, nil))
			if out.Code != 200 || out.Body.String() != "file" {
				t.Fatalf("could not load upload: %d %q", out.Code, out.Body.String())
			}
		}
	}
}

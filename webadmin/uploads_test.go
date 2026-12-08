package webadmin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/auth"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/fileupload"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/webadmin"
)

func TestUploadManagementEndToEnd(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	srv := bouncer.NewServer(db)
	uploader, err := fileupload.NewWithLimits(fileupload.DriverFS, t.TempDir(), fileupload.Limits{
		UserBytes: 5, GlobalBytes: 8,
	})
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	cfg := *srv.Config()
	cfg.FileUploader = uploader
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	svc := srv.AdminService()
	for _, name := range []string{"alice", "bob"} {
		if _, err := svc.CreateUser(t.Context(), name, adminapi.UserParams{Password: strPtr("test-password")}); err != nil {
			t.Fatal(err)
		}
	}
	uploads := &fileupload.Handler{Uploader: uploader, Auth: auth.NewInternal(), DB: db}
	post := func(name, content string, expected int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/uploads", strings.NewReader(content))
		req.SetBasicAuth(name, "test-password")
		req.Header.Set("Content-Disposition", `attachment; filename="test file.txt"`)
		resp := httptest.NewRecorder()
		uploads.ServeHTTP(resp, req)
		if resp.Code != expected {
			t.Fatalf("upload status = %d, want %d: %s", resp.Code, expected, resp.Body)
		}
		return resp.Header().Get("Location")
	}
	path := post("alice", "data", http.StatusCreated)
	post("alice", "too much", http.StatusInsufficientStorage)
	post("bob", "12345", http.StatusInsufficientStorage)

	api := httpapi.NewHandler(svc, nil)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/server/uploads", nil))
	var usage adminapi.UploadUsage
	if err := json.Unmarshal(rec.Body.Bytes(), &usage); rec.Code != http.StatusOK || err != nil || usage.Bytes != 4 || usage.QuotaBytes != 8 {
		t.Fatalf("global usage = %+v, status %d, error %v", usage, rec.Code, err)
	}

	handler, err := webadmin.New(svc, webadmin.Options{})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{h: handler}
	cookie, csrf := env.login(t, "", "alice", "test-password")
	req := httptest.NewRequest(http.MethodGet, "/users/alice/uploads", nil)
	req.AddCookie(cookie)
	if res := env.do(req); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "test file.txt") {
		t.Fatalf("user upload listing = %d, %s", res.Code, res.Body)
	}
	userUsage, err := svc.Uploads(t.Context(), "alice")
	if err != nil || len(userUsage.Files) != 1 || userUsage.Files[0].Path != path {
		t.Fatalf("account usage = %+v, %v", userUsage, err)
	}
	form := url.Values{"csrf_token": {csrf}}
	req = httptest.NewRequest(http.MethodPost, "/users/alice/uploads/"+url.PathEscape(userUsage.Files[0].ID), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	if res := env.do(req); res.Code != http.StatusSeeOther {
		t.Fatalf("delete status = %d, %s", res.Code, res.Body)
	}
	rec = httptest.NewRecorder()
	uploads.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted upload still reachable: %d", rec.Code)
	}
	post("bob", "12345", http.StatusCreated)
}

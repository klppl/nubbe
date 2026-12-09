package webadmin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/webadmin"
)

func TestAuditLogEndToEnd(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	srv := bouncer.NewServer(db)
	if err := srv.Start(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	svc := srv.AdminService()
	ctx := t.Context()
	for _, name := range []string{"alice", "admin"} {
		if _, err := svc.CreateUser(ctx, name, adminapi.UserParams{Password: strPtr("test-password"), Admin: boolPtr(name == "admin")}); err != nil {
			t.Fatal(err)
		}
	}

	api := httpapi.NewHandler(svc, nil)
	secret := "never-write-this-password"
	req := httptest.NewRequest(http.MethodPatch, "/v1/users/alice", strings.NewReader(`{"password":"`+secret+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(adminapi.WithAuditActor(req.Context(), adminapi.AuditActor{Surface: "unix", Name: "uid:501"}))
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("credential change = %d: %s", rec.Code, rec.Body.String())
	}

	handler, err := webadmin.New(svc, webadmin.Options{})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{h: handler}
	aliceCookie, csrf := env.login(t, "", "alice", secret)
	req = httptest.NewRequest(http.MethodPost, "/users", strings.NewReader(url.Values{"csrf_token": {csrf}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(aliceCookie)
	if rec := env.do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized action = %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/server/audit", nil)
	req.AddCookie(aliceCookie)
	if rec := env.do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized audit access = %d: %s", rec.Code, rec.Body.String())
	}
	adminCookie, _ := env.login(t, "", "admin", "test-password")
	req = httptest.NewRequest(http.MethodGet, "/server/audit", nil)
	req.AddCookie(adminCookie)
	if rec := env.do(req); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "credentials.password.set") || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("audit page = %d: %s", rec.Code, rec.Body.String())
	}

	expired := adminapi.AuditEntry{Time: time.Now().Add(-91 * 24 * time.Hour), Action: "expired"}
	if err := db.AppendAudit(ctx, expired); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/server/audit?limit=10", nil))
	var entries []adminapi.AuditEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); rec.Code != http.StatusOK || err != nil || len(entries) != 4 {
		t.Fatalf("audit entries = %+v, status %d, error %v", entries, rec.Code, err)
	}
	if entries[0].Actor != "alice" || entries[0].Surface != "web" || entries[0].Outcome != "denied" {
		t.Fatalf("unexpected denial entry: %+v", entries[0])
	}
	if entries[1].Actor != "uid:501" || entries[1].Action != "credentials.password.set" || entries[1].Target != "alice" {
		t.Fatalf("unexpected credential entry: %+v", entries[1])
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("audit response includes the password")
	}
}

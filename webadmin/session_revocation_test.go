package webadmin_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/webadmin"
)

func TestWebSessionRevocation(t *testing.T) {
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
	h, err := webadmin.New(svc, webadmin.Options{})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{h: h}
	ctx := t.Context()
	params := adminapi.UserParams{Password: strPtr("test-password")}
	create := func(t *testing.T, name string) {
		t.Helper()
		if _, err := svc.CreateUser(ctx, name, params); err != nil {
			t.Fatal(err)
		}
	}
	create(t, "alice")

	for _, action := range []string{"password-change", "disable-reenable", "delete-recreate", "database-reset"} {
		t.Run(action, func(t *testing.T) {
			create(t, action)
			cookie, _ := env.login(t, "", action, *params.Password)
			// A second user keeps a valid session across changes to this account.
			unrelated, _ := env.login(t, "", "alice", *params.Password)
			switch action {
			case "password-change":
				err = svc.UpdateUser(ctx, action, adminapi.UserParams{Password: strPtr("new-password")})
			case "disable-reenable":
				if err = svc.UpdateUser(ctx, action, adminapi.UserParams{Enabled: boolPtr(false)}); err == nil {
					err = svc.UpdateUser(ctx, action, adminapi.UserParams{Enabled: boolPtr(true)})
				}
			case "delete-recreate":
				if err = svc.DeleteUser(ctx, action); err == nil {
					create(t, action)
				}
			case "database-reset":
				record, getErr := db.GetUser(ctx, action)
				if getErr != nil {
					t.Fatal(getErr)
				}
				if err = record.SetPassword("new-password"); err == nil {
					err = db.UpdateUser(ctx, record.ID, database.UserUpdate{Password: &record.Password})
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(cookie)
			rec := env.do(req)
			if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
				t.Fatalf("old session returned %d and Location %q, want login redirect", rec.Code, rec.Header().Get("Location"))
			}
			req = httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(unrelated)
			if rec := env.do(req); rec.Code != http.StatusOK {
				t.Fatalf("other session returned %d, want 200", rec.Code)
			}
		})
	}
}

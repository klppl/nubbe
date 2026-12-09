package webadmin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/webadmin"
	"github.com/klppl/nubbe/xirc"
)

func TestHistoryUsageEndToEnd(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	srv := bouncer.NewServer(db)
	cfg := *srv.Config()
	cfg.MsgStore.Driver = msgstore.DriverDB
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
		enabled := false
		network, err := svc.CreateNetwork(t.Context(), name, adminapi.NetworkParams{
			Addr: strPtr("ircs://example.org"), Name: strPtr("testnet"), Enabled: &enabled,
		})
		if err != nil {
			t.Fatal(err)
		}
		old := time.Now().UTC().Add(-48 * time.Hour).Format(xirc.ServerTimeLayout)
		for _, tag := range []string{old, time.Now().UTC().Format(xirc.ServerTimeLayout)} {
			if _, err := db.StoreMessages(t.Context(), network.ID, "#test", []*irc.Message{{
				Tags: irc.Tags{"time": tag}, Prefix: &irc.Prefix{Name: "bob"}, Command: "PRIVMSG", Params: []string{"#test", "héllo"},
			}}); err != nil {
				t.Fatal(err)
			}
		}
	}

	api := httpapi.NewHandler(svc, nil)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/users/alice/history-usage?expiry=1d", nil))
	var usage adminapi.HistoryUsage
	if err := json.Unmarshal(rec.Body.Bytes(), &usage); rec.Code != http.StatusOK || err != nil ||
		usage.Totals.Messages != 2 || usage.Totals.ExpiredMessages != 1 ||
		usage.Totals.Bytes != usage.Totals.ExpiredBytes*2 || usage.Totals.ExpiredBytes == 0 ||
		len(usage.Networks) != 1 || usage.Networks[0].Username != "alice" {
		t.Fatalf("usage = %+v, status %d, error %v", usage, rec.Code, err)
	}

	handler, err := webadmin.New(svc, webadmin.Options{})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{h: handler}
	cookie, _ := env.login(t, "", "alice", "test-password")
	for path, want := range map[string]int{
		"/users/alice/history-usage?expiry=1d": http.StatusOK,
		"/users/bob/history-usage?expiry=1d":   http.StatusForbidden,
		"/server/history-usage?expiry=1d":      http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s returned %d, want %d", path, rec.Code, want)
		}
		if want == http.StatusOK && !strings.Contains(rec.Body.String(), "would delete 1 messages") {
			t.Fatalf("missing preview: %s", rec.Body.String())
		}
	}
}

package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func newPluginUIService(t *testing.T) (*memory.Service, int64) {
	t.Helper()
	svc, netID := newUserPluginsService(t)
	svc.SetPluginUI(memory.PluginUIDecl{
		Plugin: "auth",
		Scope:  "network",
		Panels: []adminapi.PluginPanel{{
			Key: "bans", Title: "Bans", Columns: []string{"ip"}, Empty: "none",
			Rows: []adminapi.PluginPanelRow{{Cells: []string{"192.0.2.1"}, Actions: []adminapi.PluginRowAction{{Action: "unban", Label: "Unban", Values: map[string]string{"ip": "192.0.2.1"}}}}},
		}},
		Actions: []adminapi.PluginAction{{
			Key: "unban", Label: "Unban", Confirm: "Really?", Danger: true,
			Fields: []adminapi.PluginSetting{{Key: "ip"}, {Key: "pw", Type: "secret"}, {Key: "mode", Type: "select", Options: []string{"a", "b"}}},
		}},
	})
	svc.SetPluginUI(memory.PluginUIDecl{
		Plugin:  "auth",
		Scope:   "server",
		Actions: []adminapi.PluginAction{{Key: "flush", Label: "Flush"}},
	})
	return svc, netID
}

func TestPluginUIRoundTrip(t *testing.T) {
	svc, netID := newPluginUIService(t)
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	ui, err := client.GetPluginUI(ctx, "alice", netID, "auth")
	if err != nil {
		t.Fatal(err)
	}
	if len(ui.Panels) != 1 || ui.Panels[0].Title != "Bans" || ui.Panels[0].Empty != "none" ||
		ui.Panels[0].Rows[0].Cells[0] != "192.0.2.1" || ui.Panels[0].Rows[0].Actions[0].Values["ip"] != "192.0.2.1" {
		t.Fatalf("panels = %+v", ui.Panels)
	}
	if a := ui.Actions; len(a) != 1 || a[0].Confirm != "Really?" || !a[0].Danger || a[0].Scope != "network" ||
		len(a[0].Fields) != 3 || a[0].Fields[2].Options[1] != "b" || a[0].Fields[1].Type != "secret" {
		t.Fatalf("actions = %+v", ui.Actions)
	}
	if ui, err := client.GetPluginUI(ctx, "alice", 0, "auth"); err != nil || len(ui.Panels)+len(ui.Actions) != 0 {
		t.Fatalf("user scope = %+v, %v", ui, err)
	}

	msg, err := client.RunPluginAction(ctx, "alice", netID, "auth", "unban", map[string]string{"ip": "192.0.2.1"})
	if err != nil || msg != "Unban: done." {
		t.Fatalf("RunPluginAction = %q, %v", msg, err)
	}
	ui, err = client.GetPluginUI(ctx, "", 0, "auth")
	if err != nil || len(ui.Actions) != 1 || ui.Actions[0].Scope != "server" {
		t.Fatalf("server ui = %+v, %v", ui, err)
	}
	if msg, err := client.RunPluginAction(ctx, "", 0, "auth", "flush", nil); err != nil || msg != "Flush: done." {
		t.Fatalf("server action = %q, %v", msg, err)
	}
	runs := svc.PluginActionRuns()
	if len(runs) != 2 || runs[0].NetworkID != netID || runs[1].Username != "" {
		t.Fatalf("runs = %+v", runs)
	}

	if _, err := client.RunPluginAction(ctx, "alice", netID, "auth", "nope", nil); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("unknown action: %v", err)
	}
	if _, err := client.RunPluginAction(ctx, "alice", netID, "auth", "unban", map[string]string{"mode": "c"}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("invalid value: %v", err)
	}
	if _, err := client.GetPluginUI(ctx, "", 0, "nope"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("unknown plugin: %v", err)
	}
}

func TestPluginUIHTTPValidation(t *testing.T) {
	svc, _ := newPluginUIService(t)
	h := httpapi.NewHandler(svc, nil)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
		contains           string
	}{
		{http.MethodGet, "/v1/plugins/auth/ui", "", http.StatusOK, `"actions":[{"key":"flush"`},
		{http.MethodGet, "/v1/plugins/auth/ui?network=1", "", http.StatusBadRequest, ""},
		{http.MethodPost, "/v1/plugins/auth/ui", "{}", http.StatusMethodNotAllowed, ""},
		{http.MethodGet, "/v1/plugins/nope/ui", "", http.StatusNotFound, ""},
		{http.MethodPost, "/v1/plugins/auth/actions/flush", "{}", http.StatusOK, `{"message":"Flush: done."}`},
		{http.MethodPost, "/v1/plugins/auth/actions/flush", "", http.StatusUnsupportedMediaType, ""},
		{http.MethodPost, "/v1/plugins/auth/actions/flush", `{"x":1}`, http.StatusBadRequest, ""},
		{http.MethodGet, "/v1/plugins/auth/actions/flush", "", http.StatusMethodNotAllowed, ""},
		{http.MethodGet, "/v1/users/alice/plugins/auth/ui?network=1", "", http.StatusOK, `"panels":[{"key":"bans"`},
		{http.MethodGet, "/v1/users/alice/plugins/auth/ui", "", http.StatusOK, `{"panels":[],"actions":[]}`},
		{http.MethodGet, "/v1/users/alice/plugins/auth/ui?network=x", "", http.StatusBadRequest, ""},
		{http.MethodGet, "/v1/users/bob/plugins/auth/ui", "", http.StatusNotFound, ""},
		{http.MethodPost, "/v1/users/alice/plugins/auth/actions/unban?network=1", `{"ip":"192.0.2.9"}`, http.StatusOK, `"message"`},
		{http.MethodPost, "/v1/users/alice/plugins/auth/actions/unban?network=1", `{"bogus":"1"}`, http.StatusBadRequest, ""},
		{http.MethodPost, "/v1/users/alice/plugins/auth/actions/unban", `{}`, http.StatusNotFound, ""},
	} {
		rr := do(tc.method, tc.path, tc.body)
		if rr.Code != tc.want || !strings.Contains(rr.Body.String(), tc.contains) {
			t.Errorf("%s %s %s: got %d %s, want %d containing %q", tc.method, tc.path, tc.body, rr.Code, rr.Body.String(), tc.want, tc.contains)
		}
	}
}

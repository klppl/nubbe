package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func newUserPluginsService(t *testing.T) (*memory.Service, int64) {
	t.Helper()
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost, UserPlugins: []memory.PluginDecl{{
		Name:        "auth",
		Description: "authenticates",
		Settings: []adminapi.PluginSetting{
			{Key: "password", Type: "secret", Scope: "network"},
			{Key: "masks", Type: "list", Scope: "network"},
			{Key: "count", Type: "number", Default: "3"},
		},
	}}})
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("test-login-password")}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org"), Enabled: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	return svc, n.ID
}

func TestUserPluginsRoundTrip(t *testing.T) {
	svc, netID := newUserPluginsService(t)
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	plugins, err := client.ListUserPlugins(ctx, "alice", 0)
	if err != nil || len(plugins) != 1 || !plugins[0].Enabled || plugins[0].Description != "authenticates" || len(plugins[0].Settings) != 1 {
		t.Fatalf("ListUserPlugins = %+v, %v", plugins, err)
	}
	if st := plugins[0].Settings[0]; st.Key != "count" || st.Default != "3" || st.Type != "number" || st.Scope != "user" || st.IsSet {
		t.Fatalf("count = %+v", st)
	}

	if err := client.SetUserPluginEnabled(ctx, "alice", netID, "auth", boolPtr(false)); err != nil {
		t.Fatal(err)
	}
	plugins, err = client.ListUserPlugins(ctx, "alice", netID)
	if err != nil || plugins[0].Enabled || plugins[0].EnabledOverride == nil || *plugins[0].EnabledOverride {
		t.Fatalf("network plugins = %+v, %v", plugins, err)
	}
	if err := client.SetUserPluginEnabled(ctx, "alice", netID, "auth", nil); err != nil {
		t.Fatal(err)
	}
	if plugins, _ = client.ListUserPlugins(ctx, "alice", netID); plugins[0].EnabledOverride != nil {
		t.Fatalf("override after inherit = %+v", plugins[0])
	}

	err = client.SetUserPluginSettings(ctx, "alice", netID, "auth", map[string]string{"password": "test-secret-value", "masks": "a\nb"})
	if err != nil {
		t.Fatal(err)
	}
	plugins, _ = client.ListUserPlugins(ctx, "alice", netID)
	for _, st := range plugins[0].Settings {
		switch st.Key {
		case "password":
			if !st.IsSet || st.Value != "" {
				t.Errorf("password = %+v", st)
			}
		case "masks":
			if st.Value != "a\nb" {
				t.Errorf("masks = %+v", st)
			}
		}
	}

	// The raw JSON never contains the secret.
	rr := httptest.NewRecorder()
	httpapi.NewHandler(svc, nil).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/users/alice/plugins?network=1", nil))
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "test-secret-value") || !strings.Contains(rr.Body.String(), `"is_set":true`) {
		t.Fatalf("list response: %d %s", rr.Code, rr.Body.String())
	}

	if err := client.SetUserPluginSettings(ctx, "alice", 0, "auth", map[string]string{"count": "many"}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid value: %v", err)
	}
	if err := client.SetUserPluginEnabled(ctx, "alice", 0, "nope", boolPtr(true)); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("unknown plugin: %v", err)
	}
	if _, err := client.ListUserPlugins(ctx, "bob", 0); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestUserPluginsHTTPValidation(t *testing.T) {
	svc, _ := newUserPluginsService(t)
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
	}{
		{http.MethodGet, "/v1/users/alice/plugins?network=x", "", http.StatusBadRequest},
		{http.MethodGet, "/v1/users/alice/plugins?network=-1", "", http.StatusBadRequest},
		{http.MethodGet, "/v1/users/alice/plugins?network=99", "", http.StatusNotFound},
		{http.MethodPost, "/v1/users/alice/plugins", "{}", http.StatusMethodNotAllowed},
		{http.MethodPut, "/v1/users/alice/plugins/auth/enabled", "{}", http.StatusBadRequest},
		{http.MethodPut, "/v1/users/alice/plugins/auth/enabled", `{"enabled":"yes"}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/users/alice/plugins/auth/enabled", `{"enabled":true,"x":1}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/users/alice/plugins/auth/enabled", `{"enabled":null}`, http.StatusNoContent},
		{http.MethodPut, "/v1/users/alice/plugins/auth/enabled", `{"enabled":true}`, http.StatusNoContent},
		{http.MethodGet, "/v1/users/alice/plugins/auth/enabled", "", http.StatusMethodNotAllowed},
		{http.MethodPatch, "/v1/users/alice/plugins/auth/settings", `{}`, http.StatusBadRequest},
		{http.MethodPatch, "/v1/users/alice/plugins/auth/settings", `{"count":5}`, http.StatusBadRequest},
		{http.MethodPatch, "/v1/users/alice/plugins/auth/settings", `{"count":"5"}`, http.StatusNoContent},
		{http.MethodPatch, "/v1/users/alice/plugins/auth/settings?network=1", `{"count":"5"}`, http.StatusBadRequest},
		{http.MethodPut, "/v1/users/alice/plugins/auth/settings", `{"count":"5"}`, http.StatusMethodNotAllowed},
	} {
		if rr := do(tc.method, tc.path, tc.body); rr.Code != tc.want {
			t.Errorf("%s %s %s: got %d, want %d (%s)", tc.method, tc.path, tc.body, rr.Code, tc.want, rr.Body.String())
		}
	}
}

package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func newChannelTestService(t *testing.T) (*memory.Service, int64) {
	t.Helper()
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("pw")}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org")})
	if err != nil {
		t.Fatal(err)
	}
	return svc, n.ID
}

func TestChannelsRoundTrip(t *testing.T) {
	svc, netID := newChannelTestService(t)
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	hour := time.Hour
	if err := client.CreateChannel(ctx, "alice", netID, "#Nubbe", adminapi.ChannelParams{
		Key:           strPtr("sekrit"),
		RelayDetached: strPtr("message"),
		DetachAfter:   &hour,
	}); err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	if err := client.CreateChannel(ctx, "alice", netID, "#nubbe", adminapi.ChannelParams{}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("duplicate CreateChannel: want ErrInvalid, got %v", err)
	}
	_ = svc.SetChannelState("alice", netID, "#nubbe", true, "hello", 7)

	l, err := client.ListChannels(ctx, "alice", netID)
	if err != nil || len(l) != 1 {
		t.Fatalf("ListChannels: %+v, %v", l, err)
	}
	ch := l[0]
	if ch.Name != "#Nubbe" || ch.RelayDetached != "message" || ch.DetachAfter != time.Hour || !ch.Joined || ch.Topic != "hello" || ch.Members != 7 {
		t.Errorf("ListChannels[0] = %+v", ch)
	}
	if ch.Key != httpapi.RedactedKey {
		t.Errorf("key = %q, want redacted placeholder", ch.Key)
	}

	// '#' must be escaped in the path.
	got, err := client.GetChannel(ctx, "alice", netID, "#NUBBE")
	if err != nil || got.Name != "#Nubbe" {
		t.Fatalf("GetChannel: %+v, %v", got, err)
	}

	if err := client.UpdateChannel(ctx, "alice", netID, "#nubbe", adminapi.ChannelParams{Detached: boolPtr(true), Key: strPtr("")}); err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}
	got, err = client.GetChannel(ctx, "alice", netID, "#nubbe")
	if err != nil || !got.Detached || got.Key != "" || got.DetachAfter != time.Hour {
		t.Errorf("after update: %+v, %v", got, err)
	}

	if err := client.DeleteChannel(ctx, "alice", netID, "#nubbe"); err != nil {
		t.Fatalf("DeleteChannel: %v", err)
	}
	if _, err := client.GetChannel(ctx, "alice", netID, "#nubbe"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("after delete: want ErrNotFound, got %v", err)
	}
	if _, err := client.ListChannels(ctx, "alice", netID+1); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("unknown network: want ErrNotFound, got %v", err)
	}
}

func TestChannelsHandler(t *testing.T) {
	svc, netID := newChannelTestService(t)
	h := httpapi.NewHandler(svc, nil)
	base := "/v1/users/alice/networks/" + strconv.FormatInt(netID, 10) + "/channels"

	do := func(method, path, body string) *httptest.ResponseRecorder {
		var req *http.Request
		if body != "" {
			req = httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		} else {
			req = httptest.NewRequest(method, path, nil)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodPost, base, `{"name":"#go","key":"k","detach_after":"30m","reattach_on":"highlight"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"k"`) {
		t.Errorf("response leaks the channel key: %s", rec.Body.String())
	}
	var created httpapi.ChannelStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Name != "#go" || !created.HasKey || created.DetachAfter != "30m0s" || created.ReattachOn != "highlight" {
		t.Errorf("created = %+v", created)
	}

	rec = do(http.MethodGet, base+"/%23go", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"#go"`) {
		t.Errorf("GET %%23go = %d: %s", rec.Code, rec.Body.String())
	}

	for _, tc := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{http.MethodPost, base, `{"name":"#x","detach_after":"soon"}`, http.StatusBadRequest, httpapi.CodeInvalid},
		{http.MethodPost, base, `{"name":"#x","relay_detached":"bogus"}`, http.StatusBadRequest, httpapi.CodeInvalid},
		{http.MethodPost, base, `{"name":"#x","bogus":true}`, http.StatusBadRequest, httpapi.CodeInvalid},
		{http.MethodPost, base, `{"name":"nochan"}`, http.StatusBadRequest, httpapi.CodeInvalid},
		{http.MethodPatch, base + "/%23missing", `{"detached":true}`, http.StatusNotFound, httpapi.CodeNotFound},
		{http.MethodDelete, base + "/%23missing", "", http.StatusNotFound, httpapi.CodeNotFound},
		{http.MethodGet, "/v1/users/alice/networks/abc/channels", "", http.StatusBadRequest, httpapi.CodeInvalid},
		{http.MethodGet, "/v1/users/bob/networks/1/channels", "", http.StatusNotFound, httpapi.CodeNotFound},
		{http.MethodPut, base, "", http.StatusMethodNotAllowed, httpapi.CodeInvalid},
		{http.MethodPost, base + "/%23go", "", http.StatusMethodNotAllowed, httpapi.CodeInvalid},
	} {
		rec := do(tc.method, tc.path, tc.body)
		var er httpapi.ErrorResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &er)
		if rec.Code != tc.status || er.Code != tc.code {
			t.Errorf("%s %s %s: got %d %q, want %d %q (body: %s)", tc.method, tc.path, tc.body, rec.Code, er.Code, tc.status, tc.code, rec.Body.String())
		}
	}

	if rec := do(http.MethodPatch, base+"/%23GO", `{"detached":true}`); rec.Code != http.StatusNoContent {
		t.Errorf("PATCH status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodDelete, base+"/%23go", ""); rec.Code != http.StatusNoContent {
		t.Errorf("DELETE status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodGet, base, "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("GET list after delete = %d: %s", rec.Code, rec.Body.String())
	}
}

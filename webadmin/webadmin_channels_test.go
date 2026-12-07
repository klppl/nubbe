package webadmin_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/webadmin"
)

func (e *testEnv) postForm(sess *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(sess)
	return e.do(req)
}

func (e *testEnv) get(sess *http.Cookie, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(sess)
	return e.do(req)
}

func aliceNetworkID(t *testing.T, env *testEnv) int64 {
	t.Helper()
	nets, err := env.svc.ListNetworks(context.Background(), "alice")
	if err != nil || len(nets) == 0 {
		t.Fatalf("ListNetworks(alice): %v, %v", nets, err)
	}
	return nets[0].ID
}

func TestChannelsCRUD(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	ctx := context.Background()
	netID := aliceNetworkID(t, env)
	sess, csrf := env.login(t, "/", "alice", "alicepass")
	base := fmt.Sprintf("/users/alice/networks/%d/channels", netID)

	// Linked from the networks list and the network edit page.
	if rec := env.get(sess, "/users/alice/networks"); !strings.Contains(rec.Body.String(), `href="`+base+`"`) {
		t.Errorf("networks list does not link to channels")
	}
	if rec := env.get(sess, fmt.Sprintf("/users/alice/networks/%d/edit", netID)); !strings.Contains(rec.Body.String(), `href="`+base+`"`) {
		t.Errorf("network edit page does not link to channels")
	}

	rec := env.postForm(sess, base, url.Values{"csrf_token": {csrf}, "name": {"#go"}, "key": {"hunter2"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create channel = %d: %s", rec.Code, rec.Body.String())
	}
	ch, err := env.svc.GetChannel(ctx, "alice", netID, "#go")
	if err != nil || ch.Key != "hunter2" || ch.Detached {
		t.Fatalf("created channel: %+v, %v", ch, err)
	}
	// The seeded network is connected: memory simulates the JOIN.
	_ = env.svc.SetChannelState("alice", netID, "#go", true, "Go <b>topic</b>", 12)

	rec = env.postForm(sess, base, url.Values{"csrf_token": {csrf}, "name": {"nochan"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not a channel name") || !strings.Contains(rec.Body.String(), `value="nochan"`) {
		t.Errorf("invalid create = %d: %s", rec.Code, rec.Body.String())
	}

	rec = env.get(sess, base)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET channels = %d", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())
	for _, want := range []string{"#go", "badge-connected", "Go &lt;b&gt;topic&lt;/b&gt;", "12", `hx-get="/fragments` + base + `"`, `hx-trigger="every 10s"`, base + "/%23go/edit"} {
		if !strings.Contains(body, want) {
			t.Errorf("channels page missing %q", want)
		}
	}
	if strings.Contains(body, "hunter2") {
		t.Errorf("channels page leaks the channel key")
	}

	rec = env.get(sess, "/fragments"+base)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "#go") || strings.Contains(rec.Body.String(), "<html") {
		t.Errorf("fragment = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `name="csrf_token" value="`+csrf+`"`) {
		t.Errorf("fragment forms lack the CSRF token")
	}

	rec = env.get(sess, base+"/%23go/edit")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "hunter2") || !strings.Contains(rec.Body.String(), "A channel key is saved") {
		t.Errorf("edit page = %d: %s", rec.Code, rec.Body.String())
	}

	rec = env.postForm(sess, base+"/%23go/edit", url.Values{
		"csrf_token":     {csrf},
		"detached":       {"on"},
		"relay_detached": {"message"},
		"reattach_on":    {"highlight"},
		"detach_on":      {"none"},
		"detach_after":   {"90m"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("edit = %d: %s", rec.Code, rec.Body.String())
	}
	ch, _ = env.svc.GetChannel(ctx, "alice", netID, "#go")
	if !ch.Detached || ch.RelayDetached != "message" || ch.ReattachOn != "highlight" || ch.DetachOn != "none" || ch.DetachAfter != 90*time.Minute || ch.Key != "hunter2" {
		t.Errorf("after edit: %+v", ch)
	}

	for _, bad := range []url.Values{
		{"detach_after": {"soon"}, "relay_detached": {"default"}, "reattach_on": {"default"}, "detach_on": {"default"}},
		{"detach_after": {"0"}, "relay_detached": {"always"}, "reattach_on": {"default"}, "detach_on": {"default"}},
	} {
		bad.Set("csrf_token", csrf)
		if rec := env.postForm(sess, base+"/%23go/edit", bad); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "alert-error") {
			t.Errorf("invalid edit %v = %d", bad, rec.Code)
		}
	}

	if rec := env.postForm(sess, base+"/%23go/edit", url.Values{"csrf_token": {csrf}, "clear_key": {"on"}, "relay_detached": {"default"}, "reattach_on": {"default"}, "detach_on": {"default"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("clear key = %d", rec.Code)
	}
	if ch, _ = env.svc.GetChannel(ctx, "alice", netID, "#go"); ch.Key != "" || ch.Detached {
		t.Errorf("after clearing key: %+v", ch)
	}

	if rec := env.postForm(sess, base+"/%23go/detach", url.Values{"csrf_token": {csrf}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("detach = %d", rec.Code)
	}
	if ch, _ = env.svc.GetChannel(ctx, "alice", netID, "#go"); !ch.Detached {
		t.Errorf("not detached: %+v", ch)
	}
	if rec := env.postForm(sess, base+"/%23go/attach", url.Values{"csrf_token": {csrf}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("attach = %d", rec.Code)
	}
	if ch, _ = env.svc.GetChannel(ctx, "alice", netID, "#go"); ch.Detached {
		t.Errorf("not attached: %+v", ch)
	}

	if rec := env.postForm(sess, base+"/%23missing/delete", url.Values{"csrf_token": {csrf}}); rec.Code != http.StatusNotFound {
		t.Errorf("delete missing = %d", rec.Code)
	}
	if rec := env.postForm(sess, base+"/%23go/delete", url.Values{"csrf_token": {csrf}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete = %d", rec.Code)
	}
	if l, _ := env.svc.ListChannels(ctx, "alice", netID); len(l) != 0 {
		t.Errorf("after delete: %+v", l)
	}

	if rec := env.get(sess, "/users/alice/networks/999/channels"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown network = %d", rec.Code)
	}
}

func TestChannelsCSRF(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	netID := aliceNetworkID(t, env)
	sess, _ := env.login(t, "/", "alice", "alicepass")
	base := fmt.Sprintf("/users/alice/networks/%d/channels", netID)
	if err := env.svc.CreateChannel(context.Background(), "alice", netID, "#go", adminapi.ChannelParams{}); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{base, base + "/%23go/edit", base + "/%23go/delete", base + "/%23go/detach"} {
		for _, tok := range []string{"", "wrong"} {
			rec := env.postForm(sess, p, url.Values{"csrf_token": {tok}, "name": {"#new"}, "detached": {"on"}})
			if rec.Code != http.StatusForbidden {
				t.Errorf("POST %s with CSRF %q = %d, want 403", p, tok, rec.Code)
			}
		}
	}
	l, _ := env.svc.ListChannels(context.Background(), "alice", netID)
	if len(l) != 1 || l[0].Detached {
		t.Errorf("channels changed by rejected requests: %+v", l)
	}
}

func TestChannelsAuthorization(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	ctx := context.Background()
	adminNet, err := env.svc.CreateNetwork(ctx, "admin", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org")})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.svc.CreateChannel(ctx, "admin", adminNet.ID, "#secret", adminapi.ChannelParams{}); err != nil {
		t.Fatal(err)
	}
	aliceNet := aliceNetworkID(t, env)

	sess, csrf := env.login(t, "/", "alice", "alicepass")
	base := fmt.Sprintf("/users/admin/networks/%d/channels", adminNet.ID)
	for _, p := range []string{base, "/fragments" + base, base + "/%23secret/edit"} {
		if rec := env.get(sess, p); rec.Code != http.StatusForbidden {
			t.Errorf("non-admin GET %s = %d, want 403", p, rec.Code)
		}
	}
	for _, p := range []string{base, base + "/%23secret/edit", base + "/%23secret/delete", base + "/%23secret/detach", base + "/%23secret/attach"} {
		rec := env.postForm(sess, p, url.Values{"csrf_token": {csrf}, "name": {"#x"}, "detached": {"on"}})
		if rec.Code != http.StatusForbidden {
			t.Errorf("non-admin POST %s = %d, want 403", p, rec.Code)
		}
	}
	// Alice's own network ID under another user's path doesn't help either.
	if rec := env.get(sess, fmt.Sprintf("/users/admin/networks/%d/channels", aliceNet)); rec.Code != http.StatusForbidden {
		t.Errorf("non-admin GET admin path with own network = %d, want 403", rec.Code)
	}
	if l, _ := env.svc.ListChannels(ctx, "admin", adminNet.ID); len(l) != 1 || l[0].Detached {
		t.Errorf("admin channels changed: %+v", l)
	}

	// Admins manage everyone's channels.
	adminSess, adminCSRF := env.login(t, "/", "admin", "adminpass")
	aliceBase := fmt.Sprintf("/users/alice/networks/%d/channels", aliceNet)
	if rec := env.get(adminSess, aliceBase); rec.Code != http.StatusOK {
		t.Errorf("admin GET alice channels = %d", rec.Code)
	}
	if rec := env.postForm(adminSess, aliceBase, url.Values{"csrf_token": {adminCSRF}, "name": {"#byadmin"}}); rec.Code != http.StatusSeeOther {
		t.Errorf("admin create alice channel = %d", rec.Code)
	}
}

package webadmin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/klppl/nubbe/webadmin"
)

func TestNetworkPerformWeb(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{BasePath: "/admin"})
	sess, csrf := env.login(t, "/admin", "alice", "alicepass")
	do := func(method, path string, form url.Values, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/admin"+path, strings.NewReader(form.Encode()))
		req.AddCookie(sess)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := env.do(req)
		if rec.Code != want {
			t.Fatalf("%s %s: got %d, want %d\n%s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}

	editPath := "/users/alice/networks/1/edit"
	performPath := "/users/alice/networks/1/perform"

	// Forbidden for another user.
	do(http.MethodPost, "/users/admin/networks/1/perform", url.Values{
		"csrf_token": {csrf}, "action": {"add"}, "command": {"MODE %nick% +i"},
	}, http.StatusForbidden)

	// Add two commands, one carrying a password.
	do(http.MethodPost, performPath, url.Values{
		"csrf_token": {csrf}, "action": {"add"}, "command": {"PRIVMSG NickServ :IDENTIFY alice topsecret"},
	}, http.StatusSeeOther)
	do(http.MethodPost, performPath, url.Values{
		"csrf_token": {csrf}, "action": {"add"}, "command": {"MODE %nick% +i"},
	}, http.StatusSeeOther)

	body := do(http.MethodGet, editPath, nil, http.StatusOK)
	if strings.Contains(body, "topsecret") {
		t.Fatal("perform command password leaked in edit page HTML")
	}
	if !strings.Contains(body, "IDENTIFY &lt;redacted&gt;") || !strings.Contains(body, "MODE %nick% +i") {
		t.Fatalf("expected redacted perform commands in edit page")
	}

	// Move command 1 -> 0 (Up).
	do(http.MethodPost, performPath, url.Values{
		"csrf_token": {csrf}, "action": {"move"}, "index": {"1"}, "to_index": {"0"},
	}, http.StatusSeeOther)
	ns, err := env.svc.GetNetwork(context.Background(), "alice", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"MODE %nick% +i", "PRIVMSG NickServ :IDENTIFY <redacted>"}
	if !slices.Equal(ns.ConnectCommandsRedacted, want) {
		t.Fatalf("after move = %q, want %q", ns.ConnectCommandsRedacted, want)
	}

	// Invalid command shows 400 with error on edit page.
	errBody := do(http.MethodPost, performPath, url.Values{
		"csrf_token": {csrf}, "action": {"add"}, "command": {"@bad "},
	}, http.StatusBadRequest)
	if !strings.Contains(errBody, "valid raw IRC command") {
		t.Fatalf("expected validation error message in body")
	}

	// Remove index 0 and then clear.
	do(http.MethodPost, performPath, url.Values{
		"csrf_token": {csrf}, "action": {"remove"}, "index": {"0"},
	}, http.StatusSeeOther)
	do(http.MethodPost, performPath, url.Values{
		"csrf_token": {csrf}, "action": {"clear"},
	}, http.StatusSeeOther)
	ns, err = env.svc.GetNetwork(context.Background(), "alice", 1)
	if err != nil {
		t.Fatal(err)
	}
	if ns.HasConnectCommands || len(ns.ConnectCommandsRedacted) != 0 {
		t.Fatalf("expected cleared perform commands, got %+v", ns.ConnectCommandsRedacted)
	}
}

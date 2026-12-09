package webadmin_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/webadmin"
)

func TestTrafficInspectorStream(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	netID := aliceNetworkID(t, env)
	sess, _ := env.login(t, "/", "alice", "alicepass")

	rec := env.get(sess, fmt.Sprintf("/users/alice/traffic?network=%d", netID))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, fmt.Sprintf(`data-stream="/users/alice/traffic/stream?network=%d"`, netID)) || !strings.Contains(body, "traffic.js") {
		t.Fatalf("traffic page = %d: %s", rec.Code, body)
	}

	ts := httptest.NewServer(env.h)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/users/alice/traffic/stream?network=%d", ts.URL, netID), nil)
	req.AddCookie(sess)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	r := bufio.NewReader(resp.Body)
	// Wait for the connection comment, then publish.
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(l, ": connected") {
			break
		}
	}
	want := adminapi.TrafficLine{NetworkID: netID, Side: "upstream", Dir: "out", Line: "PASS <redacted>"}
	if n := env.svc.PublishTraffic("bob", want); n != 0 {
		t.Fatalf("published to another user's inspector")
	}
	if n := env.svc.PublishTraffic("alice", want); n != 1 {
		t.Fatalf("PublishTraffic reached %d inspectors", n)
	}
	for {
		l, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if data, ok := strings.CutPrefix(l, "data: "); ok {
			var got adminapi.TrafficLine
			if err := json.Unmarshal([]byte(data), &got); err != nil || got.Line != want.Line || got.Side != "upstream" {
				t.Fatalf("event %q: %+v, %v", data, got, err)
			}
			break
		}
	}
}

func TestTrafficInspectorPermissions(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	// Alice can't watch the admin; the admin can watch alice.
	sess, _ := env.login(t, "/", "alice", "alicepass")
	for _, path := range []string{"/users/admin/traffic", "/users/admin/traffic/stream"} {
		if rec := env.get(sess, path); rec.Code != http.StatusForbidden {
			t.Errorf("alice GET %s = %d", path, rec.Code)
		}
	}
	admin, _ := env.login(t, "/", "admin", "adminpass")
	if rec := env.get(admin, "/users/alice/traffic"); rec.Code != http.StatusOK {
		t.Errorf("admin GET alice traffic = %d", rec.Code)
	}
	if rec := env.get(admin, "/users/alice/traffic/stream?network=999"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown network stream = %d", rec.Code)
	}
}

package bouncer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/webhook"
)

func TestServer_pluginWebhook(t *testing.T) {
	type webhookBody struct {
		Network string `json:"network"`
		Target  string `json:"target"`
		Sender  string `json:"sender"`
		Text    string `json:"text"`
		Time    string `json:"time"`
		Kind    string `json:"kind"`
	}

	gotCh := make(chan webhookBody, 16)
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b webhookBody
		if err := json.Unmarshal(raw, &b); err == nil {
			gotCh <- b
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)

	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{
			Name:   "webhook",
			Config: map[string][]string{"allow-private-targets": {"true"}},
		},
	}, plugin.Options{Logger: srv.Logger.With("component", "plugin")})
	if err != nil {
		t.Fatalf("NewManager(webhook): %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	secretURL := hookSrv.URL + "/e2e-secret-token"
	host := mgr.HostFor("webhook")
	if err := host.SetSetting(context.Background(), testUsername, "", "url", secretURL); err != nil {
		t.Fatalf("SetSetting(url): %v", err)
	}

	// Detached: highlight in channel and PM both trigger webhooks.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{"#ops", "hey " + testUsername + ", deploy finished"},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "direct message"},
	})
	roundtrip(t, uc)

	waitBody := func() webhookBody {
		t.Helper()
		select {
		case b := <-gotCh:
			return b
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for webhook delivery")
			return webhookBody{}
		}
	}

	b1 := waitBody()
	b2 := waitBody()
	kinds := map[string]webhookBody{b1.Kind: b1, b2.Kind: b2}
	if hl, ok := kinds["highlight"]; !ok || hl.Network != network.Name || hl.Target != "#ops" || hl.Sender != "bob" {
		t.Fatalf("unexpected highlight webhook: %+v (got %+v, %+v)", hl, b1, b2)
	}
	if pm, ok := kinds["private"]; !ok || pm.Network != network.Name || pm.Sender != "bob" || pm.Text != "direct message" {
		t.Fatalf("unexpected private webhook: %+v (got %+v, %+v)", pm, b1, b2)
	}

	// Connect downstream client: when=detached suppresses notifications.
	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{"#ops", testUsername + ": while attached"},
	})
	roundtrip(t, uc)
	select {
	case unexpected := <-gotCh:
		t.Fatalf("unexpected webhook while attached: %+v", unexpected)
	case <-time.After(100 * time.Millisecond):
	}

	// BouncerServ "webhook test" command queues a test payload asynchronously
	// and delivers the result as a BouncerServ notice without leaking the URL.
	dc.WriteMessage(&irc.Message{
		Command: "PRIVMSG",
		Params:  []string{serviceNick, "webhook test"},
	})
	var replies []string
	var deliveredNotice string
	checkMsg := func(m *irc.Message) {
		if m.Prefix == nil || m.Prefix.Name != serviceNick || len(m.Params) < 2 {
			return
		}
		if m.Command == "PRIVMSG" {
			replies = append(replies, m.Params[1])
		} else if m.Command == "NOTICE" && strings.Contains(m.Params[1], "delivered (HTTP 200)") {
			deliveredNotice = m.Params[1]
		}
	}
	for _, m := range roundtrip(t, dc) {
		checkMsg(m)
	}
	joined := strings.Join(replies, "\n")
	if !strings.Contains(joined, "sending test notification") {
		t.Fatalf("webhook test reply = %q, want sending confirmation", joined)
	}
	if strings.Contains(joined, "e2e-secret-token") || strings.Contains(joined, hookSrv.URL) {
		t.Fatalf("webhook test reply leaked secret URL: %q", joined)
	}

	testBody := waitBody()
	if testBody.Kind != "test" {
		t.Fatalf("webhook test payload kind = %q, want test", testBody.Kind)
	}

	deadline := time.Now().Add(3 * time.Second)
	for deliveredNotice == "" && time.Now().Before(deadline) {
		for _, m := range roundtrip(t, dc) {
			checkMsg(m)
		}
		if deliveredNotice == "" {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if deliveredNotice == "" {
		t.Fatal("timed out waiting for async webhook test completion notice")
	}
	if strings.Contains(deliveredNotice, "e2e-secret-token") || strings.Contains(deliveredNotice, hookSrv.URL) {
		t.Fatalf("webhook test notice leaked secret URL: %q", deliveredNotice)
	}
}

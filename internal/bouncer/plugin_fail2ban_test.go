package bouncer

import (
	"encoding/base64"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/fail2ban"
	"gopkg.in/irc.v4"
)

type fail2banPeer struct{ net.Conn }

func (fail2banPeer) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 15), Port: 4242}
}

func TestServer_pluginFail2ban(t *testing.T) {
	db := createTempSqliteDB(t)
	createTestUser(t, db)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{
		Name: "fail2ban", Config: map[string][]string{"count": {"2"}},
	}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()

	connect := func() ircConn {
		server, client := net.Pipe()
		t.Cleanup(func() { client.Close() })
		client.SetDeadline(time.Now().Add(5 * time.Second))
		go srv.serveConn(newNetIRCConn(fail2banPeer{server}))
		return newNetIRCConn(client)
	}
	for range 2 {
		dc := connect()
		for _, msg := range []*irc.Message{
			{Command: "PASS", Params: []string{"wrong-password"}},
			{Command: "NICK", Params: []string{testUsername}},
			{Command: "USER", Params: []string{testUsername, "0", "*", "test"}},
		} {
			if err := dc.WriteMessage(msg); err != nil {
				t.Fatal(err)
			}
		}
		readPluginMessage(t, dc, irc.ERR_PASSWDMISMATCH)
		dc.Close()
	}
	dc := connect()
	msg := expectMessage(t, dc, "ERROR")
	if msg.Params[0] != "Connection refused" {
		t.Fatalf("unexpected refusal: %v", msg)
	}
	if _, err := dc.ReadMessage(); !errors.Is(err, io.EOF) {
		t.Fatalf("read after refusal = %v, want EOF", err)
	}
}

func TestSASLFailureClosesRegistration(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		ban          bool
		limit        int
	}{
		{"ban", "Connection refused", true, 1},
		{"connection limit", "Too many SASL authentication failures", false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := createTempSqliteDB(t)
			createTestUser(t, db)
			srv := NewServer(db)
			srv.Logger = newDebugLogger(t)
			if tc.ban {
				mgr, err := plugin.NewManager([]plugin.PluginConfig{{
					Name: "fail2ban", Config: map[string][]string{"count": {"1"}},
				}}, plugin.Options{Logger: srv.Logger})
				if err != nil {
					t.Fatal(err)
				}
				srv.SetPlugins(mgr)
			}
			if err := srv.Start(); err != nil {
				t.Fatal(err)
			}
			defer srv.Shutdown()
			server, client := net.Pipe()
			defer client.Close()
			client.SetDeadline(time.Now().Add(5 * time.Second))
			go srv.serveConn(newNetIRCConn(fail2banPeer{server}))
			dc := newNetIRCConn(client)
			if err := dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "sasl"}}); err != nil {
				t.Fatal(err)
			}
			expectMessage(t, dc, "CAP")

			for range tc.limit {
				for _, payload := range []string{"PLAIN", base64.StdEncoding.EncodeToString([]byte("\x00" + testUsername + "\x00wrong-password"))} {
					if err := dc.WriteMessage(&irc.Message{Command: "AUTHENTICATE", Params: []string{payload}}); err != nil {
						t.Fatal(err)
					}
					if payload == "PLAIN" {
						expectMessage(t, dc, "AUTHENTICATE")
					}
				}
				readPluginMessage(t, dc, irc.ERR_SASLFAIL)
			}
			msg := expectMessage(t, dc, "ERROR")
			if msg.Params[0] != tc.reason {
				t.Fatalf("unexpected refusal: %v", msg)
			}
			if _, err := dc.ReadMessage(); !errors.Is(err, io.EOF) {
				t.Fatalf("read after refusal = %v, want EOF", err)
			}
		})
	}
}

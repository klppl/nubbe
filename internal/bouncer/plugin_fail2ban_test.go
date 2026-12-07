package bouncer

import (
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

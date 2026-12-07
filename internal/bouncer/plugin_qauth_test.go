package bouncer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/qauth"
)

// readUntil reads messages from c until match returns true, failing if
// forbid matches a message first or the deadline passes.
func readUntil(t *testing.T, c ircConn, what string, match, forbid func(*irc.Message) bool) *irc.Message {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	for {
		msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for %s: %v", what, err)
		}
		if forbid != nil && forbid(msg) {
			t.Fatalf("waiting for %s: got forbidden message %v", what, msg)
		}
		if match(msg) {
			return msg
		}
	}
}

func isJoin(msg *irc.Message) bool { return msg.Command == "JOIN" }

func startPluginServer(t *testing.T, db database.Database, name string, settings map[string]string, networkName string) (*Server, plugin.Host) {
	t.Helper()
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: name}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)
	host := mgr.HostFor(name)
	for k, v := range settings {
		if err := host.SetSetting(context.Background(), testUsername, networkName, k, v); err != nil {
			t.Fatalf("SetSetting(%s): %v", k, err)
		}
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	return srv, host
}

// TestServer_pluginQAuth plays QuakeNet's Q: channel joins must wait until
// the CHALLENGEAUTH login and +x have completed, and the exchange must not
// reach clients.
func TestServer_pluginQAuth(t *testing.T) {
	const (
		account   = "Fish[King]"
		password  = "iLOVEfish12345"
		challenge = "3afabede5c2859fd821e315f889d9a6c"
	)
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	if err := db.StoreChannel(context.Background(), network.ID, &database.Channel{Name: "#held"}); err != nil {
		t.Fatalf("StoreChannel: %v", err)
	}

	srv, _ := startPluginServer(t, db, "qauth", map[string]string{"username": account, "password": password}, network.Name)
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)

	readUntil(t, uc, "CHALLENGE", func(m *irc.Message) bool {
		return m.Command == "PRIVMSG" && m.Params[0] == "Q@CServe.quakenet.org" && m.Params[1] == "CHALLENGE"
	}, isJoin)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	qPrefix := &irc.Prefix{Name: "Q", User: "TheQBot", Host: "CServe.quakenet.org"}
	uc.WriteMessage(&irc.Message{
		Prefix:  qPrefix,
		Command: "NOTICE",
		Params:  []string{testUsername, "CHALLENGE " + challenge + " HMAC-MD5 HMAC-SHA-1 HMAC-SHA-256 LEGACY-MD5"},
	})

	// Expected response, from the formula documented by QuakeNet.
	hexsum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	mac := hmac.New(sha256.New, []byte(hexsum("fish{king}:"+hexsum("iLOVEfish1"))))
	mac.Write([]byte(challenge))
	want := "CHALLENGEAUTH " + account + " " + hex.EncodeToString(mac.Sum(nil)) + " HMAC-SHA-256"

	msg := readUntil(t, uc, "CHALLENGEAUTH", func(m *irc.Message) bool {
		return m.Command == "PRIVMSG" && m.Params[0] == "Q@CServe.quakenet.org"
	}, isJoin)
	if msg.Params[1] != want {
		t.Fatalf("got %q, want %q", msg.Params[1], want)
	}
	if strings.Contains(msg.String(), password) {
		t.Fatal("password sent over the wire")
	}

	uc.WriteMessage(&irc.Message{Prefix: qPrefix, Command: "NOTICE", Params: []string{testUsername, "You are now logged in as fishking."}})
	readUntil(t, uc, "MODE +x", func(m *irc.Message) bool {
		return m.Command == "MODE" && m.Params[0] == testUsername && m.Params[1] == "+x"
	}, isJoin)
	for _, m := range roundtrip(t, uc) {
		if isJoin(m) {
			t.Fatalf("JOIN before the host was hidden: %v", m)
		}
	}

	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "396", Params: []string{testUsername, "fishking.users.quakenet.org", "is now your hidden host"}})
	join := readUntil(t, uc, "JOIN", isJoin, nil)
	if join.Params[0] != "#held" {
		t.Fatalf("unexpected JOIN: %v", join)
	}

	// The client saw nothing from Q.
	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "NOTICE", Params: []string{testUsername, "marker"}})
	readUntil(t, dc, "marker", func(m *irc.Message) bool {
		return m.Command == "NOTICE" && len(m.Params) > 1 && m.Params[1] == "marker"
	}, func(m *irc.Message) bool {
		return m.Prefix != nil && m.Prefix.Name == "Q"
	})
}

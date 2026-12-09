package bouncer

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

// registerUpstreamConnCaps registers the bouncer on a fake IRC server that
// offers and acknowledges the given capabilities.
func registerUpstreamConnCaps(t *testing.T, c ircConn, caps ...string) {
	t.Helper()
	expectMessage(t, c, "CAP")
	expectMessage(t, c, "NICK")
	expectMessage(t, c, "USER")
	c.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "CAP", Params: []string{"*", "LS", strings.Join(caps, " ")}})
	for {
		msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("failed to read upstream registration: %v", err)
		}
		if msg.Command != "CAP" {
			continue
		}
		if msg.Params[0] == "REQ" {
			c.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "CAP", Params: []string{"*", "ACK", msg.Params[1]}})
			continue
		}
		if msg.Params[0] == "END" {
			break
		}
	}
	for _, m := range []*irc.Message{
		{Prefix: testServerPrefix, Command: irc.RPL_WELCOME, Params: []string{testUsername, "Welcome!"}},
		{Prefix: testServerPrefix, Command: irc.RPL_YOURHOST, Params: []string{testUsername, "Your host is nubbe-test-server"}},
		{Prefix: testServerPrefix, Command: irc.RPL_CREATED, Params: []string{testUsername, "Who cares?"}},
		{Prefix: testServerPrefix, Command: irc.RPL_MYINFO, Params: []string{testUsername, testServerPrefix.Name, "nubbe", "aiwroO", "OovaimnqpsrtklbeI"}},
		{Prefix: testServerPrefix, Command: irc.ERR_NOMOTD, Params: []string{testUsername, "No MOTD"}},
	} {
		c.WriteMessage(m)
	}
}

func startChatHistoryServer(t *testing.T, driver msgstore.Driver, path string) (*Server, *database.Network, ircConn) {
	t.Helper()
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	t.Cleanup(func() { upstream.Close() })

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := *srv.Config()
	cfg.MsgStore = config.MsgStore{Driver: driver, Source: path}
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	uc := mustAccept(t, upstream)
	t.Cleanup(func() { uc.Close() })
	registerUpstreamConnCaps(t, uc, "message-tags", "server-time", "batch")
	roundtrip(t, uc)
	return srv, network, uc
}

func chatHistoryTexts(t *testing.T, dc ircConn, params ...string) []string {
	t.Helper()
	dc.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: params})
	var got []string
	for _, msg := range roundtrip(t, dc) {
		switch msg.Command {
		case "PRIVMSG":
			got = append(got, msg.Params[1])
		case "BATCH":
		default:
			t.Fatalf("unexpected reply to %v: %v", params, msg)
		}
	}
	return got
}

func chatHistoryMsgIDs(t *testing.T, dc ircConn, target string) map[string]string {
	t.Helper()
	dc.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", target, "*", "100"}})
	ids := make(map[string]string)
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "PRIVMSG" {
			if msg.Tags["msgid"] == "" {
				t.Fatalf("history message without msgid: %v", msg)
			}
			ids[msg.Params[1]] = msg.Tags["msgid"]
		}
	}
	return ids
}

func testChatHistoryMsgID(t *testing.T, driver msgstore.Driver, path string) {
	srv, network, uc := startChatHistoryServer(t, driver, path)

	// Two messages share a timestamp: msgid bounds must split them.
	baseTime := time.Now().Add(-time.Hour).Truncate(time.Second)
	texts := []string{"one", "two", "three", "four", "five"}
	offsets := []time.Duration{0, time.Second, time.Second, 2 * time.Second, 3 * time.Second}
	for i, text := range texts {
		uc.WriteMessage(&irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(baseTime.Add(offsets[i])), "msgid": fmt.Sprintf("up;%d", i)},
			Prefix:  &irc.Prefix{Name: "foo", User: "foo", Host: "example.org"},
			Command: "PRIVMSG",
			Params:  []string{testUsername, text},
		})
	}
	roundtrip(t, uc)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network, "message-tags", "server-time", "batch", "draft/chathistory")
	roundtrip(t, dc)

	ids := chatHistoryMsgIDs(t, dc, "foo")
	if driver == msgstore.DriverDB && ids["two"] != "up;1" {
		t.Fatalf("db history should keep the upstream msgid, got %q", ids["two"])
	}
	ref := func(text string) string { return "msgid=" + ids[text] }

	for _, tc := range []struct {
		params []string
		want   []string
	}{
		{[]string{"BEFORE", "foo", ref("three"), "100"}, texts[:2]},
		{[]string{"BEFORE", "foo", ref("three"), "1"}, texts[1:2]},
		{[]string{"AFTER", "foo", ref("two"), "100"}, texts[2:]},
		{[]string{"AFTER", "foo", ref("two"), "2"}, texts[2:4]},
		{[]string{"LATEST", "foo", ref("three"), "100"}, texts[3:]},
		{[]string{"AROUND", "foo", ref("three"), "3"}, texts[:3]},
		{[]string{"AROUND", "foo", ref("three"), "4"}, texts[:4]},
		{[]string{"BETWEEN", "foo", ref("one"), ref("four"), "100"}, texts[1:3]},
		{[]string{"BETWEEN", "foo", ref("four"), ref("one"), "100"}, texts[1:3]},
		{[]string{"BETWEEN", "foo", ref("two"), "timestamp=" + xirc.FormatServerTime(baseTime.Add(3*time.Second)), "100"}, texts[2:4]},
	} {
		if got := chatHistoryTexts(t, dc, tc.params...); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("CHATHISTORY %v = %v, want %v", tc.params, got, tc.want)
		}
	}

	dc.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"BEFORE", "foo", "msgid=nope", "10"}})
	msg := expectMessage(t, dc, "FAIL")
	if msg.Params[1] != "INVALID_PARAMS" {
		t.Errorf("unknown msgid: got %v", msg)
	}
}

func TestChatHistoryMsgID(t *testing.T) {
	t.Run("db", func(t *testing.T) { testChatHistoryMsgID(t, msgstore.DriverDB, "") })
	t.Run("fs", func(t *testing.T) { testChatHistoryMsgID(t, msgstore.DriverFS, t.TempDir()) })
}

func TestChatHistoryMsgRefTypes(t *testing.T) {
	srv, network, _ := startChatHistoryServer(t, msgstore.DriverDB, "")
	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network, "draft/chathistory")
	found := false
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == irc.RPL_ISUPPORT {
			for _, tok := range msg.Params {
				if strings.HasPrefix(tok, "MSGREFTYPES=") {
					found = true
					if tok != "MSGREFTYPES=timestamp,msgid" {
						t.Errorf("got %q", tok)
					}
				}
			}
		}
	}
	if !found {
		t.Error("no MSGREFTYPES token")
	}
}

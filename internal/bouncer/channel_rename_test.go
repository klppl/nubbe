package bouncer

import (
	"context"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

func testChannelRename(t *testing.T, driver msgstore.Driver, path string) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	t.Cleanup(func() { upstream.Close() })
	if err := db.StoreChannel(context.Background(), network.ID, &database.Channel{Name: "#old"}); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := *srv.Config()
	cfg.MsgStore = config.MsgStore{Driver: driver, Source: path}
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	uc := mustAccept(t, upstream)
	t.Cleanup(func() { uc.Close() })
	registerUpstreamConnCaps(t, uc, "message-tags", "server-time", "batch", "draft/channel-rename")
	readUntil(t, uc, "JOIN #old", func(m *irc.Message) bool { return m.Command == "JOIN" }, nil)
	uc.WriteMessage(irc.MustParseMessage(":" + testUsername + "!u@h JOIN #old"))
	uc.WriteMessage(irc.MustParseMessage(":srv 353 " + testUsername + " = #old :" + testUsername + " carol"))
	uc.WriteMessage(irc.MustParseMessage(":srv 366 " + testUsername + " #old :End of /NAMES"))
	uc.WriteMessage(&irc.Message{
		Tags:    irc.Tags{"time": xirc.FormatServerTime(time.Now().Add(-time.Minute))},
		Prefix:  &irc.Prefix{Name: "carol", User: "c", Host: "h"},
		Command: "PRIVMSG",
		Params:  []string{"#old", "before the rename"},
	})
	roundtrip(t, uc)

	modern := createTestDownstream(t, srv)
	defer modern.Close()
	registerDownstreamConnCaps(t, modern, network, "draft/channel-rename")
	roundtrip(t, modern)
	legacy := createTestDownstream(t, srv)
	defer legacy.Close()
	registerDownstreamConn(t, legacy, network)
	roundtrip(t, legacy)

	uc.WriteMessage(irc.MustParseMessage(":carol!c@h RENAME #old #New :merged"))
	msg := readUntil(t, modern, "RENAME", func(m *irc.Message) bool { return m.Command == "RENAME" }, nil)
	if msg.Params[0] != "#old" || msg.Params[1] != "#New" || msg.Params[2] != "merged" {
		t.Fatalf("RENAME = %v", msg)
	}
	part := readUntil(t, legacy, "PART #old", func(m *irc.Message) bool { return m.Command == "PART" }, nil)
	if part.Params[0] != "#old" || part.Prefix.Name != testUsername {
		t.Fatalf("PART = %v", part)
	}
	join := readUntil(t, legacy, "JOIN #New", func(m *irc.Message) bool { return m.Command == "JOIN" }, nil)
	if join.Params[0] != "#New" {
		t.Fatalf("JOIN = %v", join)
	}
	readUntil(t, legacy, "NAMES of #New", func(m *irc.Message) bool { return m.Command == irc.RPL_NAMREPLY && m.Params[2] == "#New" }, nil)

	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "carol", User: "c", Host: "h"},
		Command: "PRIVMSG",
		Params:  []string{"#New", "after the rename"},
	})
	if m := readUntil(t, legacy, "PRIVMSG #New", func(m *irc.Message) bool { return m.Command == "PRIVMSG" }, nil); m.Params[0] != "#New" {
		t.Fatalf("PRIVMSG = %v", m)
	}

	channels, err := db.ListChannels(context.Background(), network.ID)
	if err != nil || len(channels) != 1 || channels[0].Name != "#New" {
		t.Fatalf("saved channels = %+v, %v", channels, err)
	}
	hist, err := srv.AdminService().QueryHistory(context.Background(), testUsername, network.ID, adminapi.HistoryQuery{Target: "#new"})
	if err != nil || len(hist) != 2 || hist[0].Text != "before the rename" || hist[1].Text != "after the rename" {
		t.Fatalf("history of #new = %+v, %v", hist, err)
	}
	if old, err := srv.AdminService().QueryHistory(context.Background(), testUsername, network.ID, adminapi.HistoryQuery{Target: "#old"}); err != nil || len(old) != 0 {
		t.Fatalf("history left under #old = %+v, %v", old, err)
	}
}

func TestChannelRename(t *testing.T) {
	t.Run("db", func(t *testing.T) { testChannelRename(t, msgstore.DriverDB, "") })
	t.Run("fs", func(t *testing.T) { testChannelRename(t, msgstore.DriverFS, t.TempDir()) })
}

package bouncer

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/engine"
	"github.com/klppl/nubbe/msgstore"
)

// TestEngine_restartEndToEnd restarts nubbed in the middle of a conversation
// with a real nubbe-engine in between: the IRC server must see no QUIT and no
// second registration, and what was said during the restart must reach the
// client and chat history.
func TestEngine_restartEndToEnd(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite support is disabled")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nubbe.db")

	// The engine, as its own long-running process would be.
	sock := filepath.Join(dir, "engine.sock")
	ln, err := engine.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	engineDone := make(chan error, 1)
	go func() { engineDone <- engine.New(engine.Options{Logger: newDebugLogger(t)}).Serve(ctx, ln) }()
	defer func() {
		cancel()
		<-engineDone
	}()

	db, err := database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	startNubbed := func(db database.Database) *Server {
		srv := NewServer(db)
		srv.Logger = newDebugLogger(t)
		cfg := *srv.Config()
		cfg.UpstreamEngine = sock
		cfg.MsgStore = config.MsgStore{Driver: msgstore.DriverDB}
		srv.SetConfig(&cfg)
		if err := srv.Start(); err != nil {
			t.Fatalf("failed to start server: %v", err)
		}
		return srv
	}

	// First nubbed: registers once, through the engine, and joins #chan.
	srv := startNubbed(db)
	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	self := &irc.Prefix{Name: testUsername, User: testUsername, Host: "host"}
	uc.WriteMessage(&irc.Message{Prefix: self, Command: "JOIN", Params: []string{"#chan"}})
	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.RPL_NAMREPLY, Params: []string{testUsername, "=", "#chan", testUsername + " bob"}})
	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.RPL_ENDOFNAMES, Params: []string{testUsername, "#chan", "End of /NAMES list"}})
	roundtrip(t, uc)

	dc := createTestDownstream(t, srv)
	registerDownstreamConn(t, dc, network)
	bob := &irc.Prefix{Name: "bob", User: "b", Host: "host"}
	uc.WriteMessage(&irc.Message{Prefix: bob, Command: "PRIVMSG", Params: []string{"#chan", "before"}})
	readAllUntil(t, dc, "message before the restart", func(msg *irc.Message) bool {
		return msg.Command == "PRIVMSG" && msg.Params[1] == "before"
	})
	roundtrip(t, uc) // what the client's arrival sent upstream (AWAY back)

	// Restart nubbed. The IRC server must not hear about it.
	srv.Shutdown()
	dc.Close()
	uc.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if msg, err := uc.ReadMessage(); err == nil {
		t.Fatalf("IRC server got %q while nubbed was shutting down", msg.String())
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("IRC connection broke while nubbed was down: %v", err)
	}
	uc.SetReadDeadline(time.Time{})

	// While nubbed is down: the engine answers PINGs and keeps what is said.
	uc.WriteMessage(&irc.Message{Command: "PING", Params: []string{"while-down"}})
	if msg := expectMessage(t, uc, "PONG"); msg.Params[len(msg.Params)-1] != "while-down" {
		t.Fatalf("engine PONG = %v", msg)
	}
	uc.WriteMessage(&irc.Message{Prefix: bob, Command: "PRIVMSG", Params: []string{"#chan", "during the restart"}})
	roundtrip(t, uc) // answered by the engine, so the line was buffered first

	db2, err := database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	srv = startNubbed(db2)
	defer srv.Shutdown()

	// The second nubbed resumes: no registration, only a state refresh.
	sawRefresh := false
	for _, msg := range readAllUntil(t, uc, "NAMES refresh", func(msg *irc.Message) bool {
		return msg.Command == "NAMES"
	}) {
		switch msg.Command {
		case "NICK", "USER", "CAP", "PASS", "AUTHENTICATE", "QUIT", "AWAY":
			t.Errorf("IRC server got %v after the restart", msg)
		case "TOPIC":
			sawRefresh = true
		}
	}
	if !sawRefresh {
		t.Error("nubbed did not refresh the channel topic after resuming")
	}
	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.RPL_NAMREPLY, Params: []string{testUsername, "=", "#chan", testUsername + " bob"}})
	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.RPL_ENDOFNAMES, Params: []string{testUsername, "#chan", "End of /NAMES list"}})

	// A client reconnecting sees the channel and finds the message from
	// during the restart in history.
	dc = createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network, "server-time", "batch", "draft/chathistory")
	readAllUntil(t, dc, "JOIN #chan", func(msg *irc.Message) bool {
		return msg.Command == "JOIN" && msg.Params[0] == "#chan"
	})
	dc.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "#chan", "*", "10"}})
	var history []string
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "PRIVMSG" {
			history = append(history, msg.Params[1])
		}
	}
	if strings.Join(history, "|") != "before|during the restart" {
		t.Errorf("chat history = %q, want before and during the restart", history)
	}

	// Live traffic flows both ways on the same IRC connection.
	uc.WriteMessage(&irc.Message{Prefix: bob, Command: "PRIVMSG", Params: []string{"#chan", "after"}})
	readAllUntil(t, dc, "message after the restart", func(msg *irc.Message) bool {
		return msg.Command == "PRIVMSG" && msg.Params[1] == "after"
	})
	dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"#chan", "hi bob"}})
	readAllUntil(t, uc, "client message upstream", func(msg *irc.Message) bool {
		return msg.Command == "PRIVMSG" && msg.Params[1] == "hi bob"
	})

	// The away state never changed across the restart.
	for _, msg := range roundtrip(t, uc) {
		if msg.Command == "AWAY" {
			t.Errorf("IRC server got %q after the restart", msg.String())
		}
	}

	// Still exactly one IRC connection.
	upstream.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	if c, err := upstream.Accept(); err == nil {
		c.Close()
		t.Error("nubbed opened a second IRC connection instead of resuming")
	}
}

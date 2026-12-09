package bouncer

import (
	"context"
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

// TestEngine_persistEndToEnd restarts nubbe-engine while nubbed is down,
// with buffer persistence: the IRC connection is lost, but what was said
// while nubbed was down reaches chat history through the new connection.
func TestEngine_persistEndToEnd(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite support is disabled")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nubbe.db")
	sock := filepath.Join(dir, "engine.sock")
	options := engine.Options{Logger: newDebugLogger(t), BufferDir: filepath.Join(dir, "buffers")}

	startEngine := func() func() {
		ln, err := engine.Listen(sock)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- engine.New(options).Serve(ctx, ln) }()
		return func() {
			cancel()
			<-done
		}
	}
	stopEngine := startEngine()

	db, err := database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	if err := db.StoreChannel(context.Background(), network.ID, &database.Channel{Name: "#chan"}); err != nil {
		t.Fatal(err)
	}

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

	srv := startNubbed(db)
	uc := mustAccept(t, upstream)
	registerUpstreamConn(t, uc)
	readAllUntil(t, uc, "JOIN", func(msg *irc.Message) bool { return msg.Command == "JOIN" })
	roundtrip(t, uc)

	// nubbed goes down, then something is said
	srv.Shutdown()
	bob := &irc.Prefix{Name: "bob", User: "b", Host: "host"}
	uc.WriteMessage(&irc.Message{Prefix: bob, Command: "PRIVMSG", Params: []string{"#chan", "while nubbed was down"}})
	roundtrip(t, uc) // answered by the engine, so the line was buffered first

	// The engine restarts: the IRC connection is lost
	quit := make(chan *irc.Message, 1)
	go func(old ircConn) {
		old.SetReadDeadline(time.Now().Add(10 * time.Second))
		msg, _ := old.ReadMessage()
		old.Close()
		quit <- msg
	}(uc)
	stopEngine()
	if msg := <-quit; msg == nil || msg.Command != "QUIT" {
		t.Fatalf("IRC server got %v when the engine stopped, want QUIT", msg)
	}
	defer startEngine()()

	db2, err := database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	srv = startNubbed(db2)
	defer srv.Shutdown()
	uc = mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	readAllUntil(t, uc, "JOIN", func(msg *irc.Message) bool { return msg.Command == "JOIN" })

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network, "server-time", "batch", "draft/chathistory")
	roundtrip(t, dc)
	dc.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "#chan", "*", "10"}})
	var history []string
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "PRIVMSG" {
			history = append(history, msg.Params[1])
		}
	}
	if strings.Join(history, "|") != "while nubbed was down" {
		t.Errorf("chat history = %q, want the message recovered from the engine", history)
	}
}

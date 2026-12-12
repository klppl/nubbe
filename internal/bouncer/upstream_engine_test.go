package bouncer

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/xirc"
)

// fakeEngine speaks the nubbe-engine protocol. Each request is handed to the
// test, which answers it; after an OpConnect reply the stream is the test's
// IRC server connection.
type fakeEngine struct {
	path string
	ln   net.Listener
	reqs chan *fakeEngineReq
}

type fakeEngineReq struct {
	*engineproto.Request
	conn net.Conn
}

func newFakeEngine(t *testing.T) *fakeEngine {
	// Unix socket paths are short, keep clear of t.TempDir()
	dir, err := os.MkdirTemp("", "nubbe-engine")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return newFakeEngineAt(t, filepath.Join(dir, "engine.sock"))
}

// newFakeEngineAt starts a fake engine listening on path.
func newFakeEngineAt(t *testing.T, path string) *fakeEngine {
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("failed to listen on %v: %v", path, err)
	}
	t.Cleanup(func() { ln.Close() })

	e := &fakeEngine{path: path, ln: ln, reqs: make(chan *fakeEngineReq, 16)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				// nubbed sends nothing after the request until the reply,
				// so the reader holds no stream bytes
				req, err := engineproto.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					conn.Close()
					return
				}
				e.reqs <- &fakeEngineReq{Request: req, conn: conn}
			}()
		}
	}()
	return e
}

// next returns the next request, which must have the given op.
func (e *fakeEngine) next(t *testing.T, op string) *fakeEngineReq {
	t.Helper()
	select {
	case req := <-e.reqs:
		if req.Op != op {
			t.Fatalf("engine request op = %q, want %q (%+v)", req.Op, op, req.Request)
		}
		return req
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for engine request %q", op)
		return nil
	}
}

// noRequest checks that no request arrives for a little while.
func (e *fakeEngine) noRequest(t *testing.T) {
	t.Helper()
	select {
	case req := <-e.reqs:
		t.Fatalf("unexpected engine request: %+v", req.Request)
	case <-time.After(200 * time.Millisecond):
	}
}

// reply answers a request. For a successful OpConnect, it writes the
// buffered lines and returns the stream; otherwise the socket is closed.
func (req *fakeEngineReq) reply(t *testing.T, rep *engineproto.Reply, buffered ...string) ircConn {
	t.Helper()
	if err := engineproto.WriteReply(req.conn, rep); err != nil {
		t.Fatalf("WriteReply: %v", err)
	}
	if !rep.OK || req.Op != engineproto.OpConnect {
		req.conn.Close()
		return nil
	}
	for _, line := range buffered {
		if _, err := req.conn.Write([]byte(line + "\r\n")); err != nil {
			t.Fatalf("failed to write buffered line: %v", err)
		}
	}
	c := newNetIRCConn(req.conn)
	t.Cleanup(func() { c.Close() })
	return c
}

type engineTestEnv struct {
	db      database.Database
	user    *database.User
	network *database.Network
	srv     *Server
	engine  *fakeEngine

	// pingInterval and pingTimeout, if set, replace the liveness check
	// defaults.
	pingInterval, pingTimeout time.Duration
}

func newEngineTestEnv(t *testing.T, setup func(*engineTestEnv), mgr *plugin.Manager) *engineTestEnv {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, ln := createTestUpstream(t, db, user)
	ln.Close() // the engine stream plays the IRC server

	env := &engineTestEnv{db: db, user: user, network: network, engine: newFakeEngine(t)}
	if setup != nil {
		setup(env)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if env.pingInterval != 0 {
		srv.upstreamPingInterval = env.pingInterval
		srv.upstreamPingTimeout = env.pingTimeout
	}
	cfg := *srv.Config()
	cfg.UpstreamEngine = env.engine.path
	cfg.MsgStore = config.MsgStore{Driver: msgstore.DriverDB}
	srv.SetConfig(&cfg)
	if mgr != nil {
		srv.SetPlugins(mgr)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	env.srv = srv
	return env
}

// registerDownstreamConnCaps registers a client with the given capabilities.
func registerDownstreamConnCaps(t *testing.T, c ircConn, network *database.Network, caps ...string) {
	t.Helper()
	c.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"LS", "302"}})
	c.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", strings.Join(caps, " ")}})
	c.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	c.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	c.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername + "/" + network.Name, "0", "*", testUsername}})
	c.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	for {
		msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("failed to read registration reply: %v", err)
		}
		if msg.Command == "CAP" && len(msg.Params) >= 2 && msg.Params[1] == "NAK" {
			t.Fatalf("capabilities refused: %v", msg)
		}
		if msg.Command == irc.RPL_WELCOME {
			return
		}
	}
}

// readUntil reads messages from c until match returns true, and returns
// everything read.
func readAllUntil(t *testing.T, c ircConn, what string, match func(*irc.Message) bool) []*irc.Message {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	var msgs []*irc.Message
	for {
		msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("failed to read message (waiting for %v): %v", what, err)
		}
		msgs = append(msgs, msg)
		if match(msg) {
			return msgs
		}
	}
}

// networkState runs fn on the user goroutine with the network's upstream
// connection.
func networkState[T any](t *testing.T, env *engineTestEnv, fn func(uc *upstreamConn) T) T {
	t.Helper()
	u := env.srv.getUser(testUsername)
	v, err := callUser(context.Background(), u, func(ctx context.Context, u *user) (T, error) {
		var zero T
		n := u.getNetworkByID(env.network.ID)
		if n == nil || n.conn == nil {
			return zero, errUserNotRunning
		}
		return fn(n.conn), nil
	})
	if err != nil {
		t.Fatalf("failed to inspect network: %v", err)
	}
	return v
}

func TestEngine_freshConnect(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	if want := engineproto.SessionID(env.user.ID, env.network.ID); req.Session != want {
		t.Errorf("session = %q, want %q", req.Session, want)
	}
	wantAddr := strings.TrimPrefix(env.network.Addr, "irc+insecure://")
	if req.Dial == nil || req.Dial.Addr != wantAddr || req.Dial.TLS != nil || req.Dial.LocalAddr != "" {
		t.Errorf("dial options = %+v, want plain-text to %v", req.Dial, wantAddr)
	}

	uc := req.reply(t, &engineproto.Reply{OK: true, LocalAddr: "127.0.0.1:40000", RemoteAddr: "127.0.0.1:6667"})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	if nick := networkState(t, env, func(uc *upstreamConn) string { return uc.nick }); nick != testUsername {
		t.Errorf("nick = %q, want %q", nick, testUsername)
	}

	dc := createTestDownstream(t, env.srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, env.network)
	roundtrip(t, dc)
}

func TestEngine_tlsDialOptions(t *testing.T) {
	env := newEngineTestEnv(t, func(env *engineTestEnv) {
		env.network.Addr = "ircs://irc.example.org"
		env.network.CertFP = "sha-256:abcd"
		if err := env.db.StoreNetwork(context.Background(), env.user.ID, env.network); err != nil {
			t.Fatalf("StoreNetwork: %v", err)
		}
	}, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	if req.Dial.Addr != "irc.example.org:6697" {
		t.Errorf("addr = %q, want default TLS port", req.Dial.Addr)
	}
	if tls := req.Dial.TLS; tls == nil || tls.ServerName != "irc.example.org" || tls.CertFP != "sha-256:abcd" {
		t.Errorf("TLS options = %+v", req.Dial.TLS)
	}
	req.reply(t, &engineproto.Reply{OK: false, Code: engineproto.CodeDialFailed, Error: "connection refused"})

	// The error ends up in the network status
	u := env.srv.getUser(testUsername)
	deadline := time.Now().Add(5 * time.Second)
	for {
		lastErr, _ := callUser(context.Background(), u, func(ctx context.Context, u *user) (string, error) {
			if n := u.getNetworkByID(env.network.ID); n != nil && n.lastError != nil {
				return n.lastError.Error(), nil
			}
			return "", nil
		})
		want := "nubbe-engine at " + env.engine.path + ": connection refused"
		if strings.Contains(lastErr, want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("network error = %q, want it to contain %q", lastErr, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEngine_versionError(t *testing.T) {
	err := engineError("/run/engine.sock", &engineproto.Error{Code: engineproto.CodeVersion, Message: "protocol version 2, want 1"})
	if s := err.Error(); !strings.Contains(s, "nubbe-engine at /run/engine.sock") || !strings.Contains(s, "upgrade nubbe-engine and nubbed together") {
		t.Errorf("error = %q", s)
	}
}

var resumeBaseTime = time.Date(2023, 5, 23, 6, 0, 0, 0, time.UTC)

func resumeState(buffered int, gap bool) *engineproto.SessionState {
	nick := testUsername + "_"
	return &engineproto.SessionState{
		Nick:    nick,
		Account: "acct",
		Registration: []string{
			":irc.test 001 " + nick + " :Welcome",
			":irc.test 002 " + nick + " :Your host is irc.test",
			":irc.test 004 " + nick + " irc.test ircd-1 aiwroO OovaimnqpsrtklbeI",
			":irc.test 005 " + nick + " CASEMAPPING=ascii CHANTYPES=#& PREFIX=(ov)@+ NETWORK=Resumed :are supported",
			":irc.test 396 " + nick + " ident@hidden.host :is now your displayed host",
		},
		CapsAvailable: map[string]string{"message-tags": "", "sasl": "PLAIN", "away-notify": ""},
		CapsEnabled:   []string{"message-tags", "away-notify"},
		UserModes:     "+iw",
		Channels:      []string{"#resumed"},
		Away:          new(bool),
		Gap:           gap,
		Buffered:      buffered,
		DetachedAt:    resumeBaseTime,
	}
}

func TestEngine_resume(t *testing.T) {
	env := newEngineTestEnv(t, func(env *engineTestEnv) {
		ctx := context.Background()
		env.network.SASL.Mechanism = "PLAIN"
		env.network.SASL.Plain.Username = "acct"
		env.network.SASL.Plain.Password = "secret"
		env.network.ConnectCommands = []string{"PRIVMSG NickServ :IDENTIFY secret"}
		if err := env.db.StoreNetwork(ctx, env.user.ID, env.network); err != nil {
			t.Fatalf("StoreNetwork: %v", err)
		}
		for _, name := range []string{"#resumed", "#saved"} {
			if err := env.db.StoreChannel(ctx, env.network.ID, &database.Channel{Name: name}); err != nil {
				t.Fatalf("StoreChannel: %v", err)
			}
		}
	}, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)

	// A client is connected before the session resumes
	dc := createTestDownstream(t, env.srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, env.network, "server-time", "message-tags")
	roundtrip(t, dc)

	// server-time was not negotiated upstream: the engine tagged the lines
	nick := testUsername + "_"
	t1 := resumeBaseTime.Add(time.Minute)
	t2 := resumeBaseTime.Add(2 * time.Minute)
	uc := req.reply(t, &engineproto.Reply{OK: true, Resumed: true, State: resumeState(2, false)},
		"@time="+xirc.FormatServerTime(t1)+" :foo!f@host PRIVMSG #resumed :while you were away",
		"@time="+xirc.FormatServerTime(t2)+" :bar!b@host PRIVMSG "+nick+" :private while away",
	)

	// nubbed refreshes the channel and joins the missing saved channel,
	// without registering again
	sent := readAllUntil(t, uc, "JOIN #saved", func(msg *irc.Message) bool { return msg.Command == "JOIN" })
	var got []string
	for _, msg := range sent {
		switch msg.Command {
		case "NICK", "USER", "CAP", "AUTHENTICATE", "PASS":
			t.Errorf("resumed session sent %v", msg)
		case "PRIVMSG":
			t.Errorf("connect command sent on resume: %v", msg)
		}
		got = append(got, msg.Command+" "+strings.Join(msg.Params, " "))
	}
	want := []string{"MODE #resumed", "TOPIC #resumed", "NAMES #resumed", "JOIN #saved"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sent upstream:\n%v\nwant:\n%v", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The server answers the refresh
	for _, line := range []string{
		":irc.test 324 " + nick + " #resumed +nt",
		":irc.test 332 " + nick + " #resumed :the topic",
		":irc.test 333 " + nick + " #resumed op!o@host 1684821600",
		":irc.test 353 " + nick + " = #resumed :@" + nick + " foo +bar",
		":irc.test 366 " + nick + " #resumed :End of /NAMES list",
	} {
		msg, err := irc.ParseMessage(line)
		if err != nil {
			t.Fatal(err)
		}
		uc.WriteMessage(msg)
	}
	roundtrip(t, uc)

	type state struct {
		registered             bool
		nick, account, host    string
		messageTags, serverTim bool
		sasl                   string
		casemapping, network   string
		modes                  string
		gotMotd                bool
		channels               []string
		topic                  string
		members                int
		complete               bool
	}
	st := networkState(t, env, func(uc *upstreamConn) state {
		s := state{
			registered:  uc.registered,
			nick:        uc.nick,
			account:     uc.account,
			host:        uc.username + "@" + uc.hostname,
			messageTags: uc.caps.IsEnabled(capMessageTags),
			serverTim:   uc.caps.IsEnabled(capServerTime),
			sasl:        uc.caps.Available["sasl"],
			modes:       string(uc.modes),
			gotMotd:     uc.gotMotd,
		}
		if v := uc.isupport["CASEMAPPING"]; v != nil {
			s.casemapping = *v
		}
		if v := uc.isupport["NETWORK"]; v != nil {
			s.network = *v
		}
		uc.channels.ForEach(func(name string, ch *upstreamChannel) {
			s.channels = append(s.channels, name)
		})
		if ch := uc.channels.Get("#resumed"); ch != nil {
			s.topic = ch.Topic
			s.members = ch.Members.Len()
			s.complete = ch.complete
		}
		return s
	})
	if !st.registered || st.nick != nick || st.account != "acct" || st.host != "ident@hidden.host" {
		t.Errorf("registration state = %+v", st)
	}
	if !st.messageTags || st.serverTim || st.sasl != "PLAIN" {
		t.Errorf("caps state = %+v", st)
	}
	if st.casemapping != "ascii" || st.network != "Resumed" || !st.gotMotd {
		t.Errorf("ISUPPORT state = %+v", st)
	}
	if !strings.Contains(st.modes, "i") || !strings.Contains(st.modes, "w") {
		t.Errorf("user modes = %q", st.modes)
	}
	if len(st.channels) != 1 || st.channels[0] != "#resumed" || st.topic != "the topic" || st.members != 3 || !st.complete {
		t.Errorf("channel state = %+v", st)
	}

	// The client got the buffered lines with their original time, then the
	// channel
	var privmsgs []*irc.Message
	var joined, topic, names bool
	for _, msg := range roundtrip(t, dc) {
		switch msg.Command {
		case "PRIVMSG":
			privmsgs = append(privmsgs, msg)
		case "JOIN":
			joined = joined || msg.Params[0] == "#resumed"
		case irc.RPL_TOPIC:
			topic = msg.Params[2] == "the topic"
		case irc.RPL_NAMREPLY:
			names = strings.Contains(msg.Params[3], "foo")
		}
	}
	if len(privmsgs) != 2 {
		t.Fatalf("client got %d buffered PRIVMSGs, want 2", len(privmsgs))
	}
	for i, wantTime := range []time.Time{t1, t2} {
		if got := privmsgs[i].Tags["time"]; got != xirc.FormatServerTime(wantTime) {
			t.Errorf("buffered message %d time = %q, want %q", i, got, xirc.FormatServerTime(wantTime))
		}
	}
	if !joined || !topic || !names {
		t.Errorf("client channel burst: join=%v topic=%v names=%v", joined, topic, names)
	}

	// Chat history has them at their original time
	dc.WriteMessage(&irc.Message{
		Command: "CHATHISTORY",
		Params:  []string{"BEFORE", "#resumed", "timestamp=" + xirc.FormatServerTime(t1.Add(time.Second)), "10"},
	})
	var history []*irc.Message
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "PRIVMSG" {
			history = append(history, msg)
		}
	}
	if len(history) != 1 || history[0].Params[1] != "while you were away" || history[0].Tags["time"] != xirc.FormatServerTime(t1) {
		t.Errorf("chat history = %v", history)
	}

	// Live traffic flows as usual
	uc.WriteMessage(&irc.Message{Prefix: &irc.Prefix{Name: "foo", User: "f", Host: "host"}, Command: "PRIVMSG", Params: []string{"#resumed", "live"}})
	readAllUntil(t, dc, "live PRIVMSG", func(msg *irc.Message) bool {
		return msg.Command == "PRIVMSG" && msg.Params[1] == "live"
	})
}

func TestEngine_resumeGap(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	dc := createTestDownstream(t, env.srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, env.network)
	roundtrip(t, dc)

	uc := req.reply(t, &engineproto.Reply{OK: true, Resumed: true, State: resumeState(0, true)})
	readAllUntil(t, uc, "NAMES", func(msg *irc.Message) bool { return msg.Command == "NAMES" })

	isGapNotice := func(msg *irc.Message) bool {
		return msg.Command == "NOTICE" && msg.Prefix != nil && msg.Prefix.Name == serviceNick &&
			strings.Contains(msg.Params[1], "may have been missed")
	}
	readAllUntil(t, dc, "gap notice", isGapNotice)

	// A client connecting shortly after is told too
	dc2 := createTestDownstream(t, env.srv)
	defer dc2.Close()
	registerDownstreamConn(t, dc2, env.network)
	found := false
	for _, msg := range roundtrip(t, dc2) {
		found = found || isGapNotice(msg)
	}
	if !found {
		t.Error("second client was not told about the gap")
	}
}

// resumeWithClient resumes a session in state st while a client is
// connected, and returns the commands nubbed sends upstream until (and
// including) the NAMES of the resumed channel.
func resumeWithClient(t *testing.T, st *engineproto.SessionState) []*irc.Message {
	t.Helper()
	env := newEngineTestEnv(t, nil, nil)
	t.Cleanup(env.srv.Shutdown)

	req := env.engine.next(t, engineproto.OpConnect)
	dc := createTestDownstream(t, env.srv)
	t.Cleanup(func() { dc.Close() })
	registerDownstreamConn(t, dc, env.network)
	roundtrip(t, dc)

	uc := req.reply(t, &engineproto.Reply{OK: true, Resumed: true, State: st})
	return readAllUntil(t, uc, "NAMES", func(msg *irc.Message) bool { return msg.Command == "NAMES" })
}

func sentCommand(msgs []*irc.Message, cmd string, params ...string) bool {
	for _, msg := range msgs {
		if msg.Command == cmd && strings.Join(msg.Params, " ") == strings.Join(params, " ") {
			return true
		}
	}
	return false
}

// A session that was auto-away when nubbed restarted is marked back when a
// client is connected (M1).
func TestEngine_resumeRestoresAway(t *testing.T) {
	st := resumeState(0, false)
	away := true
	st.Away = &away
	if sent := resumeWithClient(t, st); !sentCommand(sent, "AWAY") {
		t.Errorf("no AWAY sent to mark the user back, sent: %v", sent)
	}
}

// An engine that does not report the away state gets AWAY either way.
func TestEngine_resumeUnknownAway(t *testing.T) {
	st := resumeState(0, false)
	st.Away = nil
	if sent := resumeWithClient(t, st); !sentCommand(sent, "AWAY") {
		t.Errorf("no AWAY sent with an unknown away state, sent: %v", sent)
	}
}

// A session that is not away is left alone.
func TestEngine_resumeNotAway(t *testing.T) {
	sent := resumeWithClient(t, resumeState(0, false))
	for _, msg := range sent {
		if msg.Command == "AWAY" {
			t.Errorf("unexpected %v", msg)
		}
	}
}

// Capabilities this nubbed wants but the previous one did not request are
// requested on resume (L2).
func TestEngine_resumeRequestsCaps(t *testing.T) {
	st := resumeState(0, false)
	st.CapsAvailable["server-time"] = ""
	if sent := resumeWithClient(t, st); !sentCommand(sent, "CAP", "REQ", "server-time") {
		t.Errorf("server-time not requested on resume, sent: %v", sent)
	}
}

// Monitored targets left by the previous nubbed are cleared before the
// wanted ones are added again (L3).
func TestEngine_resumeClearsMonitor(t *testing.T) {
	st := resumeState(0, false)
	nick := st.Nick
	st.Registration = append(st.Registration, ":irc.test 005 "+nick+" MONITOR=100 :are supported")
	sent := resumeWithClient(t, st)
	clear, add := -1, -1
	for i, msg := range sent {
		if msg.Command != "MONITOR" {
			continue
		}
		if msg.Params[0] == "C" && clear < 0 {
			clear = i
		}
		if msg.Params[0] == "+" && add < 0 {
			add = i
		}
	}
	if clear < 0 {
		t.Fatalf("MONITOR C not sent on resume, sent: %v", sent)
	}
	if add >= 0 && add < clear {
		t.Errorf("MONITOR + sent before MONITOR C: %v", sent)
	}
	if add < 0 {
		t.Errorf("wanted nick not monitored again, sent: %v", sent)
	}
}

const resumeTestPluginName = "test-resume"

// resumeTestPlugin records upstream-connected events and tries to hold joins.
type resumeTestPlugin struct {
	mu      sync.Mutex
	events  []bool // Resumed of each event
	release func()
}

var lastResumeTestPlugin struct {
	sync.Mutex
	p *resumeTestPlugin
}

func init() {
	plugin.Register(func() plugin.Plugin {
		p := &resumeTestPlugin{}
		lastResumeTestPlugin.Lock()
		lastResumeTestPlugin.p = p
		lastResumeTestPlugin.Unlock()
		return p
	})
}

func (p *resumeTestPlugin) Name() string { return resumeTestPluginName }

func (p *resumeTestPlugin) OnUpstreamConnected(ctx context.Context, ev *plugin.ConnEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, ev.Resumed)
	p.release = ev.HoldJoins() // never released
}

func (p *resumeTestPlugin) OnUpstreamDisconnected(context.Context, *plugin.ConnEvent)   {}
func (p *resumeTestPlugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *resumeTestPlugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

func TestEngine_resumePlugins(t *testing.T) {
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: resumeTestPluginName}}, plugin.Options{})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	lastResumeTestPlugin.Lock()
	plug := lastResumeTestPlugin.p
	lastResumeTestPlugin.Unlock()

	env := newEngineTestEnv(t, func(env *engineTestEnv) {
		if err := env.db.StoreChannel(context.Background(), env.network.ID, &database.Channel{Name: "#saved"}); err != nil {
			t.Fatalf("StoreChannel: %v", err)
		}
	}, mgr)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true, Resumed: true, State: resumeState(0, false)})

	// The plugin's hold has no effect: the saved channel is joined at once
	readAllUntil(t, uc, "JOIN #saved", func(msg *irc.Message) bool {
		return msg.Command == "JOIN" && msg.Params[0] == "#saved"
	})

	plug.mu.Lock()
	events := append([]bool(nil), plug.events...)
	plug.mu.Unlock()
	if len(events) != 1 || !events[0] {
		t.Errorf("plugin upstream-connected events (Resumed) = %v, want [true]", events)
	}
}

func TestEngine_shutdownDetaches(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)

	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	env.srv.Shutdown()

	// The stream is closed without a QUIT, and the session is left to the
	// engine
	for {
		msg, err := uc.ReadMessage()
		if err != nil {
			break
		}
		if msg.Command == "QUIT" {
			t.Errorf("nubbed sent QUIT on shutdown")
		}
	}
	env.engine.noRequest(t)
}

func TestEngine_deleteClosesSession(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	u := env.srv.getUser(testUsername)
	if _, err := callUser(context.Background(), u, func(ctx context.Context, u *user) (struct{}, error) {
		return struct{}{}, u.deleteNetwork(ctx, env.network.ID)
	}); err != nil {
		t.Fatalf("deleteNetwork: %v", err)
	}

	closeReq := env.engine.next(t, engineproto.OpClose)
	if want := engineproto.SessionID(env.user.ID, env.network.ID); closeReq.Session != want || closeReq.Quit == "" {
		t.Errorf("close request = %+v, want session %q with a QUIT message", closeReq.Request, want)
	}
	closeReq.reply(t, &engineproto.Reply{OK: true})
}

// Removing upstream-engine with SIGHUP must not orphan the sessions that
// were dialed through it: stopping the network still closes its session.
func TestEngine_deleteClosesSessionAfterEngineRemoved(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	cfg := *env.srv.Config()
	cfg.UpstreamEngine = ""
	env.srv.SetConfig(&cfg)

	u := env.srv.getUser(testUsername)
	if _, err := callUser(context.Background(), u, func(ctx context.Context, u *user) (struct{}, error) {
		return struct{}{}, u.deleteNetwork(ctx, env.network.ID)
	}); err != nil {
		t.Fatalf("deleteNetwork: %v", err)
	}

	closeReq := env.engine.next(t, engineproto.OpClose)
	if want := engineproto.SessionID(env.user.ID, env.network.ID); closeReq.Session != want {
		t.Errorf("close request = %+v, want session %q", closeReq.Request, want)
	}
	closeReq.reply(t, &engineproto.Reply{OK: true})
}

func TestEngine_reconnectClosesSessionFirst(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	u := env.srv.getUser(testUsername)
	if _, err := callUser(context.Background(), u, func(ctx context.Context, u *user) (struct{}, error) {
		n := u.getNetworkByID(env.network.ID)
		record := n.Network
		u.replaceNetwork(ctx, n, &record)
		return struct{}{}, nil
	}); err != nil {
		t.Fatalf("replaceNetwork: %v", err)
	}

	// The old session is closed before the new connection is requested,
	// so that the reconnect is a fresh one
	closeReq := env.engine.next(t, engineproto.OpClose)
	env.engine.noRequest(t)
	closeReq.reply(t, &engineproto.Reply{OK: true})

	req = env.engine.next(t, engineproto.OpConnect)
	uc = req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)
}

func TestShutdownWithoutEngine(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	_, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	srv.Shutdown()

	// As before nubbe-engine: the connection is closed
	for {
		if _, err := uc.ReadMessage(); err != nil {
			break
		}
	}
}

func TestEngine_resumeBufferedPart(t *testing.T) {
	env := newEngineTestEnv(t, func(env *engineTestEnv) {
		if err := env.db.StoreChannel(context.Background(), env.network.ID, &database.Channel{Name: "#saved"}); err != nil {
			t.Fatalf("StoreChannel: %v", err)
		}
	}, nil)
	defer env.srv.Shutdown()

	// The session left #resumed while nubbed was away: the channel is only
	// refreshed once the buffered lines are handled, so it is not
	nick := testUsername + "_"
	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true, Resumed: true, State: resumeState(1, false)},
		":"+nick+"!u@host PART #resumed :bye",
	)
	sent := readAllUntil(t, uc, "JOIN #saved", func(msg *irc.Message) bool { return msg.Command == "JOIN" })
	for _, msg := range sent {
		switch msg.Command {
		case "MODE", "TOPIC", "NAMES":
			t.Errorf("refreshed a channel the session left: %v", msg)
		}
	}
	if last := sent[len(sent)-1]; last.Params[0] != "#saved" {
		t.Errorf("joined %v, want #saved", last.Params[0])
	}
}

// A session that never completed registration used to be resumed as a
// registered connection with an empty nick. nubbed closes it and dials a
// fresh connection instead.
func TestEngine_resumeUnregisteredDialsFresh(t *testing.T) {
	env := newEngineTestEnv(t, nil, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	req.reply(t, &engineproto.Reply{OK: true, Resumed: true, State: &engineproto.SessionState{
		Registration: []string{},
		Channels:     []string{"#chan"},
	}})

	closeReq := env.engine.next(t, engineproto.OpClose)
	if want := engineproto.SessionID(env.user.ID, env.network.ID); closeReq.Session != want {
		t.Errorf("close request session = %q, want %q", closeReq.Session, want)
	}
	closeReq.reply(t, &engineproto.Reply{OK: true})

	req = env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	if nick := networkState(t, env, func(uc *upstreamConn) string { return uc.nick }); nick != testUsername {
		t.Errorf("nick = %q, want %q", nick, testUsername)
	}
}

// TestEngine_retriesWhileEngineIsDown checks that a network retries within
// seconds while nubbe-engine isn't running (as during an engine restart),
// instead of backing off for minutes, and that clients aren't told about an
// outage shorter than engineUnavailableGrace.
func TestEngine_retriesWhileEngineIsDown(t *testing.T) {
	var path string
	env := newEngineTestEnv(t, func(env *engineTestEnv) {
		path = env.engine.path
		env.engine.ln.Close() // removes the socket: the engine is down
	}, nil)
	defer env.srv.Shutdown()

	dc := createTestDownstream(t, env.srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, env.network)

	// Let the first attempts fail, then start the engine.
	time.Sleep(engineRetryDelay + time.Second)
	env.engine = newFakeEngineAt(t, path)
	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true, LocalAddr: "127.0.0.1:40000", RemoteAddr: "127.0.0.1:6667"})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "NOTICE" && strings.Contains(msg.Trailing(), "failed connecting") {
			t.Errorf("client told about a short engine outage: %v", msg)
		}
	}
}

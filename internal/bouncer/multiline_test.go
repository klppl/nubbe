package bouncer

import (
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

func TestParseMultilineLimits(t *testing.T) {
	if got := parseMultilineLimits("max-bytes=40000,max-lines=10"); got != (multilineLimits{40000, 10}) || got.String() != "max-bytes=40000,max-lines=10" {
		t.Errorf("got %+v", got)
	}
	if got := parseMultilineLimits(""); got != (multilineLimits{multilineDefaultMaxBytes, multilineHardMaxLines}) {
		t.Errorf("defaults: got %+v", got)
	}
	if got := parseMultilineLimits("max-bytes=x,max-lines=999999"); got != (multilineLimits{multilineDefaultMaxBytes, multilineHardMaxLines}) {
		t.Errorf("bad values: got %+v", got)
	}
}

func TestParseMultilineGroupTag(t *testing.T) {
	if i, n, g, ok := parseMultilineGroupTag("1/3/ab/c"); !ok || i != 1 || n != 3 || g != "ab/c" {
		t.Errorf("got %v %v %v %v", i, n, g, ok)
	}
	for _, bad := range []string{"", "1/1/x", "a/2/x", "0/0/x", "0/2"} {
		if _, _, _, ok := parseMultilineGroupTag(bad); ok {
			t.Errorf("%q: want invalid", bad)
		}
	}
}

func startMultilineServer(t *testing.T, driver msgstore.Driver, path string, upstreamCaps ...string) (*Server, *database.Network, ircConn) {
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
	registerUpstreamConnCaps(t, uc, upstreamCaps...)
	roundtrip(t, uc)
	return srv, network, uc
}

// describe renders a client's view of a message for comparison.
func describe(msg *irc.Message) string {
	var tags []string
	for _, k := range []string{"msgid", "batch", multilineConcatTag, multilineGroupTag, "label"} {
		if v, ok := msg.Tags[k]; ok {
			tags = append(tags, k+"="+v)
		}
	}
	return strings.Join(tags, ";") + " " + msg.Command + " " + strings.Join(msg.Params, " ")
}

func describeAll(msgs []*irc.Message) []string {
	var out []string
	for _, msg := range msgs {
		out = append(out, describe(msg))
	}
	return out
}

func testMultilineFromUpstream(t *testing.T, driver msgstore.Driver, path string) {
	srv, network, uc := startMultilineServer(t, driver, path, "message-tags", "server-time", "batch", "echo-message", "draft/multiline=max-bytes=100,max-lines=5")

	ml := createTestDownstream(t, srv)
	defer ml.Close()
	registerDownstreamConnCaps(t, ml, network, "message-tags", "server-time", "batch", "draft/multiline", "draft/chathistory")
	roundtrip(t, ml)
	plain := createTestDownstream(t, srv)
	defer plain.Close()
	registerDownstreamConnCaps(t, plain, network, "message-tags", "server-time", "batch", "draft/chathistory")
	roundtrip(t, plain)

	ts := xirc.FormatServerTime(time.Now().Add(-time.Minute))
	foo := &irc.Prefix{Name: "foo", User: "f", Host: "h"}
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"msgid": "ml1", "time": ts}, Prefix: foo, Command: "BATCH", Params: []string{"+b", "draft/multiline", testUsername}})
	for _, line := range []*irc.Message{
		{Tags: irc.Tags{"batch": "b"}, Prefix: foo, Command: "PRIVMSG", Params: []string{testUsername, "hello"}},
		{Tags: irc.Tags{"batch": "b"}, Prefix: foo, Command: "PRIVMSG", Params: []string{testUsername, ""}},
		{Tags: irc.Tags{"batch": "b"}, Prefix: foo, Command: "PRIVMSG", Params: []string{testUsername, "wor"}},
		{Tags: irc.Tags{"batch": "b", multilineConcatTag: ""}, Prefix: foo, Command: "PRIVMSG", Params: []string{testUsername, "ld"}},
	} {
		uc.WriteMessage(line)
	}
	uc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"-b"}})
	roundtrip(t, uc)

	gotML := describeAll(roundtrip(t, ml))
	if len(gotML) != 6 {
		t.Fatalf("multiline client got %q", gotML)
	}
	ref := strings.TrimPrefix(strings.Fields(gotML[0])[2], "+")
	wantML := []string{
		"msgid=ml1 BATCH +" + ref + " draft/multiline " + testUsername,
		"batch=" + ref + " PRIVMSG " + testUsername + " hello",
		"batch=" + ref + " PRIVMSG " + testUsername + " ",
		"batch=" + ref + " PRIVMSG " + testUsername + " wor",
		"batch=" + ref + ";draft/multiline-concat= PRIVMSG " + testUsername + " ld",
		" BATCH -" + ref,
	}
	if !reflect.DeepEqual(gotML, wantML) {
		t.Errorf("multiline client got\n%q\nwant\n%q", gotML, wantML)
	}
	wantPlain := []string{
		"msgid=ml1 PRIVMSG " + testUsername + " hello",
		" PRIVMSG " + testUsername + " wor",
		" PRIVMSG " + testUsername + " ld",
	}
	if got := describeAll(roundtrip(t, plain)); !reflect.DeepEqual(got, wantPlain) {
		t.Errorf("plain client got\n%q\nwant\n%q", got, wantPlain)
	}

	// History regroups the lines for multiline clients.
	ml.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "foo", "*", "10"}})
	hist := roundtrip(t, ml)
	var kinds []string
	for _, msg := range hist {
		if _, ok := msg.Tags[multilineGroupTag]; ok {
			t.Errorf("internal tag leaked: %v", msg)
		}
		if msg.Command == "BATCH" && len(msg.Params) > 1 {
			kinds = append(kinds, msg.Params[1])
		}
	}
	wantKinds := []string{"chathistory", "draft/multiline"}
	if driver == msgstore.DriverFS {
		wantKinds = []string{"chathistory"} // the ZNC log format keeps no tags
	}
	if !reflect.DeepEqual(kinds, wantKinds) {
		t.Errorf("history batches = %q, want %q", kinds, wantKinds)
	}

	var texts []string
	plain.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "foo", "*", "10"}})
	for _, msg := range roundtrip(t, plain) {
		if _, ok := msg.Tags[multilineGroupTag]; ok {
			t.Errorf("internal tag leaked: %v", msg)
		}
		if msg.Command == "PRIVMSG" {
			texts = append(texts, msg.Params[1])
		}
	}
	if !reflect.DeepEqual(texts, []string{"hello", "wor", "ld"}) {
		t.Errorf("plain history = %q", texts)
	}

	if driver == msgstore.DriverDB {
		// A group cut by the limit is sent as plain lines.
		ml.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "foo", "*", "2"}})
		var got []string
		for _, msg := range roundtrip(t, ml) {
			if msg.Command == "BATCH" && len(msg.Params) > 1 && msg.Params[1] == "draft/multiline" {
				t.Errorf("partial group sent as a multiline batch")
			}
			if msg.Command == "PRIVMSG" {
				got = append(got, msg.Params[1])
			}
		}
		if !reflect.DeepEqual(got, []string{"wor", "ld"}) {
			t.Errorf("partial history = %q", got)
		}
	}
}

func TestMultilineFromUpstream(t *testing.T) {
	t.Run("db", func(t *testing.T) { testMultilineFromUpstream(t, msgstore.DriverDB, "") })
	t.Run("fs", func(t *testing.T) { testMultilineFromUpstream(t, msgstore.DriverFS, t.TempDir()) })
}

func TestMultilineToUpstream(t *testing.T) {
	srv, network, uc := startMultilineServer(t, msgstore.DriverDB, "", "message-tags", "server-time", "batch", "echo-message", "labeled-response", "draft/multiline=max-bytes=20,max-lines=3")

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network, "message-tags", "server-time", "batch", "echo-message", "labeled-response", "draft/multiline")
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "CAP" && msg.Params[1] == "NEW" && msg.Params[2] != "draft/multiline=max-bytes=20,max-lines=3" {
			t.Errorf("unexpected CAP NEW: %v", msg)
		}
	}

	dc.WriteMessage(&irc.Message{Tags: irc.Tags{"label": "l1", "+draft/reply": "x"}, Command: "BATCH", Params: []string{"+c", "draft/multiline", "bar"}})
	dc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "c"}, Command: "PRIVMSG", Params: []string{"bar", "one"}})
	dc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "c", multilineConcatTag: ""}, Command: "PRIVMSG", Params: []string{"bar", "two"}})
	dc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"-c"}})
	if got := roundtrip(t, dc); len(got) != 0 {
		t.Fatalf("client got %q before the echo", describeAll(got))
	}

	// The server receives one batch with the client tag and a label.
	open := readAllUntil(t, uc, "BATCH", func(msg *irc.Message) bool { return msg.Command == "BATCH" })
	open = open[len(open)-1:]
	ref := strings.TrimPrefix(open[0].Params[0], "+")
	if open[0].Params[1] != "draft/multiline" || open[0].Params[2] != "bar" || open[0].Tags["+draft/reply"] != "x" || open[0].Tags["label"] == "" {
		t.Fatalf("opening BATCH = %v", open[0])
	}
	got := describeAll(readBatchEnd(t, uc))
	want := []string{
		"batch=" + ref + " PRIVMSG bar one",
		"batch=" + ref + ";draft/multiline-concat= PRIVMSG bar two",
		" BATCH -" + ref,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("server got\n%q\nwant\n%q", got, want)
	}

	// The server echoes it, labeled.
	self := &irc.Prefix{Name: testUsername, User: "u", Host: "h"}
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"label": open[0].Tags["label"], "msgid": "e1"}, Prefix: self, Command: "BATCH", Params: []string{"+e", "draft/multiline", "bar"}})
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "e"}, Prefix: self, Command: "PRIVMSG", Params: []string{"bar", "one"}})
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "e", multilineConcatTag: ""}, Prefix: self, Command: "PRIVMSG", Params: []string{"bar", "two"}})
	uc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"-e"}})
	roundtripNoAway(t, uc)
	var echo []*irc.Message
	for _, msg := range roundtrip(t, dc) {
		if msg.Command != "PING" {
			echo = append(echo, msg)
		}
	}
	if len(echo) != 4 || echo[0].Tags["label"] != "l1" || echo[0].Tags["msgid"] != "e1" || echo[0].Params[1] != "draft/multiline" {
		t.Fatalf("echo = %q", describeAll(echo))
	}

	// Limits and validation.
	for _, tc := range []struct {
		lines []*irc.Message
		code  string
	}{
		{[]*irc.Message{
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"bar", "a"}},
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"bar", "b"}},
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"bar", "c"}},
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"bar", "d"}},
		}, "MULTILINE_MAX_LINES"},
		{[]*irc.Message{
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"bar", strings.Repeat("x", 21)}},
		}, "MULTILINE_MAX_BYTES"},
		{[]*irc.Message{
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"bar", "a"}},
			{Tags: irc.Tags{"batch": "d"}, Command: "NOTICE", Params: []string{"bar", "b"}},
		}, "MULTILINE_INVALID"},
		{[]*irc.Message{
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"baz", "a"}},
		}, "MULTILINE_INVALID_TARGET"},
		{[]*irc.Message{
			{Tags: irc.Tags{"batch": "d"}, Command: "PRIVMSG", Params: []string{"bar", ""}},
		}, "MULTILINE_INVALID"},
	} {
		dc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"+d", "draft/multiline", "bar"}})
		for _, line := range tc.lines {
			dc.WriteMessage(line)
		}
		dc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"-d"}})
		var fails []string
		for _, msg := range roundtrip(t, dc) {
			if msg.Command == "PING" {
				continue
			}
			if msg.Command == "FAIL" {
				fails = append(fails, msg.Params[1])
			} else {
				t.Errorf("%s: unexpected %v", tc.code, msg)
			}
		}
		if !reflect.DeepEqual(fails, []string{tc.code}) {
			t.Errorf("FAILs = %q, want %q", fails, tc.code)
		}
	}
	for _, msg := range roundtripNoAway(t, uc) {
		t.Errorf("invalid batch reached the server: %v", msg)
	}
}

// Without echo-message on the server, Nubbe echoes the batch itself.
func TestMultilineToUpstreamLocalEcho(t *testing.T) {
	srv, network, uc := startMultilineServer(t, msgstore.DriverDB, "", "message-tags", "server-time", "batch", "draft/multiline=max-bytes=100")

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network, "message-tags", "server-time", "batch", "echo-message", "draft/multiline", "draft/chathistory")
	roundtrip(t, dc)
	other := createTestDownstream(t, srv)
	defer other.Close()
	registerDownstreamConnCaps(t, other, network, "message-tags", "server-time", "batch")
	roundtrip(t, other)

	dc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"+c", "draft/multiline", "bar"}})
	dc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "c"}, Command: "PRIVMSG", Params: []string{"bar", "one"}})
	dc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "c"}, Command: "PRIVMSG", Params: []string{"bar", "two"}})
	dc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"-c"}})

	echo := roundtrip(t, dc)
	if len(echo) != 4 || echo[0].Command != "BATCH" || echo[0].Params[1] != "draft/multiline" {
		t.Fatalf("echo = %q", describeAll(echo))
	}
	var texts []string
	for _, msg := range roundtrip(t, other) {
		if msg.Command == "PRIVMSG" {
			texts = append(texts, msg.Command+" "+msg.Params[1])
		}
	}
	if !reflect.DeepEqual(texts, []string{"PRIVMSG one", "PRIVMSG two"}) {
		t.Errorf("other client got %q", texts)
	}
	if got := len(readBatchEnd(t, uc)); got != 4 {
		t.Errorf("server got %d messages, want 4", got)
	}

	dc.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "bar", "*", "10"}})
	n := 0
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "BATCH" && len(msg.Params) > 1 && msg.Params[1] == "draft/multiline" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("history has %d multiline batches, want 1", n)
	}
}

// A server without draft/multiline: the cap isn't offered to clients.
func TestMultilineNotOffered(t *testing.T) {
	srv, network, _ := startMultilineServer(t, msgstore.DriverDB, "", "message-tags", "batch")
	dc := createTestDownstream(t, srv)
	defer dc.Close()
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"LS", "302"}})
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "cap-notify batch draft/multiline"}})
	dc.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	dc.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	dc.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername + "/" + network.Name, "0", "*", testUsername}})
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	deleted := false
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "CAP" && msg.Params[1] == "DEL" && strings.Contains(msg.Params[2], "draft/multiline") {
			deleted = true
		}
	}
	if !deleted {
		t.Error("draft/multiline was not withdrawn after registration")
	}
}

func roundtripNoAway(t *testing.T, c ircConn) []*irc.Message {
	t.Helper()
	var out []*irc.Message
	for _, msg := range roundtrip(t, c) {
		if msg.Command != "AWAY" {
			out = append(out, msg)
		}
	}
	return out
}

// readBatchEnd reads from the fake IRC server's side until a closing BATCH,
// skipping AWAY. Batch lines are paced, so a roundtrip PING (answered on the
// priority lane) can overtake them.
func readBatchEnd(t *testing.T, c ircConn) []*irc.Message {
	t.Helper()
	var out []*irc.Message
	for _, msg := range readAllUntil(t, c, "closing BATCH", func(msg *irc.Message) bool {
		return msg.Command == "BATCH" && strings.HasPrefix(msg.Params[0], "-")
	}) {
		if msg.Command != "AWAY" {
			out = append(out, msg)
		}
	}
	return out
}

package bouncer

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

func TestPlaybackMaskMatch(t *testing.T) {
	for _, tc := range []struct {
		mask, name string
		want       bool
	}{
		{"*", "#chan", true},
		{"#*", "#chan", true},
		{"#*", "nick", false},
		{"#ch?n", "#chan", true},
		{"#c*n", "#chan", true},
		{"#c*x", "#chan", false},
		{"nick", "nick", true},
		{"*k", "nick", true},
		{"", "nick", false},
	} {
		if got := playbackMaskMatch(tc.mask, tc.name); got != tc.want {
			t.Errorf("playbackMaskMatch(%q, %q) = %v", tc.mask, tc.name, got)
		}
	}
}

func TestParsePlaybackTime(t *testing.T) {
	if got, err := parsePlaybackTime("0"); err != nil || !got.IsZero() {
		t.Errorf("0 = %v, %v", got, err)
	}
	got, err := parsePlaybackTime("1700000000.250")
	if err != nil || got.UnixMilli() != 1700000000250 {
		t.Errorf("float = %v, %v", got, err)
	}
	for _, bad := range []string{"x", "-1", "NaN", "Inf"} {
		if _, err := parsePlaybackTime(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func testPlayback(t *testing.T, driver msgstore.Driver, path string) {
	srv, network, uc := startChatHistoryServer(t, driver, path)

	// A client named "phone" sees one message, then goes away.
	dc1 := createTestDownstream(t, srv)
	dc1.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	dc1.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	dc1.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername + "/" + network.Name + "@phone", "0", "*", testUsername}})
	expectMessage(t, dc1, irc.RPL_WELCOME)
	roundtrip(t, dc1)
	dc1.Close()

	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, text := range []string{"one", "two", "three"} {
		uc.WriteMessage(&irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(base.Add(time.Duration(i) * time.Second))},
			Prefix:  &irc.Prefix{Name: "foo", User: "foo", Host: "example.org"},
			Command: "PRIVMSG",
			Params:  []string{testUsername, text},
		})
	}
	roundtrip(t, uc)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"LS", "302"}})
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "znc.in/playback server-time batch"}})
	dc.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	dc.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	dc.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername + "/" + network.Name + "@phone", "0", "*", testUsername}})
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	for {
		msg, err := dc.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if msg.Command == "CAP" && msg.Params[1] == "NAK" {
			t.Fatalf("znc.in/playback refused: %v", msg)
		}
		if msg.Command == irc.RPL_WELCOME {
			break
		}
	}
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "PRIVMSG" {
			t.Fatalf("automatic backlog sent to a znc.in/playback client: %v", msg)
		}
	}

	play := func(args string) []string {
		t.Helper()
		dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"*playback", args}})
		var got []string
		for _, msg := range roundtrip(t, dc) {
			switch {
			case msg.Command == "PRIVMSG" && msg.Prefix.Name == "foo":
				if msg.Tags["time"] == "" || msg.Tags["batch"] == "" {
					t.Errorf("played back message without time or batch: %v", msg)
				}
				got = append(got, msg.Params[1])
			case msg.Command == "PRIVMSG":
				got = append(got, msg.Prefix.Name+": "+msg.Params[1])
			case msg.Command == "BATCH":
			default:
				t.Errorf("unexpected reply to %q: %v", args, msg)
			}
		}
		return got
	}
	ts := func(d time.Duration) string {
		return fmt.Sprintf("%.3f", float64(base.Add(d).UnixMilli())/1000)
	}

	for _, tc := range []struct {
		args string
		want []string
	}{
		{"PLAY * 0", []string{"one", "two", "three"}},
		{"PLAY * " + ts(500*time.Millisecond), []string{"two", "three"}},
		{"PLAY FOO " + ts(-time.Second) + " " + ts(1500*time.Millisecond), []string{"one", "two"}},
		{"PLAY #*,bar 0", nil},
		{"CLEAR *", nil},
	} {
		if got := play(tc.args); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q = %q, want %q", tc.args, got, tc.want)
		}
	}
	if got := play("LIST"); len(got) != 1 || !strings.HasPrefix(got[0], "*playback: foo ") {
		t.Errorf("LIST = %q", got)
	}
	if got := play("PLAY * nope"); len(got) != 1 || !strings.Contains(got[0], "Invalid") {
		t.Errorf("bad timestamp = %q", got)
	}
}

func TestPlayback(t *testing.T) {
	t.Run("db", func(t *testing.T) { testPlayback(t, msgstore.DriverDB, "") })
	t.Run("fs", func(t *testing.T) { testPlayback(t, msgstore.DriverFS, t.TempDir()) })
}

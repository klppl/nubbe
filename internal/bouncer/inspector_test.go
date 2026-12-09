package bouncer

import (
	"context"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/msgstore"
)

func TestTrafficInspector(t *testing.T) {
	srv, network, uc := startChatHistoryServer(t, msgstore.DriverDB, "")
	svc := srv.AdminService()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	if _, err := svc.InspectTraffic(ctx, testUsername, 9999); err != adminapi.ErrNotFound {
		t.Fatalf("unknown network: %v", err)
	}
	lines, err := svc.InspectTraffic(ctx, testUsername, network.ID)
	if err != nil {
		t.Fatal(err)
	}

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network)
	roundtrip(t, dc)
	dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"NickServ", "IDENTIFY hunter2"}})
	readUntil(t, uc, "PRIVMSG to NickServ", func(msg *irc.Message) bool { return msg.Command == "PRIVMSG" }, nil)
	uc.WriteMessage(&irc.Message{Prefix: &irc.Prefix{Name: "NickServ"}, Command: "NOTICE", Params: []string{testUsername, "You are now identified"}})

	want := map[string]bool{
		"downstream in PRIVMSG NickServ :IDENTIFY <redacted>": false,
		"upstream out PRIVMSG NickServ :IDENTIFY <redacted>":  false,
		"upstream in :NickServ NOTICE":                        false,
		"downstream out 001 " + testUsername:                  false,
	}
	timeout := time.After(10 * time.Second)
	for remaining := len(want); remaining > 0; {
		select {
		case l := <-lines:
			if strings.Contains(l.Line, "hunter2") {
				t.Fatalf("credential leaked: %+v", l)
			}
			if l.NetworkID != network.ID {
				t.Fatalf("line from another network: %+v", l)
			}
			for key, seen := range want {
				side, rest, _ := strings.Cut(key, " ")
				dir, text, _ := strings.Cut(rest, " ")
				if !seen && l.Side == side && l.Dir == dir && strings.Contains(l.Line, text) {
					want[key] = true
					remaining--
				}
			}
		case <-timeout:
			t.Fatalf("missing lines: %v", want)
		}
	}

	// Per-user limit.
	for range adminapi.MaxInspectorsPerUser - 1 {
		if _, err := svc.InspectTraffic(ctx, testUsername, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.InspectTraffic(ctx, testUsername, 0); err == nil {
		t.Fatal("inspector limit not enforced")
	}
	cancel()
	for range lines {
	}
	deadline := time.Now().Add(5 * time.Second)
	for srv.inspector.active.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("inspectors still active after cancel: %d", srv.inspector.active.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

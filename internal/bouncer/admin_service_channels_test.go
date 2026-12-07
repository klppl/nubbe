package bouncer

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
)

// expectUpstreamCommand reads messages from c until one with the command cmd
// is received.
func expectUpstreamCommand(t *testing.T, c ircConn, cmd string) *irc.Message {
	t.Helper()
	for {
		msg, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("failed to read IRC message (want %q): %v", cmd, err)
		}
		if msg.Command == cmd {
			return msg
		}
	}
}

func TestAdminService_channelsOffline(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Name: ptr("net"), Addr: ptr("ircs://irc.example.org"), Enabled: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	u := srv.getUser(testUsername)

	if l, err := svc.ListChannels(ctx, testUsername, n.ID); err != nil || len(l) != 0 {
		t.Fatalf("ListChannels on empty network: %v, %v", l, err)
	}

	if err := svc.CreateChannel(ctx, testUsername, n.ID, "#Nubbe", adminapi.ChannelParams{
		Key:           ptr("sekrit"),
		RelayDetached: ptr("message"),
		DetachAfter:   ptr(time.Hour),
	}); err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	if err := svc.CreateChannel(ctx, testUsername, n.ID, "&local", adminapi.ChannelParams{Detached: ptr(true)}); err != nil {
		t.Fatalf("CreateChannel detached: %v", err)
	}

	for _, tc := range []struct {
		name string
		p    adminapi.ChannelParams
		want string
	}{
		{"#nubbe", adminapi.ChannelParams{}, `channel "#nubbe" already exists`},
		{"", adminapi.ChannelParams{}, "invalid channel name: "},
		{"#a,b", adminapi.ChannelParams{}, "invalid channel name: #a,b"},
		{"nubbe", adminapi.ChannelParams{}, "not a channel name: nubbe"},
		{"#x", adminapi.ChannelParams{ReattachOn: ptr("sometimes")}, `unknown filter: "sometimes"`},
		{"#x", adminapi.ChannelParams{DetachAfter: ptr(-time.Second)}, "detach-after must not be negative"},
		{"#x", adminapi.ChannelParams{Key: ptr("a b")}, "invalid channel key"},
	} {
		err := svc.CreateChannel(ctx, testUsername, n.ID, tc.name, tc.p)
		if !errors.Is(err, adminapi.ErrInvalid) || err.Error() != tc.want {
			t.Errorf("CreateChannel(%q): want %q, got %v", tc.name, tc.want, err)
		}
	}

	if err := svc.CreateChannel(ctx, testUsername, n.ID+100, "#x", adminapi.ChannelParams{}); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("CreateChannel on unknown network: want ErrNotFound, got %v", err)
	}

	l, err := svc.ListChannels(ctx, testUsername, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].Name != "&local" || l[1].Name != "#Nubbe" {
		t.Fatalf("ListChannels: %+v", l)
	}
	if !l[0].Detached || l[0].RelayDetached != "default" {
		t.Errorf("&local: %+v", l[0])
	}
	if l[1].Key != "sekrit" || l[1].RelayDetached != "message" || l[1].DetachAfter != time.Hour || l[1].Joined || l[1].Detached {
		t.Errorf("#Nubbe: %+v", l[1])
	}

	// Lookups are casemapped
	ch, err := svc.GetChannel(ctx, testUsername, n.ID, "#nubbe")
	if err != nil || ch.Name != "#Nubbe" {
		t.Fatalf("GetChannel: %+v, %v", ch, err)
	}
	if _, err := svc.GetChannel(ctx, testUsername, n.ID, "#missing"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("GetChannel missing: want ErrNotFound, got %v", err)
	}

	if err := svc.UpdateChannel(ctx, testUsername, n.ID, "#NUBBE", adminapi.ChannelParams{
		Detached:    ptr(true),
		ReattachOn:  ptr("highlight"),
		DetachAfter: ptr(time.Duration(0)),
		Key:         ptr(""),
	}); err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}
	// An invalid update changes nothing
	if err := svc.UpdateChannel(ctx, testUsername, n.ID, "#nubbe", adminapi.ChannelParams{
		Detached: ptr(false),
		DetachOn: ptr("bogus"),
	}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("invalid UpdateChannel: want ErrInvalid, got %v", err)
	}
	ch, err = svc.GetChannel(ctx, testUsername, n.ID, "#nubbe")
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Detached || ch.ReattachOn != "highlight" || ch.DetachAfter != 0 || ch.Key != "" || ch.RelayDetached != "message" || ch.DetachOn != "default" {
		t.Errorf("after update: %+v", ch)
	}

	// Saved to the DB
	stored, err := srv.db.ListChannels(ctx, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(stored, func(ch database.Channel) bool { return ch.Name == "#Nubbe" })
	if i < 0 || !stored[i].Detached || stored[i].ReattachOn != database.FilterHighlight {
		t.Errorf("stored channels: %+v", stored)
	}

	// BouncerServ reports the same state and shares validation
	out, err := runServiceAs(t, srv, u, "channel status -network net")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"&local [disconnected, detached]", "#Nubbe [disconnected, detached]"}
	if !slices.Equal(out, want) {
		t.Errorf("channel status = %q, want %q", out, want)
	}
	_, bsErr := runServiceAs(t, srv, u, "channel update #nubbe/net -detach-on bogus")
	svcErr := svc.UpdateChannel(ctx, testUsername, n.ID, "#nubbe", adminapi.ChannelParams{DetachOn: ptr("bogus")})
	if bsErr == nil || svcErr == nil || bsErr.Error() != svcErr.Error() {
		t.Errorf("errors differ: BouncerServ %v, admin API %v", bsErr, svcErr)
	}
	if _, err := runServiceAs(t, srv, u, "channel update #missing/net -detached true"); err == nil || err.Error() != `unknown channel "#missing"` {
		t.Errorf("BouncerServ update of unknown channel: %v", err)
	}
	if out, err := runServiceAs(t, srv, u, "channel create #bs/net -key k -detached true"); err != nil || out[0] != `created channel "#bs"` {
		t.Fatalf("BouncerServ create: %q, %v", out, err)
	}
	if ch, err := svc.GetChannel(ctx, testUsername, n.ID, "#bs"); err != nil || ch.Key != "k" || !ch.Detached {
		t.Errorf("channel created by BouncerServ: %+v, %v", ch, err)
	}
	if out, err := runServiceAs(t, srv, u, "channel delete #bs/net"); err != nil || out[0] != `deleted channel "#bs"` {
		t.Fatalf("BouncerServ delete: %q, %v", out, err)
	}

	if err := svc.DeleteChannel(ctx, testUsername, n.ID, "#nubbe"); err != nil {
		t.Fatalf("DeleteChannel: %v", err)
	}
	if err := svc.DeleteChannel(ctx, testUsername, n.ID, "#nubbe"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("DeleteChannel twice: want ErrNotFound, got %v", err)
	}
	if l, err := svc.ListChannels(ctx, testUsername, n.ID); err != nil || len(l) != 1 {
		t.Errorf("after delete: %+v, %v", l, err)
	}

	if _, err := svc.ListChannels(ctx, "nobody", n.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("ListChannels unknown user: want ErrNotFound, got %v", err)
	}
}

func TestAdminService_channelsLive(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{
		Name: ptr("testnet"),
		Addr: ptr("irc+insecure://" + ln.Addr().String()),
	})
	if err != nil {
		t.Fatal(err)
	}
	uc := mustAccept(t, ln)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	waitNetwork(t, svc, testUsername, n.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.State == adminapi.Connected
	})

	if err := svc.CreateChannel(ctx, testUsername, n.ID, "#chan", adminapi.ChannelParams{Key: ptr("k")}); err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	msg := expectUpstreamCommand(t, uc, "JOIN")
	if !slices.Equal(msg.Params, []string{"#chan", "k"}) {
		t.Fatalf("JOIN params = %q", msg.Params)
	}

	self := &irc.Prefix{Name: testUsername, User: "user", Host: "host"}
	for _, m := range []*irc.Message{
		{Prefix: self, Command: "JOIN", Params: []string{"#chan"}},
		{Prefix: testServerPrefix, Command: irc.RPL_TOPIC, Params: []string{testUsername, "#chan", "Welcome!"}},
		{Prefix: testServerPrefix, Command: irc.RPL_NAMREPLY, Params: []string{testUsername, "=", "#chan", testUsername + " @alice bob"}},
		{Prefix: testServerPrefix, Command: irc.RPL_ENDOFNAMES, Params: []string{testUsername, "#chan", "End of /NAMES list"}},
	} {
		uc.WriteMessage(m)
	}

	deadline := time.Now().Add(10 * time.Second)
	var ch *adminapi.ChannelStatus
	for {
		ch, err = svc.GetChannel(ctx, testUsername, n.ID, "#CHAN")
		if err != nil {
			t.Fatal(err)
		}
		if ch.Joined && ch.Members == 3 && ch.Topic == "Welcome!" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for live channel state: %+v", ch)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Detach and re-attach live.
	if err := svc.UpdateChannel(ctx, testUsername, n.ID, "#chan", adminapi.ChannelParams{Detached: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if ch, _ := svc.GetChannel(ctx, testUsername, n.ID, "#chan"); !ch.Detached || !ch.Joined {
		t.Errorf("after detach: %+v", ch)
	}
	out, err := runServiceAs(t, srv, srv.getUser(testUsername), "channel status")
	if err != nil || !slices.Equal(out, []string{"#chan/testnet [joined, detached]"}) {
		t.Errorf("channel status = %q, %v", out, err)
	}
	if err := svc.UpdateChannel(ctx, testUsername, n.ID, "#chan", adminapi.ChannelParams{Detached: ptr(false)}); err != nil {
		t.Fatal(err)
	}

	if err := svc.DeleteChannel(ctx, testUsername, n.ID, "#Chan"); err != nil {
		t.Fatalf("DeleteChannel: %v", err)
	}
	msg = expectUpstreamCommand(t, uc, "PART")
	if msg.Params[0] != "#chan" {
		t.Errorf("PART params = %q", msg.Params)
	}
}

func TestAdminService_channelsDBOnlyUser(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	record := database.NewUser("offline")
	if err := srv.db.StoreUser(ctx, record); err != nil {
		t.Fatal(err)
	}
	netRecord := database.NewNetwork("ircs://irc.example.invalid")
	if err := srv.db.StoreNetwork(ctx, record.ID, netRecord); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.StoreChannel(ctx, netRecord.ID, &database.Channel{Name: "#Saved", DetachOn: database.FilterNone}); err != nil {
		t.Fatal(err)
	}

	l, err := svc.ListChannels(ctx, "offline", netRecord.ID)
	if err != nil || len(l) != 1 || l[0].Name != "#Saved" || l[0].DetachOn != "none" {
		t.Fatalf("ListChannels: %+v, %v", l, err)
	}
	if ch, err := svc.GetChannel(ctx, "offline", netRecord.ID, "#saved"); err != nil || ch.Name != "#Saved" {
		t.Errorf("GetChannel: %+v, %v", ch, err)
	}
	if _, err := svc.ListChannels(ctx, "offline", netRecord.ID+1); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("ListChannels on another network: want ErrNotFound, got %v", err)
	}
	err = svc.CreateChannel(ctx, "offline", netRecord.ID, "#new", adminapi.ChannelParams{})
	if !errors.Is(err, adminapi.ErrInvalid) || !strings.Contains(err.Error(), "not loaded") {
		t.Errorf("CreateChannel on offline user: want not loaded error, got %v", err)
	}
}

// Channel commands run through "user run" must not deadlock.
func TestService_channelsNoDeadlock(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	for _, name := range []string{"root", "bob"} {
		if _, err := svc.CreateUser(ctx, name, adminapi.UserParams{Password: ptr("secret"), Admin: ptr(name == "root")}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateNetwork(ctx, "bob", adminapi.NetworkParams{Name: ptr("n"), Addr: ptr("ircs://irc.example.org"), Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	root := srv.getUser("root")
	for _, line := range []string{
		"user run bob channel create #c/n -detach-after 1h",
		"user run bob channel update #c/n -detached true",
		"user run bob channel status",
		"user run bob channel delete #c/n",
	} {
		if _, err := runServiceAs(t, srv, root, line); err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}
}

package highlight_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
	"github.com/klppl/nubbe/plugins/highlight"
)

type sentMessage struct {
	user    string
	network string
	msg     *irc.Message
}

type fakeHost struct {
	plugin.Host // unimplemented platform methods panic
	upstream    []sentMessage
	downstream  []sentMessage
	sendErr     error
	logger      *slog.Logger
}

func (h *fakeHost) SendToUpstream(user, network string, msg *irc.Message) error {
	if h.sendErr != nil {
		return h.sendErr
	}
	h.upstream = append(h.upstream, sentMessage{user: user, network: network, msg: msg.Copy()})
	return nil
}

func (h *fakeHost) SendToDownstreams(user, network string, msg *irc.Message) error {
	if h.sendErr != nil {
		return h.sendErr
	}
	h.downstream = append(h.downstream, sentMessage{user: user, network: network, msg: msg.Copy()})
	return nil
}

func (h *fakeHost) Logger() *slog.Logger {
	return h.logger
}

func TestRegisteredInDefaultRegistry(t *testing.T) {
	if !slices.Contains(plugin.Registered(), "highlight") {
		t.Fatalf("highlight not registered in DefaultRegistry: %v", plugin.Registered())
	}
}

func TestHighlightMatchesCaseInsensitive(t *testing.T) {
	m, err := plugin.NewManager([]plugin.PluginConfig{
		{
			Name: "highlight",
			Config: map[string][]string{
				"keyword": {"Alert", "prod outage"},
			},
		},
	}, plugin.Options{})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	host := &fakeHost{logger: slog.Default()}
	ctx := context.Background()

	orig := irc.MustParseMessage(":bob!b@host PRIVMSG #ops :heads up, ALERT in eu-west")
	ev := &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Msg:     orig,
		Host:    host,
	}

	if got := m.UpstreamMessage(ctx, ev); got != plugin.Continue {
		t.Fatalf("UpstreamMessage = %v, want Continue", got)
	}
	if ev.Msg != orig {
		t.Fatal("highlight unexpectedly copied or replaced ev.Msg")
	}
	if len(host.upstream) != 0 {
		t.Fatalf("unexpected upstream sends: %d", len(host.upstream))
	}
	if len(host.downstream) != 1 {
		t.Fatalf("downstream sends = %d, want 1", len(host.downstream))
	}

	sent := host.downstream[0]
	if sent.user != "alice" || sent.network != "libera" {
		t.Fatalf("sent to (%q, %q), want (alice, libera)", sent.user, sent.network)
	}
	if sent.msg.Command != "NOTICE" {
		t.Fatalf("command = %q, want NOTICE", sent.msg.Command)
	}
	if sent.msg.Prefix == nil || sent.msg.Prefix.Name != "BouncerServ" {
		t.Fatalf("prefix = %v, want BouncerServ", sent.msg.Prefix)
	}
	body := sent.msg.Trailing()
	if !strings.Contains(body, "#ops") || !strings.Contains(body, "bob") || !strings.Contains(body, "Alert") {
		t.Fatalf("unexpected notice text: %q", body)
	}

	// Second keyword also matches, and multiple keyword matches in one message emit a single notice.
	ev2 := &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Msg:     irc.MustParseMessage(":carol!c@host PRIVMSG #ops :PROD OUTAGE and alert"),
		Host:    host,
	}
	m.UpstreamMessage(ctx, ev2)
	if len(host.downstream) != 2 {
		t.Fatalf("downstream sends = %d, want 2 (one notice per matching PRIVMSG)", len(host.downstream))
	}
}

func TestHighlightIgnoresNonMatchingAndNonPrivmsg(t *testing.T) {
	m, err := plugin.NewManager([]plugin.PluginConfig{
		{
			Name:   "highlight",
			Config: map[string][]string{"keyword": {"urgent"}},
		},
	}, plugin.Options{})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	host := &fakeHost{logger: slog.Default()}
	ctx := context.Background()

	cases := []string{
		":bob!b@host PRIVMSG #ops :just chatting",
		":bob!b@host NOTICE #ops :this is urgent",
		":bob!b@host JOIN #urgent",
	}
	for _, raw := range cases {
		ev := &plugin.MessageEvent{
			User:    "alice",
			Network: "libera",
			Msg:     irc.MustParseMessage(raw),
			Host:    host,
		}
		if got := m.UpstreamMessage(ctx, ev); got != plugin.Continue {
			t.Fatalf("%q: got %v, want Continue", raw, got)
		}
	}
	if len(host.downstream) != 0 {
		t.Fatalf("expected 0 downstream notices, got %d", len(host.downstream))
	}
}

func TestHighlightSkipsOwnEchoAndHandlesCTCP(t *testing.T) {
	m, err := plugin.NewManager([]plugin.PluginConfig{
		{
			Name:   "highlight",
			Config: map[string][]string{"keyword": {"urgent", "version", "action"}},
		},
	}, plugin.Options{})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	host := &fakeHost{logger: slog.Default()}
	ctx := context.Background()

	// Own echoed message (case-insensitive nick match), non-ACTION CTCP, and
	// CTCP ACTION verb itself must not trigger highlights.
	skipped := []string{
		":Alice!a@host PRIVMSG #ops :this is urgent",
		":alice!a@host PRIVMSG #ops :\x01ACTION flags urgent issue\x01",
		":bob!b@host PRIVMSG alice :\x01VERSION\x01",
		":bob!b@host PRIVMSG #ops :\x01PING urgent\x01",
		":bob!b@host PRIVMSG #ops :\x01ACTION waves hello\x01",
	}
	for _, raw := range skipped {
		ev := &plugin.MessageEvent{
			User:    "alice",
			Network: "libera",
			Nick:    "alice",
			Msg:     irc.MustParseMessage(raw),
			Host:    host,
		}
		if got := m.UpstreamMessage(ctx, ev); got != plugin.Continue {
			t.Fatalf("%q: got %v, want Continue", raw, got)
		}
	}
	if len(host.downstream) != 0 {
		t.Fatalf("expected 0 downstream notices for own echo and non-ACTION CTCP, got %d: %+v", len(host.downstream), host.downstream)
	}

	// CTCP ACTION from another user matches on its text and strips \x01 framing.
	ev := &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Nick:    "alice",
		Msg:     irc.MustParseMessage(":bob!b@host PRIVMSG #ops :\x01ACTION reports an urgent outage\x01"),
		Host:    host,
	}
	if got := m.UpstreamMessage(ctx, ev); got != plugin.Continue {
		t.Fatalf("ACTION: got %v, want Continue", got)
	}
	if len(host.downstream) != 1 {
		t.Fatalf("downstream sends = %d, want 1", len(host.downstream))
	}
	body := host.downstream[0].msg.Trailing()
	if strings.Contains(body, "\x01") {
		t.Fatalf("ACTION notice leaked raw CTCP bytes: %q", body)
	}
	if !strings.Contains(body, "bob") || !strings.Contains(body, "reports an urgent outage") {
		t.Fatalf("unexpected ACTION notice text: %q", body)
	}
}

func TestHighlightConfigureValidation(t *testing.T) {
	p := highlight.New().(*highlight.Plugin)

	if err := p.Configure(map[string][]string{"unknown": {"x"}}); err == nil {
		t.Fatal("expected error for unknown config key")
	}
	if err := p.Configure(map[string][]string{"keyword": {"   "}}); err == nil {
		t.Fatal("expected error for empty keyword")
	}
	// Empty config is allowed and acts as a no-op.
	if err := p.Configure(map[string][]string{}); err != nil {
		t.Fatalf("empty config failed: %v", err)
	}
}

func TestHighlightLogsSendError(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	p := highlight.New().(*highlight.Plugin)
	if err := p.Configure(map[string][]string{"keyword": {"ping"}}); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	host := &fakeHost{
		sendErr: errors.New("queue full"),
		logger:  logger,
	}
	ev := &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Msg:     irc.MustParseMessage(":bob!b@host PRIVMSG #ops :ping"),
		Host:    host,
	}
	if got := p.OnUpstreamMessage(context.Background(), ev); got != plugin.Continue {
		t.Fatalf("got %v, want Continue", got)
	}
	if !strings.Contains(buf.String(), "queue full") {
		t.Fatalf("expected send error to be logged, got:\n%s", buf.String())
	}
}

func TestServerSettings(t *testing.T) {
	meta, err := plugin.DefaultRegistry.ServerMetadata("highlight")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := plugin.NormalizeServerConfig(meta, map[string][]string{"keyword": {"one\ntwo"}})
	if err != nil || !slices.Equal(cfg["keyword"], []string{"one", "two"}) {
		t.Fatalf("typed keywords = %v, %v", cfg, err)
	}
	plugintest.New(t, highlight.New, cfg)
}

package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

type capturedReq struct {
	ContentType string
	Title       string
	Body        []byte
}

func newCaptureServer(t *testing.T, status int) (*httptest.Server, chan capturedReq) {
	t.Helper()
	ch := make(chan capturedReq, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- capturedReq{
			ContentType: r.Header.Get("Content-Type"),
			Title:       r.Header.Get("Title"),
			Body:        body,
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

func waitReq(t *testing.T, ch <-chan capturedReq) capturedReq {
	t.Helper()
	select {
	case req := <-ch:
		return req
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for webhook HTTP request")
		return capturedReq{}
	}
}

func waitTestNotice(t *testing.T, env *plugintest.Env, user, network string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range env.Backend.Sent() {
			if !s.Upstream && s.User == user && s.Network == network && s.Msg.Command == "NOTICE" {
				return s.Msg.Trailing()
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for async webhook test notice for %s/%s", user, network)
	return ""
}

func assertNoReq(t *testing.T, ch <-chan capturedReq, wait time.Duration) {
	t.Helper()
	select {
	case req := <-ch:
		t.Fatalf("unexpected webhook HTTP request: %s", string(req.Body))
	case <-time.After(wait):
	}
}

func TestRegisteredAndMetadata(t *testing.T) {
	if !slices.Contains(plugin.Registered(), "webhook") {
		t.Fatalf("webhook not registered: %v", plugin.Registered())
	}
	p := New().(*Plugin)
	if p.Name() != "webhook" {
		t.Fatalf("Name() = %q", p.Name())
	}
	if p.Description() == "" {
		t.Fatal("Description() is empty")
	}
	if len(p.Settings()) != 10 {
		t.Fatalf("len(Settings()) = %d, want 10", len(p.Settings()))
	}
}

func TestConfigureValidation(t *testing.T) {
	p := New().(*Plugin)
	if err := p.Configure(map[string][]string{}); err != nil {
		t.Fatalf("empty config failed: %v", err)
	}
	if p.allowPrivate {
		t.Fatal("allowPrivate should default to false")
	}
	if err := p.Configure(map[string][]string{"allow-private-targets": {"true"}}); err != nil {
		t.Fatalf("valid allow-private-targets failed: %v", err)
	}
	if !p.allowPrivate {
		t.Fatal("allowPrivate should be true")
	}
	if err := p.Configure(map[string][]string{"allow-private-targets": {"notabool"}}); err == nil {
		t.Fatal("expected error for invalid bool")
	}
	if err := p.Configure(map[string][]string{"allow-private-targets": {"true", "false"}}); err == nil {
		t.Fatal("expected error for multiple values")
	}
	if err := p.Configure(map[string][]string{"unknown": {"1"}}); err == nil {
		t.Fatal("expected error for unknown config key")
	}
}

func TestPayloadFormats(t *testing.T) {
	srv, reqs := newCaptureServer(t, http.StatusOK)
	env := plugintest.New(t, New, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()

	if err := env.Host.SetSetting(ctx, "alice", "", "url", srv.URL+"/hook"); err != nil {
		t.Fatalf("set url: %v", err)
	}
	env.Connected("alice", "libera", "alice")

	// 1. Generic (default)
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG #ops :hey alice, check this")
	req := waitReq(t, reqs)
	if !strings.HasPrefix(req.ContentType, "application/json") {
		t.Fatalf("generic Content-Type = %q", req.ContentType)
	}
	var gp genericPayload
	if err := json.Unmarshal(req.Body, &gp); err != nil {
		t.Fatalf("unmarshal generic: %v (%s)", err, req.Body)
	}
	if gp.Network != "libera" || gp.Target != "#ops" || gp.Sender != "bob" || gp.Kind != "highlight" || gp.Text != "hey alice, check this" {
		t.Fatalf("unexpected generic payload: %+v", gp)
	}
	if _, err := time.Parse(time.RFC3339, gp.Time); err != nil {
		t.Fatalf("generic time not RFC3339: %q", gp.Time)
	}

	// 2. Discord
	if err := env.Host.SetSetting(ctx, "alice", "", "format", "discord"); err != nil {
		t.Fatalf("set format discord: %v", err)
	}
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :secret pm")
	req = waitReq(t, reqs)
	var dp struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(req.Body, &dp); err != nil {
		t.Fatalf("unmarshal discord: %v", err)
	}
	if !strings.Contains(dp.Content, "PM / libera") || !strings.Contains(dp.Content, "<bob>") || !strings.Contains(dp.Content, "secret pm") {
		t.Fatalf("unexpected discord content: %q", dp.Content)
	}

	// 3. Slack
	if err := env.Host.SetSetting(ctx, "alice", "", "format", "slack"); err != nil {
		t.Fatalf("set format slack: %v", err)
	}
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG #ops :\x01ACTION pokes alice\x01")
	req = waitReq(t, reqs)
	var sp struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(req.Body, &sp); err != nil {
		t.Fatalf("unmarshal slack: %v", err)
	}
	if !strings.Contains(sp.Text, "#ops / libera") || !strings.Contains(sp.Text, "* bob pokes alice") {
		t.Fatalf("unexpected slack text: %q", sp.Text)
	}

	// 4. ntfy
	if err := env.Host.SetSetting(ctx, "alice", "", "format", "ntfy"); err != nil {
		t.Fatalf("set format ntfy: %v", err)
	}
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG #ops :alice: deploy done")
	req = waitReq(t, reqs)
	if !strings.HasPrefix(req.ContentType, "text/plain") {
		t.Fatalf("ntfy Content-Type = %q", req.ContentType)
	}
	if !strings.Contains(req.Title, "#ops") || !strings.Contains(req.Title, "libera") {
		t.Fatalf("ntfy Title = %q", req.Title)
	}
	if string(req.Body) != "<bob> alice: deploy done" {
		t.Fatalf("ntfy body = %q", string(req.Body))
	}
}

func TestDiscordAllowedMentionsAndSlackEscaping(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	// Discord must disable all mention parsing via allowed_mentions.parse: [].
	discordBody, _, _, err := formatPayload(deliveryJob{
		network: "libera",
		target:  "#ops",
		sender:  "bob",
		text:    "alice: @everyone @here <@&12345>",
		kind:    "highlight",
		at:      now,
		format:  "discord",
	})
	if err != nil {
		t.Fatalf("formatPayload(discord): %v", err)
	}
	var dp map[string]any
	if err := json.Unmarshal(discordBody, &dp); err != nil {
		t.Fatalf("unmarshal discord: %v", err)
	}
	am, ok := dp["allowed_mentions"].(map[string]any)
	if !ok {
		t.Fatalf("discord payload missing allowed_mentions: %s", discordBody)
	}
	parseVal, exists := am["parse"]
	if !exists {
		t.Fatalf("discord allowed_mentions missing parse: %s", discordBody)
	}
	parseSlice, ok := parseVal.([]any)
	if !ok || len(parseSlice) != 0 {
		t.Fatalf("discord allowed_mentions.parse = %#v, want empty JSON array []", parseVal)
	}

	// Slack must escape &, <, > so IRC text cannot inject <!channel> or spoofed links.
	slackBody, _, _, err := formatPayload(deliveryJob{
		network: "libera",
		target:  "#ops",
		sender:  "bob",
		text:    "alice: <!channel> <!here> <https://evil.example|click> a & b",
		kind:    "highlight",
		at:      now,
		format:  "slack",
	})
	if err != nil {
		t.Fatalf("formatPayload(slack): %v", err)
	}
	var sp struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(slackBody, &sp); err != nil {
		t.Fatalf("unmarshal slack: %v", err)
	}
	if strings.ContainsAny(sp.Text, "<>") {
		t.Fatalf("slack text still contains raw angle brackets: %q", sp.Text)
	}
	for _, want := range []string{
		"&lt;bob&gt;",
		"&lt;!channel&gt;",
		"&lt;!here&gt;",
		"&lt;https://evil.example|click&gt;",
		"a &amp; b",
	} {
		if !strings.Contains(sp.Text, want) {
			t.Fatalf("slack text %q missing escaped %q", sp.Text, want)
		}
	}
}

func TestHighlightAndFilteringSemantics(t *testing.T) {
	srv, reqs := newCaptureServer(t, http.StatusOK)
	env := plugintest.New(t, New, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()

	_ = env.Host.SetSetting(ctx, "alice", "", "url", srv.URL)
	_ = env.Host.SetSetting(ctx, "alice", "", "keywords", "prod outage\nalert")
	env.Connected("alice", "libera", "[alex]")

	// Should NOT trigger:
	// - substring match (not word boundary)
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG #dev :alerting everyone")
	// - own message (self-echo)
	env.Upstream("alice", "libera", ":[alex]!a@host PRIVMSG #dev :alert [alex]")
	// - non-ACTION CTCP
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG [alex] :\x01VERSION\x01")
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG #dev :\x01PING [alex]\x01")
	// - server notice (no user/host)
	env.Upstream("alice", "libera", ":irc.libera.chat NOTICE [alex] :*** Looking up hostname")
	env.Upstream("alice", "libera", ":nubbe-test-server NOTICE [alex] :server info")
	// - service notice
	env.Upstream("alice", "libera", ":NickServ!NickServ@services.libera.chat NOTICE [alex] :This nick is registered")
	// - broadcast target
	env.Upstream("alice", "libera", ":oper!o@host NOTICE $* :global alert")

	assertNoReq(t, reqs, 80*time.Millisecond)

	// Should trigger: nick with regex metacharacters + mIRC bold/color codes.
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG #dev :yo \x0304[ALEX]\x0f, check logs")
	req := waitReq(t, reqs)
	var gp genericPayload
	_ = json.Unmarshal(req.Body, &gp)
	if gp.Kind != "highlight" || gp.Sender != "bob" {
		t.Fatalf("unexpected nick highlight: %+v", gp)
	}

	// Track NICK change: own nick changes to "alex2".
	env.Upstream("alice", "libera", ":[alex]!a@host NICK :alex2")
	// Another user changing nick shouldn't affect us.
	env.Upstream("alice", "libera", ":bob!b@host NICK :bobby")

	// Old nick no longer highlights; new nick does.
	env.Upstream("alice", "libera", ":bobby!b@host PRIVMSG #dev :hey [alex]")
	assertNoReq(t, reqs, 60*time.Millisecond)

	env.Upstream("alice", "libera", ":bobby!b@host PRIVMSG #dev :hey alex2!")
	req = waitReq(t, reqs)
	_ = json.Unmarshal(req.Body, &gp)
	if gp.Kind != "highlight" || gp.Sender != "bobby" {
		t.Fatalf("unexpected post-NICK highlight: %+v", gp)
	}

	// Multi-word keyword match.
	env.Upstream("alice", "libera", ":carol!c@host PRIVMSG #ops :we have a PROD OUTAGE right now")
	req = waitReq(t, reqs)
	_ = json.Unmarshal(req.Body, &gp)
	if gp.Kind != "highlight" || gp.Sender != "carol" {
		t.Fatalf("unexpected keyword highlight: %+v", gp)
	}

	// Private NOTICE from real user (not service/server) triggers private notification.
	env.Upstream("alice", "libera", ":carol!c@host NOTICE alex2 :heads up")
	req = waitReq(t, reqs)
	_ = json.Unmarshal(req.Body, &gp)
	if gp.Kind != "private" || gp.Sender != "carol" {
		t.Fatalf("unexpected private notice: %+v", gp)
	}

	// Detached vs always check.
	env.Backend.ClientCounts["alice/libera"] = 1
	env.Upstream("alice", "libera", ":carol!c@host PRIVMSG #ops :alex2 while attached")
	assertNoReq(t, reqs, 60*time.Millisecond)

	_ = env.Host.SetSetting(ctx, "alice", "", "when", "always")
	env.Upstream("alice", "libera", ":carol!c@host PRIVMSG #ops :alex2 always")
	req = waitReq(t, reqs)
	_ = json.Unmarshal(req.Body, &gp)
	if gp.Text != "alex2 always" {
		t.Fatalf("unexpected when=always payload: %+v", gp)
	}

	// Disabling highlights and private toggles.
	_ = env.Host.SetSetting(ctx, "alice", "", "highlights", "false")
	env.Upstream("alice", "libera", ":carol!c@host PRIVMSG #ops :alex2 ignored")
	assertNoReq(t, reqs, 60*time.Millisecond)

	_ = env.Host.SetSetting(ctx, "alice", "", "private", "false")
	env.Upstream("alice", "libera", ":carol!c@host PRIVMSG alex2 :pm ignored")
	assertNoReq(t, reqs, 60*time.Millisecond)
}

func TestSSRFProtection(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"127.255.255.254",
		"::1",
		"::ffff:127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.10",
		"fc00::1",
		"fd12:3456::1",
		"169.254.169.254",
		"fe80::1",
		"0.0.0.0",
		"::",
		"224.0.0.1",
		"ff02::1",
		"100.64.0.1",
		"::ffff:10.0.0.5",
	}
	for _, s := range blocked {
		ip := netip.MustParseAddr(s)
		if !isBlockedIP(ip) {
			t.Errorf("isBlockedIP(%s) = false, want true", s)
		}
	}

	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"93.184.216.34",
		"2606:4700:4700::1111",
	}
	for _, s := range allowed {
		ip := netip.MustParseAddr(s)
		if isBlockedIP(ip) {
			t.Errorf("isBlockedIP(%s) = true, want false", s)
		}
	}

	// Dial-time refusal against a real local httptest server when allow-private-targets is false (default).
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	secretURL := srv.URL + "/super-secret-token-xyz"
	env := plugintest.New(t, New, nil) // default: allow-private-targets = false
	ctx := context.Background()
	_ = env.Host.SetSetting(ctx, "alice", "", "url", secretURL)

	replies, err := env.Command("alice", "libera", false, "webhook", "test")
	if err != nil {
		t.Fatalf("webhook test returned error: %v", err)
	}
	notice := waitTestNotice(t, env, "alice", "libera")
	joined := strings.Join(append(replies, notice), "\n")
	if !strings.Contains(notice, "disallowed") {
		t.Fatalf("expected SSRF refusal notice, got: %q", notice)
	}
	if strings.Contains(joined, "super-secret-token-xyz") || strings.Contains(joined, srv.URL) {
		t.Fatalf("reply leaked secret URL: %q", joined)
	}
	if hits.Load() != 0 {
		t.Fatalf("local server received %d requests despite SSRF protection", hits.Load())
	}

	// Non-HTTP scheme is refused.
	_ = env.Host.SetSetting(ctx, "alice", "", "url", "file:///etc/passwd")
	replies, _ = env.Command("alice", "libera", false, "webhook", "test")
	joined = strings.Join(replies, "\n")
	if !strings.Contains(joined, "http or https") || strings.Contains(joined, "/etc/passwd") {
		t.Fatalf("unexpected scheme refusal reply: %q", joined)
	}
}

type fakeResolver struct {
	ips []netip.Addr
}

func (f fakeResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return f.ips, nil
}

func TestSSRFDNSResolutionRefusal(t *testing.T) {
	// Hostname looks public, but DNS resolves to metadata IP 169.254.169.254.
	client := newHTTPClient(false, 2*time.Second, fakeResolver{
		ips: []netip.Addr{netip.MustParseAddr("169.254.169.254")},
	})
	req, _ := http.NewRequest(http.MethodPost, "https://public.example.com/secret-path", strings.NewReader("{}"))
	_, err := client.Do(req)
	if err == nil {
		t.Fatal("expected dial-time SSRF refusal for DNS resolving to link-local")
	}
	if !isSSRFError(err) {
		t.Fatalf("expected ssrfError, got %T: %v", err, err)
	}
	sanitized := sanitizeErr(err, "https://public.example.com/secret-path")
	if strings.Contains(sanitized, "secret-path") || strings.Contains(sanitized, "public.example.com") {
		t.Fatalf("sanitized error leaked URL: %q", sanitized)
	}
}

func TestSSRFExtendedPrefixesAndHeaderSanitization(t *testing.T) {
	blocked := []string{
		"0.1.2.3",
		"0.255.255.254",
		"64:ff9b::169.254.169.254",
		"64:ff9b::127.0.0.1",
		"64:ff9b:1::10.0.0.1",
		"2002:7f00:0001::1",
		"2001:0000:4136:e378:8000:63bf:3fff:fdd2",
		"192.0.2.1",
		"198.51.100.42",
		"203.0.113.9",
		"2001:db8::1",
		"3fff::1",
	}
	for _, s := range blocked {
		ip := netip.MustParseAddr(s)
		if !isBlockedIP(ip) {
			t.Errorf("isBlockedIP(%s) = false, want true", s)
		}
	}

	// sanitizeHeader must strip all C0 controls (0x00..0x1f) and 0x7f.
	raw := "Highlight in #\x02bold\x0304chan\x00\x07\x1b\x7f\r\n(libera)\t!"
	got := sanitizeHeader(raw)
	for i := 0; i < len(got); i++ {
		if got[i] < 0x20 || got[i] == 0x7f {
			t.Fatalf("sanitizeHeader(%q) left control byte 0x%02x in %q", raw, got[i], got)
		}
	}
	if !strings.Contains(got, "#bold04chan") || !strings.Contains(got, "(libera)") {
		t.Fatalf("sanitizeHeader(%q) = %q, unexpected text", raw, got)
	}
}

func TestWebhookTestCommandSuccessAndNoSecretLeak(t *testing.T) {
	var logBuf bytes.Buffer
	var statusCode atomic.Int32
	statusCode.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(statusCode.Load()))
	}))
	defer srv.Close()

	env := plugintest.New(t, New, map[string][]string{"allow-private-targets": {"true"}})
	env.Backend.Log = slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := context.Background()

	// Unconfigured URL.
	replies, err := env.Command("alice", "libera", false, "webhook", "test")
	if err != nil {
		t.Fatalf("command err: %v", err)
	}
	if !strings.Contains(strings.Join(replies, "\n"), "no URL configured") {
		t.Fatalf("unexpected unconfigured reply: %v", replies)
	}

	secretURL := srv.URL + "/api/webhooks/12345/TOP_SECRET_TOKEN?key=MY_SECRET"
	_ = env.Host.SetSetting(ctx, "alice", "", "url", secretURL)

	// Success.
	replies, err = env.Command("alice", "libera", false, "webhook", "test")
	if err != nil {
		t.Fatalf("command err: %v", err)
	}
	notice := waitTestNotice(t, env, "alice", "libera")
	joined := strings.Join(append(replies, notice), "\n")
	if !strings.Contains(notice, "delivered (HTTP 200)") {
		t.Fatalf("expected success notice, got: %q", notice)
	}
	if strings.Contains(joined, "TOP_SECRET_TOKEN") || strings.Contains(joined, "MY_SECRET") || strings.Contains(joined, srv.URL) {
		t.Fatalf("success reply leaked URL: %q", joined)
	}

	// Failure (HTTP 502).
	statusCode.Store(http.StatusBadGateway)
	replies, _ = env.Command("alice", "libera", false, "webhook", "test")
	notice = waitTestNotice(t, env, "alice", "libera")
	joined = strings.Join(append(replies, notice), "\n")
	if !strings.Contains(notice, "failed") || !strings.Contains(notice, "502") {
		t.Fatalf("expected 502 failure notice, got: %q", notice)
	}
	if strings.Contains(joined, "TOP_SECRET_TOKEN") || strings.Contains(joined, "MY_SECRET") || strings.Contains(joined, srv.URL) {
		t.Fatalf("failure reply leaked URL: %q", joined)
	}

	// Also verify background delivery failure logs never leak URL.
	env.Connected("alice", "libera", "alice")
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :trigger log")
	// Give worker a moment to try; closed server causes fast transport error too.
	srv.Close()
	replies, _ = env.Command("alice", "libera", false, "webhook", "test")
	notice = waitTestNotice(t, env, "alice", "libera")
	joined = strings.Join(append(replies, notice), "\n")
	if strings.Contains(joined, "TOP_SECRET_TOKEN") || strings.Contains(joined, "MY_SECRET") || strings.Contains(joined, srv.URL) {
		t.Fatalf("transport error reply leaked URL: %q", joined)
	}
	if strings.Contains(logBuf.String(), "TOP_SECRET_TOKEN") || strings.Contains(logBuf.String(), "MY_SECRET") {
		t.Fatalf("logs leaked secret URL: %s", logBuf.String())
	}
}

func TestWebhookTestCommandIsNonBlocking(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		srv.Close()
	}()

	env := plugintest.New(t, New, map[string][]string{"allow-private-targets": {"true"}})
	_ = env.Host.SetSetting(context.Background(), "alice", "", "url", srv.URL+"/hook")

	cmdDone := make(chan []string, 1)
	go func() {
		replies, err := env.Command("alice", "libera", false, "webhook", "test")
		if err != nil {
			t.Errorf("webhook test error: %v", err)
		}
		cmdDone <- replies
	}()

	select {
	case <-cmdDone:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("webhook test blocked the command handler waiting for HTTP delivery")
	}

	// Wait until the background request reaches the server, then let it finish.
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background webhook test request never started")
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range env.Backend.Sent() {
			if !s.Upstream && s.User == "alice" && s.Network == "libera" &&
				s.Msg.Command == "NOTICE" && strings.Contains(s.Msg.Trailing(), "delivered (HTTP 200)") {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for async webhook test completion notice")
}

func TestRetriesWithBackoff(t *testing.T) {
	var attempts atomic.Int32
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		select {
		case done <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.retryBackoffs = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
		return p
	}
	env := plugintest.New(t, factory, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()
	_ = env.Host.SetSetting(ctx, "alice", "", "url", srv.URL)
	env.Connected("alice", "libera", "alice")

	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :retry me")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for retry success (attempts=%d)", attempts.Load())
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}

	// 400 Bad Request must NOT be retried.
	var badAttempts atomic.Int32
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badAttempts.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer badSrv.Close()

	_ = env.Host.SetSetting(ctx, "alice", "", "url", badSrv.URL)
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :do not retry 400")
	time.Sleep(80 * time.Millisecond)
	if got := badAttempts.Load(); got != 1 {
		t.Fatalf("400 attempts = %d, want 1 (no retries)", got)
	}
}

func TestRateLimitAndCoalescing(t *testing.T) {
	var mu sync.Mutex
	var gotAlice []genericPayload
	var gotBob []genericPayload
	aliceSummary := make(chan genericPayload, 1)
	bobGot := make(chan genericPayload, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var gp genericPayload
		_ = json.Unmarshal(body, &gp)
		mu.Lock()
		if r.URL.Path == "/alice" {
			gotAlice = append(gotAlice, gp)
			if gp.Kind == "summary" {
				select {
				case aliceSummary <- gp:
				default:
				}
			}
		} else if r.URL.Path == "/bob" {
			gotBob = append(gotBob, gp)
			select {
			case bobGot <- gp:
			default:
			}
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.rateLimit = 2
		p.rateWindow = 80 * time.Millisecond
		return p
	}
	env := plugintest.New(t, factory, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()
	_ = env.Host.SetSetting(ctx, "alice", "", "url", srv.URL+"/alice")
	_ = env.Host.SetSetting(ctx, "bob", "", "url", srv.URL+"/bob")
	env.Connected("alice", "libera", "alice")
	env.Connected("bob", "libera", "bob")

	// Send 5 messages to alice: 2 immediate, 3 coalesced into one "3 more messages" notice.
	for i := 0; i < 5; i++ {
		env.Upstream("alice", "libera", ":carol!c@host PRIVMSG alice :msg")
	}
	// Send 1 message to bob: must not be affected by alice's rate limit.
	env.Upstream("bob", "libera", ":carol!c@host PRIVMSG bob :hi bob")

	select {
	case gp := <-bobGot:
		if gp.Text != "hi bob" {
			t.Fatalf("bob got %+v", gp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bob's delivery")
	}

	select {
	case summary := <-aliceSummary:
		if summary.Text != "3 more messages" {
			t.Fatalf("summary text = %q, want \"3 more messages\"", summary.Text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for alice coalesced summary")
	}

	mu.Lock()
	aliceCount := len(gotAlice)
	mu.Unlock()
	if aliceCount != 3 {
		t.Fatalf("alice received %d webhooks (want 2 normal + 1 coalesced summary)", aliceCount)
	}
}

func TestBoundedQueueDropsWhenFull(t *testing.T) {
	// Do not start a worker (test Plugin directly before Init) so the queue stays full.
	p := New().(*Plugin)
	p.queueSize = 2
	p.queue = make(chan deliveryJob, 2)

	b := plugintest.NewBackend()
	reg := plugin.NewRegistry()
	reg.Register(func() plugin.Plugin { return p })
	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "webhook", Config: map[string][]string{"allow-private-targets": {"true"}}},
	}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	mgr.SetBackend(b)
	host := mgr.HostFor("webhook")
	_ = host.SetSetting(context.Background(), "alice", "", "url", "http://127.0.0.1:1/hook")

	mgr.UpstreamConnected(context.Background(), &plugin.ConnEvent{User: "alice", Network: "libera", Nick: "alice"})

	// Enqueue 5 messages into a queue of capacity 2 without a consumer: must not block, drops 3.
	for i := 0; i < 5; i++ {
		p.enqueue(deliveryJob{user: "alice", network: "libera", text: "hi", url: "http://127.0.0.1:1/hook"}, host)
	}
	if got := p.Dropped(); got != 3 {
		t.Fatalf("Dropped() = %d, want 3", got)
	}
}

func TestPanelsAndActions(t *testing.T) {
	var statusCode atomic.Int32
	statusCode.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(statusCode.Load()))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 7, 17, 0, 0, 0, time.UTC)
	var p *Plugin
	factory := func() plugin.Plugin {
		p = New().(*Plugin)
		p.rateLimit = 1
		p.rateWindow = time.Minute
		p.nowFn = func() time.Time { return now }
		return p
	}
	env := plugintest.New(t, factory, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()
	aliceReq := plugin.UIRequest{Scope: plugin.ScopeUser, User: "alice"}

	// Network scope returns routes and headers panels and actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeNetwork, User: "alice", Network: "libera"}); err != nil || len(panels) != 2 || len(actions) != 5 {
		t.Fatalf("network UI = %v, %v, %v", panels, actions, err)
	}

	// Initial empty counters and user headers panel.
	panels, actions, err := env.Manager.PluginUI(ctx, pluginName, aliceReq)
	if err != nil || len(panels) != 2 || panels[0].Title != "Delivery" || panels[1].Key != "headers" || len(actions) != 3 || actions[0].Key != "test" {
		t.Fatalf("initial UI = %+v, %+v, %v", panels, actions, err)
	}
	if got := panels[0].Rows[0].Cells; !slices.Equal(got, []string{"0", "0", "0", "0", "—", "—"}) {
		t.Fatalf("initial row = %v", got)
	}

	// Test action fails without URL configured.
	if _, err := env.Manager.RunAction(ctx, pluginName, "test", aliceReq); err == nil {
		t.Fatal("test action without URL succeeded")
	}

	secretURL := srv.URL + "/hooks/SECRET_TOKEN_XYZ?token=SUPER_SECRET"
	_ = env.Host.SetSetting(ctx, "alice", "", "url", secretURL)

	// Successful test notification increments Sent and never leaks URL.
	res, err := env.Manager.RunAction(ctx, pluginName, "test", aliceReq)
	if err != nil || !strings.Contains(res.Message, "HTTP 200") {
		t.Fatalf("test action = %v, %v", res, err)
	}
	if strings.Contains(res.Message, "SECRET_TOKEN_XYZ") || strings.Contains(res.Message, "SUPER_SECRET") || strings.Contains(res.Message, srv.URL) {
		t.Fatalf("action message leaked URL: %q", res.Message)
	}

	// Failing test notification increments Failed, records sanitized error, never leaks URL.
	statusCode.Store(http.StatusBadGateway)
	if _, err := env.Manager.RunAction(ctx, pluginName, "test", aliceReq); err == nil {
		t.Fatal("test action on 502 succeeded")
	} else if strings.Contains(err.Error(), "SECRET_TOKEN_XYZ") || strings.Contains(err.Error(), "SUPER_SECRET") || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("error leaked URL: %q", err)
	}

	// Also test transport error (closed server) does not leak URL into panel cells.
	srv.Close()
	if _, err := env.Manager.RunAction(ctx, pluginName, "test", aliceReq); err == nil {
		t.Fatal("test action on closed server succeeded")
	}

	// Record a dropped and rate-limited event for alice.
	p.recordDropped("alice")
	p.recordRateLimited("alice")

	panels, _, err = env.Manager.PluginUI(ctx, pluginName, aliceReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	cells := panels[0].Rows[0].Cells
	for _, cell := range cells {
		if strings.Contains(cell, "SECRET_TOKEN_XYZ") || strings.Contains(cell, "SUPER_SECRET") || strings.Contains(cell, srv.URL) {
			t.Fatalf("panel cell leaked webhook URL: %q", cell)
		}
	}
	if cells[0] != "1" || cells[1] != "2" || cells[2] != "1" || cells[3] != "1" || cells[4] != "2026-12-07T17:00:00Z" || cells[5] == "—" {
		t.Fatalf("delivery row = %v", cells)
	}

	// Bob's panel is isolated from alice's counters and errors.
	bobPanels, _, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeUser, User: "bob"})
	if err != nil {
		t.Fatalf("bob PluginUI: %v", err)
	}
	if got := bobPanels[0].Rows[0].Cells; !slices.Equal(got, []string{"0", "0", "0", "0", "—", "—"}) {
		t.Fatalf("bob row = %v", got)
	}
}

func TestServerSettings(t *testing.T) {
	meta, err := plugin.DefaultRegistry.ServerMetadata("webhook")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := plugin.NormalizeServerConfig(meta, map[string][]string{"allow-private-targets": {"1"}})
	if err != nil || !slices.Equal(cfg["allow-private-targets"], []string{"true"}) {
		t.Fatalf("typed options = %v, %v", cfg, err)
	}
	plugintest.New(t, New, cfg)
}

func TestLiveLoadedWithoutReconnect(t *testing.T) {
	srv, reqs := newCaptureServer(t, http.StatusOK)
	env := plugintest.New(t, New, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()

	_ = env.Host.SetSetting(ctx, "alice", "", "url", srv.URL+"/hook")
	// Note: intentionally no env.Connected call to simulate a live-loaded/reconfigured plugin.

	dispatch := func(nick, line string) {
		ev := &plugin.MessageEvent{
			User:    "alice",
			Network: "libera",
			Nick:    nick,
			Msg:     irc.MustParseMessage(line),
		}
		env.Manager.UpstreamMessage(ctx, ev)
	}

	// Self-echo must be filtered using ev.Nick.
	dispatch("alice", ":alice!a@host PRIVMSG #ops :hey alice")
	assertNoReq(t, reqs, 60*time.Millisecond)

	// Private message must be classified as private using ev.Nick.
	dispatch("alice", ":bob!b@host PRIVMSG alice :hello pm")
	req := waitReq(t, reqs)
	var gp genericPayload
	if err := json.Unmarshal(req.Body, &gp); err != nil {
		t.Fatalf("unmarshal pm: %v", err)
	}
	if gp.Kind != "private" || gp.Text != "hello pm" {
		t.Fatalf("pm payload = %+v, want kind=private", gp)
	}

	// Channel highlight must match ev.Nick.
	dispatch("alice", ":bob!b@host PRIVMSG #ops :ping alice")
	req = waitReq(t, reqs)
	if err := json.Unmarshal(req.Body, &gp); err != nil {
		t.Fatalf("unmarshal highlight: %v", err)
	}
	if gp.Kind != "highlight" || gp.Text != "ping alice" {
		t.Fatalf("highlight payload = %+v, want kind=highlight", gp)
	}

	// Fallback to Host.UpstreamNick when ev.Nick is empty.
	env.Backend.UpstreamNicks["alice/oftc"] = "alice_oftc"
	env.Upstream("alice", "oftc", ":bob!b@host PRIVMSG alice_oftc :pm via host")
	req = waitReq(t, reqs)
	if err := json.Unmarshal(req.Body, &gp); err != nil {
		t.Fatalf("unmarshal host pm: %v", err)
	}
	if gp.Kind != "private" || gp.Network != "oftc" {
		t.Fatalf("host pm payload = %+v, want kind=private network=oftc", gp)
	}
}

func TestRateLimitSummaryDeliveredWhenEnabledPerNetwork(t *testing.T) {
	summaryCh := make(chan genericPayload, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var gp genericPayload
		_ = json.Unmarshal(body, &gp)
		if gp.Kind == "summary" {
			select {
			case summaryCh <- gp:
			default:
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.rateLimit = 2
		p.rateWindow = 60 * time.Millisecond
		return p
	}
	env := plugintest.New(t, factory, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()

	// Disable globally, enable only on "work".
	if err := env.Host.SetSetting(ctx, "alice", "", plugin.EnabledKey, "false"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "work", plugin.EnabledKey, "true"); err != nil {
		t.Fatal(err)
	}
	_ = env.Host.SetSetting(ctx, "alice", "", "url", srv.URL)
	env.Connected("alice", "work", "alice")

	for i := 0; i < 4; i++ {
		env.Upstream("alice", "work", ":bob!b@host PRIVMSG alice :hello")
	}

	select {
	case gp := <-summaryCh:
		if gp.Text != "2 more messages" || gp.Network != "work" {
			t.Fatalf("summary = %+v, want text='2 more messages' network='work'", gp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for per-network coalesced summary")
	}
}

func TestSlowUserDoesNotStarveOtherUsers(t *testing.T) {
	slowEntered := make(chan struct{}, 1)
	slowUnblock := make(chan struct{})
	fastGot := make(chan genericPayload, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			select {
			case slowEntered <- struct{}{}:
			default:
			}
			select {
			case <-slowUnblock:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var gp genericPayload
		_ = json.Unmarshal(body, &gp)
		select {
		case fastGot <- gp:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer func() {
		close(slowUnblock)
		srv.Close()
	}()

	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.maxConcurrent = 4
		p.maxPerUserConcurrent = 1
		p.httpTimeout = 5 * time.Second
		p.maxRetries = 0
		return p
	}
	env := plugintest.New(t, factory, map[string][]string{"allow-private-targets": {"true"}})
	ctx := context.Background()
	_ = env.Host.SetSetting(ctx, "slow", "", "url", srv.URL+"/slow")
	_ = env.Host.SetSetting(ctx, "fast", "", "url", srv.URL+"/fast")
	env.Connected("slow", "libera", "slow")
	env.Connected("fast", "libera", "fast")

	// Send 6 messages for slow (> maxConcurrent=4). Previously this filled all 4
	// global slots and stalled the worker for every other user.
	for i := 0; i < 6; i++ {
		env.Upstream("slow", "libera", ":bob!b@host PRIVMSG slow :hang")
	}
	select {
	case <-slowEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("slow webhook never started")
	}

	// Fast user must still be delivered immediately.
	env.Upstream("fast", "libera", ":bob!b@host PRIVMSG fast :urgent")
	select {
	case gp := <-fastGot:
		if gp.Text != "urgent" {
			t.Fatalf("fast got %+v", gp)
		}
	case <-time.After(time.Second):
		t.Fatal("fast user was starved by slow user's unresponsive webhook")
	}
}

func TestPruneDeletedUserStats(t *testing.T) {
	delivered := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered <- r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var inst *Plugin
	b := plugintest.NewBackend()
	b.NetworkNames["kept"] = []string{"libera"}
	reg := plugin.NewRegistry()
	reg.Register(func() plugin.Plugin {
		inst = New().(*Plugin)
		inst.rateWindow = 10 * time.Millisecond
		inst.pruneInterval = 15 * time.Millisecond
		return inst
	})
	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: pluginName, Config: map[string][]string{"allow-private-targets": {"true"}}},
	}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	mgr.SetBackend(b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	host := mgr.HostFor(pluginName)
	_ = host.SetSetting(ctx, "kept", "", "url", srv.URL+"/kept")
	_ = host.SetSetting(ctx, "gone", "", "url", srv.URL+"/gone")
	mgr.UpstreamConnected(ctx, &plugin.ConnEvent{User: "kept", Network: "libera", Nick: "kept"})
	mgr.UpstreamConnected(ctx, &plugin.ConnEvent{User: "gone", Network: "libera", Nick: "gone"})

	mgr.UpstreamMessage(ctx, &plugin.MessageEvent{User: "kept", Network: "libera", Nick: "kept", Msg: irc.MustParseMessage(":bob!b@host PRIVMSG kept :hi")})
	mgr.UpstreamMessage(ctx, &plugin.MessageEvent{User: "gone", Network: "libera", Nick: "gone", Msg: irc.MustParseMessage(":bob!b@host PRIVMSG gone :hi")})
	for range 2 {
		select {
		case <-delivered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for deliveries")
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		inst.statsMu.Lock()
		_, goneStillThere := inst.stats["gone"]
		_, keptStillThere := inst.stats["kept"]
		inst.statsMu.Unlock()
		if !goneStillThere && keptStillThere {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("deleted user stats were not pruned")
}

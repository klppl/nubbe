// Package webhook implements a Nubbe notification plugin that delivers push
// notifications to external HTTP/HTTPS webhooks (Discord, Slack, ntfy, or
// generic JSON) when a user is highlighted or receives a private message.
//
// Outbound HTTP requests are performed asynchronously by a background worker
// started in Init, with a bounded queue, per-user rate limiting with coalescing
// of excess messages, bounded retries with backoff, and dial-time SSRF
// protection.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

var bouncerPrefix = &irc.Prefix{
	Name: "BouncerServ",
	User: "BouncerServ",
	Host: "BouncerServ",
}

const (
	pluginName = "webhook"

	defaultQueueSize            = 256
	defaultRateLimit            = 20
	defaultRateWindow           = time.Minute
	defaultHTTPTimeout          = 10 * time.Second
	defaultMaxRetries           = 2
	defaultMaxConcurrent        = 4
	defaultMaxPerUserConcurrent = 1
	defaultPerUserQueueSize     = 32
	defaultLimiterPruneInterval = 5 * time.Minute
	discordMaxLen               = 2000
)

var defaultRetryBackoffs = []time.Duration{
	500 * time.Millisecond,
	1500 * time.Millisecond,
}

var serviceNicks = map[string]struct{}{
	"nickserv":    {},
	"chanserv":    {},
	"memoserv":    {},
	"hostserv":    {},
	"operserv":    {},
	"botserv":     {},
	"global":      {},
	"authserv":    {},
	"statserv":    {},
	"infoserv":    {},
	"helpserv":    {},
	"saslserv":    {},
	"bouncerserv": {},
	"alis":        {},
	"gameserv":    {},
	"groupserv":   {},
	"projectserv": {},
	"rootserv":    {},
	"seenserv":    {},
	"userserv":    {},
	"q":           {},
	"x":           {},
	"s":           {},
	"l":           {},
}

func init() {
	plugin.Register(New)
}

type userNet struct {
	user    string
	network string
}

type deliveryJob struct {
	user     string
	network  string
	target   string
	sender   string
	text     string
	kind     string // "highlight", "private", "test", "summary"
	isAction bool
	at       time.Time
	url      string
	format   string
	headers  map[string]string
}

type userRateState struct {
	sent        []time.Time
	suppressed  int
	lastNetwork string
	lastFormat  string
	lastURL     string
	lastHeaders map[string]string
	inFlight    int
	pending     []deliveryJob
}

type userStats struct {
	sent        int64
	failed      int64
	dropped     int64
	rateLimited int64
	lastErrAt   time.Time
	lastErrMsg  string
}

// Plugin delivers highlight and private message notifications to user-configured
// webhooks.
type Plugin struct {
	allowPrivate bool

	// Tunables (overridable in package tests).
	queueSize            int
	rateLimit            int
	rateWindow           time.Duration
	httpTimeout          time.Duration
	maxRetries           int
	maxConcurrent        int
	maxPerUserConcurrent int
	perUserQueueSize     int
	pruneInterval        time.Duration
	retryBackoffs        []time.Duration
	nowFn                func() time.Time
	resolver             ipResolver

	mu      sync.RWMutex
	ctx     context.Context
	nicks   map[userNet]string
	host    plugin.Host
	client  *http.Client
	queue   chan deliveryJob
	dropped atomic.Int64

	statsMu               sync.Mutex
	stats                 map[string]*userStats
	sentMetric            plugin.Counter
	failedMetric          plugin.Counter
	droppedMetric         plugin.Counter
	rateLimitedMetric     plugin.Counter
	quietSuppressedMetric plugin.Counter
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Describer           = (*Plugin)(nil)
	_ plugin.Configurable        = (*Plugin)(nil)
	_ plugin.SettingsProvider    = (*Plugin)(nil)
	_ plugin.Initializer         = (*Plugin)(nil)
	_ plugin.ConnectionHook      = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
	_ plugin.CommandProvider     = (*Plugin)(nil)
	_ plugin.PanelProvider       = (*Plugin)(nil)
	_ plugin.ActionProvider      = (*Plugin)(nil)
)

// New returns a new webhook plugin instance with default settings.
func New() plugin.Plugin {
	return &Plugin{
		queueSize:             defaultQueueSize,
		rateLimit:             defaultRateLimit,
		rateWindow:            defaultRateWindow,
		httpTimeout:           defaultHTTPTimeout,
		maxRetries:            defaultMaxRetries,
		maxConcurrent:         defaultMaxConcurrent,
		maxPerUserConcurrent:  defaultMaxPerUserConcurrent,
		perUserQueueSize:      defaultPerUserQueueSize,
		pruneInterval:         defaultLimiterPruneInterval,
		retryBackoffs:         defaultRetryBackoffs,
		nowFn:                 time.Now,
		nicks:                 make(map[userNet]string),
		queue:                 make(chan deliveryJob, defaultQueueSize),
		stats:                 make(map[string]*userStats),
		sentMetric:            plugin.NoopCounter(),
		failedMetric:          plugin.NoopCounter(),
		droppedMetric:         plugin.NoopCounter(),
		rateLimitedMetric:     plugin.NoopCounter(),
		quietSuppressedMetric: plugin.NoopCounter(),
	}
}

// Name returns "webhook".
func (p *Plugin) Name() string { return pluginName }

// Description returns a short description for UIs and help text.
func (p *Plugin) Description() string {
	return "Send push notifications to a webhook (Discord, Slack, ntfy, generic) on highlights and private messages."
}

// Settings declares the user-editable webhook settings.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:   "url",
			Label: "Webhook URL",
			Help:  "Target http:// or https:// URL for push notifications (write-only).",
			Type:  plugin.SettingSecret,
			Scope: plugin.ScopeUser,
		},
		{
			Key:     "format",
			Label:   "Payload format",
			Help:    "Outbound request format: discord, slack, ntfy, or generic JSON.",
			Type:    plugin.SettingSelect,
			Scope:   plugin.ScopeUser,
			Options: []string{"discord", "slack", "ntfy", "generic"},
			Default: "generic",
		},
		{
			Key:     "when",
			Label:   "When to notify",
			Help:    "Send notifications only when detached (no clients connected to the network) or always.",
			Type:    plugin.SettingSelect,
			Scope:   plugin.ScopeUser,
			Options: []string{"detached", "always"},
			Default: "detached",
		},
		{
			Key:     "highlights",
			Label:   "Notify on highlights",
			Help:    "Notify when your current nick or a keyword is mentioned in a channel.",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "true",
		},
		{
			Key:     "private",
			Label:   "Notify on private messages",
			Help:    "Notify on private PRIVMSG and NOTICE messages sent to your nick.",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "true",
		},
		{
			Key:   "keywords",
			Label: "Extra highlight keywords",
			Help:  "Extra words or phrases to trigger highlights (one per line, case-insensitive, word boundary).",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeUser,
		},
		{
			Key:   "quiet-hours",
			Label: "Quiet hours",
			Help:  "Mute notifications during a daily window in 24-hour HH:MM-HH:MM format (for example 22:00-08:00; empty disables).",
			Type:  plugin.SettingText,
			Scope: plugin.ScopeUser,
		},
		{
			Key:     "quiet-timezone",
			Label:   "Quiet hours time zone",
			Help:    "IANA time zone for quiet hours (for example UTC, Europe/Stockholm, America/New_York).",
			Type:    plugin.SettingText,
			Scope:   plugin.ScopeUser,
			Default: "UTC",
		},
		{
			Key:   "network-url",
			Label: "Network webhook URL override",
			Help:  "Optional http:// or https:// URL for this network instead of your default webhook URL (write-only).",
			Type:  plugin.SettingSecret,
			Scope: plugin.ScopeNetwork,
		},
		{
			Key:     "network-format",
			Label:   "Network payload format override",
			Help:    "Payload format override for this network (default inherits your user-wide format).",
			Type:    plugin.SettingSelect,
			Scope:   plugin.ScopeNetwork,
			Options: []string{"default", "discord", "slack", "ntfy", "generic"},
			Default: "default",
		},
	}
}

// Configure parses server-wide options from the plugin config block.
func (*Plugin) ServerSettings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "allow-private-targets", Label: "Allow private targets", Type: plugin.SettingBool, Default: "false", Help: ""},
	}
}

func (p *Plugin) Configure(cfg map[string][]string) error {
	p.allowPrivate = false
	for key, vals := range cfg {
		switch key {
		case "allow-private-targets":
			if len(vals) != 1 {
				return fmt.Errorf("webhook: allow-private-targets expects exactly one boolean value")
			}
			v, err := strconv.ParseBool(strings.TrimSpace(vals[0]))
			if err != nil {
				return fmt.Errorf("webhook: invalid allow-private-targets %q: %w", vals[0], err)
			}
			p.allowPrivate = v
		default:
			return fmt.Errorf("webhook: unknown config key %q", key)
		}
	}
	return nil
}

// Init starts the background webhook delivery worker.
func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.ctx = ctx
	p.host = host
	if p.queueSize <= 0 {
		p.queueSize = defaultQueueSize
	}
	if cap(p.queue) != p.queueSize {
		p.queue = make(chan deliveryJob, p.queueSize)
	}
	if p.client == nil {
		p.client = newHTTPClient(p.allowPrivate, p.httpTimeout, p.resolver)
	}
	p.mu.Unlock()

	if host != nil {
		p.statsMu.Lock()
		p.sentMetric = host.Counter("sent_total", "Total number of webhook notifications delivered successfully.")
		p.failedMetric = host.Counter("failed_total", "Total number of failed webhook notification deliveries.")
		p.droppedMetric = host.Counter("dropped_total", "Total number of webhook notifications dropped due to full queues.")
		p.rateLimitedMetric = host.Counter("rate_limited_total", "Total number of webhook notifications suppressed by per-user rate limiting.")
		p.quietSuppressedMetric = host.Counter("quiet_suppressed_total", "Total number of webhook notifications suppressed during quiet hours.")
		p.statsMu.Unlock()
	}

	go p.runWorker(ctx)
	return nil
}

// Dropped returns the number of notifications dropped because the queue was full.
func (p *Plugin) Dropped() int64 {
	return p.dropped.Load()
}

// Commands returns the BouncerServ commands provided by webhook.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:    "webhook test",
			Usage:   "[-network name] [-channel #chan]",
			Desc:    "send a test notification to your configured webhook (or a network/channel route)",
			Handler: p.handleTestCommand,
		},
		{
			Name:    "webhook route list",
			Usage:   "[-network name]",
			Desc:    "list per-channel webhook routes on a network",
			Handler: p.handleRouteList,
		},
		{
			Name:    "webhook route set",
			Usage:   "[-network name] [-format fmt] [-header \"Name: Value\"] <#channel> <url>",
			Desc:    "route a channel (or glob like #ops-*) to a dedicated webhook URL",
			Handler: p.handleRouteSet,
		},
		{
			Name:    "webhook route del",
			Usage:   "[-network name] <#channel>",
			Desc:    "remove a per-channel webhook route",
			Handler: p.handleRouteDel,
		},
		{
			Name:    "webhook header list",
			Usage:   "[-network name]",
			Desc:    "list custom HTTP header names (user-wide or for one network)",
			Handler: p.handleHeaderList,
		},
		{
			Name:    "webhook header set",
			Usage:   "[-network name] <Name> <Value...>",
			Desc:    "set a write-only custom HTTP header (for example Authorization Bearer ...)",
			Handler: p.handleHeaderSet,
		},
		{
			Name:    "webhook header del",
			Usage:   "[-network name] <Name>",
			Desc:    "remove a custom HTTP header",
			Handler: p.handleHeaderDel,
		},
		{
			Name:    "webhook quiet",
			Usage:   "[HH:MM-HH:MM [timezone] | off]",
			Desc:    "show, set, or disable quiet hours",
			Handler: p.handleQuietCommand,
		},
	}
}

func (p *Plugin) getHost() plugin.Host {
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h
}

func (p *Plugin) pluginCtx() context.Context {
	p.mu.RLock()
	ctx := p.ctx
	p.mu.RUnlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (p *Plugin) statsLocked(user string) *userStats {
	if p.stats == nil {
		p.stats = make(map[string]*userStats)
	}
	st := p.stats[user]
	if st == nil {
		st = &userStats{}
		p.stats[user] = st
	}
	return st
}

func (p *Plugin) recordSent(user string) {
	p.statsMu.Lock()
	p.statsLocked(user).sent++
	c := p.sentMetric
	p.statsMu.Unlock()
	if c != nil {
		c.Inc()
	}
}

func (p *Plugin) recordFailed(user, rawURL string, err error) {
	p.statsMu.Lock()
	st := p.statsLocked(user)
	st.failed++
	st.lastErrAt = p.now().UTC()
	st.lastErrMsg = sanitizeErr(err, rawURL)
	c := p.failedMetric
	p.statsMu.Unlock()
	if c != nil {
		c.Inc()
	}
}

func (p *Plugin) recordDropped(user string) {
	p.statsMu.Lock()
	p.statsLocked(user).dropped++
	c := p.droppedMetric
	p.statsMu.Unlock()
	if c != nil {
		c.Inc()
	}
}

func (p *Plugin) recordRateLimited(user string) {
	p.statsMu.Lock()
	p.statsLocked(user).rateLimited++
	c := p.rateLimitedMetric
	p.statsMu.Unlock()
	if c != nil {
		c.Inc()
	}
}

func (p *Plugin) recordQuietSuppressed() {
	p.statsMu.Lock()
	c := p.quietSuppressedMetric
	p.statsMu.Unlock()
	if c != nil {
		c.Inc()
	}
}

func (p *Plugin) snapshotStats(user string) userStats {
	p.statsMu.Lock()
	defer p.statsMu.Unlock()
	if st := p.stats[user]; st != nil {
		return *st
	}
	return userStats{}
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	h := p.getHost()
	switch req.Scope {
	case plugin.ScopeUser:
		st := p.snapshotStats(req.User)
		errTime := "—"
		errMsg := "—"
		if !st.lastErrAt.IsZero() {
			errTime = st.lastErrAt.UTC().Format(time.RFC3339)
			errMsg = st.lastErrMsg
		}
		panels := []plugin.Panel{{
			Key:     "delivery",
			Title:   "Delivery",
			Columns: []string{"Sent", "Failed", "Dropped", "Rate-limited", "Last error time", "Last error"},
			Rows: []plugin.PanelRow{{
				Cells: []string{
					strconv.FormatInt(st.sent, 10),
					strconv.FormatInt(st.failed, 10),
					strconv.FormatInt(st.dropped, 10),
					strconv.FormatInt(st.rateLimited, 10),
					errTime,
					errMsg,
				},
			}},
		}}
		if h != nil {
			panels = append(panels, buildHeadersPanel(h, req.User, ""))
		}
		return panels, nil
	case plugin.ScopeNetwork:
		if h == nil {
			return nil, nil
		}
		return []plugin.Panel{
			buildRoutesPanel(h, req.User, req.Network),
			buildHeadersPanel(h, req.User, req.Network),
		}, nil
	default:
		return nil, nil
	}
}

// Actions implements plugin.ActionProvider.
func (p *Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "test",
			Label: "Send test notification",
			Help:  "Send a test notification to your configured webhook URL.",
			Scope: plugin.ScopeUser,
		},
		{
			Key:   "set-header",
			Label: "Set custom HTTP header",
			Help:  "Add or update a write-only HTTP header sent on every webhook request (for example Authorization).",
			Scope: plugin.ScopeUser,
			Fields: []plugin.Setting{
				{Key: "name", Label: "Header name", Help: "For example Authorization or X-Gotify-Key", Type: plugin.SettingText},
				{Key: "value", Label: "Header value", Help: "Write-only value (for example Bearer my-token)", Type: plugin.SettingSecret},
			},
		},
		{
			Key:    "del-header",
			Label:  "Remove custom HTTP header",
			Help:   "Remove a custom HTTP header.",
			Scope:  plugin.ScopeUser,
			Danger: true,
			Fields: []plugin.Setting{
				{Key: "name", Label: "Header name", Type: plugin.SettingText},
			},
		},
		{
			Key:   "test",
			Label: "Send test notification",
			Help:  "Send a test notification using this network's resolved webhook destination.",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "channel", Label: "Channel (optional)", Help: "Optional #channel to test a channel-specific route", Type: plugin.SettingText},
			},
		},
		{
			Key:   "set-route",
			Label: "Set channel route",
			Help:  "Route a channel (or glob like #ops-*) on this network to a dedicated webhook URL.",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "channel", Label: "Channel or glob", Help: "For example #ops or #prod-*", Type: plugin.SettingText},
				{Key: "url", Label: "Webhook URL", Help: "Target http:// or https:// URL (write-only)", Type: plugin.SettingSecret},
				{Key: "format", Label: "Payload format", Type: plugin.SettingSelect, Options: []string{"default", "discord", "slack", "ntfy", "generic"}, Default: "default"},
				{Key: "header", Label: "Custom header (optional)", Help: "Optional single header in 'Name: Value' format (write-only)", Type: plugin.SettingSecret},
			},
		},
		{
			Key:    "del-route",
			Label:  "Remove channel route",
			Help:   "Remove a per-channel webhook route on this network.",
			Scope:  plugin.ScopeNetwork,
			Danger: true,
			Fields: []plugin.Setting{
				{Key: "channel", Label: "Channel or glob", Type: plugin.SettingText},
			},
		},
		{
			Key:   "set-header",
			Label: "Set network HTTP header",
			Help:  "Add or override a write-only HTTP header for notifications on this network.",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "name", Label: "Header name", Type: plugin.SettingText},
				{Key: "value", Label: "Header value", Type: plugin.SettingSecret},
			},
		},
		{
			Key:    "del-header",
			Label:  "Remove network HTTP header",
			Help:   "Remove a network-scoped custom HTTP header.",
			Scope:  plugin.ScopeNetwork,
			Danger: true,
			Fields: []plugin.Setting{
				{Key: "name", Label: "Header name", Type: plugin.SettingText},
			},
		},
	}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	h := p.getHost()
	if h == nil {
		return nil, errors.New("plugin not initialized")
	}
	network := ""
	if req.Scope == plugin.ScopeNetwork {
		network = req.Network
	}
	switch key {
	case "test":
		channel := strings.TrimSpace(req.Values["channel"])
		status, err := p.sendTest(ctx, h, req.User, network, channel)
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: fmt.Sprintf("Test notification delivered (HTTP %d)", status)}, nil
	case "set-header":
		msg, err := p.setCustomHeader(ctx, h, req.User, network, req.Values["name"], req.Values["value"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "del-header":
		msg, err := p.delCustomHeader(ctx, h, req.User, network, req.Values["name"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "set-route":
		if req.Scope != plugin.ScopeNetwork {
			return nil, plugin.ErrUnknownAction
		}
		var hdrs map[string]string
		if rawHdr := strings.TrimSpace(req.Values["header"]); rawHdr != "" {
			k, v, err := parseHeaderPair(rawHdr)
			if err != nil {
				return nil, err
			}
			hdrs = map[string]string{k: v}
		}
		msg, err := p.setChannelRoute(ctx, h, req.User, network, req.Values["channel"], req.Values["url"], req.Values["format"], hdrs)
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "del-route":
		if req.Scope != plugin.ScopeNetwork {
			return nil, plugin.ErrUnknownAction
		}
		msg, err := p.delChannelRoute(ctx, h, req.User, network, req.Values["channel"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

func (p *Plugin) prepareTestJob(host plugin.Host, user, network, channel string) (deliveryJob, bool, error) {
	isPrivate := channel == ""
	dest := p.resolveDestination(host, user, network, channel, isPrivate, "")
	if dest.url == "" {
		return deliveryJob{}, false, errors.New("no URL configured (set the 'url' setting first)")
	}
	if _, err := validateWebhookURL(dest.url); err != nil {
		p.recordFailed(user, dest.url, err)
		return deliveryJob{}, true, err
	}

	netName := network
	if netName == "" {
		netName = "bouncer"
	}
	target := "*"
	if channel != "" {
		target = channel
	}

	return deliveryJob{
		user:    user,
		network: netName,
		target:  target,
		sender:  "BouncerServ",
		text:    "Test notification from Nubbe webhook plugin",
		kind:    "test",
		at:      p.now(),
		url:     dest.url,
		format:  dest.format,
		headers: dest.headers,
	}, true, nil
}

func (p *Plugin) deliverTestJob(ctx context.Context, job deliveryJob) (int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, p.httpTimeout)
	defer cancel()

	status, err := p.deliverOnce(reqCtx, job)
	if err != nil {
		p.recordFailed(job.user, job.url, err)
		return 0, errors.New(sanitizeErr(err, job.url))
	}
	p.recordSent(job.user)
	return status, nil
}

func (p *Plugin) sendTest(ctx context.Context, host plugin.Host, user, network, channel string) (int, error) {
	job, _, err := p.prepareTestJob(host, user, network, channel)
	if err != nil {
		return 0, err
	}
	return p.deliverTestJob(ctx, job)
}

func (p *Plugin) handleTestCommand(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	if cmdCtx == nil || cmdCtx.Host == nil {
		return errors.New("webhook: missing command context")
	}
	network := cmdCtx.Network
	var channel string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			return fmt.Errorf("unexpected argument %q", a)
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "network", "n":
			if !hasValue {
				if i+1 >= len(args) {
					return errors.New("flag needs an argument: -network")
				}
				i++
				value = args[i]
			}
			if !slices.Contains(cmdCtx.Host.Networks(cmdCtx.User), value) {
				return fmt.Errorf("unknown network %q", value)
			}
			network = value
		case "channel", "c":
			if !hasValue {
				if i+1 >= len(args) {
					return errors.New("flag needs an argument: -channel")
				}
				i++
				value = args[i]
			}
			ch, err := validateChannelPattern(value)
			if err != nil {
				return err
			}
			channel = ch
		default:
			return fmt.Errorf("unknown flag %q", a)
		}
	}

	job, hasURL, err := p.prepareTestJob(cmdCtx.Host, cmdCtx.User, network, channel)
	if err != nil {
		if !hasURL {
			cmdCtx.Reply("webhook test: " + err.Error())
		} else {
			cmdCtx.Reply("webhook test: failed: " + err.Error())
		}
		return nil
	}

	if inQuietHours(cmdCtx.Host, cmdCtx.User, p.now()) {
		cmdCtx.Reply("webhook test: sending test notification (note: quiet hours are currently active)...")
	} else {
		cmdCtx.Reply("webhook test: sending test notification...")
	}
	host := cmdCtx.Host
	user := cmdCtx.User
	replyNet := cmdCtx.Network
	bgCtx := p.pluginCtx()
	go func() {
		status, err := p.deliverTestJob(bgCtx, job)
		var text string
		if err != nil {
			text = "webhook test: failed: " + err.Error()
		} else {
			text = fmt.Sprintf("webhook test: delivered (HTTP %d)", status)
		}
		notice := &irc.Message{
			Prefix:  bouncerPrefix.Copy(),
			Command: "NOTICE",
			Params:  []string{"*", text},
		}
		_ = host.SendToDownstreams(user, replyNet, notice)
	}()
	return nil
}

// OnUpstreamConnected records the user's current nick for the network.
func (p *Plugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.User == "" || ev.Network == "" || ev.Nick == "" {
		return
	}
	p.mu.Lock()
	p.nicks[userNet{ev.User, ev.Network}] = ev.Nick
	p.mu.Unlock()
}

// OnUpstreamDisconnected clears tracked nick state for the network.
func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.User == "" || ev.Network == "" {
		return
	}
	p.mu.Lock()
	delete(p.nicks, userNet{ev.User, ev.Network})
	p.mu.Unlock()
}

func (p *Plugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *Plugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

// OnUpstreamMessage tracks nick changes and enqueues webhook notifications for
// matching highlights and private messages without blocking.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev == nil || ev.Msg == nil || ev.Host == nil {
		return plugin.Continue
	}

	cmd := strings.ToUpper(ev.Msg.Command)
	switch cmd {
	case "NICK":
		p.handleNickChange(ev)
		return plugin.Continue
	case "001":
		if len(ev.Msg.Params) >= 1 && ev.Msg.Params[0] != "" {
			p.mu.Lock()
			if p.nicks[userNet{ev.User, ev.Network}] == "" {
				p.nicks[userNet{ev.User, ev.Network}] = ev.Msg.Params[0]
			}
			p.mu.Unlock()
		}
		return plugin.Continue
	case "PRIVMSG", "NOTICE":
	default:
		return plugin.Continue
	}

	if len(ev.Msg.Params) < 2 {
		return plugin.Continue
	}
	if ev.Msg.Prefix == nil || ev.Msg.Prefix.Name == "" {
		return plugin.Continue
	}

	sender := ev.Msg.Prefix.Name
	target := ev.Msg.Params[0]
	rawText := ev.Msg.Params[1]

	// Skip server messages/notices and broadcast targets.
	if sender == "*" || strings.HasPrefix(sender, "*") || strings.Contains(sender, ".") {
		return plugin.Continue
	}
	if target == "*" || strings.HasPrefix(target, "$") {
		return plugin.Continue
	}
	if cmd == "NOTICE" {
		if ev.Msg.Prefix.User == "" && ev.Msg.Prefix.Host == "" {
			return plugin.Continue
		}
		if isServiceNick(sender) {
			return plugin.Continue
		}
	}

	curNick := ev.Nick
	if curNick == "" {
		curNick = p.currentNick(ev.User, ev.Network)
	}
	if curNick == "" {
		curNick, _ = ev.Host.UpstreamNick(ev.User, ev.Network)
	}
	if curNick != "" && strings.EqualFold(sender, curNick) {
		return plugin.Continue
	}

	// Handle CTCP: allow ACTION, skip all other CTCP messages.
	text, isAction, ok := parseCTCP(rawText)
	if !ok {
		return plugin.Continue
	}

	// Check attachment and quiet-hours conditions early.
	when := ev.Host.Setting(ev.User, ev.Network, "when")
	if when != "always" && ev.Host.ClientCount(ev.User, ev.Network) > 0 {
		return plugin.Continue
	}
	now := p.now()
	if inQuietHours(ev.Host, ev.User, now) {
		p.recordQuietSuppressed()
		return plugin.Continue
	}

	// Classify as private message or channel highlight.
	isPrivate := curNick != "" && strings.EqualFold(target, curNick)
	var kind string
	if isPrivate {
		if ev.Host.Setting(ev.User, ev.Network, "private") != "true" {
			return plugin.Continue
		}
		kind = "private"
	} else {
		if ev.Host.Setting(ev.User, ev.Network, "highlights") != "true" {
			return plugin.Continue
		}
		clean := stripIRCFormat(text)
		matched := curNick != "" && containsWordFold(clean, curNick)
		if !matched {
			if kwList := ev.Host.Setting(ev.User, ev.Network, "keywords"); kwList != "" {
				for _, kw := range strings.Split(kwList, "\n") {
					if kw = strings.TrimSpace(kw); kw != "" && containsWordFold(clean, kw) {
						matched = true
						break
					}
				}
			}
		}
		if !matched {
			return plugin.Continue
		}
		kind = "highlight"
	}

	dest := p.resolveDestination(ev.Host, ev.User, ev.Network, target, isPrivate, ev.StatusMsg)
	if dest.url == "" {
		return plugin.Continue
	}

	job := deliveryJob{
		user:     ev.User,
		network:  ev.Network,
		target:   target,
		sender:   sender,
		text:     text,
		kind:     kind,
		isAction: isAction,
		at:       now,
		url:      dest.url,
		format:   dest.format,
		headers:  dest.headers,
	}

	p.enqueue(job, ev.Host)
	return plugin.Continue
}

func (p *Plugin) handleNickChange(ev *plugin.MessageEvent) {
	if ev.Msg.Prefix == nil || len(ev.Msg.Params) < 1 || ev.Msg.Params[0] == "" {
		return
	}
	key := userNet{ev.User, ev.Network}
	p.mu.Lock()
	cur := p.nicks[key]
	if cur == "" {
		cur = ev.Nick
	}
	if cur != "" && strings.EqualFold(cur, ev.Msg.Prefix.Name) {
		p.nicks[key] = ev.Msg.Params[0]
	}
	p.mu.Unlock()
}

func (p *Plugin) currentNick(user, network string) string {
	p.mu.RLock()
	nick := p.nicks[userNet{user, network}]
	p.mu.RUnlock()
	return nick
}

func (p *Plugin) enqueue(job deliveryJob, host plugin.Host) {
	p.mu.RLock()
	q := p.queue
	p.mu.RUnlock()

	select {
	case q <- job:
	default:
		n := p.dropped.Add(1)
		p.recordDropped(job.user)
		if n == 1 || n%50 == 0 {
			if host != nil && host.Logger() != nil {
				host.Logger().Warn("webhook delivery queue full, dropping notification",
					"user", job.user,
					"network", job.network,
					"dropped_total", n,
				)
			}
		}
	}
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (p *Plugin) httpClient() *http.Client {
	p.mu.RLock()
	c := p.client
	p.mu.RUnlock()
	if c != nil {
		return c
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client == nil {
		p.client = newHTTPClient(p.allowPrivate, p.httpTimeout, p.resolver)
	}
	return p.client
}

func (p *Plugin) runWorker(ctx context.Context) {
	limiters := make(map[string]*userRateState)
	maxConcurrent := p.maxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMaxConcurrent
	}
	maxPerUser := p.maxPerUserConcurrent
	if maxPerUser <= 0 {
		maxPerUser = defaultMaxPerUserConcurrent
	}
	perUserQueue := p.perUserQueueSize
	if perUserQueue <= 0 {
		perUserQueue = defaultPerUserQueueSize
	}
	pruneInterval := p.pruneInterval
	if pruneInterval <= 0 {
		pruneInterval = defaultLimiterPruneInterval
	}

	doneCh := make(chan string, maxConcurrent)
	globalInFlight := 0
	var rrOrder []string
	rrCursor := 0

	var flushTimer *time.Timer
	var flushCh <-chan time.Time
	pruneTicker := time.NewTicker(pruneInterval)
	defer pruneTicker.Stop()

	ensureUserOrder := func(user string) {
		if !slices.Contains(rrOrder, user) {
			rrOrder = append(rrOrder, user)
		}
	}

	armTimer := func() {
		now := p.now()
		var earliest time.Time
		for _, st := range limiters {
			if st.suppressed <= 0 {
				continue
			}
			var readyAt time.Time
			if len(st.sent) >= p.rateLimit && len(st.sent) > 0 {
				readyAt = st.sent[0].Add(p.rateWindow)
			} else {
				readyAt = now
			}
			if earliest.IsZero() || readyAt.Before(earliest) {
				earliest = readyAt
			}
		}
		if earliest.IsZero() {
			if flushTimer != nil {
				flushTimer.Stop()
			}
			flushCh = nil
			return
		}
		delay := earliest.Sub(now)
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		if flushTimer == nil {
			flushTimer = time.NewTimer(delay)
		} else {
			if !flushTimer.Stop() {
				select {
				case <-flushTimer.C:
				default:
				}
			}
			flushTimer.Reset(delay)
		}
		flushCh = flushTimer.C
	}

	schedule := func() {
		for globalInFlight < maxConcurrent && len(rrOrder) > 0 {
			dispatched := false
			n := len(rrOrder)
			for i := 0; i < n; i++ {
				idx := (rrCursor + i) % n
				user := rrOrder[idx]
				st := limiters[user]
				if st == nil || len(st.pending) == 0 || st.inFlight >= maxPerUser {
					continue
				}
				job := st.pending[0]
				st.pending = st.pending[1:]
				st.inFlight++
				globalInFlight++
				rrCursor = (idx + 1) % n
				dispatched = true
				go func(job deliveryJob) {
					defer func() { doneCh <- job.user }()
					p.deliverWithRetry(ctx, job)
				}(job)
				break
			}
			if !dispatched {
				break
			}
		}
	}

	dispatch := func(st *userRateState, job deliveryJob) {
		if len(st.pending) >= perUserQueue {
			n := p.dropped.Add(1)
			p.recordDropped(job.user)
			if (n == 1 || n%50 == 0) && p.host != nil && p.host.Logger() != nil {
				p.host.Logger().Warn("webhook per-user queue full, dropping notification",
					"user", job.user,
					"network", job.network,
					"dropped_total", n,
				)
			}
			return
		}
		st.pending = append(st.pending, job)
		ensureUserOrder(job.user)
		schedule()
	}

	prune := func(st *userRateState, now time.Time) {
		cutoff := now.Add(-p.rateWindow)
		i := 0
		for i < len(st.sent) && !st.sent[i].After(cutoff) {
			i++
		}
		if i > 0 {
			st.sent = st.sent[i:]
		}
	}

	pruneIdle := func(now time.Time) {
		for user, st := range limiters {
			prune(st, now)
			if len(st.sent) == 0 && st.suppressed == 0 && st.inFlight == 0 && len(st.pending) == 0 {
				delete(limiters, user)
			}
		}
		if len(rrOrder) > 0 {
			kept := rrOrder[:0]
			for _, u := range rrOrder {
				if _, ok := limiters[u]; ok {
					kept = append(kept, u)
				}
			}
			rrOrder = kept
			if len(rrOrder) == 0 {
				rrCursor = 0
			} else {
				rrCursor %= len(rrOrder)
			}
		}
		p.pruneDeletedUserStats(limiters)
	}

	flushUser := func(user string, st *userRateState, now time.Time) {
		if st.suppressed <= 0 {
			return
		}
		prune(st, now)
		if len(st.sent) >= p.rateLimit {
			return
		}
		count := st.suppressed
		st.suppressed = 0

		targetURL := st.lastURL
		format := st.lastFormat
		headers := st.lastHeaders
		if p.host != nil {
			if !p.host.Enabled(user, st.lastNetwork) {
				return
			}
			if inQuietHours(p.host, user, now) {
				p.recordQuietSuppressed()
				return
			}
			dest := p.resolveDestination(p.host, user, st.lastNetwork, "", true, "")
			if dest.url != "" {
				targetURL = dest.url
				format = dest.format
				headers = dest.headers
			} else if targetURL == "" {
				return
			}
		}
		if format == "" {
			format = "generic"
		}

		msgText := fmt.Sprintf("%d more messages", count)
		if count == 1 {
			msgText = "1 more message"
		}
		summaryJob := deliveryJob{
			user:    user,
			network: st.lastNetwork,
			target:  "*",
			sender:  "BouncerServ",
			text:    msgText,
			kind:    "summary",
			at:      now,
			url:     targetURL,
			format:  format,
			headers: headers,
		}
		st.sent = append(st.sent, now)
		dispatch(st, summaryJob)
	}

	p.mu.RLock()
	q := p.queue
	p.mu.RUnlock()

	defer func() {
		if flushTimer != nil {
			flushTimer.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case user := <-doneCh:
			globalInFlight--
			if st := limiters[user]; st != nil && st.inFlight > 0 {
				st.inFlight--
			}
			schedule()
		case job := <-q:
			now := p.now()
			st := limiters[job.user]
			if st == nil {
				st = &userRateState{}
				limiters[job.user] = st
			}
			prune(st, now)
			if st.suppressed > 0 && len(st.sent) < p.rateLimit {
				flushUser(job.user, st, now)
			}
			if len(st.sent) < p.rateLimit {
				st.sent = append(st.sent, now)
				dispatch(st, job)
			} else {
				st.suppressed++
				p.recordRateLimited(job.user)
				st.lastNetwork = job.network
				st.lastFormat = job.format
				st.lastURL = job.url
				st.lastHeaders = job.headers
				armTimer()
			}
		case <-flushCh:
			now := p.now()
			for user, st := range limiters {
				if st.suppressed > 0 {
					flushUser(user, st, now)
				}
			}
			armTimer()
		case <-pruneTicker.C:
			pruneIdle(p.now())
		}
	}
}

func (p *Plugin) pruneDeletedUserStats(active map[string]*userRateState) {
	if p.host == nil {
		return
	}
	users := p.host.Users()
	if len(users) == 0 {
		return
	}
	present := make(map[string]struct{}, len(users))
	for _, u := range users {
		present[u] = struct{}{}
	}
	p.statsMu.Lock()
	for u := range p.stats {
		if _, ok := present[u]; ok {
			continue
		}
		if _, busy := active[u]; busy {
			continue
		}
		delete(p.stats, u)
	}
	p.statsMu.Unlock()
}

func (p *Plugin) deliverWithRetry(ctx context.Context, job deliveryJob) {
	if _, err := validateWebhookURL(job.url); err != nil {
		p.recordFailed(job.user, job.url, err)
		p.logDeliveryError(job, err)
		return
	}

	attempts := 1 + p.maxRetries
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			backoff := p.backoffFor(attempt - 1)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, p.httpTimeout)
		status, err := p.deliverOnce(reqCtx, job)
		cancel()
		if err == nil {
			p.recordSent(job.user)
			return
		}
		lastErr = err
		if !shouldRetry(status, err) {
			break
		}
	}
	p.recordFailed(job.user, job.url, lastErr)
	p.logDeliveryError(job, lastErr)
}

func (p *Plugin) backoffFor(retryIdx int) time.Duration {
	if len(p.retryBackoffs) == 0 {
		return 500 * time.Millisecond
	}
	if retryIdx >= len(p.retryBackoffs) {
		return p.retryBackoffs[len(p.retryBackoffs)-1]
	}
	return p.retryBackoffs[retryIdx]
}

func shouldRetry(status int, err error) bool {
	if err == nil {
		return false
	}
	if isSSRFError(err) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	// Retry on transport errors (status == 0) or transient HTTP statuses (429, 5xx).
	if status == 0 || status == http.StatusTooManyRequests || status >= 500 {
		return true
	}
	return false
}

func (p *Plugin) deliverOnce(ctx context.Context, job deliveryJob) (int, error) {
	if _, err := validateWebhookURL(job.url); err != nil {
		return 0, err
	}

	body, contentType, extraHeaders, err := formatPayload(job)
	if err != nil {
		return 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, job.url, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("failed to construct webhook request")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "nubbe-webhook")
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	for k, v := range job.headers {
		if canon, err := validateHeaderName(k); err == nil {
			req.Header.Set(canon, v)
		}
	}

	resp, err := p.httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func (p *Plugin) logDeliveryError(job deliveryJob, err error) {
	if p.host == nil || p.host.Logger() == nil || err == nil {
		return
	}
	p.host.Logger().Warn("webhook delivery failed",
		"user", job.user,
		"network", job.network,
		"kind", job.kind,
		"err", sanitizeErr(err, job.url),
	)
}

type genericPayload struct {
	Network string `json:"network"`
	Target  string `json:"target"`
	Sender  string `json:"sender"`
	Text    string `json:"text"`
	Time    string `json:"time"`
	Kind    string `json:"kind"`
}

var slackTextEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
)

type discordAllowedMentions struct {
	Parse []string `json:"parse"`
}

func formatPayload(job deliveryJob) (body []byte, contentType string, headers map[string]string, err error) {
	switch strings.ToLower(job.format) {
	case "discord":
		content := formatChatLine(job, "**")
		if len(content) > discordMaxLen {
			content = truncateUTF8(content, discordMaxLen-3) + "..."
		}
		b, err := json.Marshal(struct {
			Content         string                 `json:"content"`
			AllowedMentions discordAllowedMentions `json:"allowed_mentions"`
		}{
			Content:         content,
			AllowedMentions: discordAllowedMentions{Parse: []string{}},
		})
		return b, "application/json", nil, err

	case "slack":
		text := slackTextEscaper.Replace(formatChatLine(job, "*"))
		b, err := json.Marshal(struct {
			Text string `json:"text"`
		}{Text: text})
		return b, "application/json", nil, err

	case "ntfy":
		title := sanitizeHeader(formatNtfyTitle(job))
		var msg string
		switch job.kind {
		case "test", "summary":
			msg = job.text
		default:
			if job.isAction {
				msg = fmt.Sprintf("* %s %s", job.sender, job.text)
			} else {
				msg = fmt.Sprintf("<%s> %s", job.sender, job.text)
			}
		}
		return []byte(msg), "text/plain; charset=utf-8", map[string]string{"Title": title}, nil

	default: // generic
		b, err := json.Marshal(genericPayload{
			Network: job.network,
			Target:  job.target,
			Sender:  job.sender,
			Text:    job.text,
			Time:    job.at.UTC().Format(time.RFC3339),
			Kind:    job.kind,
		})
		return b, "application/json", nil, err
	}
}

func formatChatLine(job deliveryJob, emph string) string {
	switch job.kind {
	case "test":
		return fmt.Sprintf("%s[%s]%s %s", emph, job.network, emph, job.text)
	case "summary":
		if job.network != "" {
			return fmt.Sprintf("%s[%s]%s %s", emph, job.network, emph, job.text)
		}
		return job.text
	case "private":
		if job.isAction {
			return fmt.Sprintf("%s[PM / %s]%s * %s %s", emph, job.network, emph, job.sender, job.text)
		}
		return fmt.Sprintf("%s[PM / %s]%s <%s> %s", emph, job.network, emph, job.sender, job.text)
	default:
		if job.isAction {
			return fmt.Sprintf("%s[%s / %s]%s * %s %s", emph, job.target, job.network, emph, job.sender, job.text)
		}
		return fmt.Sprintf("%s[%s / %s]%s <%s> %s", emph, job.target, job.network, emph, job.sender, job.text)
	}
}

func formatNtfyTitle(job deliveryJob) string {
	switch job.kind {
	case "test":
		return "Nubbe webhook test"
	case "summary":
		return "Nubbe notifications"
	case "private":
		return fmt.Sprintf("PM from %s (%s)", job.sender, job.network)
	default:
		return fmt.Sprintf("Highlight in %s (%s)", job.target, job.network)
	}
}

func sanitizeHeader(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\r' || c == '\n' || c == '\t':
			b.WriteByte(' ')
		case c < 0x20 || c == 0x7f:
			continue
		default:
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func isServiceNick(nick string) bool {
	_, ok := serviceNicks[strings.ToLower(nick)]
	return ok
}

// parseCTCP inspects an IRC message text for CTCP framing (\x01...\x01).
// Non-CTCP messages return (text, false, true).
// CTCP ACTION messages return (actionText, true, true).
// All other CTCP messages return ("", false, false).
func parseCTCP(text string) (string, bool, bool) {
	if !strings.HasPrefix(text, "\x01") {
		return text, false, true
	}
	inner := strings.TrimPrefix(text, "\x01")
	inner = strings.TrimSuffix(inner, "\x01")
	if len(inner) >= 7 && strings.EqualFold(inner[:7], "ACTION ") {
		return inner[7:], true, true
	}
	if strings.EqualFold(inner, "ACTION") {
		return "", true, true
	}
	return "", false, false
}

// stripIRCFormat removes common mIRC formatting control codes (bold, color,
// italic, underline, reverse, reset) before highlight matching.
func stripIRCFormat(s string) string {
	if !strings.ContainsAny(s, "\x02\x03\x0f\x16\x1d\x1e\x1f") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 0x02, 0x0f, 0x16, 0x1d, 0x1e, 0x1f:
			continue
		case 0x03:
			// Skip optional foreground (1-2 digits) and optional ,background (1-2 digits).
			j := i + 1
			for digits := 0; digits < 2 && j < len(s) && s[j] >= '0' && s[j] <= '9'; digits++ {
				j++
			}
			if j > i+1 && j < len(s) && s[j] == ',' {
				k := j + 1
				for digits := 0; digits < 2 && k < len(s) && s[k] >= '0' && s[k] <= '9'; digits++ {
					k++
				}
				if k > j+1 {
					j = k
				}
			}
			i = j - 1
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// containsWordFold reports whether word appears in text case-insensitively at
// word boundaries (the characters immediately before and after the match must
// not be letters, digits, or underscores). Safe for IRC nicks containing regex
// metacharacters such as [, ], ^, |.
func containsWordFold(text, word string) bool {
	if word == "" || text == "" {
		return false
	}
	lowerText := strings.ToLower(text)
	lowerWord := strings.ToLower(word)

	offset := 0
	for offset <= len(lowerText)-len(lowerWord) {
		idx := strings.Index(lowerText[offset:], lowerWord)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerWord)

		leftOK := true
		if start > 0 {
			r, _ := utf8.DecodeLastRuneInString(lowerText[:start])
			leftOK = !isWordRune(r)
		}
		rightOK := true
		if end < len(lowerText) {
			r, _ := utf8.DecodeRuneInString(lowerText[end:])
			rightOK = !isWordRune(r)
		}
		if leftOK && rightOK {
			return true
		}

		_, size := utf8.DecodeRuneInString(lowerText[start:])
		if size <= 0 {
			size = 1
		}
		offset = start + size
	}
	return false
}

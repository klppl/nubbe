// Package fail2ban temporarily blocks IRC clients after repeated authentication failures.
package fail2ban

import (
	"container/heap"
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klppl/nubbe/plugin"
)

const pluginName = "fail2ban"

func init() { plugin.Register(New) }

const (
	KeyTimeout = "timeout"
	KeyCount   = "count"
	KeyWindow  = "window"
	KeyAllow   = "allow"
)

const (
	maxTracked     = 4096
	banStorePrefix = "ban:"
)

type persistedBan struct {
	Until    time.Time `json:"until"`
	Failures int       `json:"failures"`
}

type attempt struct {
	failures    []time.Time
	bannedUntil time.Time
	banFailures int
}

type Plugin struct {
	timeout, window time.Duration
	count           int
	allow           []netip.Prefix
	nowFn           func() time.Time

	storeMu sync.Mutex // serializes Store writes outside mu

	mu              sync.Mutex
	ctx             context.Context
	host            plugin.Host
	tracked         map[netip.Addr]attempt
	ages            map[netip.Addr]*attemptAge
	failures        attemptQueue
	bans            attemptQueue
	nextPrune       time.Time
	bansCounter     plugin.Counter
	blocksCounter   plugin.Counter
	failuresCounter plugin.Counter
}

var (
	_ plugin.Plugin                 = (*Plugin)(nil)
	_ plugin.Describer              = (*Plugin)(nil)
	_ plugin.Configurable           = (*Plugin)(nil)
	_ plugin.ServerSettingsProvider = (*Plugin)(nil)
	_ plugin.Initializer            = (*Plugin)(nil)
	_ plugin.AuthHook               = (*Plugin)(nil)
	_ plugin.CommandProvider        = (*Plugin)(nil)
	_ plugin.PanelProvider          = (*Plugin)(nil)
	_ plugin.ActionProvider         = (*Plugin)(nil)
)

func New() plugin.Plugin {
	return &Plugin{
		timeout: 15 * time.Minute, window: 15 * time.Minute, count: 5,
		nowFn: time.Now, tracked: make(map[netip.Addr]attempt),
		ages:            make(map[netip.Addr]*attemptAge),
		bansCounter:     plugin.NoopCounter(),
		blocksCounter:   plugin.NoopCounter(),
		failuresCounter: plugin.NoopCounter(),
	}
}

func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.ctx = ctx
	p.host = host
	if host != nil {
		p.bansCounter = host.Counter("bans_total", "Total number of IP bans created by fail2ban.")
		p.blocksCounter = host.Counter("blocks_total", "Total number of connection attempts blocked by fail2ban.")
		p.failuresCounter = host.Counter("failures_total", "Total number of failed authentication attempts recorded by fail2ban.")
	}
	p.mu.Unlock()

	if host == nil {
		return nil
	}
	p.loadPersistedBans(ctx, host)
	return nil
}

func (p *Plugin) loadPersistedBans(ctx context.Context, host plugin.Host) {
	entries := host.Store().List("", "", banStorePrefix)
	if len(entries) == 0 {
		return
	}
	now := p.nowFn()
	var staleKeys []string

	p.mu.Lock()
	for k, raw := range entries {
		rawIP := strings.TrimPrefix(k, banStorePrefix)
		ip := p.trackedIP(rawIP)
		if !ip.IsValid() {
			staleKeys = append(staleKeys, k)
			continue
		}
		rec, err := plugin.JSONValue[persistedBan](k).Decode(raw)
		if err != nil || !now.Before(rec.Until) {
			staleKeys = append(staleKeys, k)
			continue
		}
		if p.makeRoom(ip, now) {
			p.track(ip, attempt{bannedUntil: rec.Until, banFailures: rec.Failures})
		}
	}
	p.mu.Unlock()

	for _, k := range staleKeys {
		_ = host.Store().Delete(ctx, "", "", k)
	}
}

func (p *Plugin) getHostAndCtx() (plugin.Host, context.Context) {
	p.mu.Lock()
	h, ctx := p.host, p.ctx
	p.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	return h, ctx
}

func (p *Plugin) persistBanState(ctx context.Context, ip netip.Addr) {
	h, bgCtx := p.getHostAndCtx()
	if h == nil {
		return
	}
	if ctx == nil {
		ctx = bgCtx
	}
	p.storeMu.Lock()
	defer p.storeMu.Unlock()

	now := p.nowFn()
	p.mu.Lock()
	a, exists := p.tracked[ip]
	active := exists && now.Before(a.bannedUntil)
	rec := persistedBan{Until: a.bannedUntil.UTC(), Failures: a.banFailures}
	p.mu.Unlock()

	key := banStorePrefix + ip.String()
	if !active {
		if err := h.Store().Delete(ctx, "", "", key); err != nil && h.Logger() != nil {
			h.Logger().Warn("fail2ban: failed to delete persisted ban", "ip", ip.String(), "err", err)
		}
		return
	}
	value := plugin.JSONValue[persistedBan](key)
	if err := value.Set(ctx, h.Store(), "", "", rec); err != nil && h.Logger() != nil {
		h.Logger().Warn("fail2ban: failed to persist ban", "ip", ip.String(), "err", err)
	}
}

func (p *Plugin) deleteExpiredBansAsync(ips []netip.Addr) {
	if len(ips) == 0 {
		return
	}
	h, ctx := p.getHostAndCtx()
	if h == nil {
		return
	}
	go func() {
		for _, ip := range ips {
			if ctx.Err() != nil {
				return
			}
			p.persistBanState(ctx, ip)
		}
	}()
}

func (p *Plugin) Name() string { return pluginName }
func (p *Plugin) Description() string {
	return "Temporarily bans IPs after repeated failed IRC logins."
}

func (p *Plugin) ServerSettings() []plugin.Setting {
	return []plugin.Setting{
		{Key: KeyTimeout, Label: "Ban duration", Type: plugin.SettingText, Default: "15m", Help: "Go duration, for example 10m"},
		{Key: KeyCount, Label: "Failed attempts", Type: plugin.SettingNumber, Default: "5", Help: ""},
		{Key: KeyWindow, Label: "Failure window", Type: plugin.SettingText, Default: "15m", Help: "Go duration, for example 5m"},
		{Key: KeyAllow, Label: "Allowed IP addresses or CIDRs", Type: plugin.SettingList, Default: "", Help: ""},
	}
}

func (p *Plugin) Configure(cfg map[string][]string) error {
	for key, values := range cfg {
		if key != KeyAllow && len(values) != 1 {
			return fmt.Errorf("%s requires one value", key)
		}
		switch key {
		case KeyTimeout, KeyWindow:
			d, err := time.ParseDuration(values[0])
			if err != nil || d <= 0 {
				return fmt.Errorf("%s must be a positive duration", key)
			}
			if key == KeyTimeout {
				p.timeout = d
			} else {
				p.window = d
			}
		case KeyCount:
			count, err := strconv.Atoi(values[0])
			if err != nil || count < 1 || count > 1024 {
				return fmt.Errorf("count must be between 1 and 1024")
			}
			p.count = count
		case KeyAllow:
			for _, value := range values {
				if ip, err := netip.ParseAddr(value); err == nil && ip.Zone() == "" {
					ip = ip.Unmap()
					p.allow = append(p.allow, netip.PrefixFrom(ip, ip.BitLen()))
					continue
				}
				prefix, err := netip.ParsePrefix(value)
				if err != nil {
					return fmt.Errorf("allow requires an IP address or CIDR")
				}
				if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
					prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
				}
				p.allow = append(p.allow, prefix.Masked())
			}
		default:
			return fmt.Errorf("unknown option %q", key)
		}
	}
	return nil
}

func (p *Plugin) trackedIP(raw string) netip.Addr {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}
	}
	ip = ip.WithZone("").Unmap()
	if ip.IsLoopback() {
		return netip.Addr{}
	}
	for _, prefix := range p.allow {
		if prefix.Contains(ip) {
			return netip.Addr{}
		}
	}
	return trackingKey(ip)
}

func trackingKey(ip netip.Addr) netip.Addr {
	ip = ip.WithZone("").Unmap()
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	return ip
}

type attemptAge struct {
	ip     netip.Addr
	at     time.Time
	banned bool
	index  int
}

type attemptQueue []*attemptAge

func (q attemptQueue) Len() int           { return len(q) }
func (q attemptQueue) Less(i, j int) bool { return q[i].at.Before(q[j].at) }
func (q attemptQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].index, q[j].index = i, j
}
func (q *attemptQueue) Push(x any) {
	a := x.(*attemptAge)
	a.index = len(*q)
	*q = append(*q, a)
}
func (q *attemptQueue) Pop() any {
	last := len(*q) - 1
	a := (*q)[last]
	(*q)[last] = nil
	*q = (*q)[:last]
	return a
}

func (p *Plugin) removeAge(ip netip.Addr) {
	if a := p.ages[ip]; a != nil {
		if a.banned {
			heap.Remove(&p.bans, a.index)
		} else {
			heap.Remove(&p.failures, a.index)
		}
		delete(p.ages, ip)
	}
}

func (p *Plugin) track(ip netip.Addr, a attempt) {
	p.removeAge(ip)
	p.tracked[ip] = a
	age := &attemptAge{ip: ip, at: a.bannedUntil, banned: !a.bannedUntil.IsZero()}
	if age.banned {
		heap.Push(&p.bans, age)
	} else {
		age.at = a.failures[len(a.failures)-1]
		heap.Push(&p.failures, age)
	}
	p.ages[ip] = age
}

func (p *Plugin) untrack(ip netip.Addr) {
	p.removeAge(ip)
	delete(p.tracked, ip)
}

func (p *Plugin) makeRoom(ip netip.Addr, now time.Time) bool {
	if _, exists := p.tracked[ip]; exists || len(p.tracked) < maxTracked {
		return true
	}
	var oldest *attemptAge
	if len(p.failures) > 0 {
		oldest = p.failures[0]
	}
	if len(p.bans) > 0 {
		expired := p.bans[0]
		if !now.Before(expired.at) && (oldest == nil || expired.at.Before(oldest.at)) {
			oldest = expired
		}
	}
	if oldest == nil {
		return false
	}
	p.untrack(oldest.ip)
	return true
}

func (p *Plugin) prune(now time.Time) []netip.Addr {
	if now.Before(p.nextPrune) {
		return nil
	}
	p.nextPrune = now.Add(time.Second)
	cutoff := now.Add(-p.window)
	var expiredBans []netip.Addr
	for ip, a := range p.tracked {
		if !now.Before(a.bannedUntil) && (len(a.failures) == 0 || !a.failures[len(a.failures)-1].After(cutoff)) {
			if !a.bannedUntil.IsZero() {
				expiredBans = append(expiredBans, ip)
			}
			p.untrack(ip)
		}
	}
	return expiredBans
}

func (p *Plugin) OnConnectionAttempt(_ context.Context, ev *plugin.AuthEvent) plugin.Verdict {
	ip := p.trackedIP(ev.RemoteIP)
	if !ip.IsValid() {
		return plugin.Continue
	}
	p.mu.Lock()
	now := p.nowFn()
	expired := p.prune(now)
	blocked := now.Before(p.tracked[ip].bannedUntil)
	blocksCounter := p.blocksCounter
	p.mu.Unlock()

	p.deleteExpiredBansAsync(expired)
	if blocked {
		blocksCounter.Inc()
		return plugin.Drop
	}
	return plugin.Continue
}

func (p *Plugin) OnAuthResult(ctx context.Context, ev *plugin.AuthEvent) {
	ip := p.trackedIP(ev.RemoteIP)
	if !ip.IsValid() {
		return
	}
	p.mu.Lock()
	now := p.nowFn()
	expired := p.prune(now)
	a := p.tracked[ip]
	if now.Before(a.bannedUntil) {
		p.mu.Unlock()
		p.deleteExpiredBansAsync(expired)
		return
	}
	if ev.Err == nil {
		p.untrack(ip)
		p.mu.Unlock()
		p.deleteExpiredBansAsync(expired)
		return
	}
	failuresCounter := p.failuresCounter
	bansCounter := p.bansCounter
	if !p.makeRoom(ip, now) {
		p.mu.Unlock()
		failuresCounter.Inc()
		p.deleteExpiredBansAsync(expired)
		return
	}
	cutoff := now.Add(-p.window)
	a.failures = slices.DeleteFunc(a.failures, func(t time.Time) bool {
		return !t.After(cutoff)
	})
	a.failures = append(a.failures, now)
	bannedNow := false
	if len(a.failures) >= p.count {
		a = attempt{bannedUntil: now.Add(p.timeout), banFailures: len(a.failures)}
		bannedNow = true
	}
	p.track(ip, a)
	p.mu.Unlock()

	failuresCounter.Inc()
	p.deleteExpiredBansAsync(expired)
	if bannedNow {
		bansCounter.Inc()
		p.persistBanState(ctx, ip)
	}
}

func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{{
		Name: "fail2ban", Usage: "list | unban <ip>", Admin: true,
		Desc: "List or remove temporary IP bans.", Handler: p.command,
	}}
}

func (p *Plugin) command(ctx context.Context, cmd *plugin.CommandContext, args []string) error {
	if !cmd.Admin {
		return fmt.Errorf("you must be an admin to use this command")
	}
	switch {
	case len(args) == 1 && args[0] == "list":
		now := p.nowFn()
		p.mu.Lock()
		expired := p.prune(now)
		var entries []string
		for ip, a := range p.tracked {
			if now.Before(a.bannedUntil) {
				entries = append(entries, fmt.Sprintf("%s until %s", ip, a.bannedUntil.UTC().Format(time.RFC3339)))
			}
		}
		p.mu.Unlock()
		p.deleteExpiredBansAsync(expired)
		slices.Sort(entries)
		if len(entries) == 0 {
			cmd.Reply("No active bans.")
		}
		for _, entry := range entries {
			cmd.Reply(entry)
		}
	case len(args) == 2 && args[0] == "unban":
		msg, err := p.unbanIP(ctx, args[1])
		if err != nil {
			return err
		}
		cmd.Reply(msg)
	default:
		return fmt.Errorf("usage: fail2ban list | unban <ip>")
	}
	return nil
}

func (p *Plugin) banIP(ctx context.Context, rawIP, rawMinutes string) (string, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return "", fmt.Errorf("invalid IP address")
	}
	ip = ip.WithZone("").Unmap()
	key := p.trackedIP(ip.String())
	if !key.IsValid() {
		return "", fmt.Errorf("IP address %s is exempt (loopback or allowlisted)", ip)
	}
	ip = key
	dur := p.timeout
	if strings.TrimSpace(rawMinutes) != "" {
		m, err := strconv.ParseInt(strings.TrimSpace(rawMinutes), 10, 64)
		if err != nil || m <= 0 || m > 525600 {
			return "", fmt.Errorf("minutes must be between 1 and 525600")
		}
		dur = time.Duration(m) * time.Minute
	}
	p.mu.Lock()
	now := p.nowFn()
	expired := p.prune(now)
	if !p.makeRoom(ip, now) {
		p.mu.Unlock()
		p.deleteExpiredBansAsync(expired)
		return "", fmt.Errorf("ban table is full")
	}
	cutoff := now.Add(-p.window)
	prev := p.tracked[ip]
	activeFailures := prev.banFailures
	if !now.Before(prev.bannedUntil) {
		activeFailures = 0
		for _, t := range prev.failures {
			if t.After(cutoff) {
				activeFailures++
			}
		}
	}
	until := now.Add(dur)
	p.track(ip, attempt{bannedUntil: until, banFailures: activeFailures})
	bansCounter := p.bansCounter
	p.mu.Unlock()

	p.deleteExpiredBansAsync(expired)
	bansCounter.Inc()
	p.persistBanState(ctx, ip)
	return fmt.Sprintf("Banned %s until %s", ip.String(), until.UTC().Format(time.RFC3339)), nil
}

func (p *Plugin) unbanIP(ctx context.Context, rawIP string) (string, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return "", fmt.Errorf("invalid IP address")
	}
	ip = trackingKey(ip)
	p.mu.Lock()
	p.untrack(ip)
	p.mu.Unlock()
	p.persistBanState(ctx, ip)
	return "Cleared login failures and any ban for " + ip.String(), nil
}

func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeServer {
		return nil, nil
	}
	type banEntry struct {
		ip       netip.Addr
		failures int
		until    time.Time
	}
	type failEntry struct {
		ip         netip.Addr
		count      int
		windowEnds time.Time
	}

	p.mu.Lock()
	now := p.nowFn()
	expired := p.prune(now)
	cutoff := now.Add(-p.window)
	var bans []banEntry
	var failures []failEntry
	for ip, a := range p.tracked {
		if now.Before(a.bannedUntil) {
			bans = append(bans, banEntry{ip: ip, failures: a.banFailures, until: a.bannedUntil})
			continue
		}
		var count int
		var latest time.Time
		for _, t := range a.failures {
			if t.After(cutoff) {
				count++
				if t.After(latest) {
					latest = t
				}
			}
		}
		if count > 0 {
			failures = append(failures, failEntry{ip: ip, count: count, windowEnds: latest.Add(p.window)})
		}
	}
	p.mu.Unlock()
	p.deleteExpiredBansAsync(expired)

	slices.SortFunc(bans, func(a, b banEntry) int { return a.ip.Compare(b.ip) })
	slices.SortFunc(failures, func(a, b failEntry) int { return a.ip.Compare(b.ip) })

	banRows := make([]plugin.PanelRow, 0, len(bans))
	for _, b := range bans {
		failStr := "manual"
		if b.failures > 0 {
			failStr = strconv.Itoa(b.failures)
		}
		banRows = append(banRows, plugin.PanelRow{
			Cells: []string{b.ip.String(), failStr, b.until.UTC().Format(time.RFC3339)},
			Actions: []plugin.RowAction{{
				Action: "unban",
				Label:  "Unban",
				Values: map[string]string{"ip": b.ip.String()},
			}},
		})
	}

	failRows := make([]plugin.PanelRow, 0, len(failures))
	for _, f := range failures {
		failRows = append(failRows, plugin.PanelRow{
			Cells: []string{f.ip.String(), strconv.Itoa(f.count), f.windowEnds.UTC().Format(time.RFC3339)},
		})
	}

	return []plugin.Panel{
		{
			Key:     "bans",
			Title:   "Bans",
			Columns: []string{"IP", "Failures", "Banned until"},
			Rows:    banRows,
			Empty:   "No active bans.",
		},
		{
			Key:     "failures",
			Title:   "Recent failures",
			Columns: []string{"IP", "Count", "Window ends"},
			Rows:    failRows,
			Empty:   "No recent login failures.",
		},
	}, nil
}

func (p *Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "ban",
			Label: "Ban IP",
			Help:  "Temporarily ban an IP address from connecting.",
			Scope: plugin.ScopeServer,
			Fields: []plugin.Setting{
				{Key: "ip", Label: "IP address", Type: plugin.SettingText},
				{Key: "minutes", Label: "Minutes", Help: "Ban duration in minutes (default: configured timeout)", Type: plugin.SettingNumber},
			},
		},
		{
			Key:   "unban",
			Label: "Unban IP",
			Help:  "Clear login failures and any ban for an IP address.",
			Scope: plugin.ScopeServer,
			Fields: []plugin.Setting{
				{Key: "ip", Label: "IP address", Type: plugin.SettingText},
			},
		},
	}
}

func (p *Plugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	switch key {
	case "ban":
		msg, err := p.banIP(ctx, req.Values["ip"], req.Values["minutes"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "unban":
		msg, err := p.unbanIP(ctx, req.Values["ip"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

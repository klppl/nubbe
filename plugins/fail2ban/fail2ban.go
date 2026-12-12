// Package fail2ban temporarily blocks IRC clients after repeated authentication failures.
package fail2ban

import (
	"container/heap"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klppl/nubbe/plugin"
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

type guard struct {
	timeout, window time.Duration
	count           int
	allow           []netip.Prefix
	now             func() time.Time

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
	_ plugin.Plugin                 = (*guard)(nil)
	_ plugin.Describer              = (*guard)(nil)
	_ plugin.Configurable           = (*guard)(nil)
	_ plugin.ServerSettingsProvider = (*guard)(nil)
	_ plugin.Initializer            = (*guard)(nil)
	_ plugin.AuthHook               = (*guard)(nil)
	_ plugin.CommandProvider        = (*guard)(nil)
	_ plugin.PanelProvider          = (*guard)(nil)
	_ plugin.ActionProvider         = (*guard)(nil)
)

func New() plugin.Plugin {
	return &guard{
		timeout: 15 * time.Minute, window: 15 * time.Minute, count: 5,
		now: time.Now, tracked: make(map[netip.Addr]attempt),
		ages:            make(map[netip.Addr]*attemptAge),
		bansCounter:     plugin.NoopCounter(),
		blocksCounter:   plugin.NoopCounter(),
		failuresCounter: plugin.NoopCounter(),
	}
}

func (g *guard) Init(ctx context.Context, host plugin.Host) error {
	g.mu.Lock()
	g.ctx = ctx
	g.host = host
	if host != nil {
		g.bansCounter = host.Counter("bans_total", "Total number of IP bans created by fail2ban.")
		g.blocksCounter = host.Counter("blocks_total", "Total number of connection attempts blocked by fail2ban.")
		g.failuresCounter = host.Counter("failures_total", "Total number of failed authentication attempts recorded by fail2ban.")
	}
	g.mu.Unlock()

	if host == nil {
		return nil
	}
	g.loadPersistedBans(ctx, host)
	return nil
}

func (g *guard) loadPersistedBans(ctx context.Context, host plugin.Host) {
	entries := host.Store().List("", "", banStorePrefix)
	if len(entries) == 0 {
		return
	}
	now := g.now()
	var staleKeys []string

	g.mu.Lock()
	for k, raw := range entries {
		rawIP := strings.TrimPrefix(k, banStorePrefix)
		ip := g.trackedIP(rawIP)
		if !ip.IsValid() {
			staleKeys = append(staleKeys, k)
			continue
		}
		var rec persistedBan
		if err := json.Unmarshal([]byte(raw), &rec); err != nil || !now.Before(rec.Until) {
			staleKeys = append(staleKeys, k)
			continue
		}
		if g.makeRoom(ip, now) {
			g.track(ip, attempt{bannedUntil: rec.Until, banFailures: rec.Failures})
		}
	}
	g.mu.Unlock()

	for _, k := range staleKeys {
		_ = host.Store().Delete(ctx, "", "", k)
	}
}

func (g *guard) getHostAndCtx() (plugin.Host, context.Context) {
	g.mu.Lock()
	h, ctx := g.host, g.ctx
	g.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	return h, ctx
}

func (g *guard) persistBanState(ctx context.Context, ip netip.Addr) {
	h, bgCtx := g.getHostAndCtx()
	if h == nil {
		return
	}
	if ctx == nil {
		ctx = bgCtx
	}
	g.storeMu.Lock()
	defer g.storeMu.Unlock()

	now := g.now()
	g.mu.Lock()
	a, exists := g.tracked[ip]
	active := exists && now.Before(a.bannedUntil)
	rec := persistedBan{Until: a.bannedUntil.UTC(), Failures: a.banFailures}
	g.mu.Unlock()

	key := banStorePrefix + ip.String()
	if !active {
		if err := h.Store().Delete(ctx, "", "", key); err != nil && h.Logger() != nil {
			h.Logger().Warn("fail2ban: failed to delete persisted ban", "ip", ip.String(), "err", err)
		}
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	if err := h.Store().Set(ctx, "", "", key, string(raw)); err != nil && h.Logger() != nil {
		h.Logger().Warn("fail2ban: failed to persist ban", "ip", ip.String(), "err", err)
	}
}

func (g *guard) deleteExpiredBansAsync(ips []netip.Addr) {
	if len(ips) == 0 {
		return
	}
	h, ctx := g.getHostAndCtx()
	if h == nil {
		return
	}
	go func() {
		for _, ip := range ips {
			if ctx.Err() != nil {
				return
			}
			g.persistBanState(ctx, ip)
		}
	}()
}

func init() { plugin.Register(New) }

func (*guard) Name() string        { return "fail2ban" }
func (*guard) Description() string { return "Temporarily bans IPs after repeated failed IRC logins." }

func (*guard) ServerSettings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "timeout", Label: "Ban duration", Type: plugin.SettingText, Default: "15m", Help: "Go duration, for example 10m"},
		{Key: "count", Label: "Failed attempts", Type: plugin.SettingNumber, Default: "5", Help: ""},
		{Key: "window", Label: "Failure window", Type: plugin.SettingText, Default: "15m", Help: "Go duration, for example 5m"},
		{Key: "allow", Label: "Allowed IP addresses or CIDRs", Type: plugin.SettingList, Default: "", Help: ""},
	}
}

func (g *guard) Configure(cfg map[string][]string) error {
	for key, values := range cfg {
		if key != "allow" && len(values) != 1 {
			return fmt.Errorf("%s requires one value", key)
		}
		switch key {
		case "timeout", "window":
			d, err := time.ParseDuration(values[0])
			if err != nil || d <= 0 {
				return fmt.Errorf("%s must be a positive duration", key)
			}
			if key == "timeout" {
				g.timeout = d
			} else {
				g.window = d
			}
		case "count":
			count, err := strconv.Atoi(values[0])
			if err != nil || count < 1 || count > 1024 {
				return fmt.Errorf("count must be between 1 and 1024")
			}
			g.count = count
		case "allow":
			for _, value := range values {
				if ip, err := netip.ParseAddr(value); err == nil && ip.Zone() == "" {
					ip = ip.Unmap()
					g.allow = append(g.allow, netip.PrefixFrom(ip, ip.BitLen()))
					continue
				}
				prefix, err := netip.ParsePrefix(value)
				if err != nil {
					return fmt.Errorf("allow requires an IP address or CIDR")
				}
				if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
					prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
				}
				g.allow = append(g.allow, prefix.Masked())
			}
		default:
			return fmt.Errorf("unknown option %q", key)
		}
	}
	return nil
}

func (g *guard) trackedIP(raw string) netip.Addr {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}
	}
	ip = ip.WithZone("").Unmap()
	if ip.IsLoopback() {
		return netip.Addr{}
	}
	for _, prefix := range g.allow {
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

func (g *guard) removeAge(ip netip.Addr) {
	if a := g.ages[ip]; a != nil {
		if a.banned {
			heap.Remove(&g.bans, a.index)
		} else {
			heap.Remove(&g.failures, a.index)
		}
		delete(g.ages, ip)
	}
}

func (g *guard) track(ip netip.Addr, a attempt) {
	g.removeAge(ip)
	g.tracked[ip] = a
	age := &attemptAge{ip: ip, at: a.bannedUntil, banned: !a.bannedUntil.IsZero()}
	if age.banned {
		heap.Push(&g.bans, age)
	} else {
		age.at = a.failures[len(a.failures)-1]
		heap.Push(&g.failures, age)
	}
	g.ages[ip] = age
}

func (g *guard) untrack(ip netip.Addr) {
	g.removeAge(ip)
	delete(g.tracked, ip)
}

func (g *guard) makeRoom(ip netip.Addr, now time.Time) bool {
	if _, exists := g.tracked[ip]; exists || len(g.tracked) < maxTracked {
		return true
	}
	var oldest *attemptAge
	if len(g.failures) > 0 {
		oldest = g.failures[0]
	}
	if len(g.bans) > 0 {
		expired := g.bans[0]
		if !now.Before(expired.at) && (oldest == nil || expired.at.Before(oldest.at)) {
			oldest = expired
		}
	}
	if oldest == nil {
		return false
	}
	g.untrack(oldest.ip)
	return true
}

func (g *guard) prune(now time.Time) []netip.Addr {
	if now.Before(g.nextPrune) {
		return nil
	}
	g.nextPrune = now.Add(time.Second)
	cutoff := now.Add(-g.window)
	var expiredBans []netip.Addr
	for ip, a := range g.tracked {
		if !now.Before(a.bannedUntil) && (len(a.failures) == 0 || !a.failures[len(a.failures)-1].After(cutoff)) {
			if !a.bannedUntil.IsZero() {
				expiredBans = append(expiredBans, ip)
			}
			g.untrack(ip)
		}
	}
	return expiredBans
}

func (g *guard) OnConnectionAttempt(_ context.Context, ev *plugin.AuthEvent) plugin.Verdict {
	ip := g.trackedIP(ev.RemoteIP)
	if !ip.IsValid() {
		return plugin.Continue
	}
	g.mu.Lock()
	now := g.now()
	expired := g.prune(now)
	blocked := now.Before(g.tracked[ip].bannedUntil)
	blocksCounter := g.blocksCounter
	g.mu.Unlock()

	g.deleteExpiredBansAsync(expired)
	if blocked {
		blocksCounter.Inc()
		return plugin.Drop
	}
	return plugin.Continue
}

func (g *guard) OnAuthResult(ctx context.Context, ev *plugin.AuthEvent) {
	ip := g.trackedIP(ev.RemoteIP)
	if !ip.IsValid() {
		return
	}
	g.mu.Lock()
	now := g.now()
	expired := g.prune(now)
	a := g.tracked[ip]
	if now.Before(a.bannedUntil) {
		g.mu.Unlock()
		g.deleteExpiredBansAsync(expired)
		return
	}
	if ev.Err == nil {
		g.untrack(ip)
		g.mu.Unlock()
		g.deleteExpiredBansAsync(expired)
		return
	}
	failuresCounter := g.failuresCounter
	bansCounter := g.bansCounter
	if !g.makeRoom(ip, now) {
		g.mu.Unlock()
		failuresCounter.Inc()
		g.deleteExpiredBansAsync(expired)
		return
	}
	cutoff := now.Add(-g.window)
	a.failures = slices.DeleteFunc(a.failures, func(t time.Time) bool {
		return !t.After(cutoff)
	})
	a.failures = append(a.failures, now)
	bannedNow := false
	if len(a.failures) >= g.count {
		a = attempt{bannedUntil: now.Add(g.timeout), banFailures: len(a.failures)}
		bannedNow = true
	}
	g.track(ip, a)
	g.mu.Unlock()

	failuresCounter.Inc()
	g.deleteExpiredBansAsync(expired)
	if bannedNow {
		bansCounter.Inc()
		g.persistBanState(ctx, ip)
	}
}

func (g *guard) Commands() []plugin.Command {
	return []plugin.Command{{
		Name: "fail2ban", Usage: "list | unban <ip>", Admin: true,
		Desc: "List or remove temporary IP bans.", Handler: g.command,
	}}
}

func (g *guard) command(ctx context.Context, cmd *plugin.CommandContext, args []string) error {
	if !cmd.Admin {
		return fmt.Errorf("you must be an admin to use this command")
	}
	switch {
	case len(args) == 1 && args[0] == "list":
		now := g.now()
		g.mu.Lock()
		expired := g.prune(now)
		var entries []string
		for ip, a := range g.tracked {
			if now.Before(a.bannedUntil) {
				entries = append(entries, fmt.Sprintf("%s until %s", ip, a.bannedUntil.UTC().Format(time.RFC3339)))
			}
		}
		g.mu.Unlock()
		g.deleteExpiredBansAsync(expired)
		slices.Sort(entries)
		if len(entries) == 0 {
			cmd.Reply("No active bans.")
		}
		for _, entry := range entries {
			cmd.Reply(entry)
		}
	case len(args) == 2 && args[0] == "unban":
		msg, err := g.unbanIP(ctx, args[1])
		if err != nil {
			return err
		}
		cmd.Reply(msg)
	default:
		return fmt.Errorf("usage: fail2ban list | unban <ip>")
	}
	return nil
}

func (g *guard) banIP(ctx context.Context, rawIP, rawMinutes string) (string, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return "", fmt.Errorf("invalid IP address")
	}
	ip = ip.WithZone("").Unmap()
	key := g.trackedIP(ip.String())
	if !key.IsValid() {
		return "", fmt.Errorf("IP address %s is exempt (loopback or allowlisted)", ip)
	}
	ip = key
	dur := g.timeout
	if strings.TrimSpace(rawMinutes) != "" {
		m, err := strconv.ParseInt(strings.TrimSpace(rawMinutes), 10, 64)
		if err != nil || m <= 0 || m > 525600 {
			return "", fmt.Errorf("minutes must be between 1 and 525600")
		}
		dur = time.Duration(m) * time.Minute
	}
	g.mu.Lock()
	now := g.now()
	expired := g.prune(now)
	if !g.makeRoom(ip, now) {
		g.mu.Unlock()
		g.deleteExpiredBansAsync(expired)
		return "", fmt.Errorf("ban table is full")
	}
	cutoff := now.Add(-g.window)
	prev := g.tracked[ip]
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
	g.track(ip, attempt{bannedUntil: until, banFailures: activeFailures})
	bansCounter := g.bansCounter
	g.mu.Unlock()

	g.deleteExpiredBansAsync(expired)
	bansCounter.Inc()
	g.persistBanState(ctx, ip)
	return fmt.Sprintf("Banned %s until %s", ip.String(), until.UTC().Format(time.RFC3339)), nil
}

func (g *guard) unbanIP(ctx context.Context, rawIP string) (string, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return "", fmt.Errorf("invalid IP address")
	}
	ip = trackingKey(ip)
	g.mu.Lock()
	g.untrack(ip)
	g.mu.Unlock()
	g.persistBanState(ctx, ip)
	return "Cleared login failures and any ban for " + ip.String(), nil
}

func (g *guard) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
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

	g.mu.Lock()
	now := g.now()
	expired := g.prune(now)
	cutoff := now.Add(-g.window)
	var bans []banEntry
	var failures []failEntry
	for ip, a := range g.tracked {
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
			failures = append(failures, failEntry{ip: ip, count: count, windowEnds: latest.Add(g.window)})
		}
	}
	g.mu.Unlock()
	g.deleteExpiredBansAsync(expired)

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

func (*guard) Actions() []plugin.Action {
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

func (g *guard) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	switch key {
	case "ban":
		msg, err := g.banIP(ctx, req.Values["ip"], req.Values["minutes"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "unban":
		msg, err := g.unbanIP(ctx, req.Values["ip"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

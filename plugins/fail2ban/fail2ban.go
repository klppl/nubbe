// Package fail2ban temporarily blocks IRC clients after repeated authentication failures.
package fail2ban

import (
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

const maxTracked = 4096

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

	mu        sync.Mutex
	tracked   map[netip.Addr]attempt
	nextPrune time.Time
}

var (
	_ plugin.Plugin          = (*guard)(nil)
	_ plugin.Describer       = (*guard)(nil)
	_ plugin.Configurable    = (*guard)(nil)
	_ plugin.AuthHook        = (*guard)(nil)
	_ plugin.CommandProvider = (*guard)(nil)
	_ plugin.PanelProvider   = (*guard)(nil)
	_ plugin.ActionProvider  = (*guard)(nil)
)

func New() plugin.Plugin {
	return &guard{
		timeout: 15 * time.Minute, window: 15 * time.Minute, count: 5,
		now: time.Now, tracked: make(map[netip.Addr]attempt),
	}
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

func (g *guard) makeRoom(ip netip.Addr, now time.Time) bool {
	if _, exists := g.tracked[ip]; exists || len(g.tracked) < maxTracked {
		return true
	}
	var oldest netip.Addr
	var oldestTime time.Time
	for key, a := range g.tracked {
		if now.Before(a.bannedUntil) {
			continue
		}
		last := a.bannedUntil
		if len(a.failures) > 0 {
			last = a.failures[len(a.failures)-1]
		}
		if !oldest.IsValid() || last.Before(oldestTime) {
			oldest, oldestTime = key, last
		}
	}
	if !oldest.IsValid() {
		return false
	}
	delete(g.tracked, oldest)
	return true
}

func (g *guard) prune(now time.Time) {
	if now.Before(g.nextPrune) {
		return
	}
	g.nextPrune = now.Add(time.Second)
	cutoff := now.Add(-g.window)
	for ip, a := range g.tracked {
		if !now.Before(a.bannedUntil) && (len(a.failures) == 0 || !a.failures[len(a.failures)-1].After(cutoff)) {
			delete(g.tracked, ip)
		}
	}
}

func (g *guard) OnConnectionAttempt(_ context.Context, ev *plugin.AuthEvent) plugin.Verdict {
	ip := g.trackedIP(ev.RemoteIP)
	if !ip.IsValid() {
		return plugin.Continue
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.prune(now)
	if now.Before(g.tracked[ip].bannedUntil) {
		return plugin.Drop
	}
	return plugin.Continue
}

func (g *guard) OnAuthResult(_ context.Context, ev *plugin.AuthEvent) {
	ip := g.trackedIP(ev.RemoteIP)
	if !ip.IsValid() {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.prune(now)
	a := g.tracked[ip]
	if now.Before(a.bannedUntil) {
		return
	}
	if ev.Err == nil {
		delete(g.tracked, ip)
		return
	}
	if !g.makeRoom(ip, now) {
		return
	}
	cutoff := now.Add(-g.window)
	a.failures = slices.DeleteFunc(a.failures, func(t time.Time) bool {
		return !t.After(cutoff)
	})
	a.failures = append(a.failures, now)
	if len(a.failures) >= g.count {
		a = attempt{bannedUntil: now.Add(g.timeout), banFailures: len(a.failures)}
	}
	g.tracked[ip] = a
}

func (g *guard) Commands() []plugin.Command {
	return []plugin.Command{{
		Name: "fail2ban", Usage: "list | unban <ip>", Admin: true,
		Desc: "List or remove temporary IP bans.", Handler: g.command,
	}}
}

func (g *guard) command(_ context.Context, cmd *plugin.CommandContext, args []string) error {
	if !cmd.Admin {
		return fmt.Errorf("you must be an admin to use this command")
	}
	switch {
	case len(args) == 1 && args[0] == "list":
		now := g.now()
		g.mu.Lock()
		g.prune(now)
		var entries []string
		for ip, a := range g.tracked {
			if now.Before(a.bannedUntil) {
				entries = append(entries, fmt.Sprintf("%s until %s", ip, a.bannedUntil.UTC().Format(time.RFC3339)))
			}
		}
		g.mu.Unlock()
		slices.Sort(entries)
		if len(entries) == 0 {
			cmd.Reply("No active bans.")
		}
		for _, entry := range entries {
			cmd.Reply(entry)
		}
	case len(args) == 2 && args[0] == "unban":
		msg, err := g.unbanIP(args[1])
		if err != nil {
			return err
		}
		cmd.Reply(msg)
	default:
		return fmt.Errorf("usage: fail2ban list | unban <ip>")
	}
	return nil
}

func (g *guard) banIP(rawIP, rawMinutes string) (string, error) {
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
	g.prune(now)
	if !g.makeRoom(ip, now) {
		g.mu.Unlock()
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
	g.tracked[ip] = attempt{bannedUntil: until, banFailures: activeFailures}
	g.mu.Unlock()
	return fmt.Sprintf("Banned %s until %s", ip.String(), until.UTC().Format(time.RFC3339)), nil
}

func (g *guard) unbanIP(rawIP string) (string, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return "", fmt.Errorf("invalid IP address")
	}
	ip = trackingKey(ip)
	g.mu.Lock()
	delete(g.tracked, ip)
	g.mu.Unlock()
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
	g.prune(now)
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

func (g *guard) RunAction(_ context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	switch key {
	case "ban":
		msg, err := g.banIP(req.Values["ip"], req.Values["minutes"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "unban":
		msg, err := g.unbanIP(req.Values["ip"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

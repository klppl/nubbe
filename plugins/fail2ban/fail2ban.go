// Package fail2ban temporarily blocks IRC clients after repeated authentication failures.
package fail2ban

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/klppl/nubbe/plugin"
)

const maxTracked = 4096

type attempt struct {
	failures    []time.Time
	bannedUntil time.Time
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
	return ip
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
	a, exists := g.tracked[ip]
	if ev.Err == nil {
		delete(g.tracked, ip)
		return
	}
	if now.Before(a.bannedUntil) || (!exists && len(g.tracked) >= maxTracked) {
		return
	}
	cutoff := now.Add(-g.window)
	a.failures = slices.DeleteFunc(a.failures, func(t time.Time) bool {
		return !t.After(cutoff)
	})
	a.failures = append(a.failures, now)
	if len(a.failures) >= g.count {
		a = attempt{bannedUntil: now.Add(g.timeout)}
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
		ip, err := netip.ParseAddr(args[1])
		if err != nil {
			return fmt.Errorf("invalid IP address")
		}
		g.mu.Lock()
		delete(g.tracked, ip.WithZone("").Unmap())
		g.mu.Unlock()
		cmd.Reply("Cleared login failures and any ban for " + ip.String())
	default:
		return fmt.Errorf("usage: fail2ban list | unban <ip>")
	}
	return nil
}

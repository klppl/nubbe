package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Embed IANA timezone database for static/container builds.

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugins/internal/lru"
)

const (
	headerStorePrefix = "header:"
	routeStorePrefix  = "route:"
	stdChannelTypes   = "#&!+"
)

// forbiddenHeaders are HTTP framing/routing headers that user-supplied custom
// headers must never override.
var forbiddenHeaders = map[string]struct{}{
	"Host":              {},
	"Content-Length":    {},
	"Transfer-Encoding": {},
	"Connection":        {},
	"Te":                {},
	"Trailer":           {},
	"Upgrade":           {},
}

type channelRoute struct {
	Channel string            `json:"channel"`
	URL     string            `json:"url"`
	Format  string            `json:"format,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type resolvedDestination struct {
	url     string
	format  string
	headers map[string]string
}

func validateHeaderName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("header name must not be empty")
	}
	if len(name) > 128 {
		return "", errors.New("header name is too long")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !isHTTPTTokenChar(c) {
			return "", fmt.Errorf("invalid header name %q", name)
		}
	}
	canon := http.CanonicalHeaderKey(name)
	if _, forbidden := forbiddenHeaders[canon]; forbidden {
		return "", fmt.Errorf("header %q cannot be overridden", canon)
	}
	return canon, nil
}

func isHTTPTTokenChar(c byte) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

func validateHeaderValue(val string) (string, error) {
	val = strings.TrimSpace(val)
	if val == "" {
		return "", errors.New("header value must not be empty")
	}
	if len(val) > 4096 {
		return "", errors.New("header value is too long")
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if c == '\r' || c == '\n' || (c < 0x20 && c != '\t') || c == 0x7f {
			return "", errors.New("header value contains invalid control characters")
		}
	}
	return val, nil
}

func parseHeaderPair(raw string) (string, string, error) {
	name, value, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", errors.New("header must be in 'Name: Value' format")
	}
	canon, err := validateHeaderName(name)
	if err != nil {
		return "", "", err
	}
	val, err := validateHeaderValue(value)
	if err != nil {
		return "", "", err
	}
	return canon, val, nil
}

func validateChannelPattern(ch string) (string, error) {
	ch = strings.TrimSpace(ch)
	if ch == "" || strings.ContainsAny(ch, " \t\r\n,") {
		return "", fmt.Errorf("invalid channel %q", ch)
	}
	if !strings.ContainsRune(stdChannelTypes, rune(ch[0])) {
		return "", fmt.Errorf("channel %q must start with a channel prefix (for example #)", ch)
	}
	return ch, nil
}

func validateFormat(format string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(format))
	switch f {
	case "", "default":
		return "", nil
	case "discord", "slack", "ntfy", "generic":
		return f, nil
	default:
		return "", fmt.Errorf("unknown format %q (expected discord, slack, ntfy, generic, or default)", format)
	}
}

func redactURLForUI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "(set)"
	}
	return strings.ToLower(u.Scheme) + "://" + u.Host + "/…"
}

func loadCustomHeaders(host plugin.Host, user, network string) map[string]string {
	if host == nil || user == "" {
		return nil
	}
	entries := host.Store().List(user, network, headerStorePrefix)
	if len(entries) == 0 {
		return nil
	}
	out := make(map[string]string, len(entries))
	for k, v := range entries {
		name := strings.TrimPrefix(k, headerStorePrefix)
		if canon, err := validateHeaderName(name); err == nil {
			if val, err := validateHeaderValue(v); err == nil {
				out[canon] = val
			}
		}
	}
	return out
}

func loadChannelRoutes(host plugin.Host, user, network string) []channelRoute {
	if host == nil || user == "" || network == "" {
		return nil
	}
	entries := host.Store().List(user, network, routeStorePrefix)
	if len(entries) == 0 {
		return nil
	}
	routes := make([]channelRoute, 0, len(entries))
	for _, raw := range entries {
		var r channelRoute
		if err := json.Unmarshal([]byte(raw), &r); err != nil || r.Channel == "" || r.URL == "" {
			continue
		}
		routes = append(routes, r)
	}
	slices.SortFunc(routes, func(a, b channelRoute) int {
		return strings.Compare(strings.ToLower(a.Channel), strings.ToLower(b.Channel))
	})
	return routes
}

func matchChannelRoute(routes []channelRoute, channel string) (channelRoute, bool) {
	if len(routes) == 0 || channel == "" {
		return channelRoute{}, false
	}
	target := strings.ToLower(channel)
	// Prefer exact match before glob patterns.
	for _, r := range routes {
		if !strings.ContainsAny(r.Channel, "*?") && strings.ToLower(r.Channel) == target {
			return r, true
		}
	}
	for _, r := range routes {
		if strings.ContainsAny(r.Channel, "*?") && globMatch(strings.ToLower(r.Channel), target) {
			return r, true
		}
	}
	return channelRoute{}, false
}

// resolveDestination computes the effective webhook URL, payload format, and
// custom HTTP headers for (user, network, channel), applying precedence:
// channel route > network override > user default.
func (p *Plugin) resolveDestination(host plugin.Host, user, network, target string, isPrivate bool, statusMsg string) resolvedDestination {
	if host == nil || user == "" {
		return resolvedDestination{}
	}
	dest := resolvedDestination{
		url:    strings.TrimSpace(host.Setting(user, "", "url")),
		format: host.Setting(user, "", "format"),
	}
	headers := loadCustomHeaders(host, user, "")

	if network != "" {
		if netURL := strings.TrimSpace(host.Setting(user, network, "network-url")); netURL != "" {
			dest.url = netURL
		}
		if netFmt := host.Setting(user, network, "network-format"); netFmt != "" && netFmt != "default" {
			dest.format = netFmt
		}
		if netHeaders := loadCustomHeaders(host, user, network); len(netHeaders) > 0 {
			if headers == nil {
				headers = make(map[string]string, len(netHeaders))
			}
			maps.Copy(headers, netHeaders)
		}

		if !isPrivate && target != "" {
			ch := target
			if statusMsg != "" {
				ch = strings.TrimLeft(ch, statusMsg)
			}
			if route, ok := matchChannelRoute(loadChannelRoutes(host, user, network), ch); ok {
				dest.url = strings.TrimSpace(route.URL)
				if route.Format != "" && route.Format != "default" {
					dest.format = route.Format
				}
				if len(route.Headers) > 0 {
					if headers == nil {
						headers = make(map[string]string, len(route.Headers))
					}
					for k, v := range route.Headers {
						if canon, err := validateHeaderName(k); err == nil {
							if val, err := validateHeaderValue(v); err == nil {
								headers[canon] = val
							}
						}
					}
				}
			}
		}
	}

	if dest.format == "" || dest.format == "default" {
		dest.format = "generic"
	}
	dest.headers = headers
	return dest
}

// parseQuietWindow parses "HH:MM-HH:MM" into start and end minutes since
// midnight (0..1439). Equal start and end is rejected as ambiguous.
func parseQuietWindow(raw string) (startMin, endMin int, ok bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, false, nil
	}
	left, right, found := strings.Cut(raw, "-")
	if !found {
		return 0, 0, false, errors.New("quiet-hours must be in HH:MM-HH:MM format (for example 22:00-08:00)")
	}
	s, err := parseClockMinutes(left)
	if err != nil {
		return 0, 0, false, fmt.Errorf("invalid quiet-hours start: %w", err)
	}
	e, err := parseClockMinutes(right)
	if err != nil {
		return 0, 0, false, fmt.Errorf("invalid quiet-hours end: %w", err)
	}
	if s == e {
		return 0, 0, false, errors.New("quiet-hours start and end must differ")
	}
	return s, e, true, nil
}

func parseClockMinutes(s string) (int, error) {
	s = strings.TrimSpace(s)
	hStr, mStr, ok := strings.Cut(s, ":")
	if !ok || len(hStr) < 1 || len(hStr) > 2 || len(mStr) != 2 {
		return 0, fmt.Errorf("expected HH:MM, got %q", s)
	}
	h, err := strconv.Atoi(hStr)
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("hour must be 00-23, got %q", s)
	}
	m, err := strconv.Atoi(mStr)
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("minute must be 00-59, got %q", s)
	}
	return h*60 + m, nil
}

var timezones lru.Cache[string, *time.Location]

func loadTimezone(tz string) (*time.Location, error) {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.UTC, nil
	}
	loc := timezones.Get(tz, 64, func(tz string) *time.Location {
		loc, _ := time.LoadLocation(tz)
		return loc
	})
	if loc == nil {
		return nil, fmt.Errorf("unknown time zone %q (use an IANA name like UTC or Europe/Stockholm)", tz)
	}
	return loc, nil
}

// inQuietHours reports whether at falls within the user's configured quiet
// hours window in their configured time zone.
func inQuietHours(host plugin.Host, user string, at time.Time) bool {
	if host == nil || user == "" {
		return false
	}
	startMin, endMin, enabled, err := parseQuietWindow(host.Setting(user, "", "quiet-hours"))
	if err != nil || !enabled {
		return false
	}
	loc, err := loadTimezone(host.Setting(user, "", "quiet-timezone"))
	if err != nil {
		loc = time.UTC
	}
	local := at.In(loc)
	curMin := local.Hour()*60 + local.Minute()
	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	// Overnight window (e.g. 22:00-08:00).
	return curMin >= startMin || curMin < endMin
}

func globMatch(pattern, s string) bool {
	px, sx := 0, 0
	starPx, starSx := -1, 0
	for sx < len(s) {
		switch {
		case px < len(pattern) && pattern[px] == '*':
			starPx, starSx = px, sx
			px++
		case px < len(pattern) && (pattern[px] == '?' || pattern[px] == s[sx]):
			px++
			sx++
		case starPx >= 0:
			starSx++
			px, sx = starPx+1, starSx
		default:
			return false
		}
	}
	for px < len(pattern) && pattern[px] == '*' {
		px++
	}
	return px == len(pattern)
}

func parseNetworkFlag(cmdCtx *plugin.CommandContext, args []string, requireNetwork bool) (network string, rest []string, err error) {
	var netFlag string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-network" || a == "--network" || a == "-n" || strings.HasPrefix(a, "-network=") || strings.HasPrefix(a, "--network=") || strings.HasPrefix(a, "-n=") {
			_, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
			if !hasValue {
				if i+1 >= len(args) {
					return "", nil, fmt.Errorf("flag needs an argument: %s", a)
				}
				i++
				value = args[i]
			}
			netFlag = value
			continue
		}
		rest = append(rest, a)
	}
	if netFlag != "" {
		if cmdCtx.Host != nil && !slices.Contains(cmdCtx.Host.Networks(cmdCtx.User), netFlag) {
			return "", nil, fmt.Errorf("unknown network %q", netFlag)
		}
		return netFlag, rest, nil
	}
	if requireNetwork {
		if cmdCtx.Network == "" {
			return "", nil, errors.New("no network selected: use -network <name>")
		}
		return cmdCtx.Network, rest, nil
	}
	return "", rest, nil
}

func (p *Plugin) handleRouteList(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFlag(cmdCtx, args, true)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", rest[0])
	}
	routes := loadChannelRoutes(cmdCtx.Host, cmdCtx.User, network)
	if len(routes) == 0 {
		cmdCtx.Reply(fmt.Sprintf("no channel routes configured on %s", network))
		return nil
	}
	for _, r := range routes {
		f := r.Format
		if f == "" {
			f = "default"
		}
		hdrs := formatHeaderNames(r.Headers)
		cmdCtx.Reply(fmt.Sprintf("%s -> %s (format: %s, headers: %s)", r.Channel, redactURLForUI(r.URL), f, hdrs))
	}
	return nil
}

func (p *Plugin) handleRouteSet(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFlag(cmdCtx, args, true)
	if err != nil {
		return err
	}
	var format string
	headers := make(map[string]string)
	var pos []string
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "format":
			if !hasValue {
				if i+1 >= len(rest) {
					return errors.New("flag needs an argument: -format")
				}
				i++
				value = rest[i]
			}
			f, err := validateFormat(value)
			if err != nil {
				return err
			}
			format = f
		case "header":
			if !hasValue {
				if i+1 >= len(rest) {
					return errors.New("flag needs an argument: -header")
				}
				i++
				value = rest[i]
			}
			k, v, err := parseHeaderPair(value)
			if err != nil {
				return err
			}
			headers[k] = v
		default:
			return fmt.Errorf("unknown flag %q", a)
		}
	}
	if len(pos) != 2 {
		return errors.New("usage: webhook route set [-network name] [-format fmt] [-header \"Name: Value\"] <#channel> <url>")
	}
	msg, err := p.setChannelRoute(ctx, cmdCtx.Host, cmdCtx.User, network, pos[0], pos[1], format, headers)
	if err != nil {
		return err
	}
	cmdCtx.Reply(msg)
	return nil
}

func (p *Plugin) handleRouteDel(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFlag(cmdCtx, args, true)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: webhook route del [-network name] <#channel>")
	}
	msg, err := p.delChannelRoute(ctx, cmdCtx.Host, cmdCtx.User, network, rest[0])
	if err != nil {
		return err
	}
	cmdCtx.Reply(msg)
	return nil
}

func (p *Plugin) setChannelRoute(ctx context.Context, host plugin.Host, user, network, channel, rawURL, format string, headers map[string]string) (string, error) {
	ch, err := validateChannelPattern(channel)
	if err != nil {
		return "", err
	}
	rawURL = strings.TrimSpace(rawURL)
	if _, err := validateWebhookURL(rawURL); err != nil {
		return "", err
	}
	f, err := validateFormat(format)
	if err != nil {
		return "", err
	}
	cleanHeaders := make(map[string]string, len(headers))
	for k, v := range headers {
		canon, err := validateHeaderName(k)
		if err != nil {
			return "", err
		}
		val, err := validateHeaderValue(v)
		if err != nil {
			return "", err
		}
		cleanHeaders[canon] = val
	}
	if len(cleanHeaders) == 0 {
		cleanHeaders = nil
	}
	route := channelRoute{
		Channel: ch,
		URL:     rawURL,
		Format:  f,
		Headers: cleanHeaders,
	}
	raw, err := json.Marshal(route)
	if err != nil {
		return "", err
	}
	key := routeStorePrefix + strings.ToLower(ch)
	if err := host.Store().Set(ctx, user, network, key, string(raw)); err != nil {
		return "", fmt.Errorf("failed to save route: %w", err)
	}
	return fmt.Sprintf("Saved webhook route for %s on %s (%s)", ch, network, redactURLForUI(rawURL)), nil
}

func (p *Plugin) delChannelRoute(ctx context.Context, host plugin.Host, user, network, channel string) (string, error) {
	ch := strings.TrimSpace(channel)
	if ch == "" {
		return "", errors.New("channel is required")
	}
	key := routeStorePrefix + strings.ToLower(ch)
	if _, ok := host.Store().Get(user, network, key); !ok {
		return "", fmt.Errorf("no route configured for %s on %s", ch, network)
	}
	if err := host.Store().Delete(ctx, user, network, key); err != nil {
		return "", fmt.Errorf("failed to remove route: %w", err)
	}
	return fmt.Sprintf("Removed webhook route for %s on %s", ch, network), nil
}

func (p *Plugin) handleHeaderList(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFlag(cmdCtx, args, false)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", rest[0])
	}
	scopeLabel := "all networks"
	if network != "" {
		scopeLabel = network
	}
	hdrs := loadCustomHeaders(cmdCtx.Host, cmdCtx.User, network)
	if len(hdrs) == 0 {
		cmdCtx.Reply(fmt.Sprintf("no custom HTTP headers configured for %s", scopeLabel))
		return nil
	}
	names := slices.Sorted(maps.Keys(hdrs))
	cmdCtx.Reply(fmt.Sprintf("custom HTTP headers for %s: %s (values hidden)", scopeLabel, strings.Join(names, ", ")))
	return nil
}

func (p *Plugin) handleHeaderSet(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFlag(cmdCtx, args, false)
	if err != nil {
		return err
	}
	if len(rest) < 2 {
		return errors.New("usage: webhook header set [-network name] <Name> <Value...>")
	}
	name := strings.TrimSuffix(rest[0], ":")
	val := strings.Join(rest[1:], " ")
	msg, err := p.setCustomHeader(ctx, cmdCtx.Host, cmdCtx.User, network, name, val)
	if err != nil {
		return err
	}
	cmdCtx.Reply(msg)
	return nil
}

func (p *Plugin) handleHeaderDel(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFlag(cmdCtx, args, false)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("usage: webhook header del [-network name] <Name>")
	}
	msg, err := p.delCustomHeader(ctx, cmdCtx.Host, cmdCtx.User, network, rest[0])
	if err != nil {
		return err
	}
	cmdCtx.Reply(msg)
	return nil
}

func (p *Plugin) setCustomHeader(ctx context.Context, host plugin.Host, user, network, name, value string) (string, error) {
	canon, err := validateHeaderName(name)
	if err != nil {
		return "", err
	}
	val, err := validateHeaderValue(value)
	if err != nil {
		return "", err
	}
	if err := host.Store().Set(ctx, user, network, headerStorePrefix+canon, val); err != nil {
		return "", fmt.Errorf("failed to save header: %w", err)
	}
	if network != "" {
		return fmt.Sprintf("Set custom header %s for %s", canon, network), nil
	}
	return fmt.Sprintf("Set custom header %s", canon), nil
}

func (p *Plugin) delCustomHeader(ctx context.Context, host plugin.Host, user, network, name string) (string, error) {
	canon, err := validateHeaderName(name)
	if err != nil {
		return "", err
	}
	key := headerStorePrefix + canon
	if _, ok := host.Store().Get(user, network, key); !ok {
		return "", fmt.Errorf("header %s is not configured", canon)
	}
	if err := host.Store().Delete(ctx, user, network, key); err != nil {
		return "", fmt.Errorf("failed to remove header: %w", err)
	}
	if network != "" {
		return fmt.Sprintf("Removed custom header %s for %s", canon, network), nil
	}
	return fmt.Sprintf("Removed custom header %s", canon), nil
}

func (p *Plugin) handleQuietCommand(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	if len(args) == 0 {
		win := strings.TrimSpace(cmdCtx.Host.Setting(cmdCtx.User, "", "quiet-hours"))
		tz := strings.TrimSpace(cmdCtx.Host.Setting(cmdCtx.User, "", "quiet-timezone"))
		if tz == "" {
			tz = "UTC"
		}
		if win == "" {
			cmdCtx.Reply("quiet hours are disabled")
			return nil
		}
		state := "inactive"
		if inQuietHours(cmdCtx.Host, cmdCtx.User, p.now()) {
			state = "active now"
		}
		cmdCtx.Reply(fmt.Sprintf("quiet hours: %s (%s, %s)", win, tz, state))
		return nil
	}
	if len(args) == 1 && strings.EqualFold(args[0], "off") {
		if err := cmdCtx.Host.SetSetting(ctx, cmdCtx.User, "", "quiet-hours", ""); err != nil {
			return err
		}
		cmdCtx.Reply("disabled quiet hours")
		return nil
	}
	if len(args) > 2 {
		return errors.New("usage: webhook quiet [HH:MM-HH:MM [timezone] | off]")
	}
	if _, _, _, err := parseQuietWindow(args[0]); err != nil {
		return err
	}
	tz := strings.TrimSpace(cmdCtx.Host.Setting(cmdCtx.User, "", "quiet-timezone"))
	if len(args) == 2 {
		if _, err := loadTimezone(args[1]); err != nil {
			return err
		}
		tz = strings.TrimSpace(args[1])
		if err := cmdCtx.Host.SetSetting(ctx, cmdCtx.User, "", "quiet-timezone", tz); err != nil {
			return err
		}
	}
	if tz == "" {
		tz = "UTC"
	}
	if err := cmdCtx.Host.SetSetting(ctx, cmdCtx.User, "", "quiet-hours", strings.TrimSpace(args[0])); err != nil {
		return err
	}
	cmdCtx.Reply(fmt.Sprintf("set quiet hours to %s (%s)", strings.TrimSpace(args[0]), tz))
	return nil
}

func formatHeaderNames(hdrs map[string]string) string {
	if len(hdrs) == 0 {
		return "—"
	}
	names := slices.Sorted(maps.Keys(hdrs))
	return strings.Join(names, ", ")
}

func buildHeadersPanel(host plugin.Host, user, network string) plugin.Panel {
	hdrs := loadCustomHeaders(host, user, network)
	names := slices.Sorted(maps.Keys(hdrs))
	rows := make([]plugin.PanelRow, 0, len(names))
	for _, name := range names {
		rows = append(rows, plugin.PanelRow{
			Cells: []string{name, "(set)"},
			Actions: []plugin.RowAction{{
				Action: "del-header",
				Label:  "Remove",
				Values: map[string]string{"name": name},
			}},
		})
	}
	help := "Custom HTTP headers sent on every webhook request (values are write-only)."
	empty := "No custom HTTP headers configured."
	if network != "" {
		help = "Custom HTTP headers added or overridden for this network (values are write-only)."
		empty = "No network custom HTTP headers configured."
	}
	return plugin.Panel{
		Key:     "headers",
		Title:   "Custom HTTP headers",
		Help:    help,
		Columns: []string{"Header", "Value"},
		Rows:    rows,
		Empty:   empty,
	}
}

func buildRoutesPanel(host plugin.Host, user, network string) plugin.Panel {
	routes := loadChannelRoutes(host, user, network)
	rows := make([]plugin.PanelRow, 0, len(routes))
	for _, r := range routes {
		f := r.Format
		if f == "" {
			f = "default"
		}
		rows = append(rows, plugin.PanelRow{
			Cells: []string{r.Channel, redactURLForUI(r.URL), f, formatHeaderNames(r.Headers)},
			Actions: []plugin.RowAction{{
				Action: "del-route",
				Label:  "Remove",
				Values: map[string]string{"channel": r.Channel},
			}},
		})
	}
	return plugin.Panel{
		Key:     "routes",
		Title:   "Channel routes",
		Help:    "Route specific channels (or globs like #ops-*) on this network to a dedicated webhook URL.",
		Columns: []string{"Channel", "Target", "Format", "Headers"},
		Rows:    rows,
		Empty:   "No channel routes configured on this network.",
	}
}

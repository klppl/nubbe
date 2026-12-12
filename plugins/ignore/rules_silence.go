package ignore

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const (
	// KeyUseSilence enables syncing non-channel-scoped ignore masks to the
	// upstream IRC server using SILENCE when advertised in RPL_ISUPPORT (005).
	KeyUseSilence = "use-silence"

	rulesStoreKey         = "rules"
	defaultSilenceMax     = 15
	defaultExpiryInterval = 30 * time.Second
	stdChannelTypes       = "#&!+"
)

// timedRule represents a channel-scoped and/or timed ignore entry stored in
// plugin.Store.
type timedRule struct {
	Mask      string    `json:"mask"`
	Channel   string    `json:"channel,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

func (r timedRule) expired(now time.Time) bool {
	return !r.ExpiresAt.IsZero() && !now.Before(r.ExpiresAt)
}

type silenceState struct {
	supported bool
	max       int
	// synced maps RFC1459-folded silence mask -> wire mask currently active on server.
	synced map[string]string
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

// parseDuration parses positive durations supporting standard Go units (s, m, h)
// as well as days (d) and weeks (w), for example "24h", "7d", "1w", "1d12h".
func parseDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || s[0] < '0' || s[0] > '9' {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	var total time.Duration
	i := 0
	for i < len(s) {
		startNum := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == startNum || i >= len(s) {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		n, err := strconv.ParseInt(s[startNum:i], 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		startUnit := i
		for i < len(s) && (s[i] < '0' || s[i] > '9') {
			i++
		}
		unit := s[startUnit:i]
		var mult time.Duration
		switch unit {
		case "s", "sec", "secs":
			mult = time.Second
		case "m", "min", "mins":
			mult = time.Minute
		case "h", "hr", "hrs":
			mult = time.Hour
		case "d", "day", "days":
			mult = 24 * time.Hour
		case "w", "wk", "wks":
			mult = 7 * 24 * time.Hour
		default:
			return 0, fmt.Errorf("unknown duration unit %q in %q", unit, raw)
		}
		if n > int64(time.Duration(1<<63-1)/mult) {
			return 0, fmt.Errorf("duration %q is too large", raw)
		}
		add := time.Duration(n) * mult
		if total > time.Duration(1<<63-1)-add {
			return 0, fmt.Errorf("duration %q is too large", raw)
		}
		total += add
	}
	if total <= 0 {
		return 0, fmt.Errorf("duration must be positive")
	}
	return total, nil
}

func looksLikeDuration(s string) bool {
	if s == "" || s[0] < '0' || s[0] > '9' {
		return false
	}
	if strings.ContainsAny(s, "!@*?") {
		return false
	}
	_, err := parseDuration(s)
	return err == nil
}

func validateChannel(ch string) (string, error) {
	ch = strings.TrimSpace(ch)
	if ch == "" || strings.ContainsAny(ch, " \t\r\n,") {
		return "", fmt.Errorf("invalid channel %q", ch)
	}
	if !strings.ContainsRune(stdChannelTypes, rune(ch[0])) {
		return "", fmt.Errorf("invalid channel %q: expected channel prefix (for example #)", ch)
	}
	return ch, nil
}

func loadRules(host plugin.Host, user, network string) []timedRule {
	if host == nil || user == "" {
		return nil
	}
	raw, ok := host.Store().Get(user, network, rulesStoreKey)
	if !ok || raw == "" {
		return nil
	}
	var rules []timedRule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return nil
	}
	return rules
}

func saveRules(ctx context.Context, host plugin.Host, user, network string, rules []timedRule) error {
	if len(rules) == 0 {
		return host.Store().Delete(ctx, user, network, rulesStoreKey)
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return host.Store().Set(ctx, user, network, rulesStoreKey, string(raw))
}

func activeRules(host plugin.Host, user, network string, now time.Time) []timedRule {
	all := loadRules(host, user, network)
	if len(all) == 0 {
		return nil
	}
	out := make([]timedRule, 0, len(all))
	for _, r := range all {
		if !r.expired(now) {
			out = append(out, r)
		}
	}
	return out
}

func (p *Plugin) addTimedRules(ctx context.Context, host plugin.Host, user string, t target, masks []string, channel string, dur time.Duration) (added, updated []string, err error) {
	if len(masks) == 0 {
		return nil, nil, fmt.Errorf("expected at least one mask")
	}
	for _, m := range masks {
		if err := validateMask(m); err != nil {
			return nil, nil, err
		}
	}
	if channel != "" {
		channel, err = validateChannel(channel)
		if err != nil {
			return nil, nil, err
		}
	}

	now := p.now()
	var expiresAt time.Time
	if dur > 0 {
		expiresAt = now.Add(dur).UTC()
	}

	p.editMu.Lock()
	defer p.editMu.Unlock()

	rules := activeRules(host, user, t.network, now)
	for _, m := range masks {
		idx := slices.IndexFunc(rules, func(r timedRule) bool {
			return foldEqual(r.Mask, m) && foldEqual(r.Channel, channel)
		})
		if idx >= 0 {
			rules[idx].ExpiresAt = expiresAt
			updated = append(updated, m)
			continue
		}
		rules = append(rules, timedRule{
			Mask:      m,
			Channel:   channel,
			ExpiresAt: expiresAt,
		})
		added = append(added, m)
	}

	if err := saveRules(ctx, host, user, t.network, rules); err != nil {
		return nil, nil, fmt.Errorf("failed to save ignore rules: %w", err)
	}
	if dur > 0 {
		p.trackExpiringScope(user, t.network)
	}
	return added, updated, nil
}

func (p *Plugin) removeTimedRules(ctx context.Context, host plugin.Host, user string, t target, masks []string, channel string) (removed []string, err error) {
	p.editMu.Lock()
	defer p.editMu.Unlock()

	now := p.now()
	rules := loadRules(host, user, t.network)
	if len(rules) == 0 {
		return nil, nil
	}
	kept := make([]timedRule, 0, len(rules))
	changed := false
	for _, r := range rules {
		if r.expired(now) {
			changed = true
			continue
		}
		matched := false
		for _, m := range masks {
			if foldEqual(r.Mask, m) && (channel == "" || foldEqual(r.Channel, channel)) {
				matched = true
				break
			}
		}
		if matched {
			removed = append(removed, r.Mask)
			changed = true
			continue
		}
		kept = append(kept, r)
	}
	if !changed {
		return nil, nil
	}
	if err := saveRules(ctx, host, user, t.network, kept); err != nil {
		return nil, fmt.Errorf("failed to save ignore rules: %w", err)
	}
	return removed, nil
}

func (p *Plugin) trackExpiringScope(user, network string) {
	p.mu.Lock()
	if p.expiring == nil {
		p.expiring = make(map[nickKey]struct{})
	}
	p.expiring[nickKey{user, network}] = struct{}{}
	p.mu.Unlock()
}

func (p *Plugin) runExpiryLoop(ctx context.Context) {
	interval := p.expiryInterval
	if interval <= 0 {
		interval = defaultExpiryInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.pruneExpiredRules(ctx)
		}
	}
}

func (p *Plugin) pruneExpiredRules(ctx context.Context) {
	h := p.getHost()
	if h == nil {
		return
	}
	// Collect candidate (user, network) scopes from tracked expiring scopes and
	// active silence connections.
	scopes := make(map[nickKey]struct{})
	p.mu.Lock()
	for k := range p.expiring {
		scopes[k] = struct{}{}
	}
	for k := range p.silence {
		scopes[k] = struct{}{}
		scopes[nickKey{k.user, ""}] = struct{}{}
	}
	p.mu.Unlock()

	now := p.now()
	var syncTargets []nickKey

	for sc := range scopes {
		p.editMu.Lock()
		rules := loadRules(h, sc.user, sc.network)
		if len(rules) == 0 {
			p.editMu.Unlock()
			p.mu.Lock()
			delete(p.expiring, sc)
			p.mu.Unlock()
			continue
		}
		var kept []timedRule
		hasFutureExpiry := false
		expiredAny := false
		for _, r := range rules {
			if r.expired(now) {
				expiredAny = true
				continue
			}
			if !r.ExpiresAt.IsZero() {
				hasFutureExpiry = true
			}
			kept = append(kept, r)
		}
		if expiredAny {
			_ = saveRules(ctx, h, sc.user, sc.network, kept)
		}
		p.editMu.Unlock()

		if !hasFutureExpiry {
			p.mu.Lock()
			delete(p.expiring, sc)
			p.mu.Unlock()
		}
		if expiredAny {
			if sc.network != "" {
				syncTargets = append(syncTargets, sc)
			} else {
				for _, net := range h.Networks(sc.user) {
					syncTargets = append(syncTargets, nickKey{sc.user, net})
				}
			}
		}
	}

	for _, nk := range syncTargets {
		p.syncSilence(h, nk.user, nk.network)
	}
}

func messageChannel(ev *plugin.MessageEvent) string {
	msg := ev.Msg
	if msg == nil {
		return ""
	}
	var candidate string
	switch msg.Command {
	case "INVITE":
		if len(msg.Params) >= 2 {
			candidate = msg.Params[1]
		}
	case "PRIVMSG", "NOTICE", "TAGMSG":
		if len(msg.Params) >= 1 {
			candidate = msg.Params[0]
		}
	}
	if candidate == "" {
		return ""
	}
	if ev.StatusMsg != "" {
		candidate = strings.TrimLeft(candidate, ev.StatusMsg)
	}
	chanTypes := ev.ChannelTypes
	if chanTypes == "" {
		chanTypes = stdChannelTypes
	}
	if candidate != "" && strings.ContainsRune(chanTypes, rune(candidate[0])) {
		return candidate
	}
	return ""
}

type compiledRule struct {
	rule timedRule
	mask mask
}

// Cache by stored value so a successful write is visible on the next read.
func (p *Plugin) compiledTimedRules(host plugin.Host, user, network string) []compiledRule {
	if user == "" {
		return nil
	}
	raw, ok := host.Store().Get(user, network, rulesStoreKey)
	if !ok || raw == "" {
		return nil
	}
	return p.timedRules.Get(raw, maxCompiled, func(raw string) []compiledRule {
		var rules []timedRule
		if json.Unmarshal([]byte(raw), &rules) != nil {
			return nil
		}
		compiled := make([]compiledRule, 0, len(rules))
		for _, r := range rules {
			compiled = append(compiled, compiledRule{rule: r, mask: compileMask(r.Mask)})
		}
		return compiled
	})
}

func matchTimedRules(rules []compiledRule, s subject, msgChan string, now time.Time) bool {
	for _, r := range rules {
		if r.rule.expired(now) || (r.rule.Channel != "" && !foldEqual(r.rule.Channel, msgChan)) {
			continue
		}
		target := s.nick
		if r.mask.full {
			target = s.full
		}
		if globMatch(r.mask.pattern, target) {
			return true
		}
	}
	return false
}

// formatSilenceMask converts a nick or partial nick!user@host mask into a full
// nick!user@host mask suitable for IRC SILENCE +mask / -mask commands.
func formatSilenceMask(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.ContainsAny(raw, "!@") {
		return raw + "!*@*"
	}
	nick, userhost, hasBang := strings.Cut(raw, "!")
	if !hasBang {
		nick, userhost = "*", raw
	}
	if nick == "" {
		nick = "*"
	}
	user, host, hasAt := strings.Cut(userhost, "@")
	if !hasAt {
		host = "*"
	}
	if user == "" {
		user = "*"
	}
	if host == "" {
		host = "*"
	}
	return nick + "!" + user + "@" + host
}

func (p *Plugin) handleISUPPORT(ev *plugin.MessageEvent) {
	if ev.Msg == nil || len(ev.Msg.Params) < 2 {
		return
	}
	tokens := ev.Msg.Params[1:]
	if len(tokens) > 1 {
		// Last parameter in 005 is the human-readable trailing text ("are supported by this server").
		tokens = tokens[:len(tokens)-1]
	}
	changed := false
	supported := false
	maxEntries := defaultSilenceMax
	negated := false

	for _, tok := range tokens {
		if strings.EqualFold(tok, "-SILENCE") {
			changed = true
			negated = true
			supported = false
			continue
		}
		name, val, hasVal := strings.Cut(tok, "=")
		if !strings.EqualFold(name, "SILENCE") {
			continue
		}
		changed = true
		negated = false
		supported = true
		if hasVal && val != "" {
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				maxEntries = n
			}
		}
	}
	if !changed {
		return
	}

	key := nickKey{ev.User, ev.Network}
	p.mu.Lock()
	if p.silence == nil {
		p.silence = make(map[nickKey]*silenceState)
	}
	if negated || !supported {
		delete(p.silence, key)
		p.mu.Unlock()
		return
	}
	st := p.silence[key]
	if st == nil {
		st = &silenceState{synced: make(map[string]string)}
		p.silence[key] = st
	}
	st.supported = true
	st.max = maxEntries
	p.mu.Unlock()

	if ev.Host != nil {
		p.syncSilence(ev.Host, ev.User, ev.Network)
	}
}

// syncSilence reconciles the upstream IRC server's SILENCE list with the
// user's non-channel-scoped network and global ignore masks when use-silence
// is enabled and the server advertised SILENCE in RPL_ISUPPORT.
func (p *Plugin) syncSilence(host plugin.Host, user, network string) {
	if host == nil || user == "" || network == "" {
		return
	}

	key := nickKey{user, network}
	p.mu.Lock()
	st := p.silence[key]
	if st == nil || !st.supported {
		p.mu.Unlock()
		return
	}
	maxEntries := st.max
	if maxEntries <= 0 {
		maxEntries = defaultSilenceMax
	}
	p.mu.Unlock()

	enabled := host.Enabled(user, network) && host.Setting(user, network, KeyUseSilence) == "true"

	desired := make(map[string]string)
	var desiredOrder []string
	if enabled {
		now := p.now()
		addCandidate := func(raw string) {
			if len(desiredOrder) >= maxEntries {
				return
			}
			wire := formatSilenceMask(raw)
			if wire == "" {
				return
			}
			folded := fold(wire)
			if _, exists := desired[folded]; exists {
				return
			}
			desired[folded] = wire
			desiredOrder = append(desiredOrder, folded)
		}
		for _, m := range splitList(host.Setting(user, network, KeyMasks)) {
			addCandidate(m)
		}
		for _, m := range splitList(host.Setting(user, "", KeyGlobalMasks)) {
			addCandidate(m)
		}
		for _, r := range activeRules(host, user, network, now) {
			if r.Channel == "" {
				addCandidate(r.Mask)
			}
		}
		for _, r := range activeRules(host, user, "", now) {
			if r.Channel == "" {
				addCandidate(r.Mask)
			}
		}
	}

	var toRemove, toAdd []string
	p.mu.Lock()
	st = p.silence[key]
	if st == nil || !st.supported {
		p.mu.Unlock()
		return
	}
	for folded, wire := range st.synced {
		if _, keep := desired[folded]; !keep {
			toRemove = append(toRemove, wire)
			delete(st.synced, folded)
		}
	}
	for _, folded := range desiredOrder {
		if _, already := st.synced[folded]; !already {
			wire := desired[folded]
			toAdd = append(toAdd, wire)
			st.synced[folded] = wire
		}
	}
	p.mu.Unlock()

	slices.Sort(toRemove)
	for _, wire := range toRemove {
		_ = host.SendToUpstream(user, network, &irc.Message{
			Command: "SILENCE",
			Params:  []string{"-" + wire},
		})
	}
	for _, wire := range toAdd {
		_ = host.SendToUpstream(user, network, &irc.Message{
			Command: "SILENCE",
			Params:  []string{"+" + wire},
		})
	}
}

func (p *Plugin) syncSilenceForTarget(host plugin.Host, user string, t target) {
	if host == nil || user == "" {
		return
	}
	if !t.global {
		p.syncSilence(host, user, t.network)
		return
	}
	for _, net := range host.Networks(user) {
		p.syncSilence(host, user, net)
	}
}

func formatRemaining(now, expiresAt time.Time) string {
	if expiresAt.IsZero() {
		return "never"
	}
	rem := expiresAt.Sub(now)
	if rem <= 0 {
		return "expired"
	}
	rem = rem.Round(time.Second)
	if rem >= 24*time.Hour {
		days := rem / (24 * time.Hour)
		hours := (rem % (24 * time.Hour)) / time.Hour
		if hours > 0 {
			return fmt.Sprintf("%dd%dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	return rem.String()
}

func formatRuleSummary(r timedRule, now time.Time) string {
	var parts []string
	if r.Channel != "" {
		parts = append(parts, r.Channel)
	}
	if !r.ExpiresAt.IsZero() {
		parts = append(parts, "expires in "+formatRemaining(now, r.ExpiresAt))
	}
	if len(parts) == 0 {
		return r.Mask
	}
	return fmt.Sprintf("%s (%s)", r.Mask, strings.Join(parts, ", "))
}

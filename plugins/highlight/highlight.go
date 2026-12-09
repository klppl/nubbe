// Package highlight provides a Nubbe plugin that watches upstream PRIVMSG
// traffic for server-wide keywords and per-user highlight rules (keywords,
// regular expressions, nick mentions, and per-channel include/exclude filters),
// sends BouncerServ notices to connected clients, and records matches in a
// persistent per-user highlight inbox.
package highlight

import (
	"context"
	"fmt"
	"regexp"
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

const (
	pluginName = "highlight"

	KeyKeywords        = "keywords"
	KeyRegex           = "regex"
	KeyNick            = "nick"
	KeyNickOnly        = "nick-only"
	KeyNotice          = "notice"
	KeyInboxLimit      = "inbox-limit"
	KeyIncludeChannels = "include-channels"
	KeyExcludeChannels = "exclude-channels"

	defaultInboxLimit = 50
	maxInboxLimit     = 500
	maxCompiledCache  = 256
	stdChannelTypes   = "#&!+"
)

var bouncerPrefix = &irc.Prefix{
	Name: "BouncerServ",
	User: "BouncerServ",
	Host: "BouncerServ",
}

func init() {
	plugin.Register(New)
}

type keyword struct {
	raw   string
	lower string
}

type compiledRegex struct {
	raw string
	re  *regexp.Regexp
}

type userInbox struct {
	loaded  bool
	entries []inboxEntry
	dirty   bool
}

// Plugin matches incoming upstream PRIVMSG lines against server-wide keywords
// and per-user highlight rules, alerts downstream clients with a BouncerServ
// NOTICE, and stores matches in a persistent highlight inbox.
type Plugin struct {
	keywords []keyword
	nowFn    func() time.Time

	editMu sync.Mutex // serializes rule setting read-modify-write edits
	saveMu sync.Mutex // serializes Store writes across background flusher and commands

	mu           sync.Mutex
	host         plugin.Host
	inboxes      map[string]*userInbox
	regexCache   map[string][]compiledRegex
	writeNotify  chan struct{}
	flushDone    chan struct{}
	entryCounter atomic.Uint64
}

var (
	_ plugin.Plugin                 = (*Plugin)(nil)
	_ plugin.Describer              = (*Plugin)(nil)
	_ plugin.Configurable           = (*Plugin)(nil)
	_ plugin.ServerSettingsProvider = (*Plugin)(nil)
	_ plugin.SettingsProvider       = (*Plugin)(nil)
	_ plugin.Initializer            = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook    = (*Plugin)(nil)
	_ plugin.CommandProvider        = (*Plugin)(nil)
	_ plugin.PanelProvider          = (*Plugin)(nil)
	_ plugin.ActionProvider         = (*Plugin)(nil)
)

// New returns a new unconfigured highlight plugin instance.
func New() plugin.Plugin {
	return &Plugin{
		nowFn:       time.Now,
		inboxes:     make(map[string]*userInbox),
		regexCache:  make(map[string][]compiledRegex),
		writeNotify: make(chan struct{}, 1),
	}
}

// Name returns "highlight".
func (p *Plugin) Name() string {
	return pluginName
}

// Description implements plugin.Describer.
func (p *Plugin) Description() string {
	return "Alert your clients and record a persistent highlight inbox when messages match server or personal highlight rules."
}

// ServerSettings declares server-wide options accepted by Configure.
func (*Plugin) ServerSettings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "keyword", Label: "Keywords", Type: plugin.SettingList, Default: "", Help: "Server-wide keywords applied to every user."},
	}
}

// Settings declares per-user and per-network highlight settings.
func (*Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:   KeyKeywords,
			Label: "Highlight keywords",
			Help:  "Personal words or phrases to highlight on (one per line, case-insensitive, word boundary).",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeUser,
		},
		{
			Key:   KeyRegex,
			Label: "Highlight regular expressions",
			Help:  "Personal RE2 regular expressions (one per line, case-insensitive unless (?-i) is set).",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeUser,
		},
		{
			Key:     KeyNick,
			Label:   "Highlight on current nick",
			Help:    "Highlight when your current nickname is mentioned in a message.",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "false",
		},
		{
			Key:     KeyNickOnly,
			Label:   "Nick-only mode",
			Help:    "Only highlight when your current nickname is mentioned (ignores server keywords, personal keywords, and regular expressions).",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "false",
		},
		{
			Key:     KeyNotice,
			Label:   "Send BouncerServ notice",
			Help:    "Send a BouncerServ NOTICE to connected clients when a highlight matches.",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "true",
		},
		{
			Key:     KeyInboxLimit,
			Label:   "Inbox size limit",
			Help:    "Maximum number of highlights kept in your persistent inbox (0 disables recording, max 500).",
			Type:    plugin.SettingNumber,
			Scope:   plugin.ScopeUser,
			Default: strconv.Itoa(defaultInboxLimit),
		},
		{
			Key:   KeyIncludeChannels,
			Label: "Include channels",
			Help:  "Only highlight in these channels on this network (one per line, * and ? wildcards; empty means all channels).",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeNetwork,
		},
		{
			Key:   KeyExcludeChannels,
			Label: "Exclude channels",
			Help:  "Never highlight in these channels on this network (one per line, * and ? wildcards; overrides include channels).",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeNetwork,
		},
	}
}

// Configure accepts the "keyword" key (one or more non-empty values).
func (p *Plugin) Configure(cfg map[string][]string) error {
	p.keywords = nil
	for key, vals := range cfg {
		if key != "keyword" {
			return fmt.Errorf("highlight: unknown config key %q", key)
		}
		for _, v := range vals {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("highlight: empty keyword")
			}
			p.keywords = append(p.keywords, keyword{
				raw:   v,
				lower: strings.ToLower(v),
			})
		}
	}
	return nil
}

// Init implements plugin.Initializer and starts the asynchronous inbox writer.
func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.host = host
	if p.inboxes == nil {
		p.inboxes = make(map[string]*userInbox)
	}
	if p.regexCache == nil {
		p.regexCache = make(map[string][]compiledRegex)
	}
	if p.writeNotify == nil {
		p.writeNotify = make(chan struct{}, 1)
	}
	done := make(chan struct{})
	p.flushDone = done
	p.mu.Unlock()

	go p.runWriter(ctx, done)
	return nil
}

func (p *Plugin) getHost() plugin.Host {
	p.mu.Lock()
	h := p.host
	p.mu.Unlock()
	return h
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

// OnUpstreamMessage inspects incoming upstream PRIVMSG messages, sends a
// BouncerServ NOTICE on match (if enabled), and records the match in the
// user's persistent highlight inbox.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev == nil || ev.Msg == nil || ev.Host == nil {
		return plugin.Continue
	}
	if !strings.EqualFold(ev.Msg.Command, "PRIVMSG") || len(ev.Msg.Params) < 2 {
		return plugin.Continue
	}

	h := p.getHost()
	if h == nil && len(p.keywords) == 0 {
		return plugin.Continue
	}

	curNick := ev.Nick
	if curNick == "" && h != nil && ev.User != "" && ev.Network != "" {
		curNick, _ = h.UpstreamNick(ev.User, ev.Network)
	}
	if curNick != "" && ev.Msg.Prefix != nil && strings.EqualFold(ev.Msg.Prefix.Name, curNick) {
		return plugin.Continue
	}

	target := ev.Msg.Params[0]
	text, isAction, ok := parseCTCP(ev.Msg.Params[1])
	if !ok {
		return plugin.Continue
	}

	// Apply per-channel include/exclude filters when configured for this network.
	if h != nil && ev.User != "" && ev.Network != "" {
		if ch, isChan := extractChannel(target, ev.ChannelTypes, ev.StatusMsg); isChan {
			if !channelAllowed(ch, h.Setting(ev.User, ev.Network, KeyIncludeChannels), h.Setting(ev.User, ev.Network, KeyExcludeChannels)) {
				return plugin.Continue
			}
		}
	}

	matched := p.matchMessage(h, ev.User, curNick, text)
	if matched == "" {
		return plugin.Continue
	}

	sender := ""
	if ev.Msg.Prefix != nil {
		sender = ev.Msg.Prefix.Name
	}

	// Record in persistent inbox (non-blocking background flush).
	if h != nil && ev.User != "" {
		limit := parseInboxLimit(h.Setting(ev.User, "", KeyInboxLimit))
		if limit > 0 {
			p.recordInbox(h, ev.User, inboxEntry{
				ID:       p.nextEntryID(),
				Time:     p.now().UTC(),
				Network:  ev.Network,
				Target:   target,
				Sender:   sender,
				Text:     text,
				Matched:  matched,
				IsAction: isAction,
			}, limit)
		}
	}

	sendNotice := true
	if h != nil && ev.User != "" && h.Setting(ev.User, "", KeyNotice) == "false" {
		sendNotice = false
	}
	if !sendNotice {
		return plugin.Continue
	}

	var noticeText string
	if isAction {
		if sender != "" {
			noticeText = fmt.Sprintf("highlight (%s) in %s: * %s %s", matched, target, sender, text)
		} else {
			noticeText = fmt.Sprintf("highlight (%s) in %s: * %s", matched, target, text)
		}
	} else if sender != "" {
		noticeText = fmt.Sprintf("highlight (%s) in %s from %s: %s", matched, target, sender, text)
	} else {
		noticeText = fmt.Sprintf("highlight (%s) in %s: %s", matched, target, text)
	}

	// Target "*" is used because the plugin does not track each downstream's
	// current nick; the host routes the notice to the user's downstreams.
	notice := &irc.Message{
		Prefix:  bouncerPrefix.Copy(),
		Command: "NOTICE",
		Params:  []string{"*", noticeText},
	}
	if err := ev.Host.SendToDownstreams(ev.User, ev.Network, notice); err != nil {
		if logger := ev.Host.Logger(); logger != nil {
			logger.Warn("highlight: failed to send notice",
				"user", ev.User,
				"network", ev.Network,
				"err", err,
			)
		}
	}
	return plugin.Continue
}

func (p *Plugin) matchMessage(h plugin.Host, user, curNick, text string) string {
	clean := stripIRCFormat(text)

	if h != nil && user != "" {
		if h.Setting(user, "", KeyNickOnly) == "true" {
			if curNick != "" && containsWordFold(clean, curNick) {
				return curNick
			}
			return ""
		}
		if h.Setting(user, "", KeyNick) == "true" && curNick != "" && containsWordFold(clean, curNick) {
			return curNick
		}
	}

	if len(p.keywords) > 0 {
		lowerText := strings.ToLower(text)
		for _, kw := range p.keywords {
			if strings.Contains(lowerText, kw.lower) {
				return kw.raw
			}
		}
	}

	if h == nil || user == "" {
		return ""
	}

	if rawKWs := h.Setting(user, "", KeyKeywords); rawKWs != "" {
		for _, kw := range splitList(rawKWs) {
			if containsWordFold(clean, kw) {
				return kw
			}
		}
	}

	if rawRegex := h.Setting(user, "", KeyRegex); rawRegex != "" {
		for _, cr := range p.compileRegexList(rawRegex) {
			if cr.re.MatchString(clean) {
				return "/" + cr.raw + "/"
			}
		}
	}

	return ""
}

func (p *Plugin) compileRegexList(raw string) []compiledRegex {
	p.mu.Lock()
	if cached, ok := p.regexCache[raw]; ok {
		p.mu.Unlock()
		return cached
	}
	p.mu.Unlock()

	var compiled []compiledRegex
	for _, pat := range splitList(raw) {
		re, err := compileUserRegex(pat)
		if err != nil {
			continue
		}
		compiled = append(compiled, compiledRegex{raw: pat, re: re})
	}

	p.mu.Lock()
	if len(p.regexCache) >= maxCompiledCache {
		clear(p.regexCache)
	}
	p.regexCache[raw] = compiled
	p.mu.Unlock()
	return compiled
}

func compileUserRegex(pattern string) (*regexp.Regexp, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, fmt.Errorf("regex pattern must not be empty")
	}
	// Wrap with (?i:...) so regexes are case-insensitive by default while still
	// honoring an explicit (?-i) inside the pattern.
	re, err := regexp.Compile("(?i:" + pattern + ")")
	if err != nil {
		return nil, fmt.Errorf("invalid regular expression %q: %w", pattern, err)
	}
	return re, nil
}

func extractChannel(target, chanTypes, statusMsg string) (string, bool) {
	if target == "" {
		return "", false
	}
	s := target
	if statusMsg != "" {
		s = strings.TrimLeft(s, statusMsg)
	}
	if s == "" {
		return "", false
	}
	if chanTypes == "" {
		chanTypes = stdChannelTypes
	}
	if strings.ContainsRune(chanTypes, rune(s[0])) {
		return s, true
	}
	return "", false
}

func channelAllowed(ch, includeRaw, excludeRaw string) bool {
	folded := strings.ToLower(ch)
	for _, pat := range splitList(excludeRaw) {
		if globMatch(strings.ToLower(pat), folded) {
			return false
		}
	}
	includes := splitList(includeRaw)
	if len(includes) == 0 {
		return true
	}
	for _, pat := range includes {
		if globMatch(strings.ToLower(pat), folded) {
			return true
		}
	}
	return false
}

func parseInboxLimit(raw string) int {
	if strings.TrimSpace(raw) == "" {
		return defaultInboxLimit
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return defaultInboxLimit
	}
	if n <= 0 {
		return 0
	}
	if n > maxInboxLimit {
		return maxInboxLimit
	}
	return n
}

func splitList(v string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(v, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// globMatch reports whether s matches pattern, where "*" matches any sequence
// of bytes and "?" matches a single byte.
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
// italic, underline, reverse, reset) before rule matching.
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
// word boundaries.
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

package highlight

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/ircutil"
)

const (
	inboxStoreKey      = "inbox"
	defaultListCount   = 20
	maxListCount       = 100
	shutdownFlushLimit = 2 * time.Second
)

type inboxEntry struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Network  string    `json:"network"`
	Target   string    `json:"target"`
	Sender   string    `json:"sender"`
	Text     string    `json:"text"`
	Matched  string    `json:"matched"`
	IsAction bool      `json:"is_action,omitempty"`
}

func (p *Plugin) nextEntryID() string {
	seq := p.entryCounter.Add(1)
	return fmt.Sprintf("%d-%d", p.now().UnixNano(), seq)
}

func (p *Plugin) ensureInboxLoadedLocked(h plugin.Host, user string) *userInbox {
	ib := p.inboxes[user]
	if ib != nil && ib.loaded {
		return ib
	}
	if ib == nil {
		ib = &userInbox{}
		p.inboxes[user] = ib
	}
	if h != nil {
		if raw, ok := h.Store().Get(user, "", inboxStoreKey); ok && raw != "" {
			var loaded []inboxEntry
			if err := json.Unmarshal([]byte(raw), &loaded); err == nil {
				ib.entries = loaded
			}
		}
	}
	ib.loaded = true
	return ib
}

func (p *Plugin) recordInbox(h plugin.Host, user string, entry inboxEntry, limit int) {
	p.mu.Lock()
	ib := p.ensureInboxLoadedLocked(h, user)
	// Prepend newest entry first.
	ib.entries = append([]inboxEntry{entry}, ib.entries...)
	if len(ib.entries) > limit {
		ib.entries = ib.entries[:limit]
	}
	ib.dirty = true
	notify := p.writeNotify
	p.mu.Unlock()

	if notify != nil {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
}

func (p *Plugin) runWriter(ctx context.Context, done chan struct{}) {
	defer close(done)
	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), shutdownFlushLimit)
			p.flushDirty(flushCtx)
			cancel()
			return
		case <-p.writeNotify:
			p.flushDirty(ctx)
		}
	}
}

func (p *Plugin) flushDirty(ctx context.Context) {
	h := p.getHost()
	if h == nil {
		return
	}
	p.saveMu.Lock()
	defer p.saveMu.Unlock()

	type pending struct {
		user    string
		entries []inboxEntry
	}
	p.mu.Lock()
	var todo []pending
	for user, ib := range p.inboxes {
		if !ib.dirty {
			continue
		}
		ib.dirty = false
		todo = append(todo, pending{
			user:    user,
			entries: slices.Clone(ib.entries),
		})
	}
	p.mu.Unlock()

	for _, item := range todo {
		if err := p.writeInboxStore(ctx, h, item.user, item.entries); err != nil {
			p.mu.Lock()
			if ib := p.inboxes[item.user]; ib != nil {
				ib.dirty = true
			}
			p.mu.Unlock()
			if logger := h.Logger(); logger != nil {
				logger.Warn("highlight: failed to persist inbox", "user", item.user, "err", err)
			}
		}
	}
}

func (p *Plugin) writeInboxStore(ctx context.Context, h plugin.Host, user string, entries []inboxEntry) error {
	if len(entries) == 0 {
		return h.Store().Delete(ctx, user, "", inboxStoreKey)
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return h.Store().Set(ctx, user, "", inboxStoreKey, string(raw))
}

func (p *Plugin) snapshotInbox(h plugin.Host, user string) []inboxEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	ib := p.ensureInboxLoadedLocked(h, user)
	return slices.Clone(ib.entries)
}

func (p *Plugin) clearInbox(ctx context.Context, h plugin.Host, user, network string) (int, error) {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()

	p.mu.Lock()
	ib := p.ensureInboxLoadedLocked(h, user)
	before := len(ib.entries)
	var kept []inboxEntry
	if network == "" {
		kept = nil
	} else {
		for _, e := range ib.entries {
			if e.Network != network {
				kept = append(kept, e)
			}
		}
	}
	removed := before - len(kept)
	if removed == 0 {
		p.mu.Unlock()
		return 0, nil
	}
	prev := ib.entries
	ib.entries = kept
	ib.dirty = false
	snapshot := slices.Clone(kept)
	p.mu.Unlock()

	if err := p.writeInboxStore(ctx, h, user, snapshot); err != nil {
		p.mu.Lock()
		if cur := p.inboxes[user]; cur == ib {
			cur.entries = prev
			cur.dirty = true
		}
		p.mu.Unlock()
		return 0, fmt.Errorf("failed to save highlight inbox: %w", err)
	}
	return removed, nil
}

func (p *Plugin) dismissEntry(ctx context.Context, h plugin.Host, user, id string) (bool, error) {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()

	p.mu.Lock()
	ib := p.ensureInboxLoadedLocked(h, user)
	idx := slices.IndexFunc(ib.entries, func(e inboxEntry) bool { return e.ID == id })
	if idx < 0 {
		p.mu.Unlock()
		return false, nil
	}
	prev := slices.Clone(ib.entries)
	ib.entries = slices.Delete(ib.entries, idx, idx+1)
	ib.dirty = false
	snapshot := slices.Clone(ib.entries)
	p.mu.Unlock()

	if err := p.writeInboxStore(ctx, h, user, snapshot); err != nil {
		p.mu.Lock()
		if cur := p.inboxes[user]; cur == ib {
			cur.entries = prev
			cur.dirty = true
		}
		p.mu.Unlock()
		return false, fmt.Errorf("failed to update highlight inbox: %w", err)
	}
	return true, nil
}

// Commands implements plugin.CommandProvider.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:    "highlight list",
			Usage:   "[count] [-network name]",
			Desc:    "show recent highlights from your persistent highlight inbox",
			Handler: p.handleList,
		},
		{
			Name:    "highlight clear",
			Usage:   "[-network name]",
			Desc:    "clear your highlight inbox (or only one network's highlights)",
			Handler: p.handleClear,
		},
		{
			Name:    "highlight add",
			Usage:   "[-regex] <pattern...>",
			Desc:    "add a personal highlight keyword or regular expression",
			Handler: p.handleAddRule,
		},
		{
			Name:    "highlight del",
			Usage:   "[-regex] <pattern...>",
			Desc:    "remove a personal highlight keyword or regular expression",
			Handler: p.handleDelRule,
		},
	}
}

func parseNetworkFilter(cmdCtx *plugin.CommandContext, args []string) (network string, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			rest = append(rest, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "network", "n":
			if !hasValue {
				if i+1 >= len(args) {
					return "", nil, fmt.Errorf("flag needs an argument: -network")
				}
				i++
				value = args[i]
			}
			if cmdCtx.Host != nil && !slices.Contains(cmdCtx.Host.Networks(cmdCtx.User), value) {
				return "", nil, fmt.Errorf("unknown network %q", value)
			}
			network = value
		default:
			return "", nil, fmt.Errorf("unknown flag %q", a)
		}
	}
	return network, rest, nil
}

func (p *Plugin) handleList(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFilter(cmdCtx, args)
	if err != nil {
		return err
	}
	count := defaultListCount
	if len(rest) > 1 {
		return fmt.Errorf("usage: highlight list [count] [-network name]")
	}
	if len(rest) == 1 {
		n, err := strconv.Atoi(rest[0])
		if err != nil || n <= 0 {
			return fmt.Errorf("count must be a positive number")
		}
		if n > maxListCount {
			n = maxListCount
		}
		count = n
	}

	entries := p.snapshotInbox(cmdCtx.Host, cmdCtx.User)
	if network != "" {
		filtered := entries[:0]
		for _, e := range entries {
			if e.Network == network {
				filtered = append(filtered, e)
			}
		}
		entries = filtered
	}
	if len(entries) == 0 {
		if network != "" {
			cmdCtx.Reply(fmt.Sprintf("highlight inbox is empty for %s", network))
		} else {
			cmdCtx.Reply("highlight inbox is empty")
		}
		return nil
	}
	if len(entries) > count {
		entries = entries[:count]
	}
	for _, e := range entries {
		cmdCtx.Reply(formatInboxLine(e))
	}
	return nil
}

func formatInboxLine(e inboxEntry) string {
	ts := e.Time.UTC().Format("2006-01-02 15:04:05")
	where := e.Target
	if e.Network != "" {
		where = e.Network + "/" + e.Target
	}
	if e.IsAction {
		if e.Sender != "" {
			return fmt.Sprintf("[%s] (%s) %s: * %s %s", ts, e.Matched, where, e.Sender, e.Text)
		}
		return fmt.Sprintf("[%s] (%s) %s: * %s", ts, e.Matched, where, e.Text)
	}
	if e.Sender != "" {
		return fmt.Sprintf("[%s] (%s) %s <%s> %s", ts, e.Matched, where, e.Sender, e.Text)
	}
	return fmt.Sprintf("[%s] (%s) %s: %s", ts, e.Matched, where, e.Text)
}

func (p *Plugin) handleClear(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetworkFilter(cmdCtx, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", rest[0])
	}
	removed, err := p.clearInbox(ctx, cmdCtx.Host, cmdCtx.User, network)
	if err != nil {
		return err
	}
	if removed == 0 {
		cmdCtx.Reply("highlight inbox is already empty")
		return nil
	}
	if network != "" {
		cmdCtx.Reply(fmt.Sprintf("cleared %d highlight(s) for %s", removed, network))
	} else {
		cmdCtx.Reply(fmt.Sprintf("cleared %d highlight(s)", removed))
	}
	return nil
}

func (p *Plugin) addRule(ctx context.Context, h plugin.Host, user, kind, pattern string) (bool, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false, fmt.Errorf("pattern is required")
	}
	if strings.ContainsAny(pattern, "\r\n") {
		return false, fmt.Errorf("pattern must be a single line")
	}
	settingKey := KeyKeywords
	switch kind {
	case "", "keyword":
		settingKey = KeyKeywords
	case "regex":
		if _, err := compileUserRegex(pattern); err != nil {
			return false, err
		}
		settingKey = KeyRegex
	default:
		return false, fmt.Errorf("kind must be keyword or regex")
	}

	p.editMu.Lock()
	defer p.editMu.Unlock()
	list := ircutil.SplitList(h.Setting(user, "", settingKey))
	if slices.ContainsFunc(list, func(existing string) bool {
		if settingKey == KeyKeywords {
			return strings.EqualFold(existing, pattern)
		}
		return existing == pattern
	}) {
		return false, nil
	}
	list = append(list, pattern)
	if err := h.SetSetting(ctx, user, "", settingKey, strings.Join(list, "\n")); err != nil {
		return false, fmt.Errorf("failed to save highlight rule: %w", err)
	}
	return true, nil
}

func (p *Plugin) removeRule(ctx context.Context, h plugin.Host, user, kind, pattern string) (bool, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false, fmt.Errorf("pattern is required")
	}
	settingKey := KeyKeywords
	if kind == "regex" {
		settingKey = KeyRegex
	}

	p.editMu.Lock()
	defer p.editMu.Unlock()
	list := ircutil.SplitList(h.Setting(user, "", settingKey))
	idx := slices.IndexFunc(list, func(existing string) bool {
		if settingKey == KeyKeywords {
			return strings.EqualFold(existing, pattern)
		}
		return existing == pattern
	})
	if idx < 0 {
		return false, nil
	}
	list = slices.Delete(list, idx, idx+1)
	if err := h.SetSetting(ctx, user, "", settingKey, strings.Join(list, "\n")); err != nil {
		return false, fmt.Errorf("failed to update highlight rules: %w", err)
	}
	return true, nil
}

func parseRuleCommandArgs(args []string) (kind, pattern string, err error) {
	kind = "keyword"
	var rest []string
	for _, a := range args {
		if len(rest) == 0 && (a == "-regex" || a == "--regex") {
			kind = "regex"
			continue
		}
		if len(rest) == 0 && strings.HasPrefix(a, "-") {
			return "", "", fmt.Errorf("unknown flag %q", a)
		}
		rest = append(rest, a)
	}
	pattern = strings.TrimSpace(strings.Join(rest, " "))
	if pattern == "" {
		return "", "", fmt.Errorf("a pattern is required")
	}
	return kind, pattern, nil
}

func (p *Plugin) handleAddRule(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	kind, pattern, err := parseRuleCommandArgs(args)
	if err != nil {
		return err
	}
	added, err := p.addRule(ctx, cmdCtx.Host, cmdCtx.User, kind, pattern)
	if err != nil {
		return err
	}
	if !added {
		cmdCtx.Reply(fmt.Sprintf("highlight %s %q is already configured", kind, pattern))
		return nil
	}
	cmdCtx.Reply(fmt.Sprintf("added highlight %s %q", kind, pattern))
	return nil
}

func (p *Plugin) handleDelRule(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	kind, pattern, err := parseRuleCommandArgs(args)
	if err != nil {
		return err
	}
	removed, err := p.removeRule(ctx, cmdCtx.Host, cmdCtx.User, kind, pattern)
	if err != nil {
		return err
	}
	if !removed {
		cmdCtx.Reply(fmt.Sprintf("highlight %s %q was not configured", kind, pattern))
		return nil
	}
	cmdCtx.Reply(fmt.Sprintf("removed highlight %s %q", kind, pattern))
	return nil
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeUser {
		return nil, nil
	}
	h := p.getHost()
	if h == nil {
		return nil, nil
	}
	entries := p.snapshotInbox(h, req.User)
	rows := make([]plugin.PanelRow, 0, len(entries))
	for _, e := range entries {
		msg := e.Text
		if e.IsAction {
			msg = "* " + msg
		}
		rows = append(rows, plugin.PanelRow{
			Cells: []string{
				e.Time.UTC().Format(time.RFC3339),
				e.Network,
				e.Target,
				e.Sender,
				e.Matched,
				msg,
			},
			Actions: []plugin.RowAction{{
				Action: "dismiss",
				Label:  "Dismiss",
				Values: map[string]string{"id": e.ID},
			}},
		})
	}
	return []plugin.Panel{{
		Key:     "inbox",
		Title:   "Highlight inbox",
		Help:    "Recent highlights recorded for your account (newest first).",
		Columns: []string{"Time", "Network", "Channel", "Sender", "Match", "Message"},
		Rows:    rows,
		Empty:   "No highlights recorded.",
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (*Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "add-rule",
			Label: "Add highlight rule",
			Help:  "Add a personal keyword or regular expression (validates regular expressions before saving).",
			Scope: plugin.ScopeUser,
			Fields: []plugin.Setting{
				{Key: "kind", Label: "Rule type", Type: plugin.SettingSelect, Options: []string{"keyword", "regex"}, Default: "keyword"},
				{Key: "pattern", Label: "Pattern", Help: "Word/phrase or RE2 regular expression", Type: plugin.SettingText},
			},
		},
		{
			Key:     "clear-inbox",
			Label:   "Clear inbox",
			Help:    "Remove all recorded highlights from your inbox.",
			Scope:   plugin.ScopeUser,
			Confirm: "Clear all recorded highlights?",
			Danger:  true,
		},
		{
			Key:    "dismiss",
			Label:  "Dismiss highlight",
			Help:   "Remove a single highlight entry from your inbox.",
			Scope:  plugin.ScopeUser,
			Danger: true,
			Fields: []plugin.Setting{
				{Key: "id", Label: "Entry ID", Type: plugin.SettingText},
			},
		},
	}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	if req.Scope != plugin.ScopeUser {
		return nil, plugin.ErrUnknownAction
	}
	h := p.getHost()
	if h == nil {
		return nil, fmt.Errorf("plugin not initialized")
	}
	switch key {
	case "add-rule":
		kind := req.Values["kind"]
		pattern := req.Values["pattern"]
		added, err := p.addRule(ctx, h, req.User, kind, pattern)
		if err != nil {
			return nil, err
		}
		if !added {
			return &plugin.ActionResult{Message: fmt.Sprintf("Highlight %s %q is already configured", kind, pattern)}, nil
		}
		return &plugin.ActionResult{Message: fmt.Sprintf("Added highlight %s %q", kind, pattern)}, nil
	case "clear-inbox":
		removed, err := p.clearInbox(ctx, h, req.User, "")
		if err != nil {
			return nil, err
		}
		if removed == 0 {
			return &plugin.ActionResult{Message: "Highlight inbox is already empty"}, nil
		}
		return &plugin.ActionResult{Message: fmt.Sprintf("Cleared %d highlight(s)", removed)}, nil
	case "dismiss":
		id := strings.TrimSpace(req.Values["id"])
		if id == "" {
			return nil, fmt.Errorf("entry id is required")
		}
		removed, err := p.dismissEntry(ctx, h, req.User, id)
		if err != nil {
			return nil, err
		}
		if !removed {
			return nil, fmt.Errorf("highlight entry not found")
		}
		return &plugin.ActionResult{Message: "Dismissed highlight"}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

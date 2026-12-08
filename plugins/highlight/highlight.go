// Package highlight provides an example Nubbe plugin that watches upstream
// PRIVMSG traffic for configured keywords and alerts the user's downstream
// clients with a bouncer NOTICE.
package highlight

import (
	"context"
	"fmt"
	"strings"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const pluginName = "highlight"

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

// Plugin matches incoming upstream PRIVMSG lines against configured keywords
// (case-insensitively) and sends a NOTICE from BouncerServ to the user's
// downstream clients via Host.SendToDownstreams.
type Plugin struct {
	keywords []keyword
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Configurable        = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
)

// New returns a new unconfigured highlight plugin instance.
func New() plugin.Plugin {
	return &Plugin{}
}

// Name returns "highlight".
func (p *Plugin) Name() string {
	return pluginName
}

// Description implements plugin.Describer.
func (p *Plugin) Description() string {
	return "Alert your clients with a BouncerServ notice when a message contains one of the server's keywords."
}

// Configure accepts the "keyword" key (one or more non-empty values).
func (*Plugin) ServerSettings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "keyword", Label: "Keywords", Type: plugin.SettingList, Default: "", Help: ""},
	}
}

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

// OnUpstreamMessage inspects incoming upstream PRIVMSG messages and sends a
// BouncerServ NOTICE to the user's downstreams on the first keyword match.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev == nil || ev.Msg == nil || ev.Host == nil || len(p.keywords) == 0 {
		return plugin.Continue
	}
	if !strings.EqualFold(ev.Msg.Command, "PRIVMSG") || len(ev.Msg.Params) < 2 {
		return plugin.Continue
	}
	if ev.Nick != "" && ev.Msg.Prefix != nil && strings.EqualFold(ev.Msg.Prefix.Name, ev.Nick) {
		return plugin.Continue
	}

	target := ev.Msg.Params[0]
	text, isAction, ok := parseCTCP(ev.Msg.Params[1])
	if !ok {
		return plugin.Continue
	}
	lowerText := strings.ToLower(text)

	var matched string
	for _, kw := range p.keywords {
		if strings.Contains(lowerText, kw.lower) {
			matched = kw.raw
			break
		}
	}
	if matched == "" {
		return plugin.Continue
	}

	var noticeText string
	if isAction {
		if ev.Msg.Prefix != nil && ev.Msg.Prefix.Name != "" {
			noticeText = fmt.Sprintf("highlight (%s) in %s: * %s %s", matched, target, ev.Msg.Prefix.Name, text)
		} else {
			noticeText = fmt.Sprintf("highlight (%s) in %s: * %s", matched, target, text)
		}
	} else if ev.Msg.Prefix != nil && ev.Msg.Prefix.Name != "" {
		noticeText = fmt.Sprintf("highlight (%s) in %s from %s: %s", matched, target, ev.Msg.Prefix.Name, text)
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

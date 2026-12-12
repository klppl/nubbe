// Package fish provides FiSH-compatible IRC message encryption at the bouncer.
package fish

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugins/internal/lru"
	"github.com/klppl/nubbe/xirc"
	"golang.org/x/crypto/blowfish"
	"gopkg.in/irc.v4"
)

type fish struct {
	ciphers   lru.Cache[string, *blowfish.Cipher]
	mu        sync.RWMutex
	host      plugin.Host
	exchanges chan exchange

	rateMu            sync.Mutex
	userRates         map[string][]time.Time
	peerRates         map[peerRateKey][]time.Time
	incomingUserLimit int
	incomingPeerLimit int
	incomingWindow    time.Duration
	nowFn             func() time.Time
}

var (
	_ plugin.Plugin              = (*fish)(nil)
	_ plugin.Describer           = (*fish)(nil)
	_ plugin.SettingsProvider    = (*fish)(nil)
	_ plugin.Initializer         = (*fish)(nil)
	_ plugin.UpstreamMessageHook = (*fish)(nil)
	_ plugin.UpstreamSendHook    = (*fish)(nil)
	_ plugin.CommandProvider     = (*fish)(nil)
	_ plugin.PanelProvider       = (*fish)(nil)
	_ plugin.ActionProvider      = (*fish)(nil)
)

func New() plugin.Plugin {
	return &fish{
		exchanges:         make(chan exchange, 64),
		userRates:         make(map[string][]time.Time),
		peerRates:         make(map[peerRateKey][]time.Time),
		incomingUserLimit: defaultIncomingUserLimit,
		incomingPeerLimit: defaultIncomingPeerLimit,
		incomingWindow:    defaultIncomingWindow,
		nowFn:             time.Now,
	}
}
func init() { plugin.Register(New) }

func (*fish) Name() string        { return "fish" }
func (*fish) Description() string { return "FiSH Blowfish encryption for IRC messages and topics." }

func (*fish) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "mark", Label: "Decrypted text prefix", Type: plugin.SettingText, Scope: plugin.ScopeNetwork},
		{Key: "encrypt-outgoing", Label: "Encrypt outgoing messages", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true"},
		{
			Key:     "accept-keyx",
			Label:   "Accept incoming key exchange",
			Help:    "Policy for unsolicited DH1080_INIT: new-cbc (new peers, CBC only), replace-cbc (allow re-keying, CBC only), any (allow replace and ECB), or off.",
			Type:    plugin.SettingSelect,
			Scope:   plugin.ScopeNetwork,
			Options: []string{"new-cbc", "replace-cbc", "any", "off"},
			Default: "new-cbc",
		},
	}
}

func (f *fish) Init(ctx context.Context, host plugin.Host) error {
	f.mu.Lock()
	f.host = host
	f.mu.Unlock()
	go f.runExchanges(ctx)
	return nil
}

func (f *fish) getHost() plugin.Host {
	f.mu.RLock()
	h := f.host
	f.mu.RUnlock()
	return h
}

func targetKey(target string) string { return "key:" + xirc.CaseMappingRFC1459(target) }

const defaultChannelTypes = "#&+!"

func isChannel(target, channelTypes string) bool {
	if channelTypes == "" {
		channelTypes = defaultChannelTypes
	}
	return len(target) > 0 && strings.ContainsRune(channelTypes, rune(target[0]))
}

func messageTarget(ev *plugin.MessageEvent, index int) string {
	target := ev.Msg.Params[index]
	if ev.Msg.Command == "PRIVMSG" || ev.Msg.Command == "NOTICE" {
		target = strings.TrimLeft(target, ev.StatusMsg)
	}
	return target
}

func lookup(host plugin.Host, user, network, target string) (mode, key string) {
	value, _ := host.Store().Get(user, network, targetKey(target))
	mode, key, _ = strings.Cut(value, "\t")
	return
}

func setKey(ctx context.Context, host plugin.Host, user, network, target, mode, key string) error {
	if err := host.Store().Set(ctx, user, network, targetKey(target), mode+"\t"+key); err != nil {
		return fmt.Errorf("could not save FiSH key")
	}
	return nil
}

func action(text string) (inner, left, right string) {
	if value, ok := strings.CutPrefix(text, "\x01ACTION "); ok {
		if value, ok := strings.CutSuffix(value, "\x01"); ok {
			return value, "\x01ACTION ", "\x01"
		}
	}
	return text, "", ""
}

func (f *fish) cipher(key string) *blowfish.Cipher {
	if key == "" || len(key) > 56 {
		return nil
	}
	return f.ciphers.Get(key, 64, func(key string) *blowfish.Cipher {
		block, _ := blowfish.NewCipher([]byte(key))
		return block
	})
}

func (f *fish) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	switch msg.Command {
	case "NOTICE", "PRIVMSG", "TOPIC":
		if len(msg.Params) != 2 {
			return plugin.Continue
		}
	case "332":
		if len(msg.Params) != 3 {
			return plugin.Continue
		}
	default:
		return plugin.Continue
	}
	index := len(msg.Params) - 1
	target := messageTarget(ev, index-1)
	channel := isChannel(target, ev.ChannelTypes)
	text := msg.Params[index]
	if msg.Command == "NOTICE" && f.onExchange(ev, target, channel, text) {
		return plugin.Drop
	}
	if !channel && (msg.Command == "PRIVMSG" || msg.Command == "NOTICE") {
		if msg.Prefix == nil {
			return plugin.Continue
		}
		if ev.Nick == "" || targetKey(msg.Prefix.Name) != targetKey(ev.Nick) {
			target = msg.Prefix.Name
		}
	}
	inner, left, right := action(text)
	if _, ok := payload(inner); !ok {
		return plugin.Continue
	}
	_, key := lookup(ev.Host, ev.User, ev.Network, target)
	block := f.cipher(key)
	if block == nil {
		return plugin.Continue
	}
	if plain, ok := decrypt(block, inner); ok {
		mark := ev.Host.Setting(ev.User, ev.Network, "mark")
		mark = strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == 0 || r == '\x01' {
				return -1
			}
			return r
		}, mark)
		ev.Mutable().Params[index] = left + mark + plain + right
	}
	return plugin.Continue
}

func (f *fish) OnUpstreamSend(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	switch msg.Command {
	case "NOTICE", "PRIVMSG", "TOPIC":
	default:
		return plugin.Continue
	}
	if len(msg.Params) != 2 || ev.Host.Setting(ev.User, ev.Network, "encrypt-outgoing") != "true" {
		return plugin.Continue
	}
	if msg.Command == "TOPIC" && msg.Params[1] == "" {
		return plugin.Continue
	}
	text, left, right := action(msg.Params[1])
	if _, ok := payload(text); ok || (msg.Command == "NOTICE" && exchangeCommand(text) != "") {
		return plugin.Continue
	}
	target := messageTarget(ev, 0)
	mode, key := lookup(ev.Host, ev.User, ev.Network, target)
	if key == "" {
		return plugin.Continue
	}
	block := f.cipher(key)
	if block == nil {
		return plugin.Drop
	}

	// Leave room for the prefix that the server adds when forwarding the line.
	// IRCv3 tags have their own length limit.
	const wireBudget = 510 - 100
	framing := len(msg.Command) + 1 + len(msg.Params[0]) + 2 + len(left) + len(right)
	limit := 0
	if framing+encryptedLen(0, mode) > wireBudget {
		notify(ev.Host, ev.User, ev.Network, "FiSH could not fit an encrypted IRC line.")
		return plugin.Drop
	}
	for framing+encryptedLen(limit+1, mode) <= wireBudget {
		limit++
	}
	if msg.Command == "TOPIC" && len(text) > limit {
		notify(ev.Host, ev.User, ev.Network, "FiSH topic is too long to encrypt as one line.")
		return plugin.Drop
	}
	chunks := splitText(text, limit)
	if chunks == nil {
		notify(ev.Host, ev.User, ev.Network, "FiSH could not fit an encrypted IRC line.")
		return plugin.Drop
	}
	first := ev.Mutable()
	first.Params[1] = left + encrypt(block, mode, chunks[0]) + right
	for _, chunk := range chunks[1:] {
		next := first.Copy()
		delete(next.Tags, "label")
		next.Params[1] = left + encrypt(block, mode, chunk) + right
		ev.Extra = append(ev.Extra, next)
	}
	return plugin.Continue
}

func splitText(text string, limit int) []string {
	var chunks []string
	for len(text) > limit {
		end := limit
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		if end == 0 {
			return nil
		}
		chunks = append(chunks, text[:end])
		text = text[end:]
	}
	return append(chunks, text)
}

func (f *fish) Commands() []plugin.Command {
	return []plugin.Command{{
		Name: "fish", Usage: "setkey [-ecb] <target> <key> | delkey <target> | showkey <target> | list | keyx <nick>",
		Desc: "Manage FiSH keys for this network.", Handler: f.command,
	}}
}

func (f *fish) command(ctx context.Context, cmd *plugin.CommandContext, args []string) error {
	user, network := cmd.User, cmd.Network
	if user == "" || network == "" {
		return fmt.Errorf("FiSH commands require a network connection")
	}
	host := cmd.Host
	if len(args) == 0 {
		return fmt.Errorf("choose setkey, delkey, showkey, list or keyx")
	}
	switch strings.ToLower(args[0]) {
	case "setkey":
		args = args[1:]
		mode := "cbc"
		if len(args) > 0 && args[0] == "-ecb" {
			mode, args = "ecb", args[1:]
		}
		if len(args) != 2 || !validTarget(args[0]) {
			return fmt.Errorf("usage: fish setkey [-ecb] <target> <key>")
		}
		msg, err := f.saveKey(ctx, host, user, network, args[0], mode, args[1])
		if err != nil {
			return err
		}
		cmd.Reply(msg)
	case "delkey", "showkey":
		if len(args) != 2 || !validTarget(args[1]) {
			return fmt.Errorf("usage: fish %s <target>", strings.ToLower(args[0]))
		}
		if strings.EqualFold(args[0], "delkey") {
			msg, err := f.deleteKey(ctx, host, user, network, args[1])
			if err != nil {
				return err
			}
			cmd.Reply(msg)
		} else {
			mode, key := lookup(host, user, network, args[1])
			if key == "" {
				return fmt.Errorf("no FiSH key for that target")
			}
			cmd.Reply(strings.ToUpper(mode) + " key for " + args[1] + ": " + key)
		}
	case "list":
		if len(args) != 1 {
			return fmt.Errorf("usage: fish list")
		}
		values := host.Store().List(user, network, "key:")
		names := make([]string, 0, len(values))
		for target := range values {
			names = append(names, target)
		}
		slices.Sort(names)
		for _, name := range names {
			mode, _, _ := strings.Cut(values[name], "\t")
			cmd.Reply(strings.TrimPrefix(name, "key:") + " (" + mode + ")")
		}
		if len(names) == 0 {
			cmd.Reply("No FiSH keys for this network.")
		}
	case "keyx":
		if len(args) != 2 || !validTarget(args[1]) {
			return fmt.Errorf("usage: fish keyx <nick>")
		}
		msg, err := f.startKeyExchange(user, network, args[1])
		if err != nil {
			return err
		}
		cmd.Reply(msg)
	default:
		return fmt.Errorf("unknown FiSH command")
	}
	return nil
}

func (f *fish) saveKey(ctx context.Context, host plugin.Host, user, network, target, mode, key string) (string, error) {
	if !validTarget(target) {
		return "", fmt.Errorf("invalid target %q", target)
	}
	if mode == "" {
		mode = "cbc"
	}
	if mode != "cbc" && mode != "ecb" {
		return "", fmt.Errorf("mode must be cbc or ecb")
	}
	if len(key) < 1 || len(key) > 56 || strings.ContainsAny(key, "\x00\r\n") {
		return "", fmt.Errorf("FiSH key must be 1 to 56 IRC-safe bytes")
	}
	if err := setKey(ctx, host, user, network, target, mode, key); err != nil {
		return "", err
	}
	return "Saved FiSH " + strings.ToUpper(mode) + " key for " + target, nil
}

func (f *fish) deleteKey(ctx context.Context, host plugin.Host, user, network, target string) (string, error) {
	if !validTarget(target) {
		return "", fmt.Errorf("invalid target %q", target)
	}
	if err := host.Store().Delete(ctx, user, network, targetKey(target)); err != nil {
		return "", fmt.Errorf("could not delete FiSH key")
	}
	return "Deleted FiSH key for " + target, nil
}

func (f *fish) startKeyExchange(user, network, nick string) (string, error) {
	if !validTarget(nick) {
		return "", fmt.Errorf("invalid nick %q", nick)
	}
	if isChannel(nick, defaultChannelTypes) {
		return "", fmt.Errorf("FiSH key exchange requires a nick")
	}
	if !f.queue(exchange{user: user, network: network, peer: nick, command: "start"}) {
		return "", fmt.Errorf("FiSH exchange queue is full")
	}
	return "Queued FiSH key exchange with " + nick, nil
}

func maskKey(key string) string {
	unit := "bytes"
	if len(key) == 1 {
		unit = "byte"
	}
	return fmt.Sprintf("set (%d %s)", len(key), unit)
}

func (f *fish) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeNetwork {
		return nil, nil
	}
	host := f.getHost()
	if host == nil {
		return nil, nil
	}
	values := host.Store().List(req.User, req.Network, "key:")
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	rows := make([]plugin.PanelRow, 0, len(names))
	for _, name := range names {
		target := strings.TrimPrefix(name, "key:")
		mode, key, _ := strings.Cut(values[name], "\t")
		rows = append(rows, plugin.PanelRow{
			Cells: []string{target, strings.ToUpper(mode), maskKey(key)},
			Actions: []plugin.RowAction{{
				Action: "delete-key",
				Label:  "Delete",
				Values: map[string]string{"target": target},
			}},
		})
	}
	return []plugin.Panel{{
		Key:     "keys",
		Title:   "Keys",
		Columns: []string{"Target", "Mode", "Key"},
		Rows:    rows,
		Empty:   "No FiSH keys for this network.",
	}}, nil
}

func (*fish) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "set-key",
			Label: "Set key",
			Help:  "Save a 1–56 byte FiSH key for a nick or channel.",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "target", Label: "Target", Help: "Nick or channel name", Type: plugin.SettingText},
				{Key: "key", Label: "Key", Help: "1–56 IRC-safe bytes (hidden in the web UI; visible via fish showkey)", Type: plugin.SettingSecret},
				{Key: "mode", Label: "Mode", Type: plugin.SettingSelect, Options: []string{"cbc", "ecb"}, Default: "cbc"},
			},
		},
		{
			Key:     "delete-key",
			Label:   "Delete key",
			Help:    "Delete the FiSH key for a nick or channel.",
			Scope:   plugin.ScopeNetwork,
			Danger:  true,
			Confirm: "Delete this FiSH key?",
			Fields: []plugin.Setting{
				{Key: "target", Label: "Target", Help: "Nick or channel name", Type: plugin.SettingText},
			},
		},
		{
			Key:   "key-exchange",
			Label: "Key exchange",
			Help:  "Start a DH1080 key exchange (CBC) with a nick.",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "nick", Label: "Nick", Type: plugin.SettingText},
			},
		},
	}
}

func (f *fish) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	host := f.getHost()
	if host == nil {
		return nil, fmt.Errorf("plugin not initialized")
	}
	switch key {
	case "set-key":
		msg, err := f.saveKey(ctx, host, req.User, req.Network, req.Values["target"], req.Values["mode"], req.Values["key"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "delete-key":
		msg, err := f.deleteKey(ctx, host, req.User, req.Network, req.Values["target"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "key-exchange":
		msg, err := f.startKeyExchange(req.User, req.Network, req.Values["nick"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

func validTarget(target string) bool {
	return target != "" && !strings.ContainsAny(target, " ,:\t\r\n\x00")
}

func notify(host plugin.Host, user, network, text string) {
	_ = host.SendToDownstreams(user, network, &irc.Message{
		Prefix:  &irc.Prefix{Name: "BouncerServ", User: "BouncerServ", Host: "BouncerServ"},
		Command: "NOTICE", Params: []string{"*", text},
	})
}

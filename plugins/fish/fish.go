// Package fish provides FiSH-compatible IRC message encryption at the bouncer.
package fish

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/xirc"
	"golang.org/x/crypto/blowfish"
	"gopkg.in/irc.v4"
)

type fish struct {
	host      plugin.Host
	exchanges chan exchange
}

func New() plugin.Plugin { return &fish{exchanges: make(chan exchange, 64)} }
func init()              { plugin.Register(New) }

func (*fish) Name() string        { return "fish" }
func (*fish) Description() string { return "FiSH Blowfish encryption for IRC messages and topics." }

func (*fish) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "mark", Label: "Decrypted text prefix", Type: plugin.SettingText, Scope: plugin.ScopeNetwork},
		{Key: "encrypt-outgoing", Label: "Encrypt outgoing messages", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true"},
	}
}

func (f *fish) Init(ctx context.Context, host plugin.Host) error {
	f.host = host
	go f.runExchanges(ctx)
	return nil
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
	block, err := blowfish.NewCipher([]byte(key))
	if err != nil {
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

func (*fish) OnUpstreamSend(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	switch msg.Command {
	case "NOTICE", "PRIVMSG", "TOPIC":
	default:
		return plugin.Continue
	}
	if len(msg.Params) != 2 || ev.Host.Setting(ev.User, ev.Network, "encrypt-outgoing") != "true" {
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
	block, err := blowfish.NewCipher([]byte(key))
	if err != nil {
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
		if err := ev.Host.SendToUpstream(ev.User, ev.Network, next); err != nil {
			notify(ev.Host, ev.User, ev.Network, "FiSH could not queue all encrypted fragments.")
			break
		}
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
		if len(args[1]) < 1 || len(args[1]) > 56 || strings.ContainsAny(args[1], "\x00\r\n") {
			return fmt.Errorf("FiSH key must be 1 to 56 IRC-safe bytes")
		}
		if err := setKey(ctx, host, user, network, args[0], mode, args[1]); err != nil {
			return err
		}
		cmd.Reply("Saved FiSH " + strings.ToUpper(mode) + " key for " + args[0])
	case "delkey", "showkey":
		if len(args) != 2 || !validTarget(args[1]) {
			return fmt.Errorf("usage: fish %s <target>", strings.ToLower(args[0]))
		}
		if strings.EqualFold(args[0], "delkey") {
			if err := host.Store().Delete(ctx, user, network, targetKey(args[1])); err != nil {
				return fmt.Errorf("could not delete FiSH key")
			}
			cmd.Reply("Deleted FiSH key for " + args[1])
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
		if isChannel(args[1], defaultChannelTypes) {
			return fmt.Errorf("FiSH key exchange requires a nick")
		}
		if !f.queue(exchange{user: user, network: network, peer: args[1], command: "start"}) {
			return fmt.Errorf("FiSH exchange queue is full")
		}
		cmd.Reply("Queued FiSH key exchange with " + args[1])
	default:
		return fmt.Errorf("unknown FiSH command")
	}
	return nil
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

package bouncer

import (
	"fmt"
	"strings"

	"gopkg.in/irc.v4"
)

var buffextrasPrefix = &irc.Prefix{
	Name: "*buffextras",
	User: "buffextras",
	Host: "nubbe.local",
}

// isBuffextrasEvent reports whether cmd is a channel lifecycle event that
// buffextras renders as a NOTICE for clients without draft/event-playback.
func isBuffextrasEvent(cmd string) bool {
	switch strings.ToUpper(cmd) {
	case "JOIN", "PART", "QUIT", "KICK", "TOPIC", "MODE", "NICK":
		return true
	default:
		return false
	}
}

func formatActor(prefix *irc.Prefix) (nick, withHost string) {
	if prefix == nil || prefix.Name == "" {
		return "*", "*"
	}
	nick = prefix.Name
	if prefix.User != "" && prefix.Host != "" {
		return nick, fmt.Sprintf("%s (%s@%s)", nick, prefix.User, prefix.Host)
	}
	return nick, nick
}

// formatBuffextrasMessage renders a stored IRC channel event (JOIN, PART, QUIT,
// KICK, TOPIC, MODE, NICK) into a NOTICE addressed to target from *buffextras,
// preserving the original @time and @msgid tags. Returns nil for unsupported
// commands.
func formatBuffextrasMessage(target string, msg *irc.Message) *irc.Message {
	if msg == nil || target == "" {
		return nil
	}
	nick, actor := formatActor(msg.Prefix)
	var text string
	switch strings.ToUpper(msg.Command) {
	case "JOIN":
		text = actor + " joined"
	case "PART":
		if len(msg.Params) > 1 && msg.Params[1] != "" {
			text = fmt.Sprintf("%s parted: %s", actor, msg.Params[1])
		} else {
			text = actor + " parted"
		}
	case "QUIT":
		if len(msg.Params) > 0 && msg.Params[0] != "" {
			text = fmt.Sprintf("%s quit: %s", actor, msg.Params[0])
		} else {
			text = actor + " quit"
		}
	case "KICK":
		if len(msg.Params) < 2 {
			return nil
		}
		victim := msg.Params[1]
		if len(msg.Params) > 2 && msg.Params[2] != "" {
			text = fmt.Sprintf("%s kicked %s: %s", nick, victim, msg.Params[2])
		} else {
			text = fmt.Sprintf("%s kicked %s", nick, victim)
		}
	case "TOPIC":
		if len(msg.Params) > 1 && msg.Params[1] != "" {
			text = fmt.Sprintf("%s changed the topic to: %s", nick, msg.Params[1])
		} else {
			text = nick + " cleared the topic"
		}
	case "MODE":
		if len(msg.Params) < 2 {
			return nil
		}
		text = fmt.Sprintf("%s set mode: %s", nick, strings.Join(msg.Params[1:], " "))
	case "NICK":
		if len(msg.Params) < 1 || msg.Params[0] == "" {
			return nil
		}
		text = fmt.Sprintf("%s is now known as %s", nick, msg.Params[0])
	default:
		return nil
	}

	tags := irc.Tags{}
	if t, ok := msg.Tags["time"]; ok {
		tags["time"] = t
	}
	if id, ok := msg.Tags["msgid"]; ok {
		tags["msgid"] = id
	}
	return &irc.Message{
		Tags:    tags,
		Prefix:  buffextrasPrefix.Copy(),
		Command: "NOTICE",
		Params:  []string{target, text},
	}
}

package xirc

import (
	"strings"

	"gopkg.in/irc.v4"
)

// sensitiveServices are message targets whose text may carry credentials
// (bouncer commands, services identification).
var sensitiveServices = []string{
	"BouncerServ", "*nubbe", "*status",
	"NickServ", "ChanServ", "MemoServ", "HostServ", "OperServ",
	"Q", "Q@CServe.quakenet.org",
	"AuthServ", "X", "X@channels.undernet.org", "S",
}

// sensitiveServiceCommands are raw IRC service alias commands that may carry
// credentials in their parameters.
var sensitiveServiceCommands = map[string]bool{
	"NS":       true,
	"NICKSERV": true,
	"CS":       true,
	"CHANSERV": true,
	"AS":       true,
	"AUTHSERV": true,
	"OS":       true,
	"OPERSERV": true,
	"HS":       true,
	"HOSTSERV": true,
	"MS":       true,
	"MEMOSERV": true,
}

// sensitiveVerbs are message text prefixes carrying credentials when sent to
// any target.
var sensitiveVerbs = []string{
	"IDENTIFY", "AUTH", "LOGIN", "REGISTER", "APP-PASSWORD",
	"GHOST", "REGAIN", "RECOVER", "CHALLENGEAUTH",
}

const RedactedPlaceholder = "<redacted>"

// RedactMessage formats msg for display or debug logs, hiding credentials:
// PASS, OPER and AUTHENTICATE parameters, bouncer commands, raw service alias
// commands, and services identification. Only the first word of a redacted
// message text is kept.
func RedactMessage(msg *irc.Message) string {
	if msg == nil {
		return ""
	}
	cmd := strings.ToUpper(msg.Command)
	switch cmd {
	case "PASS", "OPER", "AUTHENTICATE":
		return redactParams(msg, 0)
	case "PRIVMSG", "NOTICE":
		if len(msg.Params) < 2 {
			break
		}
		target, text := msg.Params[0], msg.Params[1]
		sensitive := false
		for _, svc := range sensitiveServices {
			if strings.EqualFold(target, svc) {
				sensitive = true
				break
			}
		}
		first, _, hasRest := strings.Cut(strings.TrimSpace(text), " ")
		for _, verb := range sensitiveVerbs {
			if strings.EqualFold(first, verb) {
				sensitive = true
				break
			}
		}
		if !sensitive || !hasRest {
			break
		}
		m := msg.Copy()
		m.Params[1] = first + " " + RedactedPlaceholder
		return m.String()
	default:
		if sensitiveServiceCommands[cmd] && len(msg.Params) > 0 {
			if len(msg.Params) == 1 {
				first, _, hasRest := strings.Cut(strings.TrimSpace(msg.Params[0]), " ")
				if hasRest {
					m := msg.Copy()
					m.Params[0] = first + " " + RedactedPlaceholder
					return m.String()
				}
				break
			}
			return redactParams(msg, 1)
		}
	}
	return msg.String()
}

// RedactLine parses a raw IRC line and returns its redacted representation.
// Unparseable lines are replaced with "<redacted>" so credentials cannot leak.
func RedactLine(raw string) string {
	msg, err := ParseMessage(raw)
	if err != nil {
		return RedactedPlaceholder
	}
	return RedactMessage(msg)
}

// RedactLines returns a redacted copy of cmds (nil when cmds is empty).
func RedactLines(cmds []string) []string {
	if len(cmds) == 0 {
		return nil
	}
	out := make([]string, len(cmds))
	for i, c := range cmds {
		out[i] = RedactLine(c)
	}
	return out
}

// redactParams replaces every parameter from index from on.
func redactParams(msg *irc.Message, from int) string {
	if len(msg.Params) <= from {
		return msg.String()
	}
	m := msg.Copy()
	for i := from; i < len(m.Params); i++ {
		m.Params[i] = RedactedPlaceholder
	}
	return m.String()
}

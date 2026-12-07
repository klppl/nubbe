package bouncer

import (
	"strings"

	"gopkg.in/irc.v4"
)

// sensitiveServices are message targets whose text may carry credentials
// (bouncer commands, services identification).
var sensitiveServices = []string{serviceNick, "*nubbe", "*status", "NickServ", "Q", "Q@CServe.quakenet.org", "AuthServ", "X", "X@channels.undernet.org"}

// sensitiveVerbs are message text prefixes carrying credentials when sent to
// any target.
var sensitiveVerbs = []string{"IDENTIFY", "AUTH", "LOGIN", "REGISTER", "GHOST", "REGAIN", "RECOVER", "CHALLENGEAUTH"}

const redacted = "<redacted>"

// redactIRCLine formats msg for debug logs, hiding credentials: PASS, OPER and
// AUTHENTICATE parameters, bouncer commands and services identification.
// Only the first word of a redacted message text is kept.
func redactIRCLine(msg *irc.Message) string {
	switch strings.ToUpper(msg.Command) {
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
		m.Params[1] = first + " " + redacted
		return m.String()
	}
	return msg.String()
}

// redactParams replaces every parameter from index from on.
func redactParams(msg *irc.Message, from int) string {
	if len(msg.Params) <= from {
		return msg.String()
	}
	m := msg.Copy()
	for i := from; i < len(m.Params); i++ {
		m.Params[i] = redacted
	}
	return m.String()
}

package bouncer

import (
	"gopkg.in/irc.v4"
)

// Standard reply kinds, see https://ircv3.net/specs/extensions/standard-replies
const (
	replyFail = "FAIL"
	replyWarn = "WARN"
	replyNote = "NOTE"
)

// standardReply builds a FAIL, WARN or NOTE message. params are the
// command, the code, any context and the description.
func standardReply(kind string, params ...string) *irc.Message {
	return &irc.Message{Command: kind, Params: params}
}

// failReply builds a FAIL standard reply, see standardReply.
func failReply(params ...string) *irc.Message {
	return standardReply(replyFail, params...)
}

// noteReply builds a NOTE standard reply, see standardReply.
func noteReply(params ...string) *irc.Message {
	return standardReply(replyNote, params...)
}

// withTags sets the tags of msg and returns it.
func withTags(msg *irc.Message, tags irc.Tags) *irc.Message {
	msg.Tags = tags
	return msg
}

// saslFail builds an ERR_SASLFAIL reply to the client.
func (dc *downstreamConn) saslFail(reason string) *irc.Message {
	return &irc.Message{
		Command: irc.ERR_SASLFAIL,
		Params:  []string{dc.nick, reason},
	}
}

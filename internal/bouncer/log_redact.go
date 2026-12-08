package bouncer

import (
	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/xirc"
)

// redactIRCLine formats msg for debug logs, hiding credentials: PASS, OPER and
// AUTHENTICATE parameters, bouncer commands and services identification.
// Only the first word of a redacted message text is kept.
func redactIRCLine(msg *irc.Message) string {
	return xirc.RedactMessage(msg)
}

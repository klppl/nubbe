package bouncer

import (
	"context"
	"fmt"
	"strings"

	"github.com/klppl/nubbe/xirc"
)

// deliverRecovered handles the messages nubbe-engine saved for an earlier
// connection it lost (buffer persistence), once the new connection is
// registered: PRIVMSG and NOTICE go to chat history and clients like live
// messages, with their original time. The rest of those lines (joins,
// modes, ...) described the earlier connection and is skipped.
func (uc *upstreamConn) deliverRecovered(ctx context.Context) {
	if !uc.recovered {
		return
	}
	lines := uc.recoveredLines
	uc.recoveredLines = nil
	n := 0
	for _, raw := range lines {
		msg, err := xirc.ParseMessage(raw)
		if err != nil || msg.Prefix == nil || len(msg.Params) < 2 {
			continue
		}
		if msg.Command != "PRIVMSG" && msg.Command != "NOTICE" {
			continue
		}
		// Batches and labels belonged to the earlier connection
		delete(msg.Tags, "batch")
		delete(msg.Tags, "label")
		// A message to the earlier connection's nick is a direct message,
		// even if the nick changed since
		if target := strings.TrimLeft(msg.Params[0], uc.availableStatusMsg); !uc.isChannel(target) {
			msg.Params[0] = uc.nick
		}
		if err := uc.handleMessage(ctx, msg); err != nil {
			uc.logger.Warn("failed to handle recovered message", "line", redactIRCLine(msg), "err", err)
			continue
		}
		n++
	}
	if info := uc.network.lastConnect; info != nil && uc.network.conn == uc {
		info.Recovered = n
	}
	uc.logger.Info("delivered messages recovered by nubbe-engine", "messages", n)
	notice := recoveredNotice(uc.network, n)
	uc.forEachDownstream(func(dc *downstreamConn) {
		sendServiceNOTICE(ctx, dc, notice)
	})
}

func recoveredNotice(network *network, n int) string {
	return fmt.Sprintf("the connection to %s was lost while the bouncer was away: %d saved messages recovered, later messages may have been missed", network.GetName(), n)
}

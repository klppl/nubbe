package bouncer

import (
	"context"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/msgstore"
)

// IRCv3 draft/channel-rename. The upstream server renames a channel with
// "RENAME <old> <new> [reason]". Nubbe renames the channel in its live
// state, its saved channel and its history, then tells clients: with the
// capability they get the RENAME, without it a PART of the old name and a
// JOIN of the new one.

func (uc *upstreamConn) handleRename(ctx context.Context, msg *irc.Message) error {
	var oldName, newName string
	if err := parseMessageParams(msg, &oldName, &newName); err != nil {
		return err
	}
	reason := ""
	if len(msg.Params) > 2 {
		reason = msg.Params[2]
	}
	n := uc.network
	oldCM, newCM := n.casemap(oldName), n.casemap(newName)

	uch := uc.channels.Get(oldName)
	if uch == nil {
		uc.logger.Warn("RENAME for an unknown channel", "channel", oldName)
		return nil
	}
	uc.logger.Info("channel renamed", "channel", oldName, "new", newName)
	uc.channels.Del(oldName)
	uch.Name = newName
	uc.channels.Set(newName, uch)

	detached := false
	if ch := n.channels.Get(oldName); ch != nil {
		n.channels.Del(oldName)
		ch.Name = newName
		n.channels.Set(newName, ch)
		detached = ch.Detached
		if err := uc.srv.db.StoreChannel(ctx, n.ID, ch); err != nil {
			uc.logger.Error("failed to save renamed channel", "channel", newName, "err", err)
		}
	}
	uc.updateChannelAutoDetach(newName)

	if renamer, ok := uc.user.msgStore.(msgstore.TargetRenamer); ok && oldCM != newCM {
		if err := renamer.RenameTarget(ctx, &n.Network, oldCM, newCM); err != nil {
			uc.logger.Error("failed to move history of renamed channel", "channel", oldName, "new", newName, "err", err)
		}
	}
	n.forgetTargetFlags(oldCM, newCM)

	if detached {
		return nil
	}
	uc.forEachDownstream(func(dc *downstreamConn) {
		if dc.caps.IsEnabled(capDraftChannelRename) {
			dc.SendMessage(ctx, msg)
			return
		}
		partReason := "Channel renamed to " + newName
		if reason != "" {
			partReason += ": " + reason
		}
		dc.SendMessage(ctx, &irc.Message{
			Prefix:  dc.prefix(),
			Command: "PART",
			Params:  []string{oldName, partReason},
		})
		sendSelfJoin(ctx, dc, uch)
		if uch.complete {
			forwardChannel(ctx, dc, uch)
		}
	})
	return nil
}

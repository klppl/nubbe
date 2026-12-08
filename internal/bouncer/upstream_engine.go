package bouncer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/xirc"
)

// applyResumeState sets up a connection resumed by nubbe-engine as if it had
// just registered: nick, server info, ISUPPORT, capabilities, user modes and
// channels. It runs on the user goroutine, before the buffered lines that
// follow the engine's reply are handled.
func (uc *upstreamConn) applyResumeState(ctx context.Context) {
	st := uc.resumeState

	uc.nick = resumedNick(st)
	uc.username = database.GetUsername(&uc.user.User, &uc.network.Network)
	uc.realname = database.GetRealname(&uc.user.User, &uc.network.Network)

	for _, raw := range st.Registration {
		msg, err := xirc.ParseMessage(raw)
		if err != nil {
			uc.logger.Warn("failed to parse resumed registration line", "err", err)
			continue
		}
		if msg.Prefix == nil {
			msg.Prefix = uc.serverPrefix
		}
		switch msg.Command {
		case irc.RPL_WELCOME:
			// Set directly: the handler would mark the connection
			// registered before the rest of the state is in place
			uc.serverPrefix = msg.Prefix
		case irc.RPL_MYINFO, irc.RPL_ISUPPORT:
			if err := uc.handleMessage(ctx, msg); err != nil {
				uc.logger.Warn("failed to handle resumed registration line", "line", redactIRCLine(msg), "err", err)
			}
		case xirc.RPL_VISIBLEHOST:
			// Set directly: the handler notifies clients, which happens
			// once the connection is in place
			if len(msg.Params) >= 2 {
				if user, host, ok := strings.Cut(msg.Params[1], "@"); ok {
					uc.username, uc.hostname = user, host
				} else {
					uc.hostname = msg.Params[1]
				}
			}
		case irc.RPL_UMODEIS:
			// Applied from st.UserModes below, which is more recent
		}
	}
	for name, value := range st.CapsAvailable {
		uc.caps.Available[strings.ToLower(name)] = value
	}
	for _, name := range st.CapsEnabled {
		uc.caps.SetEnabled(strings.ToLower(name), true)
	}

	uc.account = st.Account
	if st.Away != nil {
		uc.away = *st.Away
	} else {
		// An older engine that does not track it: the first updateAway
		// sends AWAY either way.
		uc.awayUnknown = true
	}
	uc.modes = ""
	if st.UserModes != "" {
		modes := st.UserModes
		if modes[0] != '+' && modes[0] != '-' {
			modes = "+" + modes
		}
		if err := uc.modes.Apply(modes); err != nil {
			uc.logger.Warn("failed to apply resumed user modes", "modes", st.UserModes, "err", err)
		}
	}

	wantNick := database.GetNick(&uc.user.User, &uc.network.Network)
	uc.hasDesiredNick = uc.network.equalCasemap(wantNick, uc.nick)

	// The registration burst (with its MOTD) is over
	uc.gotMotd = true
	if uc.isupport["CASEMAPPING"] == nil {
		uc.network.updateCasemapping(stdCaseMapping)
	}

	uc.registered = true

	for _, name := range st.Channels {
		if uc.channels.Has(name) {
			continue
		}
		// As a self-JOIN would, without telling clients yet: the channel
		// is forwarded to them once NAMES completes, see finishResume.
		uc.channels.Set(name, &upstreamChannel{
			Name:    name,
			conn:    uc,
			Members: xirc.NewCaseMappingMap[*xirc.MembershipSet](uc.network.casemap),
			resumed: true,
		})
		uc.updateChannelAutoDetach(name)
	}

	// The previous nubbed process may have left targets monitored that no
	// client wants now. Start from an empty list: updateMonitor adds the
	// wanted targets back once the connection is in place.
	if _, ok := uc.isupport["MONITOR"]; ok {
		uc.SendMessage(ctx, &irc.Message{Command: "MONITOR", Params: []string{"C"}})
	}

	uc.resumeBuffered = st.Buffered
	uc.logger.Info("connection resumed", "nick", uc.nick, "channels", uc.channels.Len())
}

// startResumed finishes a resumed connection on the user goroutine, once
// network.conn is set.
func (u *user) startResumed(ctx context.Context, uc *upstreamConn) {
	st := uc.resumeState

	// This nubbed may want capabilities the previous one did not request
	uc.requestCaps(ctx, true)

	if _, ok := uc.isupport["MONITOR"]; !ok {
		uc.startRegainNickTimer()
	}

	if st.Gap {
		uc.logger.Warn("nubbe-engine dropped messages while nubbed was away", "detached_at", st.DetachedAt)
		uc.network.gapNoticeUntil = time.Now().Add(engineGapNoticeWindow)
		uc.forEachDownstream(func(dc *downstreamConn) {
			sendServiceNOTICE(ctx, dc, gapNotice(uc.network))
		})
	}

	if u.srv.pluginManager() != nil {
		// No join holder: plugins must not hold joins on a resumed session
		u.srv.dispatchUpstreamConnected(ctx, u.Username, uc.network.GetName(), uc.nick, true, nil)
	}

	if uc.resumeBuffered == 0 {
		uc.finishResume(ctx)
	}
}

func gapNotice(net *network) string {
	return fmt.Sprintf("messages on %s may have been missed while the bouncer restarted", net.GetName())
}

// handledResumeLine is called after each message handled on the user
// goroutine. Once the buffered lines of a resumed session are handled, the
// connection is brought up to date with the server.
func (uc *upstreamConn) handledResumeLine(ctx context.Context) {
	if uc.resumeBuffered == 0 {
		return
	}
	uc.resumeBuffered--
	if uc.resumeBuffered == 0 {
		uc.finishResume(ctx)
	}
}

// finishResume refreshes the topic, modes and members of the channels the
// session was in, and joins the saved channels it is not in.
func (uc *upstreamConn) finishResume(ctx context.Context) {
	if uc.isClosed() || uc.network.conn != uc {
		return
	}

	uc.channels.ForEach(func(name string, ch *upstreamChannel) {
		if ch.complete {
			return // joined while detached, the server sent everything
		}
		for _, cmd := range []string{"MODE", "TOPIC", "NAMES"} {
			uc.SendMessage(ctx, &irc.Message{Command: cmd, Params: []string{name}})
		}
	})

	var channels, keys []string
	uc.network.channels.ForEach(func(_ string, ch *database.Channel) {
		if uc.channels.Has(ch.Name) {
			return
		}
		channels = append(channels, ch.Name)
		keys = append(keys, ch.Key)
	})
	for _, msg := range xirc.GenerateJoin(channels, keys) {
		uc.SendMessage(ctx, msg)
	}
}

// resumeAwayGrace is how long auto-away waits after a resume for clients to
// reconnect.
var resumeAwayGrace = 2 * time.Minute

// startAwayGrace delays auto-away on a resumed connection and re-checks it
// once the grace period ends.
func (uc *upstreamConn) startAwayGrace() {
	uc.awayGraceUntil = time.Now().Add(resumeAwayGrace)
	time.AfterFunc(resumeAwayGrace, func() {
		e := eventUserCall{fn: func(ctx context.Context, u *user) {
			if uc.network.conn == uc {
				uc.updateAway(ctx)
			}
		}}
		select {
		case uc.network.user.events <- e:
		default:
			uc.logger.Warn("skipping auto-away check: event queue is full")
		}
	})
}

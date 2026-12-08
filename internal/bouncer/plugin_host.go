package bouncer

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

type eventPluginSend struct {
	network         string
	msg             *irc.Message
	toUpstream      bool
	targetClientID  uint64
	excludeClientID uint64
}

type serverPluginHost struct {
	srv *Server
}

func (h *serverPluginHost) SendToUpstream(username, networkName string, msg *irc.Message) error {
	return h.enqueueSend(username, networkName, msg, true, 0, 0)
}

func (h *serverPluginHost) SendToDownstreams(username, networkName string, msg *irc.Message) error {
	return h.enqueueSend(username, networkName, msg, false, 0, 0)
}

func (h *serverPluginHost) SendToDownstream(username, networkName string, clientID uint64, msg *irc.Message) error {
	if clientID == 0 {
		return fmt.Errorf("plugin host: invalid client ID")
	}
	return h.enqueueSend(username, networkName, msg, false, clientID, 0)
}

func (h *serverPluginHost) SendToOtherDownstreams(username, networkName string, excludeClientID uint64, msg *irc.Message) error {
	return h.enqueueSend(username, networkName, msg, false, 0, excludeClientID)
}

func (h *serverPluginHost) enqueueSend(username, networkName string, msg *irc.Message, toUpstream bool, targetClientID, excludeClientID uint64) error {
	if msg == nil {
		return fmt.Errorf("plugin host: nil message")
	}
	u := h.srv.getUser(username)
	if u == nil {
		return fmt.Errorf("plugin host: unknown user %q", username)
	}
	select {
	case <-u.done:
		return fmt.Errorf("plugin host: user %q stopped", username)
	default:
	}

	ev := eventPluginSend{
		network:         networkName,
		msg:             msg.Copy(),
		toUpstream:      toUpstream,
		targetClientID:  targetClientID,
		excludeClientID: excludeClientID,
	}
	select {
	case <-u.done:
		return fmt.Errorf("plugin host: user %q stopped", username)
	case u.events <- ev:
		return nil
	default:
		return fmt.Errorf("plugin host: event queue full")
	}
}

func (h *serverPluginHost) Logger() *slog.Logger {
	base := h.srv.Logger
	if base == nil {
		base = slog.Default()
	}
	return base.With("component", "plugin")
}

// SetPlugins attaches a plugin manager to the server. It must be called before
// Start.
func (s *Server) SetPlugins(m *plugin.Manager) {
	m.SetBackend(&serverPluginHost{srv: s})
	s.plugins.Store(m)
}

func (dc *downstreamConn) networkName() string {
	if dc.network != nil {
		return dc.network.GetName()
	}
	return ""
}

func (u *user) handlePluginSend(ctx context.Context, e eventPluginSend) {
	if e.msg == nil {
		return
	}
	if e.toUpstream {
		net := u.getNetwork(e.network)
		if net == nil || net.conn == nil {
			u.logger.Debug("plugin SendToUpstream dropped: network not connected", "network", e.network)
			return
		}
		net.conn.SendMessage(ctx, e.msg)
		return
	}

	sendToDC := func(dc *downstreamConn) {
		if e.targetClientID != 0 && dc.id != e.targetClientID {
			return
		}
		if e.excludeClientID != 0 && dc.id == e.excludeClientID {
			return
		}
		out := e.msg
		if strings.EqualFold(out.Command, "NOTICE") && len(out.Params) >= 1 && out.Params[0] == "*" && dc.nick != "" {
			out = out.Copy()
			out.Params[0] = dc.nick
		}
		dc.SendMessage(ctx, out)
	}

	if e.network == "" {
		for _, dc := range u.downstreamConns {
			if dc.network == nil {
				sendToDC(dc)
			}
		}
		return
	}

	net := u.getNetwork(e.network)
	if net == nil {
		u.logger.Debug("plugin SendToDownstreams dropped: unknown network", "network", e.network)
		return
	}
	net.forEachDownstream(sendToDC)
}

func (uc *upstreamConn) pluginMessageEvent(msg *irc.Message) plugin.MessageEvent {
	return plugin.MessageEvent{
		User:         uc.user.Username,
		Network:      uc.network.GetName(),
		Nick:         uc.nick,
		ChannelTypes: uc.availableChannelTypes,
		StatusMsg:    uc.availableStatusMsg,
		Msg:          msg,
	}
}

func (uc *upstreamConn) dispatchUpstreamMessage(ctx context.Context, msg *irc.Message) *irc.Message {
	ev := uc.pluginMessageEvent(msg)
	if uc.srv.pluginManager().UpstreamMessage(ctx, &ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

func (uc *upstreamConn) dispatchUpstreamSend(ctx context.Context, msg *irc.Message) (*irc.Message, []*irc.Message) {
	ev := uc.pluginMessageEvent(msg)
	if uc.srv.pluginManager().UpstreamSend(ctx, &ev) == plugin.Drop {
		return nil, nil
	}
	return ev.Msg, ev.Extra
}

func (s *Server) dispatchDownstreamSend(ctx context.Context, username, networkName string, msg *irc.Message) *irc.Message {
	ev := plugin.MessageEvent{
		User:    username,
		Network: networkName,
		Msg:     msg,
	}
	if s.pluginManager().DownstreamSend(ctx, &ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

func (s *Server) dispatchDownstreamMessage(ctx context.Context, username, networkName string, msg *irc.Message) *irc.Message {
	ev := plugin.MessageEvent{
		User:    username,
		Network: networkName,
		Msg:     msg,
	}
	if s.pluginManager().DownstreamMessage(ctx, &ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

func (s *Server) dispatchUpstreamConnected(ctx context.Context, username, networkName, nick string, resumed bool, holdJoins func() (release func())) {
	ev := &plugin.ConnEvent{
		User:    username,
		Network: networkName,
		Nick:    nick,
		Resumed: resumed,
	}
	if holdJoins != nil {
		ev.SetJoinHolder(holdJoins)
	}
	s.pluginManager().UpstreamConnected(ctx, ev)
}

func (dc *downstreamConn) remoteIP() string {
	return remoteIPString(dc.conn.RemoteAddr())
}

func (dc *downstreamConn) enabledCaps() []string {
	if len(dc.caps.Enabled) == 0 {
		return nil
	}
	caps := make([]string, 0, len(dc.caps.Enabled))
	for name := range dc.caps.Enabled {
		caps = append(caps, name)
	}
	slices.Sort(caps)
	return caps
}

func remoteIPString(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr.String()); err == nil {
		return host
	}
	return addr.String()
}

// dispatchConnectionAttempt runs AuthHook plugins for an unregistered client
// connection. It returns false if the connection must be closed.
func (s *Server) dispatchConnectionAttempt(ctx context.Context, addr net.Addr) bool {
	if s.pluginManager() == nil {
		return true
	}
	return s.pluginManager().ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: remoteIPString(addr)}) != plugin.Drop
}

// dispatchAuthResult reports a client login attempt to AuthHook plugins.
func (s *Server) dispatchAuthResult(ctx context.Context, addr net.Addr, username, mechanism string, err error) {
	if s.pluginManager() == nil {
		return
	}
	s.pluginManager().AuthResult(ctx, &plugin.AuthEvent{
		RemoteIP:  remoteIPString(addr),
		Username:  username,
		Mechanism: mechanism,
		Err:       err,
	})
}

func (s *Server) dispatchUpstreamDisconnected(ctx context.Context, username, networkName, nick string, err error) {
	s.pluginManager().UpstreamDisconnected(ctx, &plugin.ConnEvent{
		User:    username,
		Network: networkName,
		Nick:    nick,
		Err:     err,
	})
}

func (s *Server) dispatchDownstreamConnected(ctx context.Context, username, networkName, remoteIP string, clientID uint64, caps []string) {
	s.pluginManager().DownstreamConnected(ctx, &plugin.ConnEvent{
		User:     username,
		Network:  networkName,
		RemoteIP: remoteIP,
		ClientID: clientID,
		Caps:     caps,
	})
}

func (s *Server) dispatchDownstreamDisconnected(ctx context.Context, username, networkName, remoteIP string, clientID uint64, caps []string) {
	s.pluginManager().DownstreamDisconnected(ctx, &plugin.ConnEvent{
		User:     username,
		Network:  networkName,
		RemoteIP: remoteIP,
		ClientID: clientID,
		Caps:     caps,
	})
}

func (s *Server) matchPluginCommand(words []string) (plugin.Command, []string, bool) {
	var best plugin.Command
	bestLen := 0
	for _, cmd := range s.pluginManager().Commands() {
		cmdWords := strings.Fields(cmd.Name)
		if len(cmdWords) == 0 || len(cmdWords) > len(words) || len(cmdWords) <= bestLen {
			continue
		}
		match := true
		for i, w := range cmdWords {
			if !strings.EqualFold(words[i], w) {
				match = false
				break
			}
		}
		if match {
			best = cmd
			bestLen = len(cmdWords)
		}
	}
	if bestLen == 0 {
		return plugin.Command{}, nil, false
	}
	return best, words[bestLen:], true
}

func (s *Server) handlePluginServiceCommand(ctx *serviceContext, words []string) (bool, error) {
	cmd, args, ok := s.matchPluginCommand(words)
	if !ok {
		return false, nil
	}
	if cmd.Admin && !ctx.admin {
		return true, fmt.Errorf("you must be an admin to use this command")
	}

	callCtx := ctx.Context
	if callCtx == nil {
		callCtx = context.Background()
	}
	cmdCtx := &plugin.CommandContext{
		Admin: ctx.admin,
		Reply: ctx.print,
	}
	if ctx.user != nil {
		cmdCtx.User = ctx.user.Username
	}
	if ctx.network != nil {
		cmdCtx.Network = ctx.network.GetName()
	}

	return true, cmd.Handler(callCtx, cmdCtx, args)
}

func (s *Server) appendPluginCommandHelp(admin bool, l *[]string) {
	for _, cmd := range s.pluginManager().Commands() {
		if cmd.Admin && !admin {
			continue
		}
		*l = append(*l, cmd.Name)
	}
}

func (s *Server) handlePluginServiceHelp(ctx *serviceContext, params []string) bool {
	cmd, rest, ok := s.matchPluginCommand(params)
	if !ok || len(rest) != 0 {
		return false
	}
	if cmd.Admin && !ctx.admin {
		return false
	}
	text := cmd.Name
	if cmd.Usage != "" {
		text += " " + cmd.Usage
	}
	if cmd.Desc != "" {
		text += ": " + cmd.Desc
	}
	ctx.print(text)
	return true
}

// pluginManager returns the current plugin manager, or nil. Use it instead
// of reading s.plugins directly: the manager may be replaced at runtime.
func (s *Server) pluginManager() *plugin.Manager {
	return s.plugins.Load()
}

package nubbe

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

type eventPluginSend struct {
	network    string
	msg        *irc.Message
	toUpstream bool
}

type serverPluginHost struct {
	srv *Server
}

var _ plugin.Host = (*serverPluginHost)(nil)

func (h *serverPluginHost) SendToUpstream(username, networkName string, msg *irc.Message) error {
	return h.enqueueSend(username, networkName, msg, true)
}

func (h *serverPluginHost) SendToDownstreams(username, networkName string, msg *irc.Message) error {
	return h.enqueueSend(username, networkName, msg, false)
}

func (h *serverPluginHost) enqueueSend(username, networkName string, msg *irc.Message, toUpstream bool) error {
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
		network:    networkName,
		msg:        msg.Copy(),
		toUpstream: toUpstream,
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
	s.plugins = m
	if m != nil {
		s.pluginHost = &serverPluginHost{srv: s}
	} else {
		s.pluginHost = nil
	}
}

func (s *Server) getPluginHost() plugin.Host {
	if s.pluginHost != nil {
		return s.pluginHost
	}
	return &serverPluginHost{srv: s}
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

func (s *Server) dispatchUpstreamMessage(ctx context.Context, username, networkName string, msg *irc.Message) *irc.Message {
	ev := plugin.MessageEvent{
		User:    username,
		Network: networkName,
		Msg:     msg,
		Host:    s.getPluginHost(),
	}
	if s.plugins.UpstreamMessage(ctx, &ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

func (s *Server) dispatchUpstreamSend(ctx context.Context, username, networkName string, msg *irc.Message) *irc.Message {
	ev := plugin.MessageEvent{
		User:    username,
		Network: networkName,
		Msg:     msg,
		Host:    s.getPluginHost(),
	}
	if s.plugins.UpstreamSend(ctx, &ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

func (s *Server) dispatchDownstreamSend(ctx context.Context, username, networkName string, msg *irc.Message) *irc.Message {
	ev := plugin.MessageEvent{
		User:    username,
		Network: networkName,
		Msg:     msg,
		Host:    s.getPluginHost(),
	}
	if s.plugins.DownstreamSend(ctx, &ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

func (s *Server) dispatchDownstreamMessage(ctx context.Context, username, networkName string, msg *irc.Message) *irc.Message {
	ev := plugin.MessageEvent{
		User:    username,
		Network: networkName,
		Msg:     msg,
		Host:    s.getPluginHost(),
	}
	if s.plugins.DownstreamMessage(ctx, &ev) == plugin.Drop {
		return nil
	}
	return ev.Msg
}

func (s *Server) dispatchUpstreamConnected(ctx context.Context, username, networkName string) {
	s.plugins.UpstreamConnected(ctx, &plugin.ConnEvent{
		User:    username,
		Network: networkName,
		Host:    s.getPluginHost(),
	})
}

func (s *Server) dispatchUpstreamDisconnected(ctx context.Context, username, networkName string, err error) {
	s.plugins.UpstreamDisconnected(ctx, &plugin.ConnEvent{
		User:    username,
		Network: networkName,
		Host:    s.getPluginHost(),
		Err:     err,
	})
}

func (s *Server) dispatchDownstreamConnected(ctx context.Context, username, networkName string) {
	s.plugins.DownstreamConnected(ctx, &plugin.ConnEvent{
		User:    username,
		Network: networkName,
		Host:    s.getPluginHost(),
	})
}

func (s *Server) dispatchDownstreamDisconnected(ctx context.Context, username, networkName string) {
	s.plugins.DownstreamDisconnected(ctx, &plugin.ConnEvent{
		User:    username,
		Network: networkName,
		Host:    s.getPluginHost(),
	})
}

func (s *Server) matchPluginCommand(words []string) (plugin.Command, []string, bool) {
	var best plugin.Command
	bestLen := 0
	for _, cmd := range s.plugins.Commands() {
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
		Host:  s.getPluginHost(),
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
	for _, cmd := range s.plugins.Commands() {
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

package plugin

import (
	"context"
	"errors"
	"sync/atomic"

	"gopkg.in/irc.v4"
)

// NoopConnectionHook can be embedded to implement the connection hooks a
// plugin does not use.
type NoopConnectionHook struct{}

func (NoopConnectionHook) OnUpstreamConnected(context.Context, *ConnEvent)      {}
func (NoopConnectionHook) OnUpstreamDisconnected(context.Context, *ConnEvent)   {}
func (NoopConnectionHook) OnDownstreamConnected(context.Context, *ConnEvent)    {}
func (NoopConnectionHook) OnDownstreamDisconnected(context.Context, *ConnEvent) {}

const BouncerServ = "BouncerServ"

// UserNetwork identifies one user's network. An empty Network means the
// user-wide scope.
type UserNetwork struct {
	User, Network string
}

// BouncerServPrefix returns a fresh prefix for service-generated messages.
func BouncerServPrefix() *irc.Prefix {
	return &irc.Prefix{Name: BouncerServ, User: BouncerServ, Host: BouncerServ}
}

// HostRef stores the host given to a plugin at initialization for later use.
type HostRef struct {
	host atomic.Pointer[Host]
}

func (r *HostRef) Set(host Host) { r.host.Store(&host) }

func (r *HostRef) Get() Host {
	if host := r.host.Load(); host != nil {
		return *host
	}
	return nil
}

var ErrNotInitialized = errors.New("plugin not initialized")

// CurrentNick returns the upstream nick on the event, with a fallback to
// the registered nick from the host.
func (ev *MessageEvent) CurrentNick() string {
	if ev.Nick != "" {
		return ev.Nick
	}
	if ev.Host != nil {
		nick, _ := ev.Host.UpstreamNick(ev.User, ev.Network)
		return nick
	}
	return ""
}

package adminapi

import (
	"fmt"
	"time"
)

// ConnectInfo describes how a network's upstream connection was last set
// up: directly, freshly dialed through nubbe-engine, or resumed from a
// detached engine session.
type ConnectInfo struct {
	// At is when the connection was established or resumed.
	At time.Time
	// Engine is set when the connection goes through nubbe-engine.
	Engine bool
	// Resumed is set when the engine resumed a session held while nubbed
	// was away.
	Resumed bool
	// Replayed is the number of buffered lines the engine replayed.
	Replayed int
	// Gap is set when the engine's buffer overflowed while detached, so
	// messages may have been missed.
	Gap bool
	// DetachedAt is when the resumed session was detached.
	DetachedAt time.Time
}

// Summary describes the connection in a few words, for status output.
func (c *ConnectInfo) Summary() string {
	switch {
	case c == nil:
		return ""
	case !c.Engine:
		return "direct connection"
	case !c.Resumed:
		return "new connection through nubbe-engine"
	}
	s := "resumed through nubbe-engine"
	if !c.DetachedAt.IsZero() && !c.At.IsZero() && c.At.After(c.DetachedAt) {
		s += fmt.Sprintf(" after %v", c.At.Sub(c.DetachedAt).Round(time.Second))
	}
	if c.Gap {
		return s + ", buffer overflowed: messages may have been missed"
	}
	if c.Replayed == 1 {
		return s + ", 1 buffered line replayed"
	}
	return s + fmt.Sprintf(", %d buffered lines replayed", c.Replayed)
}

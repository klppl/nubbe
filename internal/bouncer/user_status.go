package bouncer

import (
	"slices"

	"github.com/klppl/nubbe/adminapi"
)

// userStatusSnapshot is the live status of a user, published by the user
// goroutine so that admin status pages can read it without queueing behind
// the user's event loop. It is never modified once published.
type userStatusSnapshot struct {
	status *adminapi.UserStatus
	// upstreams counts networks with a registered upstream connection.
	upstreams int
}

// publishStatus refreshes the user's status snapshot after an event.
//
// Upstream messages are by far the most common events, and the only status
// they can change is the channel count of a network: for them the snapshot
// is only rebuilt when a channel count changed. Every other event rebuilds
// it.
func (u *user) publishStatus(upstreamMessage bool) {
	if upstreamMessage && !u.channelCountsChanged() {
		return
	}
	u.channelCounts = u.channelCounts[:0]
	upstreams := 0
	for _, network := range u.networks {
		n := -1
		if network.conn != nil {
			n = network.conn.channels.Len()
			upstreams++
		}
		u.channelCounts = append(u.channelCounts, n)
	}
	u.statusSnapshot.Store(&userStatusSnapshot{
		status:    liveUserStatus(u),
		upstreams: upstreams,
	})
}

// channelCountsChanged reports whether a network's upstream channel count
// (or connection) differs from the last published snapshot.
func (u *user) channelCountsChanged() bool {
	if len(u.channelCounts) != len(u.networks) {
		return true
	}
	for i, network := range u.networks {
		n := -1
		if network.conn != nil {
			n = network.conn.channels.Len()
		}
		if u.channelCounts[i] != n {
			return true
		}
	}
	return false
}

// loadStatus returns a copy of the last published status, or nil if the
// user goroutine is not running.
func (u *user) loadStatus() (*adminapi.UserStatus, int, bool) {
	snap := u.statusSnapshot.Load()
	if snap == nil {
		return nil, 0, false
	}
	return cloneUserStatus(snap.status), snap.upstreams, true
}

func cloneUserStatus(st *adminapi.UserStatus) *adminapi.UserStatus {
	cp := *st
	cp.Networks = slices.Clone(st.Networks)
	for i := range cp.Networks {
		ns := &cp.Networks[i]
		ns.ConnectCommandsRedacted = slices.Clone(ns.ConnectCommandsRedacted)
		ns.Buffextras = cloneBoolPtr(ns.Buffextras)
		if ns.LastConnect != nil {
			info := *ns.LastConnect
			ns.LastConnect = &info
		}
	}
	return &cp
}

package bouncer

import (
	"context"

	"github.com/klppl/nubbe/database"
)

// targetFlags is the muted/blocked state of a message target.
type targetFlags struct {
	muted, blocked bool
}

// targetFlagsCache remembers the muted/blocked state of a network's message
// targets, so that incoming PRIVMSG, NOTICE and INVITE don't query the
// database each time. Keys are the case-mapped target names the database is
// queried with; a target missing from the database is cached as the zero
// value.
//
// It is only used on the user goroutine, so it needs no lock.
type targetFlagsCache struct {
	m map[string]targetFlags
}

// maxTargetFlagsCache bounds the cache: when it is full it is cleared and
// filled again on demand.
const maxTargetFlagsCache = 4096

// targetFlags returns the muted/blocked state of a target, loading it from
// the database on first use. On a database error nothing is cached and the
// zero value is returned with the error.
func (net *network) targetFlags(ctx context.Context, targetCM string) (targetFlags, error) {
	if f, ok := net.targetFlagsCache.m[targetCM]; ok {
		return f, nil
	}
	mt, err := net.user.srv.db.GetMessageTarget(ctx, net.ID, targetCM)
	if err != nil {
		return targetFlags{}, err
	}
	var f targetFlags
	if mt != nil {
		f = targetFlags{muted: mt.Muted, blocked: mt.Blocked}
	}
	net.setTargetFlags(targetCM, f)
	return f, nil
}

func (net *network) setTargetFlags(targetCM string, f targetFlags) {
	c := &net.targetFlagsCache
	if c.m == nil || len(c.m) >= maxTargetFlagsCache {
		c.m = make(map[string]targetFlags)
	}
	c.m[targetCM] = f
}

// storeMessageTarget saves mt and updates the cache.
func (net *network) storeMessageTarget(ctx context.Context, targetCM string, mt *database.MessageTarget) error {
	if err := net.user.srv.db.StoreMessageTarget(ctx, net.ID, mt); err != nil {
		// The database may or may not hold the new state.
		net.forgetTargetFlags(targetCM)
		return err
	}
	net.setTargetFlags(targetCM, targetFlags{muted: mt.Muted, blocked: mt.Blocked})
	return nil
}

// forgetTargetFlags drops cached state, for targets that were renamed or
// deleted.
func (net *network) forgetTargetFlags(targetsCM ...string) {
	for _, t := range targetsCM {
		delete(net.targetFlagsCache.m, t)
	}
}

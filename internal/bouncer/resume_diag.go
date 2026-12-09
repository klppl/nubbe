package bouncer

import (
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// connectInfo describes how uc was set up, for network status. It is
// called on the user goroutine when the connection is in place.
func (uc *upstreamConn) connectInfo(at time.Time) *adminapi.ConnectInfo {
	info := &adminapi.ConnectInfo{At: at, Engine: uc.engineSession != ""}
	if st := uc.resumeState; st != nil {
		info.Resumed = true
		info.Replayed = st.Buffered
		info.Gap = st.Gap
		info.DetachedAt = st.DetachedAt
	} else if uc.recovered {
		// The engine lost the earlier connection: what it saved is
		// delivered by deliverRecovered, which updates Recovered
		info.Recovered = len(uc.recoveredLines)
		info.Gap = true
	}
	return info
}

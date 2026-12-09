package bouncer

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/xirc"
)

// The traffic inspector copies the redacted IRC lines of a user's
// connections to web admin and JSON API watchers. Nothing is logged or
// stored. When nobody watches, the cost per line is one atomic load.

// inspectorBuffer is how many lines a watcher may fall behind before lines
// are dropped.
const inspectorBuffer = 512

// inspectSource identifies the owner of a conn for the inspector.
type inspectSource struct {
	username  string
	networkID int64
	side      string // "upstream" or "downstream"
	connID    uint64
}

type inspectWatcher struct {
	username  string
	networkID int64
	ch        chan adminapi.TrafficLine
	dropped   atomic.Int64
}

type trafficInspector struct {
	active   atomic.Int32
	mu       sync.Mutex
	watchers map[*inspectWatcher]struct{}
}

func (ti *trafficInspector) watch(ctx context.Context, username string, networkID int64) (<-chan adminapi.TrafficLine, error) {
	w := &inspectWatcher{username: username, networkID: networkID, ch: make(chan adminapi.TrafficLine, inspectorBuffer)}
	ti.mu.Lock()
	n := 0
	for other := range ti.watchers {
		if other.username == username {
			n++
		}
	}
	if n >= adminapi.MaxInspectorsPerUser {
		ti.mu.Unlock()
		return nil, adminapi.InvalidError("too many traffic inspectors are open for this user")
	}
	if ti.watchers == nil {
		ti.watchers = make(map[*inspectWatcher]struct{})
	}
	ti.watchers[w] = struct{}{}
	ti.active.Add(1)
	ti.mu.Unlock()

	out := make(chan adminapi.TrafficLine)
	go func() {
		defer close(out)
		defer func() {
			ti.mu.Lock()
			delete(ti.watchers, w)
			ti.active.Add(-1)
			ti.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(ctx, adminapi.MaxInspectorDuration)
		defer cancel()
		for {
			select {
			case line := <-w.ch:
				select {
				case out <- line:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// publish must stay cheap: it runs on connection reader and writer
// goroutines.
func (ti *trafficInspector) publish(src *inspectSource, dir string, msg *irc.Message) {
	var line *adminapi.TrafficLine
	ti.mu.Lock()
	defer ti.mu.Unlock()
	for w := range ti.watchers {
		if w.username != src.username || (w.networkID != 0 && w.networkID != src.networkID) {
			continue
		}
		if line == nil {
			line = &adminapi.TrafficLine{
				Time:      time.Now().UTC(),
				NetworkID: src.networkID,
				Side:      src.side,
				Conn:      src.connID,
				Dir:       dir,
				Line:      xirc.RedactMessage(msg),
			}
		}
		l := *line
		l.Dropped = w.dropped.Load()
		select {
		case w.ch <- l:
			w.dropped.Add(-l.Dropped)
		default:
			w.dropped.Add(1)
		}
	}
}

// inspect reports a line read ("in") or written ("out") on c.
func (c *conn) inspect(dir string, msg *irc.Message) {
	if c.srv == nil || c.srv.inspector.active.Load() == 0 {
		return
	}
	if src := c.inspectSource.Load(); src != nil {
		c.srv.inspector.publish(src, dir, msg)
	}
}

func (s *adminService) InspectTraffic(ctx context.Context, username string, networkID int64) (<-chan adminapi.TrafficLine, error) {
	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return nil, err
	}
	if networkID != 0 {
		networks, err := s.srv.db.ListNetworks(ctx, record.ID)
		if err != nil {
			return nil, err
		}
		found := false
		for _, n := range networks {
			found = found || n.ID == networkID
		}
		if !found {
			return nil, adminapi.ErrNotFound
		}
	}
	return s.srv.inspector.watch(ctx, username, networkID)
}

func (dc *downstreamConn) inspectSource() *inspectSource {
	src := &inspectSource{username: dc.user.Username, side: "downstream", connID: dc.id}
	if dc.network != nil {
		src.networkID = dc.network.ID
	}
	return src
}

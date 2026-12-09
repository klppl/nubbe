package adminapi

import (
	"context"
	"time"
)

// TrafficLine is one IRC line seen by the traffic inspector, with
// credentials redacted.
type TrafficLine struct {
	Time      time.Time `json:"time"`
	NetworkID int64     `json:"network_id,omitempty"` // 0 for a bouncer connection
	// Side is "upstream" (the IRC server) or "downstream" (a client).
	Side string `json:"side"`
	// Conn identifies a downstream connection, like the "irc-N" session IDs.
	Conn uint64 `json:"conn,omitempty"`
	// Dir is "in" for lines Nubbe received and "out" for lines it sent.
	Dir  string `json:"dir"`
	Line string `json:"line"`
	// Dropped counts lines skipped before this one because the watcher
	// was too slow.
	Dropped int64 `json:"dropped,omitempty"`
}

// Traffic inspector limits.
const (
	// MaxInspectorsPerUser caps the inspectors open on one account.
	MaxInspectorsPerUser = 4
	// MaxInspectorDuration ends an inspector after this long.
	MaxInspectorDuration = time.Hour
)

// InspectorService streams live, redacted IRC traffic. Callers check that
// the watcher may see username's traffic.
type InspectorService interface {
	// InspectTraffic streams the lines of username's upstream and client
	// connections, of one network or all of them when networkID is 0. The
	// channel is closed when ctx is done or after MaxInspectorDuration.
	InspectTraffic(ctx context.Context, username string, networkID int64) (<-chan TrafficLine, error)
}

package adminapi

import (
	"context"
	"time"
)

// PluginInfo describes a compiled-in plugin.
type PluginInfo struct {
	Name     string
	Hooks    []string // e.g. "upstream-message", "connection"
	Commands []string // BouncerServ commands it provides
	Disabled bool     // disabled after repeated panics
}

// ServerInfo is a read-only summary of the daemon configuration (ZNC:
// global settings page). It never includes secrets.
type ServerInfo struct {
	Hostname          string
	Title             string
	Listeners         []string
	TLSConfigured     bool
	MaxUserNetworks   int
	MOTD              string
	UpstreamTLSPolicy string
	DatabaseDriver    string
	MessageStore      string
}

// TrafficStats reports traffic counters for one network since Since.
type TrafficStats struct {
	Username    string
	NetworkID   int64
	NetworkName string
	BytesIn     uint64
	BytesOut    uint64
	MessagesIn  uint64
	MessagesOut uint64
	Since       time.Time
}

// OpsService covers server-wide operations (ZNC: global settings, modules,
// traffic and broadcast pages).
type OpsService interface {
	ServerInfo(ctx context.Context) (*ServerInfo, error)
	ListPlugins(ctx context.Context) ([]PluginInfo, error)
	// Traffic returns per-network counters; username "" means all users.
	Traffic(ctx context.Context, username string) ([]TrafficStats, error)
	// Broadcast sends a server notice to every connected client.
	Broadcast(ctx context.Context, text string) error
}

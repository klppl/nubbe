package httpapi

import (
	"slices"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// ServerInfo is the JSON representation of adminapi.ServerInfo.
type ServerInfo struct {
	Hostname          string   `json:"hostname"`
	Title             string   `json:"title"`
	Listeners         []string `json:"listeners"`
	MaxUserNetworks   int      `json:"max_user_networks"`
	MOTD              string   `json:"motd"`
	TLSConfigured     bool     `json:"tls_configured"`
	UpstreamTLSPolicy string   `json:"upstream_tls_policy"`
	DatabaseDriver    string   `json:"database_driver"`
	MessageStore      string   `json:"message_store"`
}

// PluginInfo is the JSON representation of adminapi.PluginInfo.
type PluginInfo struct {
	Name     string   `json:"name"`
	Hooks    []string `json:"hooks"`
	Commands []string `json:"commands"`
	Disabled bool     `json:"disabled"`
}

// TrafficStats is the JSON representation of adminapi.TrafficStats.
type TrafficStats struct {
	Username    string    `json:"username"`
	NetworkID   int64     `json:"network_id"`
	NetworkName string    `json:"network_name"`
	BytesIn     uint64    `json:"bytes_in"`
	BytesOut    uint64    `json:"bytes_out"`
	MessagesIn  uint64    `json:"messages_in"`
	MessagesOut uint64    `json:"messages_out"`
	Since       time.Time `json:"since"`
}

// BroadcastRequest is the JSON body for POST /v1/server/broadcast.
type BroadcastRequest struct {
	Text string `json:"text"`
}

func nonNilSlice(s []string) []string {
	if len(s) == 0 {
		return []string{}
	}
	return slices.Clone(s)
}

// FromServerInfo converts an adminapi.ServerInfo to its JSON DTO.
func FromServerInfo(info *adminapi.ServerInfo) ServerInfo {
	return ServerInfo{
		Hostname:          info.Hostname,
		Title:             info.Title,
		Listeners:         nonNilSlice(info.Listeners),
		MaxUserNetworks:   info.MaxUserNetworks,
		MOTD:              info.MOTD,
		TLSConfigured:     info.TLSConfigured,
		UpstreamTLSPolicy: info.UpstreamTLSPolicy,
		DatabaseDriver:    info.DatabaseDriver,
		MessageStore:      info.MessageStore,
	}
}

func (i ServerInfo) toAPI() *adminapi.ServerInfo {
	return &adminapi.ServerInfo{
		Hostname:          i.Hostname,
		Title:             i.Title,
		Listeners:         slices.Clone(i.Listeners),
		MaxUserNetworks:   i.MaxUserNetworks,
		MOTD:              i.MOTD,
		TLSConfigured:     i.TLSConfigured,
		UpstreamTLSPolicy: i.UpstreamTLSPolicy,
		DatabaseDriver:    i.DatabaseDriver,
		MessageStore:      i.MessageStore,
	}
}

// FromPluginInfo converts an adminapi.PluginInfo to its JSON DTO.
func FromPluginInfo(p adminapi.PluginInfo) PluginInfo {
	return PluginInfo{
		Name:     p.Name,
		Hooks:    nonNilSlice(p.Hooks),
		Commands: nonNilSlice(p.Commands),
		Disabled: p.Disabled,
	}
}

func (p PluginInfo) toAPI() adminapi.PluginInfo {
	return adminapi.PluginInfo{
		Name:     p.Name,
		Hooks:    slices.Clone(p.Hooks),
		Commands: slices.Clone(p.Commands),
		Disabled: p.Disabled,
	}
}

// FromTrafficStats converts an adminapi.TrafficStats to its JSON DTO.
func FromTrafficStats(t adminapi.TrafficStats) TrafficStats {
	return TrafficStats{
		Username:    t.Username,
		NetworkID:   t.NetworkID,
		NetworkName: t.NetworkName,
		BytesIn:     t.BytesIn,
		BytesOut:    t.BytesOut,
		MessagesIn:  t.MessagesIn,
		MessagesOut: t.MessagesOut,
		Since:       t.Since,
	}
}

func (t TrafficStats) toAPI() adminapi.TrafficStats {
	return adminapi.TrafficStats{
		Username:    t.Username,
		NetworkID:   t.NetworkID,
		NetworkName: t.NetworkName,
		BytesIn:     t.BytesIn,
		BytesOut:    t.BytesOut,
		MessagesIn:  t.MessagesIn,
		MessagesOut: t.MessagesOut,
		Since:       t.Since,
	}
}

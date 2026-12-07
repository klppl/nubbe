package memory

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/plugin"
)

func (s *Service) ServerInfo(ctx context.Context) (*adminapi.ServerInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	info := s.baseServerInfo()
	for key, value := range s.settingsOverrides {
		switch key {
		case "title":
			info.Title = value
		case "motd":
			info.MOTD = value
		case "max-user-networks":
			info.MaxUserNetworks, _ = strconv.Atoi(value)
		}
	}
	return info, nil
}

func (s *Service) baseServerInfo() *adminapi.ServerInfo {
	if s.serverInfo != nil {
		cp := *s.serverInfo
		cp.Listeners = append([]string{}, s.serverInfo.Listeners...)
		cp.Engine = cloneEngineInfo(s.serverInfo.Engine)
		return &cp
	}
	return &adminapi.ServerInfo{
		Hostname: s.hostname, Listeners: []string{}, MaxUserNetworks: -1,
		UpstreamTLSPolicy: "allow", DatabaseDriver: "memory", MessageStore: "memory",
	}

}

func cloneEngineInfo(e *adminapi.EngineInfo) *adminapi.EngineInfo {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Sessions = slices.Clone(e.Sessions)
	return &cp
}

func (s *Service) ListPlugins(ctx context.Context) ([]adminapi.PluginInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]adminapi.PluginInfo, len(s.plugins))
	for i, p := range s.plugins {
		out[i] = adminapi.PluginInfo{
			Name:     p.Name,
			Hooks:    slices.Clone(p.Hooks),
			Commands: slices.Clone(p.Commands),
			Disabled: p.Disabled,
		}
	}
	for _, p := range s.adminPlugins {
		if slices.ContainsFunc(s.plugins, func(info adminapi.PluginInfo) bool { return info.Name == p.Name }) {
			continue
		}
		meta, err := plugin.DefaultRegistry.ServerMetadata(p.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, adminapi.PluginInfo{Name: p.Name, Hooks: meta.Hooks, Commands: meta.Commands})
	}
	return out, nil
}

func (s *Service) Traffic(ctx context.Context, username string) ([]adminapi.TrafficStats, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	collectUser := func(entry *userEntry, dst *[]adminapi.TrafficStats) {
		for _, ns := range entry.networks {
			name := ns.Name
			if name == "" {
				name = ns.Addr
			}
			ts := adminapi.TrafficStats{
				Username:    entry.user.Username,
				NetworkID:   ns.ID,
				NetworkName: name,
			}
			if stored, ok := s.traffic[ns.ID]; ok {
				ts.BytesIn = stored.BytesIn
				ts.BytesOut = stored.BytesOut
				ts.MessagesIn = stored.MessagesIn
				ts.MessagesOut = stored.MessagesOut
				ts.Since = stored.Since
			} else if ns.State == adminapi.Connected {
				ts.Since = ns.ConnectedSince
			}
			*dst = append(*dst, ts)
		}
	}

	out := make([]adminapi.TrafficStats, 0)
	if username != "" {
		entry, ok := s.users[username]
		if !ok {
			return nil, adminapi.ErrNotFound
		}
		collectUser(entry, &out)
	} else {
		for _, entry := range s.users {
			collectUser(entry, &out)
		}
	}

	slices.SortFunc(out, func(a, b adminapi.TrafficStats) int {
		if c := strings.Compare(a.Username, b.Username); c != 0 {
			return c
		}
		switch {
		case a.NetworkID < b.NetworkID:
			return -1
		case a.NetworkID > b.NetworkID:
			return 1
		default:
			return 0
		}
	})
	return out, nil
}

func (s *Service) Broadcast(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.ContainsRune(text, '\x00') {
		return adminapi.InvalidError("broadcast message must not contain NUL bytes")
	}
	if strings.TrimSpace(text) == "" {
		return adminapi.InvalidError("broadcast message is required")
	}

	s.mu.Lock()
	s.broadcasts = append(s.broadcasts, text)
	s.mu.Unlock()
	return nil
}

// SetServerInfo configures the ServerInfo returned by this in-memory service
// for tests and previews.
func (s *Service) SetServerInfo(info adminapi.ServerInfo) {
	cp := info
	cp.Listeners = slices.Clone(info.Listeners)
	cp.Engine = cloneEngineInfo(info.Engine)
	s.mu.Lock()
	s.serverInfo = &cp
	s.mu.Unlock()
}

// SetPlugins configures the plugin list returned by this in-memory service
// for tests and previews.
func (s *Service) SetPlugins(plugins []adminapi.PluginInfo) {
	cp := make([]adminapi.PluginInfo, len(plugins))
	for i, p := range plugins {
		cp[i] = adminapi.PluginInfo{
			Name:     p.Name,
			Hooks:    slices.Clone(p.Hooks),
			Commands: slices.Clone(p.Commands),
			Disabled: p.Disabled,
		}
	}
	s.mu.Lock()
	s.plugins = cp
	s.mu.Unlock()
}

// SetNetworkTraffic sets simulated traffic counters for a user's network.
func (s *Service) SetNetworkTraffic(username string, id int64, bytesIn, bytesOut, messagesIn, messagesOut uint64, since time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return adminapi.ErrNotFound
	}
	if _, ok := entry.networks[id]; !ok {
		return adminapi.ErrNotFound
	}
	if s.traffic == nil {
		s.traffic = make(map[int64]adminapi.TrafficStats)
	}
	s.traffic[id] = adminapi.TrafficStats{
		BytesIn:     bytesIn,
		BytesOut:    bytesOut,
		MessagesIn:  messagesIn,
		MessagesOut: messagesOut,
		Since:       since,
	}
	return nil
}

// Broadcasts returns a snapshot of broadcast messages recorded by this service.
func (s *Service) Broadcasts() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.broadcasts)
}

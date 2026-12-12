package bouncer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/engineproto"
)

func (s *adminService) ServerInfo(ctx context.Context) (*adminapi.ServerInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg := s.srv.Config()

	s.srv.lock.Lock()
	tlsConfigured := s.srv.tlsConfigured
	rawListeners := slices.Clone(s.srv.listenAddrs)
	if len(rawListeners) == 0 && len(s.srv.listeners) > 0 {
		rawListeners = make([]string, 0, len(s.srv.listeners))
		for ln := range s.srv.listeners {
			rawListeners = append(rawListeners, ln.Addr().String())
		}
		slices.Sort(rawListeners)
	}
	s.srv.lock.Unlock()

	listeners := make([]string, 0, len(rawListeners))
	for _, raw := range rawListeners {
		listeners = append(listeners, sanitizeListenerURI(raw))
	}

	policy := string(cfg.UpstreamInsecure)
	if policy == "" {
		policy = string(config.UpstreamInsecureAllow)
	}

	var engine *adminapi.EngineInfo
	if cfg.UpstreamEngine != "" {
		engine = s.engineInfo(ctx, cfg.UpstreamEngine)
	}

	return &adminapi.ServerInfo{
		Version:           nubbeVersion(),
		Hostname:          cfg.Hostname,
		TLSConfigured:     tlsConfigured,
		Title:             cfg.Title,
		Listeners:         listeners,
		MaxUserNetworks:   cfg.MaxUserNetworks,
		MOTD:              cfg.MOTD,
		UpstreamTLSPolicy: policy,
		DatabaseDriver:    databaseDriverName(s.srv.db),
		MessageStore:      string(cfg.MsgStore.Driver),
		Engine:            engine,
	}, nil
}

func (s *adminService) engineInfo(ctx context.Context, socketPath string) *adminapi.EngineInfo {
	info := &adminapi.EngineInfo{
		Socket: socketPath,
	}
	client := engineproto.Client{
		Path:    socketPath,
		Timeout: 3 * time.Second,
	}
	reply, err := client.ListWithVersion(ctx)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.Reachable = true
	info.Version = engineproto.DisplayVersion(reply.EngineVersion)
	info.VersionNote = engineproto.OlderEngineNote(reply.EngineVersion, nubbeVersion())
	s.srv.logEngineVersion(socketPath, reply.EngineVersion)
	rawSessions := reply.Sessions

	// Resolve session IDs ("u<userID>/n<networkID>") to usernames and network
	// names where possible. Lookup failures never fail the ServerInfo call.
	type userLookup struct {
		username string
		networks map[int64]string
	}
	users := make(map[int64]*userLookup)
	if len(rawSessions) > 0 && s.srv.db != nil {
		for _, rs := range rawSessions {
			uid, _, ok := parseEngineSessionID(rs.Session)
			if !ok {
				continue
			}
			if _, seen := users[uid]; seen {
				continue
			}
			entry := &userLookup{networks: make(map[int64]string)}
			users[uid] = entry
			if name, err := s.srv.db.GetUsernameByID(ctx, uid); err == nil {
				entry.username = name
			}
			if nets, err := s.srv.db.ListNetworks(ctx, uid); err == nil {
				for i := range nets {
					entry.networks[nets[i].ID] = nets[i].GetName()
				}
			}
		}
	}

	sessions := make([]adminapi.EngineSession, 0, len(rawSessions))
	for _, rs := range rawSessions {
		es := adminapi.EngineSession{
			Session:        rs.Session,
			Addr:           rs.Addr,
			Nick:           rs.Nick,
			Attached:       rs.Attached,
			ConnectedSince: rs.ConnectedAt,
			Channels:       rs.Channels,
			Buffered:       rs.Buffered,
			Gap:            rs.Gap,
		}
		if rs.DetachedAt != nil {
			es.DetachedSince = *rs.DetachedAt
		}
		if uid, nid, ok := parseEngineSessionID(rs.Session); ok {
			if entry := users[uid]; entry != nil {
				es.Username = entry.username
				if name, found := entry.networks[nid]; found {
					es.NetworkID = nid
					es.NetworkName = name
				}
			}
		}
		sessions = append(sessions, es)
	}

	slices.SortFunc(sessions, func(a, b adminapi.EngineSession) int {
		if a.Username != b.Username {
			if a.Username == "" {
				return 1
			}
			if b.Username == "" {
				return -1
			}
			return strings.Compare(a.Username, b.Username)
		}
		if a.NetworkID != b.NetworkID {
			if a.NetworkID < b.NetworkID {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Session, b.Session)
	})
	info.Sessions = sessions
	return info
}

// logEngineVersion records the first successful engine contact for this daemon.
func (s *Server) logEngineVersion(socket, engineVersion string) {
	s.engineVersionOnce.Do(func() {
		version := nubbeVersion()
		message := engineproto.OlderEngineNote(engineVersion, version)
		if message == "" {
			message = "connected to nubbe-engine"
		}
		s.Logger.Info(message, "socket", socket, "engine_version", engineproto.DisplayVersion(engineVersion), "nubbed_version", version)
	})
}

func parseEngineSessionID(id string) (userID, networkID int64, ok bool) {
	rest, found := strings.CutPrefix(id, "u")
	if !found {
		return 0, 0, false
	}
	uStr, nStr, found := strings.Cut(rest, "/n")
	if !found {
		return 0, 0, false
	}
	uid, err := strconv.ParseInt(uStr, 10, 64)
	if err != nil || uid < 0 {
		return 0, 0, false
	}
	nid, err := strconv.ParseInt(nStr, 10, 64)
	if err != nil || nid < 0 {
		return 0, 0, false
	}
	if engineproto.SessionID(uid, nid) != id {
		return 0, 0, false
	}
	return uid, nid, true
}

func sanitizeListenerURI(raw string) string {
	if !strings.Contains(raw, "://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	cp := *u
	cp.User = nil
	return cp.String()
}

func databaseDriverName(db database.Database) string {
	if db == nil {
		return ""
	}
	if _, ok := db.(*database.PostgresDB); ok {
		return string(database.DriverPostgres)
	}
	// Avoid referencing *database.SqliteDB directly so -tags nosqlite builds cleanly.
	if strings.Contains(fmt.Sprintf("%T", db), "SqliteDB") {
		return string(database.DriverSQLite3)
	}
	return ""
}

func (s *adminService) ListPlugins(ctx context.Context) ([]adminapi.PluginInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	infos := s.srv.pluginManager().PluginInfos()
	out := make([]adminapi.PluginInfo, len(infos))
	for i, info := range infos {
		out[i] = adminapi.PluginInfo{
			Name:     info.Name,
			Hooks:    info.Hooks,
			Commands: info.Commands,
			Disabled: info.Disabled,
		}
	}
	return out, nil
}

// Traffic returns per-network upstream IRC byte and message counters since each
// network's current upstream connection was established. Disconnected or
// disabled networks (and networks belonging to unloaded users) report zero
// counters and a zero Since timestamp. An empty username returns all users.
func (s *adminService) Traffic(ctx context.Context, username string) ([]adminapi.TrafficStats, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var out []adminapi.TrafficStats
	if username != "" {
		record, err := s.getUserRecord(ctx, username)
		if err != nil {
			return nil, err
		}
		stats, err := s.userTraffic(ctx, record)
		if err != nil {
			return nil, err
		}
		out = stats
	} else {
		records, err := s.srv.db.ListUsers(ctx)
		if err != nil {
			return nil, err
		}
		out = make([]adminapi.TrafficStats, 0)
		for i := range records {
			stats, err := s.userTraffic(ctx, &records[i])
			if err != nil {
				return nil, err
			}
			out = append(out, stats...)
		}
	}

	sortTrafficStats(out)
	return out, nil
}

func (s *adminService) userTraffic(ctx context.Context, record *database.User) ([]adminapi.TrafficStats, error) {
	if u := s.lookupUser(record.Username); u != nil {
		stats, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) ([]adminapi.TrafficStats, error) {
			out := make([]adminapi.TrafficStats, 0, len(u.networks))
			for _, network := range u.networks {
				ts := adminapi.TrafficStats{
					Username:    u.Username,
					NetworkID:   network.ID,
					NetworkName: network.GetName(),
				}
				if network.conn != nil && network.conn.traffic != nil {
					tc := network.conn.traffic
					ts.BytesIn = tc.bytesIn.Load()
					ts.BytesOut = tc.bytesOut.Load()
					ts.MessagesIn = tc.messagesIn.Load()
					ts.MessagesOut = tc.messagesOut.Load()
					ts.Since = tc.since
				}
				out = append(out, ts)
			}
			return out, nil
		})
		if !errors.Is(err, errUserNotRunning) && !errors.Is(err, errUserBusy) {
			return stats, err
		}
	}

	networks, err := s.srv.db.ListNetworks(ctx, record.ID)
	if err != nil {
		return nil, err
	}
	out := make([]adminapi.TrafficStats, 0, len(networks))
	for i := range networks {
		out = append(out, adminapi.TrafficStats{
			Username:    record.Username,
			NetworkID:   networks[i].ID,
			NetworkName: networks[i].GetName(),
		})
	}
	return out, nil
}

func sortTrafficStats(l []adminapi.TrafficStats) {
	slices.SortFunc(l, func(a, b adminapi.TrafficStats) int {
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
}

func parseBroadcastLines(text string) ([]string, error) {
	if strings.ContainsRune(text, '\x00') {
		return nil, adminapi.InvalidError("broadcast message must not contain NUL bytes")
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var lines []string
	for _, raw := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(raw)
		if line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return nil, adminapi.InvalidError("broadcast message is required")
	}
	return lines, nil
}

func (s *adminService) Broadcast(ctx context.Context, text string) error {
	_, _, err := s.broadcast(ctx, text)
	return err
}

func (s *adminService) broadcast(ctx context.Context, text string) (sent, total int, err error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	lines, err := parseBroadcastLines(text)
	if err != nil {
		return 0, 0, err
	}

	var logger *slog.Logger
	if s.self != nil {
		logger = s.self.logger
	} else {
		logger = s.logger()
	}
	logger.Info("broadcasting bouncer-wide NOTICE", "text", text)

	hostname := s.srv.Config().Hostname
	msgs := make([]*irc.Message, len(lines))
	for i, line := range lines {
		msgs[i] = &irc.Message{
			Prefix:  servicePrefix,
			Command: "NOTICE",
			Params:  []string{"$" + hostname, line},
		}
	}

	var users []*user
	s.srv.forEachUser(func(u *user) {
		users = append(users, u)
	})

	sendCtx, cancel := context.WithTimeout(ctx, adminCallTimeout)
	defer cancel()

	total = len(users)
	for _, u := range users {
		if u == s.self {
			for _, msg := range msgs {
				for _, dc := range u.downstreamConns {
					dc.SendMessage(sendCtx, msg)
				}
			}
			sent++
			continue
		}
		delivered := true
		for _, msg := range msgs {
			select {
			case <-sendCtx.Done():
				err = sendCtx.Err()
				delivered = false
			case <-u.done:
				delivered = false
			case u.events <- eventBroadcast{msg}:
			}
			if !delivered {
				break
			}
		}
		if delivered {
			sent++
		}
		if err != nil {
			break
		}
	}

	logger.Info("broadcast bouncer-wide NOTICE", "sent", sent, "total", total)
	return sent, total, err
}

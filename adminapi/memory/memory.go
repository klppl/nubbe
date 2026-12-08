// Package memory provides an in-memory implementation of adminapi.Service
// backed by bcrypt password hashing, suitable for unit tests and local
// development previews.
package memory

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/upstreamproxy"
	"github.com/klppl/nubbe/plugin"
)

var _ adminapi.Service = (*Service)(nil)

// Options configures an in-memory adminapi.Service.
type Options struct {
	Hostname   string
	Version    string
	StartedAt  time.Time
	BcryptCost int // 0 uses bcrypt.DefaultCost
	MaxLogs    int // 0 defaults to 1000
	// UserPlugins declares fake plugins for the per-user plugin pages (see
	// userplugins.go). Nil means no plugins are loaded.
	UserPlugins []PluginDecl
}

type userEntry struct {
	user            adminapi.User
	passwordHash    []byte
	downstreamCount int
	networks        map[int64]*adminapi.NetworkStatus
	auth            map[int64]networkAuth
	devices         []adminapi.DeviceCertificate
	channels        map[int64][]*adminapi.ChannelStatus // by network ID, see channels.go
}

// Service is a concurrency-safe in-memory adminapi.Service.
type Service struct {
	adminapi.BrowserSessionRegistry
	mu         sync.RWMutex
	hostname   string
	version    string
	startedAt  time.Time
	bcryptCost int
	maxLogs    int
	dummyHash  []byte

	nextNetID         int64
	sessionGeneration uint64
	users             map[string]*userEntry
	logs              []adminapi.LogRecord

	// Ops area state.
	serverInfo        *adminapi.ServerInfo
	plugins           []adminapi.PluginInfo
	adminPlugins      []plugin.PluginConfig
	settingsOverrides map[string]string
	traffic           map[int64]adminapi.TrafficStats
	broadcasts        []string

	// User plugins area state, see userplugins.go.
	userPlugins      []PluginDecl
	userPluginValues map[userPluginKey]string

	// Plugin panels and actions, see pluginui.go.
	pluginUIs  map[pluginUIKey]*PluginUIDecl
	actionRuns []PluginActionRun
}

// New creates a new in-memory adminapi.Service.
func New(opts Options) *Service {
	hostname := opts.Hostname
	if hostname == "" {
		hostname = "localhost"
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	startedAt := opts.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	cost := opts.BcryptCost
	if cost == 0 {
		cost = bcrypt.DefaultCost
	}
	maxLogs := opts.MaxLogs
	if maxLogs <= 0 {
		maxLogs = 1000
	}

	dummy, err := bcrypt.GenerateFromPassword([]byte("nubbe-dummy-password"), cost)
	if err != nil {
		// Fall back to DefaultCost if caller passed an out-of-range cost.
		cost = bcrypt.DefaultCost
		dummy, _ = bcrypt.GenerateFromPassword([]byte("nubbe-dummy-password"), cost)
	}

	return &Service{
		hostname:   hostname,
		version:    version,
		startedAt:  startedAt,
		bcryptCost: cost,
		maxLogs:    maxLogs,
		dummyHash:  dummy,
		nextNetID:  1,
		users:      make(map[string]*userEntry),

		userPlugins:      clonePluginDecls(opts.UserPlugins),
		userPluginValues: make(map[userPluginKey]string),
	}
}

func (s *Service) Authenticate(ctx context.Context, username, password string) (*adminapi.User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	entry, ok := s.users[username]
	hash := s.dummyHash
	var userCopy adminapi.User
	if ok {
		hash = entry.passwordHash
		userCopy = entry.user
	}
	s.mu.RUnlock()

	// Always run bcrypt comparison to avoid timing-based username enumeration.
	err := bcrypt.CompareHashAndPassword(hash, []byte(password))
	if !ok || err != nil || !userCopy.Enabled {
		return nil, adminapi.ErrUnauthorized
	}
	return &userCopy, nil
}

func (s *Service) ServerStatus(ctx context.Context) (*adminapi.ServerStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var downstreams, upstreams int
	for _, u := range s.users {
		downstreams += u.downstreamCount
		for _, n := range u.networks {
			if n.State == adminapi.Connected {
				upstreams++
			}
		}
	}

	return &adminapi.ServerStatus{
		Hostname:    s.hostname,
		Version:     s.version,
		StartedAt:   s.startedAt,
		Users:       len(s.users),
		Downstreams: downstreams,
		Upstreams:   upstreams,
	}, nil
}

func (s *Service) ListUsers(ctx context.Context) ([]adminapi.UserStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]adminapi.UserStatus, 0, len(s.users))
	for _, entry := range s.users {
		out = append(out, snapshotUserStatus(entry))
	}
	slices.SortFunc(out, func(a, b adminapi.UserStatus) int {
		return strings.Compare(a.Username, b.Username)
	})
	return out, nil
}

func (s *Service) GetUser(ctx context.Context, username string) (*adminapi.UserStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, ok := s.users[username]
	if !ok {
		return nil, adminapi.ErrNotFound
	}
	st := snapshotUserStatus(entry)
	return &st, nil
}

func (s *Service) CreateUser(ctx context.Context, username string, p adminapi.UserParams) (*adminapi.User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateUsername(username); err != nil {
		return nil, err
	}
	if err := checkPasswordParams(p); err != nil {
		return nil, err
	}
	if !p.DisablePassword && (p.Password == nil || *p.Password == "") {
		return nil, adminapi.InvalidError("password is required")
	}
	maxNet := -1
	if p.MaxNetworks != nil {
		if *p.MaxNetworks < -1 {
			return nil, adminapi.InvalidError("max networks must be -1 or greater")
		}
		maxNet = *p.MaxNetworks
	}

	var hash []byte
	if !p.DisablePassword {
		var err error
		if hash, err = hashPassword(*p.Password, s.bcryptCost); err != nil {
			return nil, err
		}
	}

	enabled := true
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	admin := false
	if p.Admin != nil {
		admin = *p.Admin
	}
	var nick, realname string
	if p.Nick != nil {
		nick = strings.TrimSpace(*p.Nick)
	}
	if p.Realname != nil {
		realname = strings.TrimSpace(*p.Realname)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.users[username]; exists {
		return nil, adminapi.InvalidError("username already exists")
	}

	s.sessionGeneration++
	u := adminapi.User{
		Session:     adminapi.SessionIdentity{AccountID: int64(s.sessionGeneration), Generation: s.sessionGeneration},
		Username:    username,
		Admin:       admin,
		Enabled:     enabled,
		Nick:        nick,
		Realname:    realname,
		MaxNetworks: maxNet,
		CreatedAt:   time.Now().UTC(),
	}
	s.users[username] = &userEntry{
		user:         u,
		passwordHash: hash,
		networks:     make(map[int64]*adminapi.NetworkStatus),
	}
	return &u, nil
}

func (s *Service) UpdateUser(ctx context.Context, username string, p adminapi.UserParams) error {
	if err := adminapi.CheckRevokeOnPasswordChange(p); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.MaxNetworks != nil && *p.MaxNetworks < -1 {
		return adminapi.InvalidError("max networks must be -1 or greater")
	}

	if err := checkPasswordParams(p); err != nil {
		return err
	}
	var newHash []byte
	if p.Password != nil && !p.DisablePassword {
		if *p.Password == "" {
			return adminapi.InvalidError("password cannot be empty")
		}
		var err error
		newHash, err = hashPassword(*p.Password, s.bcryptCost)
		if err != nil {
			return err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return adminapi.ErrNotFound
	}
	if newHash != nil || p.DisablePassword || (p.Enabled != nil && !*p.Enabled) {
		s.sessionGeneration++
		entry.user.Session.Generation = s.sessionGeneration
	}
	if newHash != nil || p.DisablePassword {
		entry.passwordHash = newHash
	}
	if p.Admin != nil {
		entry.user.Admin = *p.Admin
	}
	if p.Enabled != nil {
		entry.user.Enabled = *p.Enabled
	}
	if p.Nick != nil {
		entry.user.Nick = strings.TrimSpace(*p.Nick)
	}
	if p.Realname != nil {
		entry.user.Realname = strings.TrimSpace(*p.Realname)
	}
	if p.MaxNetworks != nil {
		entry.user.MaxNetworks = *p.MaxNetworks
	}
	return nil
}

func (s *Service) DeleteUser(ctx context.Context, username string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.users[username]; !ok {
		return adminapi.ErrNotFound
	}
	delete(s.users, username)
	return nil
}

func (s *Service) ListNetworks(ctx context.Context, username string) ([]adminapi.NetworkStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, ok := s.users[username]
	if !ok {
		return nil, adminapi.ErrNotFound
	}
	return snapshotNetworks(entry.networks), nil
}

func (s *Service) GetNetwork(ctx context.Context, username string, id int64) (*adminapi.NetworkStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, ok := s.users[username]
	if !ok {
		return nil, adminapi.ErrNotFound
	}
	ns, ok := entry.networks[id]
	if !ok {
		return nil, adminapi.ErrNotFound
	}
	cp := *ns
	return &cp, nil
}

func (s *Service) CreateNetwork(ctx context.Context, username string, p adminapi.NetworkParams) (*adminapi.Network, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Addr == nil || strings.TrimSpace(*p.Addr) == "" {
		return nil, adminapi.InvalidError("network address is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return nil, adminapi.ErrNotFound
	}
	if !p.IgnoreLimit && entry.user.MaxNetworks >= 0 && len(entry.networks) >= entry.user.MaxNetworks {
		return nil, adminapi.InvalidError("maximum number of networks reached")
	}

	id := s.nextNetID
	s.nextNetID++

	enabled := true
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	net := adminapi.Network{
		ID:      id,
		Addr:    strings.TrimSpace(*p.Addr),
		Enabled: enabled,
	}
	applyNetworkParams(&net, p)

	state := adminapi.Disconnected
	if !net.Enabled {
		state = adminapi.Disabled
	}

	entry.networks[id] = &adminapi.NetworkStatus{
		Network: net,
		State:   state,
	}

	return &net, nil
}

func (s *Service) UpdateNetwork(ctx context.Context, username string, id int64, p adminapi.NetworkParams) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.Addr != nil && strings.TrimSpace(*p.Addr) == "" {
		return adminapi.InvalidError("network address is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return adminapi.ErrNotFound
	}
	ns, ok := entry.networks[id]
	if !ok {
		return adminapi.ErrNotFound
	}

	applyNetworkParams(&ns.Network, p)
	if !ns.Enabled {
		ns.State = adminapi.Disabled
		ns.ConnectedSince = time.Time{}
		ns.Channels = 0
	} else if ns.State == adminapi.Disabled {
		ns.State = adminapi.Disconnected
	}
	return nil
}

func (s *Service) DeleteNetwork(ctx context.Context, username string, id int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return adminapi.ErrNotFound
	}
	if _, ok := entry.networks[id]; !ok {
		return adminapi.ErrNotFound
	}
	delete(entry.networks, id)
	delete(entry.auth, id)
	return nil
}

func (s *Service) RecentLogs(ctx context.Context, limit int, minLevel slog.Level) ([]adminapi.LogRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []adminapi.LogRecord
	for i := len(s.logs) - 1; i >= 0; i-- {
		rec := s.logs[i]
		if rec.Level < minLevel {
			continue
		}
		out = append(out, cloneLogRecord(rec))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// SetNetworkState updates simulated live connection state for tests and previews.
func (s *Service) SetNetworkState(username string, id int64, state adminapi.ConnState, lastErr string, channels int, since time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return adminapi.ErrNotFound
	}
	ns, ok := entry.networks[id]
	if !ok {
		return adminapi.ErrNotFound
	}
	ns.State = state
	ns.LastError = lastErr
	ns.Channels = channels
	ns.ConnectedSince = since
	return nil
}

// SetDownstreamCount updates the simulated active downstream client count for a user.
func (s *Service) SetDownstreamCount(username string, count int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return adminapi.ErrNotFound
	}
	entry.downstreamCount = count
	return nil
}

// AppendLog adds a log record to the in-memory ring buffer.
func (s *Service) AppendLog(rec adminapi.LogRecord) {
	if rec.Time.IsZero() {
		rec.Time = time.Now().UTC()
	}
	cp := cloneLogRecord(rec)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.logs = append(s.logs, cp)
	if len(s.logs) > s.maxLogs {
		s.logs = slices.Clone(s.logs[len(s.logs)-s.maxLogs:])
	}
}

func validateUsername(username string) error {
	if username == "" {
		return adminapi.InvalidError("username is required")
	}
	if len(username) > 64 {
		return adminapi.InvalidError("username must be at most 64 characters")
	}
	for _, r := range username {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '/' || r == '\\' {
			return adminapi.InvalidError("username contains invalid characters")
		}
	}
	return nil
}

func checkPasswordParams(p adminapi.UserParams) error {
	if p.DisablePassword && p.Password != nil && *p.Password != "" {
		return adminapi.InvalidError("password and disable-password are mutually exclusive")
	}
	return nil
}

func hashPassword(password string, cost int) ([]byte, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		if errors.Is(err, bcrypt.ErrPasswordTooLong) {
			return nil, adminapi.InvalidError("password must be at most 72 bytes")
		}
		return nil, err
	}
	return hash, nil
}

func applyNetworkParams(n *adminapi.Network, p adminapi.NetworkParams) {
	if p.Name != nil {
		n.Name = strings.TrimSpace(*p.Name)
	}
	if p.Addr != nil {
		n.Addr = strings.TrimSpace(*p.Addr)
	}
	if p.Nick != nil {
		n.Nick = strings.TrimSpace(*p.Nick)
	}
	if p.Username != nil {
		n.Username = strings.TrimSpace(*p.Username)
	}
	if p.Realname != nil {
		n.Realname = strings.TrimSpace(*p.Realname)
	}
	if p.Pass != nil {
		n.HasPass = *p.Pass != ""
	}
	if p.ConnectCommands != nil {
		n.HasConnectCommands = slices.ContainsFunc(*p.ConnectCommands, func(cmd string) bool {
			return strings.TrimSpace(cmd) != ""
		})
	}
	if p.CertFP != nil {
		n.CertFP = strings.TrimSpace(*p.CertFP)
	}
	if p.TLSInsecureSkipVerify != nil {
		n.TLSInsecureSkipVerify = *p.TLSInsecureSkipVerify
	}
	if p.Proxy != nil && *p.Proxy != n.Proxy {
		n.Proxy = upstreamproxy.Redact(strings.TrimSpace(*p.Proxy))
	}
	if p.AutoAway != nil {
		n.AutoAway = *p.AutoAway
	}
	if p.Enabled != nil {
		n.Enabled = *p.Enabled
	}
}

func snapshotUserStatus(entry *userEntry) adminapi.UserStatus {
	return adminapi.UserStatus{
		User:            entry.user,
		DownstreamCount: entry.downstreamCount,
		Networks:        snapshotNetworks(entry.networks),
	}
}

func snapshotNetworks(m map[int64]*adminapi.NetworkStatus) []adminapi.NetworkStatus {
	out := make([]adminapi.NetworkStatus, 0, len(m))
	for _, ns := range m {
		out = append(out, *ns)
	}
	slices.SortFunc(out, func(a, b adminapi.NetworkStatus) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out
}

func cloneLogRecord(rec adminapi.LogRecord) adminapi.LogRecord {
	if rec.Attrs != nil {
		rec.Attrs = maps.Clone(rec.Attrs)
	}
	return rec
}

func (s *Service) ListSessions(ctx context.Context, username string) ([]adminapi.AccountSession, error) {
	user, err := s.GetUser(ctx, username)
	if err != nil {
		return nil, err
	}
	return s.Sessions(user.Session, username, "", false), nil
}
func (s *Service) RevokeSessions(ctx context.Context, username, id string) (int, error) {
	return s.RevokeBrowserSessions(ctx, s, username, id)
}

func (*Service) Uploads(context.Context, string) (adminapi.UploadUsage, error) {
	return adminapi.UploadUsage{}, adminapi.ErrUploadsUnavailable
}
func (*Service) DeleteUpload(context.Context, string, string) error {
	return adminapi.ErrUploadsUnavailable
}

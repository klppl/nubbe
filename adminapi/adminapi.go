// Package adminapi defines the transport-neutral administration API contract
// for Nubbe. Core implements Service, while the web UI, nubbectl, and
// BouncerServ consume it.
package adminapi

import (
	"context"
	"log/slog"
	"time"
)

// ConnState describes the live connection state of an upstream IRC network.
type ConnState string

const (
	Connected    ConnState = "connected"
	Connecting   ConnState = "connecting"
	Disconnected ConnState = "disconnected"
	Disabled     ConnState = "disabled"
)

// String returns the string representation of ConnState.
func (s ConnState) String() string {
	return string(s)
}

// SessionIdentity binds in-process browser sessions to an account and its credentials.
type SessionIdentity struct {
	AccountID      int64
	Generation     uint64
	PasswordDigest [32]byte
}

// User describes a Nubbe user account.
type User struct {
	Session     SessionIdentity `json:"-"`
	Username    string
	Admin       bool
	Enabled     bool
	Nick        string
	Realname    string
	MaxNetworks int // -1 means server default
	AwayMessage string
	AwayDelay   int // seconds; 0 means immediate
	AwayNick    string
	Buffextras  bool
	CreatedAt   time.Time
}

// UserStatus combines a User with live connection counts and network states.
type UserStatus struct {
	User
	DownstreamCount int
	Networks        []NetworkStatus
}

// Network describes a configured upstream IRC network belonging to a user.
type Network struct {
	ID                      int64
	Name                    string
	Addr                    string
	Nick                    string
	Username                string
	Realname                string
	HasPass                 bool
	HasConnectCommands      bool
	ConnectCommandsRedacted []string
	CertFP                  string
	TLSInsecureSkipVerify   bool
	// Proxy is the SOCKS5 proxy URL, with the password redacted. Sending it
	// back unchanged in NetworkParams keeps the stored password.
	Proxy       string
	AutoAway    bool
	AwayMessage string
	AwayDelay   int // seconds; -1 inherits from user, 0 means immediate
	AwayNick    string
	Buffextras  *bool // nil inherits from user
	Enabled     bool
}

// NetworkStatus combines a Network with live upstream connection metadata.
type NetworkStatus struct {
	Network
	State          ConnState
	LastError      string
	Channels       int
	ConnectedSince time.Time
	// LastConnect describes how the last connection was set up, nil if
	// the network has not connected since nubbed started.
	LastConnect *ConnectInfo
}

// ServerStatus summarizes daemon identity, uptime, and live connection totals.
type ServerStatus struct {
	Hostname    string
	Version     string
	StartedAt   time.Time
	Users       int
	Downstreams int
	Upstreams   int
}

// LogRecord represents a structured daemon log entry.
type LogRecord struct {
	Time    time.Time
	Level   slog.Level
	Message string
	Attrs   map[string]string
}

// UserParams holds optional fields for creating or partially updating a user.
// Nil pointer fields are left unchanged on update or defaulted on create.
type UserParams struct {
	Password *string
	// DisablePassword clears the password, so that the user can only log
	// in with other mechanisms (e.g. client certificates). It is mutually
	// exclusive with a non-empty Password.
	DisablePassword   bool
	RevokeAllSessions bool
	Admin             *bool
	Enabled           *bool
	Nick              *string
	Realname          *string
	MaxNetworks       *int
	AwayMessage       *string
	AwayDelay         *int
	AwayNick          *string
	Buffextras        *bool
}

// NetworkParams holds optional fields for creating or partially updating a
// network. Nil pointer fields are left unchanged on update or defaulted on
// create.
type NetworkParams struct {
	Name                  *string
	Addr                  *string
	Nick                  *string
	Username              *string
	Realname              *string
	Pass                  *string
	ConnectCommands       *[]string
	CertFP                *string
	TLSInsecureSkipVerify *bool
	// Proxy is a SOCKS5 proxy URL ("socks5://[user:pass@]host:port"); an
	// empty string connects directly.
	Proxy           *string
	AutoAway        *bool
	AwayMessage     *string
	AwayDelay       *int
	AwayNick        *string
	Buffextras      *bool
	ClearBuffextras bool
	Enabled         *bool

	// IgnoreLimit skips the maximum number of enabled networks check. It is
	// an operation flag, not a stored field.
	IgnoreLimit bool
}

// Service is the transport-neutral administration contract implemented by the
// Nubbe core (and by in-memory doubles for tests and previews).
type Service interface {
	ChannelService
	NetworkAuthService
	PerformService
	OpsService
	ServerPluginService
	ServerSettingsService
	UserPluginService
	PluginUIService
	SessionService
	UploadService
	HistoryService
	InspectorService
	CertRotationService
	AuditService
	AppPasswordService
	AccountConfigService

	ResetBrowserTOTP(ctx context.Context, username string) error
	Authenticate(ctx context.Context, username, password string) (*User, error)
	ServerStatus(ctx context.Context) (*ServerStatus, error)

	ListUsers(ctx context.Context) ([]UserStatus, error)
	GetUser(ctx context.Context, username string) (*UserStatus, error)
	CreateUser(ctx context.Context, username string, p UserParams) (*User, error)
	UpdateUser(ctx context.Context, username string, p UserParams) error
	DeleteUser(ctx context.Context, username string) error

	ListNetworks(ctx context.Context, username string) ([]NetworkStatus, error)
	GetNetwork(ctx context.Context, username string, id int64) (*NetworkStatus, error)
	CreateNetwork(ctx context.Context, username string, p NetworkParams) (*Network, error)
	UpdateNetwork(ctx context.Context, username string, id int64, p NetworkParams) error
	DeleteNetwork(ctx context.Context, username string, id int64) error

	// RecentLogs returns up to limit recent log records with Level >= minLevel,
	// ordered newest-first. A non-positive limit returns all matching records
	// retained by the backend.
	RecentLogs(ctx context.Context, limit int, minLevel slog.Level) ([]LogRecord, error)
}

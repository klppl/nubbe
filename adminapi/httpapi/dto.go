// Package httpapi serves and consumes Nubbe's administration API as JSON over
// HTTP.
//
// SECURITY: The HTTP handler returned by NewHandler performs NO authentication
// or authorization. Every caller that can send requests to it has full
// administrative control over the bouncer (managing all users and networks and
// reading daemon logs). Access MUST be controlled by the transport —
// specifically, a Unix domain socket with restrictive file permissions (mode
// 0600, matching unix+admin://). Never expose this handler on a TCP listener.
package httpapi

import (
	"log/slog"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// Error codes returned in ErrorResponse.Code.
const (
	CodeNotFound       = "not_found"
	CodeInvalid        = "invalid"
	CodeForbidden      = "forbidden"
	CodeUnauthorized   = "unauthorized"
	CodeInternal       = "internal"
	CodeNotImplemented = "not_implemented"
)

// ErrorResponse is the JSON body returned on all error responses.
type ErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

// ServerStatus is the JSON representation of adminapi.ServerStatus.
type ServerStatus struct {
	Hostname    string    `json:"hostname"`
	Version     string    `json:"version"`
	StartedAt   time.Time `json:"started_at"`
	Users       int       `json:"users"`
	Downstreams int       `json:"downstreams"`
	Upstreams   int       `json:"upstreams"`
}

// User is the JSON representation of adminapi.User.
type User struct {
	Username    string    `json:"username"`
	Admin       bool      `json:"admin"`
	Enabled     bool      `json:"enabled"`
	Nick        string    `json:"nick"`
	Realname    string    `json:"realname"`
	MaxNetworks int       `json:"max_networks"`
	AwayMessage string    `json:"away_message,omitempty"`
	AwayDelay   int       `json:"away_delay"`
	AwayNick    string    `json:"away_nick,omitempty"`
	Buffextras  bool      `json:"buffextras"`
	CreatedAt   time.Time `json:"created_at"`
}

// UserStatus is the JSON representation of adminapi.UserStatus.
type UserStatus struct {
	User
	DownstreamCount int             `json:"downstream_count"`
	Networks        []NetworkStatus `json:"networks"`
}

// Network is the JSON representation of adminapi.Network.
type Network struct {
	ID                      int64    `json:"id"`
	Name                    string   `json:"name"`
	Addr                    string   `json:"addr"`
	Nick                    string   `json:"nick"`
	Username                string   `json:"username"`
	Realname                string   `json:"realname"`
	HasPass                 bool     `json:"has_pass"`
	HasConnectCommands      bool     `json:"has_connect_commands"`
	ConnectCommandsRedacted []string `json:"connect_commands_redacted,omitempty"`
	CertFP                  string   `json:"certfp"`
	TLSInsecureSkipVerify   bool     `json:"tls_insecure_skip_verify"`
	// Proxy has its password redacted.
	Proxy       string `json:"proxy"`
	AutoAway    bool   `json:"auto_away"`
	AwayMessage string `json:"away_message,omitempty"`
	AwayDelay   int    `json:"away_delay"`
	AwayNick    string `json:"away_nick,omitempty"`
	Buffextras  *bool  `json:"buffextras,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// NetworkStatus is the JSON representation of adminapi.NetworkStatus.
type NetworkStatus struct {
	Network
	State          adminapi.ConnState `json:"state"`
	LastError      string             `json:"last_error"`
	Channels       int                `json:"channels"`
	ConnectedSince time.Time          `json:"connected_since"`
	LastConnect    *ConnectInfo       `json:"last_connect,omitempty"`
}

// ConnectInfo is the JSON representation of adminapi.ConnectInfo.
type ConnectInfo struct {
	At         time.Time  `json:"at"`
	Engine     bool       `json:"engine"`
	Resumed    bool       `json:"resumed"`
	Replayed   int        `json:"replayed"`
	Gap        bool       `json:"gap"`
	DetachedAt *time.Time `json:"detached_at,omitempty"`
	Recovered  int        `json:"recovered,omitempty"`
	Summary    string     `json:"summary"`
}

func fromConnectInfo(c *adminapi.ConnectInfo) *ConnectInfo {
	if c == nil {
		return nil
	}
	out := &ConnectInfo{At: c.At, Engine: c.Engine, Resumed: c.Resumed, Replayed: c.Replayed, Gap: c.Gap, Recovered: c.Recovered, Summary: c.Summary()}
	if !c.DetachedAt.IsZero() {
		at := c.DetachedAt
		out.DetachedAt = &at
	}
	return out
}

func (c *ConnectInfo) toAPI() *adminapi.ConnectInfo {
	if c == nil {
		return nil
	}
	out := &adminapi.ConnectInfo{At: c.At, Engine: c.Engine, Resumed: c.Resumed, Replayed: c.Replayed, Gap: c.Gap, Recovered: c.Recovered}
	if c.DetachedAt != nil {
		out.DetachedAt = *c.DetachedAt
	}
	return out
}

// LogRecord is the JSON representation of adminapi.LogRecord.
type LogRecord struct {
	Time    time.Time         `json:"time"`
	Level   slog.Level        `json:"level"`
	Message string            `json:"message"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

// UserParams is the JSON representation of adminapi.UserParams.
type UserParams struct {
	Password    *string `json:"password,omitempty"`
	Admin       *bool   `json:"admin,omitempty"`
	Enabled     *bool   `json:"enabled,omitempty"`
	Nick        *string `json:"nick,omitempty"`
	Realname    *string `json:"realname,omitempty"`
	MaxNetworks *int    `json:"max_networks,omitempty"`
	AwayMessage *string `json:"away_message,omitempty"`
	AwayDelay   *int    `json:"away_delay,omitempty"`
	AwayNick    *string `json:"away_nick,omitempty"`
	Buffextras  *bool   `json:"buffextras,omitempty"`
	// DisablePassword clears the password (password-less login only).
	DisablePassword   bool `json:"disable_password,omitempty"`
	RevokeAllSessions bool `json:"revoke_all_sessions,omitempty"`
}

// CreateUserRequest is the JSON body for POST /v1/users.
type CreateUserRequest struct {
	Username string     `json:"username"`
	Params   UserParams `json:"params"`
}

// AuthenticateRequest is the JSON body for POST /v1/authenticate.
type AuthenticateRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// NetworkParams is the JSON representation of adminapi.NetworkParams.
type NetworkParams struct {
	Name                  *string   `json:"name,omitempty"`
	Addr                  *string   `json:"addr,omitempty"`
	Nick                  *string   `json:"nick,omitempty"`
	Username              *string   `json:"username,omitempty"`
	Realname              *string   `json:"realname,omitempty"`
	Pass                  *string   `json:"pass,omitempty"`
	ConnectCommands       *[]string `json:"connect_commands,omitempty"`
	CertFP                *string   `json:"certfp,omitempty"`
	TLSInsecureSkipVerify *bool     `json:"tls_insecure_skip_verify,omitempty"`
	Proxy                 *string   `json:"proxy,omitempty"`
	AutoAway              *bool     `json:"auto_away,omitempty"`
	AwayMessage           *string   `json:"away_message,omitempty"`
	AwayDelay             *int      `json:"away_delay,omitempty"`
	AwayNick              *string   `json:"away_nick,omitempty"`
	Buffextras            *bool     `json:"buffextras,omitempty"`
	ClearBuffextras       bool      `json:"clear_buffextras,omitempty"`
	Enabled               *bool     `json:"enabled,omitempty"`
	// IgnoreLimit skips the max-networks check for this request.
	IgnoreLimit bool `json:"ignore_limit,omitempty"`
}

// FromServerStatus converts an adminapi.ServerStatus to its JSON DTO.
func FromServerStatus(s *adminapi.ServerStatus) ServerStatus {
	return ServerStatus{
		Hostname:    s.Hostname,
		Version:     s.Version,
		StartedAt:   s.StartedAt,
		Users:       s.Users,
		Downstreams: s.Downstreams,
		Upstreams:   s.Upstreams,
	}
}

func (s ServerStatus) toAPI() *adminapi.ServerStatus {
	return &adminapi.ServerStatus{
		Hostname:    s.Hostname,
		Version:     s.Version,
		StartedAt:   s.StartedAt,
		Users:       s.Users,
		Downstreams: s.Downstreams,
		Upstreams:   s.Upstreams,
	}
}

// FromUser converts an adminapi.User to its JSON DTO.
func FromUser(u adminapi.User) User {
	return User{
		Username:    u.Username,
		Admin:       u.Admin,
		Enabled:     u.Enabled,
		Nick:        u.Nick,
		Realname:    u.Realname,
		MaxNetworks: u.MaxNetworks,
		AwayMessage: u.AwayMessage,
		AwayDelay:   u.AwayDelay,
		AwayNick:    u.AwayNick,
		Buffextras:  u.Buffextras,
		CreatedAt:   u.CreatedAt,
	}
}

func (u User) toAPI() adminapi.User {
	return adminapi.User{
		Username:    u.Username,
		Admin:       u.Admin,
		Enabled:     u.Enabled,
		Nick:        u.Nick,
		Realname:    u.Realname,
		MaxNetworks: u.MaxNetworks,
		AwayMessage: u.AwayMessage,
		AwayDelay:   u.AwayDelay,
		AwayNick:    u.AwayNick,
		Buffextras:  u.Buffextras,
		CreatedAt:   u.CreatedAt,
	}
}

// FromUserStatus converts an adminapi.UserStatus to its JSON DTO.
func FromUserStatus(u adminapi.UserStatus) UserStatus {
	nets := make([]NetworkStatus, len(u.Networks))
	for i, n := range u.Networks {
		nets[i] = FromNetworkStatus(n)
	}
	return UserStatus{
		User:            FromUser(u.User),
		DownstreamCount: u.DownstreamCount,
		Networks:        nets,
	}
}

func (u UserStatus) toAPI() adminapi.UserStatus {
	nets := make([]adminapi.NetworkStatus, len(u.Networks))
	for i, n := range u.Networks {
		nets[i] = n.toAPI()
	}
	return adminapi.UserStatus{
		User:            u.User.toAPI(),
		DownstreamCount: u.DownstreamCount,
		Networks:        nets,
	}
}

// FromNetwork converts an adminapi.Network to its JSON DTO.
func FromNetwork(n adminapi.Network) Network {
	return Network{
		ID:                      n.ID,
		Name:                    n.Name,
		Addr:                    n.Addr,
		Nick:                    n.Nick,
		Username:                n.Username,
		Realname:                n.Realname,
		HasPass:                 n.HasPass,
		HasConnectCommands:      n.HasConnectCommands,
		ConnectCommandsRedacted: n.ConnectCommandsRedacted,
		CertFP:                  n.CertFP,
		TLSInsecureSkipVerify:   n.TLSInsecureSkipVerify,
		Proxy:                   n.Proxy,
		AutoAway:                n.AutoAway,
		AwayMessage:             n.AwayMessage,
		AwayDelay:               n.AwayDelay,
		AwayNick:                n.AwayNick,
		Buffextras:              cloneBoolPtr(n.Buffextras),
		Enabled:                 n.Enabled,
	}
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (n Network) toAPI() adminapi.Network {
	return adminapi.Network{
		ID:                      n.ID,
		Name:                    n.Name,
		Addr:                    n.Addr,
		Nick:                    n.Nick,
		Username:                n.Username,
		Realname:                n.Realname,
		HasPass:                 n.HasPass,
		HasConnectCommands:      n.HasConnectCommands,
		ConnectCommandsRedacted: n.ConnectCommandsRedacted,
		CertFP:                  n.CertFP,
		TLSInsecureSkipVerify:   n.TLSInsecureSkipVerify,
		Proxy:                   n.Proxy,
		AutoAway:                n.AutoAway,
		AwayMessage:             n.AwayMessage,
		AwayDelay:               n.AwayDelay,
		AwayNick:                n.AwayNick,
		Buffextras:              cloneBoolPtr(n.Buffextras),
		Enabled:                 n.Enabled,
	}
}

// FromNetworkStatus converts an adminapi.NetworkStatus to its JSON DTO.
func FromNetworkStatus(n adminapi.NetworkStatus) NetworkStatus {
	return NetworkStatus{
		Network:        FromNetwork(n.Network),
		State:          n.State,
		LastError:      n.LastError,
		Channels:       n.Channels,
		ConnectedSince: n.ConnectedSince,
		LastConnect:    fromConnectInfo(n.LastConnect),
	}
}

func (n NetworkStatus) toAPI() adminapi.NetworkStatus {
	return adminapi.NetworkStatus{
		Network:        n.Network.toAPI(),
		State:          n.State,
		LastError:      n.LastError,
		Channels:       n.Channels,
		ConnectedSince: n.ConnectedSince,
		LastConnect:    n.LastConnect.toAPI(),
	}
}

// FromLogRecord converts an adminapi.LogRecord to its JSON DTO.
func FromLogRecord(r adminapi.LogRecord) LogRecord {
	return LogRecord{
		Time:    r.Time,
		Level:   r.Level,
		Message: r.Message,
		Attrs:   r.Attrs,
	}
}

func (r LogRecord) toAPI() adminapi.LogRecord {
	return adminapi.LogRecord{
		Time:    r.Time,
		Level:   r.Level,
		Message: r.Message,
		Attrs:   r.Attrs,
	}
}

func fromUserParams(p adminapi.UserParams) UserParams {
	return UserParams{
		Password:    p.Password,
		Admin:       p.Admin,
		Enabled:     p.Enabled,
		Nick:        p.Nick,
		Realname:    p.Realname,
		MaxNetworks: p.MaxNetworks,
		AwayMessage: p.AwayMessage,
		AwayDelay:   p.AwayDelay,
		AwayNick:    p.AwayNick,
		Buffextras:  p.Buffextras,

		DisablePassword:   p.DisablePassword,
		RevokeAllSessions: p.RevokeAllSessions,
	}
}

func (p UserParams) toAPI() adminapi.UserParams {
	return adminapi.UserParams{
		Password:    p.Password,
		Admin:       p.Admin,
		Enabled:     p.Enabled,
		Nick:        p.Nick,
		Realname:    p.Realname,
		MaxNetworks: p.MaxNetworks,
		AwayMessage: p.AwayMessage,
		AwayDelay:   p.AwayDelay,
		AwayNick:    p.AwayNick,
		Buffextras:  p.Buffextras,

		DisablePassword:   p.DisablePassword,
		RevokeAllSessions: p.RevokeAllSessions,
	}
}

func fromNetworkParams(p adminapi.NetworkParams) NetworkParams {
	return NetworkParams{
		Name:                  p.Name,
		Addr:                  p.Addr,
		Nick:                  p.Nick,
		Username:              p.Username,
		Realname:              p.Realname,
		Pass:                  p.Pass,
		ConnectCommands:       p.ConnectCommands,
		CertFP:                p.CertFP,
		TLSInsecureSkipVerify: p.TLSInsecureSkipVerify,
		Proxy:                 p.Proxy,
		AutoAway:              p.AutoAway,
		AwayMessage:           p.AwayMessage,
		AwayDelay:             p.AwayDelay,
		AwayNick:              p.AwayNick,
		Buffextras:            p.Buffextras,
		ClearBuffextras:       p.ClearBuffextras,
		Enabled:               p.Enabled,
		IgnoreLimit:           p.IgnoreLimit,
	}
}

func (p NetworkParams) toAPI() adminapi.NetworkParams {
	return adminapi.NetworkParams{
		Name:                  p.Name,
		Addr:                  p.Addr,
		Nick:                  p.Nick,
		Username:              p.Username,
		Realname:              p.Realname,
		Pass:                  p.Pass,
		ConnectCommands:       p.ConnectCommands,
		CertFP:                p.CertFP,
		TLSInsecureSkipVerify: p.TLSInsecureSkipVerify,
		Proxy:                 p.Proxy,
		AutoAway:              p.AutoAway,
		AwayMessage:           p.AwayMessage,
		AwayDelay:             p.AwayDelay,
		AwayNick:              p.AwayNick,
		Buffextras:            p.Buffextras,
		ClearBuffextras:       p.ClearBuffextras,
		Enabled:               p.Enabled,
		IgnoreLimit:           p.IgnoreLimit,
	}
}

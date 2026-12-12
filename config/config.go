package config

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"codeberg.org/emersion/go-scfg"

	"github.com/klppl/nubbe/auth"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/fileupload"
	"github.com/klppl/nubbe/logging"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/plugin"
)

var (
	DefaultPath             string
	DefaultUnixAdminPath    = "/run/nubbe/admin"
	DefaultUnixAdminAPIPath = "/run/nubbe/adminapi"
)

type IPSet []*net.IPNet

func (set IPSet) Contains(ip net.IP) bool {
	for _, n := range set {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// loopbackIPs contains the loopback networks 127.0.0.0/8 and ::1/128.
var loopbackIPs = IPSet{
	&net.IPNet{
		IP:   net.IP{127, 0, 0, 0},
		Mask: net.CIDRMask(8, 32),
	},
	&net.IPNet{
		IP:   net.IPv6loopback,
		Mask: net.CIDRMask(128, 128),
	},
}

// ParseDayDuration parses a decimal duration with a d (days) suffix.
func ParseDayDuration(s string) (time.Duration, error) {
	if !strings.HasSuffix(s, "d") {
		return 0, fmt.Errorf("missing 'd' suffix in duration")
	}
	s = strings.TrimSuffix(s, "d")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid duration: %v", err)
	}
	return time.Duration(v * 24 * float64(time.Hour)), nil
}

type TLS struct {
	CertPath, KeyPath string
}

type DB struct {
	Driver database.Driver
	Source string
}

type MsgStore struct {
	Driver msgstore.Driver
	Source string
}

// Log configures daemon logging (not chat history, see MsgStore).
type Log struct {
	Level      slog.Level
	Format     logging.Format
	File       string // empty means stderr
	MaxSizeMiB int
	MaxBackups int
}

type Auth struct {
	Driver auth.Driver
	Source string
}

type FileUpload struct {
	Driver fileupload.Driver
	Source string
	Limits fileupload.Limits
}

// UpstreamInsecurePolicy controls whether networks may use insecure upstream
// connections: plain-text (irc+insecure://) or TLS without certificate
// verification (-tls-insecure-skip-verify).
type UpstreamInsecurePolicy string

const (
	UpstreamInsecureAllow     UpstreamInsecurePolicy = "allow"
	UpstreamInsecureAdminOnly UpstreamInsecurePolicy = "admin-only"
	UpstreamInsecureDeny      UpstreamInsecurePolicy = "deny"
)

// ParseUpstreamInsecurePolicy parses the value of the upstream-insecure
// directive.
func ParseUpstreamInsecurePolicy(s string) (UpstreamInsecurePolicy, error) {
	switch p := UpstreamInsecurePolicy(s); p {
	case UpstreamInsecureAllow, UpstreamInsecureAdminOnly, UpstreamInsecureDeny:
		return p, nil
	default:
		return "", fmt.Errorf("unknown policy %q (expected allow, admin-only or deny)", s)
	}
}

// Allows reports whether a user with the given admin status may use insecure
// upstream connections. The zero value behaves like UpstreamInsecureAllow.
func (p UpstreamInsecurePolicy) Allows(admin bool) bool {
	switch p {
	case UpstreamInsecureDeny:
		return false
	case UpstreamInsecureAdminOnly:
		return admin
	default:
		return true
	}
}

type BasicServer struct {
	Hostname        string
	Title           string
	MsgStore        MsgStore
	HTTPOrigins     []string
	HTTPIngress     string
	AcceptProxyIPs  IPSet
	AcceptProxyUnix bool
	MaxUserNetworks int
	// MaxUnauthConnsPerIP limits the client connections from one IP (one
	// /64 for IPv6) that have not authenticated yet. 0 means no limit.
	MaxUnauthConnsPerIP int
	// MaxConnRatePerIP limits the client connections one IP (one /64 for
	// IPv6) may open per minute. 0 means no limit.
	MaxConnRatePerIP          int
	UpstreamUserIPs           []*net.IPNet
	DisableInactiveUsersDelay time.Duration
	MessageExpiry             time.Duration
	AuditLogExpiry            time.Duration
	EnableUsersOnAuth         bool
	ClientCertAuth            bool
	UpstreamInsecure          UpstreamInsecurePolicy
	// UpstreamEngine is the Unix socket path of a nubbe-engine that holds
	// upstream connections, or empty to connect directly.
	UpstreamEngine string
	// UpstreamFloodDelay and UpstreamFloodBurst configure the token bucket
	// that paces lines sent to each IRC server: UpstreamFloodBurst lines at
	// once, then one per UpstreamFloodDelay. A zero delay disables it.
	UpstreamFloodDelay time.Duration
	UpstreamFloodBurst int
}

// Defaults of the upstream-flood directive: a burst of 10 lines, then one
// line every two seconds, which stays under the flood limits of common IRC
// servers.
const (
	DefaultUpstreamFloodDelay = 2 * time.Second
	DefaultUpstreamFloodBurst = 10
)

type Server struct {
	BasicServer

	Listen   []string
	TLS      *TLS
	Icon     string
	MOTDPath string

	DB         DB
	Auth       []Auth
	FileUpload *FileUpload
	Log        Log
	Plugins    []plugin.PluginConfig
}

// Defaults of the per-IP client connection limits.
const (
	DefaultMaxUnauthConnsPerIP = 10
	DefaultMaxConnRatePerIP    = 30
)

func Defaults() *Server {
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "localhost"
	}
	return &Server{
		BasicServer: BasicServer{
			Hostname: hostname,
			MsgStore: MsgStore{
				Driver: msgstore.DriverDB,
			},
			HTTPIngress:      "https://" + hostname,
			MaxUserNetworks:  -1,
			UpstreamInsecure: UpstreamInsecureAllow,
			// Generous for people behind one NAT, tight enough to stop
			// one host from piling up unauthenticated connections.
			MaxUnauthConnsPerIP: DefaultMaxUnauthConnsPerIP,
			MaxConnRatePerIP:    DefaultMaxConnRatePerIP,
			UpstreamFloodDelay:  DefaultUpstreamFloodDelay,
			UpstreamFloodBurst:  DefaultUpstreamFloodBurst,
		},
		DB: DB{
			Driver: database.DriverSQLite3,
			Source: "nubbe.db",
		},
		Auth: []Auth{{
			Driver: auth.DriverInternal,
		}},
		Log: Log{
			Level:      slog.LevelInfo,
			Format:     logging.FormatText,
			MaxSizeMiB: logging.DefaultMaxSizeMiB,
			MaxBackups: logging.DefaultMaxBackups,
		},
	}
}

func Load(filename string) (*Server, error) {
	var raw struct {
		Listen []struct {
			Addr string `scfg:",param"`
		} `scfg:"listen"`
		Hostname     string     `scfg:"hostname"`
		Title        string     `scfg:"title"`
		Icon         string     `scfg:"icon"`
		MOTD         string     `scfg:"motd"`
		TLS          *[2]string `scfg:"tls"`
		DB           *[2]string `scfg:"db"`
		MessageStore []string   `scfg:"message-store"`
		Log          []string   `scfg:"log"` // alias for message-store
		LogLevel     string     `scfg:"log-level"`
		LogFormat    string     `scfg:"log-format"`
		LogFile      []string   `scfg:"log-file"`
		Auth         []struct {
			Params []string `scfg:",param"`
		} `scfg:"auth"`
		FileUpload            []string `scfg:"file-upload"`
		FileUploadUserQuota   string   `scfg:"file-upload-user-quota"`
		FileUploadGlobalQuota string   `scfg:"file-upload-global-quota"`
		FileUploadExpiry      string   `scfg:"file-upload-expiry"`
		HTTPOrigin            []string `scfg:"http-origin"`
		HTTPIngress           string   `scfg:"http-ingress"`
		AcceptProxyIP         []string `scfg:"accept-proxy-ip"`
		AcceptProxyUnix       string   `scfg:"accept-proxy-unix"`
		MaxUserNetworks       int      `scfg:"max-user-networks"`
		MaxUnauthConnsPerIP   string   `scfg:"max-unauth-conns-per-ip"`
		MaxConnRatePerIP      string   `scfg:"max-conn-rate-per-ip"`
		UpstreamUserIP        []string `scfg:"upstream-user-ip"`
		DisableInactiveUser   string   `scfg:"disable-inactive-user"`
		MessageExpiry         string   `scfg:"message-expiry"`
		AuditLogExpiry        string   `scfg:"audit-log-expiry"`
		EnableUserOnAuth      string   `scfg:"enable-user-on-auth"`
		ClientCertAuth        string   `scfg:"client-cert-auth"`
		UpstreamInsecure      string   `scfg:"upstream-insecure"`
		UpstreamEngine        string   `scfg:"upstream-engine"`
		UpstreamFlood         []string `scfg:"upstream-flood"`
	}

	raw.MaxUserNetworks = -1

	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	block, err := scfg.Read(f)
	if err != nil {
		return nil, err
	}

	var remaining scfg.Block
	var pluginDirs []*scfg.Directive
	for _, dir := range block {
		if dir.Name == "plugin" {
			pluginDirs = append(pluginDirs, dir)
		} else {
			remaining = append(remaining, dir)
		}
	}

	var buf bytes.Buffer
	if err := scfg.Write(&buf, remaining); err != nil {
		return nil, err
	}
	if err := scfg.NewDecoder(&buf).Decode(&raw); err != nil {
		return nil, err
	}

	srv := Defaults()

	for _, listen := range raw.Listen {
		srv.Listen = append(srv.Listen, listen.Addr)
	}
	if raw.Hostname != "" {
		srv.Hostname = raw.Hostname
	}
	srv.Title = raw.Title
	srv.Icon = raw.Icon
	srv.MOTDPath = raw.MOTD
	if raw.TLS != nil {
		srv.TLS = &TLS{CertPath: raw.TLS[0], KeyPath: raw.TLS[1]}
	}
	if raw.DB != nil {
		driver := database.Driver(raw.DB[0])
		switch driver {
		case database.DriverSQLite3, database.DriverPostgres:
			// ok
		default:
			return nil, fmt.Errorf("directive db: unknown driver %q", driver)
		}
		srv.DB = DB{Driver: driver, Source: raw.DB[1]}
	}
	if raw.MessageStore == nil {
		raw.MessageStore = raw.Log
	}
	if raw.MessageStore != nil {
		driver, source, err := parseDriverSource("message-store", raw.MessageStore)
		if err != nil {
			return nil, err
		}
		switch msgstore.Driver(driver) {
		case msgstore.DriverMemory, msgstore.DriverDB:
			if source != "" {
				return nil, fmt.Errorf("directive message-store: driver %q requires zero parameters", driver)
			}
		case msgstore.DriverFS:
			if source == "" {
				return nil, fmt.Errorf("directive message-store: driver %q requires a source", driver)
			}
		default:
			return nil, fmt.Errorf("directive message-store: unknown driver %q", driver)
		}
		srv.MsgStore = MsgStore{Driver: msgstore.Driver(driver), Source: source}
	}
	if len(raw.Auth) != 0 {
		// drop default auth if we are explicitly defining any auth
		srv.Auth = nil
	}
	for _, authCfg := range raw.Auth {
		driver, source, err := parseDriverSource("auth", authCfg.Params)
		if err != nil {
			return nil, err
		}
		switch auth.Driver(driver) {
		case auth.DriverInternal, auth.DriverPAM:
			if source != "" {
				return nil, fmt.Errorf("directive auth: driver %q requires zero parameters", driver)
			}
		case auth.DriverHTTP, auth.DriverOAuth2:
			if source == "" {
				return nil, fmt.Errorf("directive auth: driver %q requires a source", driver)
			}
		default:
			return nil, fmt.Errorf("directive auth: unknown driver %q", driver)
		}
		srv.Auth = append(srv.Auth, Auth{Driver: auth.Driver(driver), Source: source})
	}
	if raw.FileUpload != nil {
		driver, source, err := parseDriverSource("file-upload", raw.FileUpload)
		if err != nil {
			return nil, err
		}
		switch fileupload.Driver(driver) {
		case fileupload.DriverFS, fileupload.DriverHTTP:
			if source == "" {
				return nil, fmt.Errorf("directive file-upload: driver %q requires a source", driver)
			}
		default:
			return nil, fmt.Errorf("directive file-upload: unknown driver %q", driver)
		}
		srv.FileUpload = &FileUpload{Driver: fileupload.Driver(driver), Source: source}
	}
	if raw.FileUploadUserQuota != "" || raw.FileUploadGlobalQuota != "" || raw.FileUploadExpiry != "" {
		if srv.FileUpload == nil || srv.FileUpload.Driver != fileupload.DriverFS {
			return nil, fmt.Errorf("file-upload quotas and expiry require the fs driver")
		}
		limits := &srv.FileUpload.Limits
		for _, quota := range []struct {
			directive, value string
			target           *int64
		}{
			{"file-upload-user-quota", raw.FileUploadUserQuota, &limits.UserBytes},
			{"file-upload-global-quota", raw.FileUploadGlobalQuota, &limits.GlobalBytes},
		} {
			if quota.value == "" {
				continue
			}
			bytes, err := strconv.ParseInt(quota.value, 10, 64)
			if err != nil || bytes < 0 {
				return nil, fmt.Errorf("directive %s: expected a non-negative number of bytes", quota.directive)
			}
			*quota.target = bytes
		}
		if raw.FileUploadExpiry != "" {
			expiry, err := ParseDayDuration(raw.FileUploadExpiry)
			if err != nil || expiry < 0 {
				return nil, fmt.Errorf("directive file-upload-expiry: expected a non-negative duration")
			}
			limits.Expiry = expiry
		}
	}

	for _, origin := range raw.HTTPOrigin {
		if _, err := path.Match(origin, origin); err != nil {
			return nil, fmt.Errorf("directive http-origin: %v", err)
		}
	}
	srv.HTTPOrigins = raw.HTTPOrigin
	if raw.HTTPIngress != "" {
		srv.HTTPIngress = raw.HTTPIngress
	} else {
		srv.HTTPIngress = "https://" + srv.Hostname
	}
	for _, s := range raw.AcceptProxyIP {
		if s == "localhost" {
			srv.AcceptProxyIPs = append(srv.AcceptProxyIPs, loopbackIPs...)
			continue
		}
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, fmt.Errorf("directive accept-proxy-ip: failed to parse CIDR: %v", err)
		}
		srv.AcceptProxyIPs = append(srv.AcceptProxyIPs, n)
	}
	if raw.AcceptProxyUnix != "" {
		b, err := strconv.ParseBool(raw.AcceptProxyUnix)
		if err != nil {
			return nil, fmt.Errorf("directive accept-proxy-unix: %v", err)
		}
		srv.AcceptProxyUnix = b
	}
	srv.MaxUserNetworks = raw.MaxUserNetworks
	for _, d := range []struct {
		name  string
		value string
		dst   *int
	}{
		{"max-unauth-conns-per-ip", raw.MaxUnauthConnsPerIP, &srv.MaxUnauthConnsPerIP},
		{"max-conn-rate-per-ip", raw.MaxConnRatePerIP, &srv.MaxConnRatePerIP},
	} {
		if d.value == "" {
			continue
		}
		n, err := strconv.Atoi(d.value)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("directive %v: want a number, 0 or more, got %q", d.name, d.value)
		}
		*d.dst = n
	}
	var hasIPv4, hasIPv6 bool
	for _, s := range raw.UpstreamUserIP {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return nil, fmt.Errorf("directive upstream-user-ip: failed to parse CIDR: %v", err)
		}
		if n.IP.To4() == nil {
			if hasIPv6 {
				return nil, fmt.Errorf("directive upstream-user-ip: found two IPv6 CIDRs")
			}
			hasIPv6 = true
		} else {
			if hasIPv4 {
				return nil, fmt.Errorf("directive upstream-user-ip: found two IPv4 CIDRs")
			}
			hasIPv4 = true
		}
		srv.UpstreamUserIPs = append(srv.UpstreamUserIPs, n)
	}
	if raw.DisableInactiveUser != "" {
		dur, err := ParseDayDuration(raw.DisableInactiveUser)
		if err != nil {
			return nil, fmt.Errorf("directive disable-inactive-user: %v", err)
		} else if dur < 0 {
			return nil, fmt.Errorf("directive disable-inactive-user: duration must be positive")
		}
		srv.DisableInactiveUsersDelay = dur
	}
	if raw.AuditLogExpiry != "" {
		dur, err := ParseDayDuration(raw.AuditLogExpiry)
		if err != nil || dur <= 0 {
			return nil, fmt.Errorf("directive audit-log-expiry: duration must be positive, such as 90d")
		}
		srv.AuditLogExpiry = dur
	}

	if raw.MessageExpiry != "" {
		dur, err := ParseDayDuration(raw.MessageExpiry)
		if err != nil {
			return nil, fmt.Errorf("directive message-expiry: %v", err)
		} else if dur < 0 {
			return nil, fmt.Errorf("directive message-expiry: duration must be positive")
		}
		srv.MessageExpiry = dur
	}
	if raw.EnableUserOnAuth != "" {
		b, err := strconv.ParseBool(raw.EnableUserOnAuth)
		if err != nil {
			return nil, fmt.Errorf("directive enable-user-on-auth: %v", err)
		}
		srv.EnableUsersOnAuth = b
	}
	if raw.ClientCertAuth != "" {
		b, err := strconv.ParseBool(raw.ClientCertAuth)
		if err != nil {
			return nil, fmt.Errorf("directive client-cert-auth: %v", err)
		}
		srv.ClientCertAuth = b
	}
	if raw.UpstreamInsecure != "" {
		p, err := ParseUpstreamInsecurePolicy(raw.UpstreamInsecure)
		if err != nil {
			return nil, fmt.Errorf("directive upstream-insecure: %v", err)
		}
		srv.UpstreamInsecure = p
	}

	if raw.UpstreamEngine != "" {
		path := strings.TrimPrefix(raw.UpstreamEngine, "unix://")
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("directive upstream-engine: %q is not an absolute socket path", raw.UpstreamEngine)
		}
		srv.UpstreamEngine = path
	}

	if raw.UpstreamFlood != nil {
		if len(raw.UpstreamFlood) != 2 {
			return nil, fmt.Errorf("directive upstream-flood: expected 2 parameters (delay burst)")
		}
		delay, err := time.ParseDuration(raw.UpstreamFlood[0])
		if err != nil || delay < 0 {
			return nil, fmt.Errorf("directive upstream-flood: invalid delay %q (a duration such as 2s, or 0 to disable)", raw.UpstreamFlood[0])
		}
		burst, err := strconv.Atoi(raw.UpstreamFlood[1])
		if err != nil || burst < 1 {
			return nil, fmt.Errorf("directive upstream-flood: invalid burst %q (a positive number of lines)", raw.UpstreamFlood[1])
		}
		srv.UpstreamFloodDelay = delay
		srv.UpstreamFloodBurst = burst
	}

	if raw.LogLevel != "" {
		level, err := logging.ParseLevel(raw.LogLevel)
		if err != nil {
			return nil, fmt.Errorf("directive log-level: %v", err)
		}
		srv.Log.Level = level
	}
	if raw.LogFormat != "" {
		format, err := logging.ParseFormat(raw.LogFormat)
		if err != nil {
			return nil, fmt.Errorf("directive log-format: %v", err)
		}
		srv.Log.Format = format
	}
	if raw.LogFile != nil {
		if len(raw.LogFile) < 1 || len(raw.LogFile) > 3 {
			return nil, fmt.Errorf("directive log-file: expected 1 to 3 parameters (path [max-size-mib [max-backups]])")
		}
		if raw.LogFile[0] == "" {
			return nil, fmt.Errorf("directive log-file: path must not be empty")
		}
		srv.Log.File = raw.LogFile[0]
		if len(raw.LogFile) >= 2 {
			n, err := strconv.Atoi(raw.LogFile[1])
			if err != nil || n <= 0 || int64(n) > logging.MaxRotationSizeMiB {
				return nil, fmt.Errorf("directive log-file: max size must be between 1 and %d MiB, got %q", logging.MaxRotationSizeMiB, raw.LogFile[1])
			}
			srv.Log.MaxSizeMiB = n
		}
		if len(raw.LogFile) == 3 {
			n, err := strconv.Atoi(raw.LogFile[2])
			if err != nil || n < 0 {
				return nil, fmt.Errorf("directive log-file: max backups must be a non-negative integer, got %q", raw.LogFile[2])
			}
			srv.Log.MaxBackups = n
		}
	}

	if len(pluginDirs) > 0 {
		plugins, err := parsePlugins(pluginDirs)
		if err != nil {
			return nil, err
		}
		srv.Plugins = plugins
	}

	return srv, nil
}

func parsePlugins(dirs []*scfg.Directive) ([]plugin.PluginConfig, error) {
	seen := make(map[string]struct{}, len(dirs))
	out := make([]plugin.PluginConfig, 0, len(dirs))
	for _, dir := range dirs {
		if len(dir.Params) != 1 {
			return nil, fmt.Errorf("directive plugin: requires exactly one parameter (plugin name)")
		}
		name := dir.Params[0]
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("directive plugin: plugin name must not be empty")
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("directive plugin: duplicate plugin %q", name)
		}
		seen[name] = struct{}{}

		cfg, err := pluginOptions(dir.Children)
		if err != nil {
			return nil, fmt.Errorf("directive plugin %q: %w", name, err)
		}

		out = append(out, plugin.PluginConfig{
			Name:   name,
			Config: cfg,
		})
	}
	return out, nil
}

// ReadPluginOptions parses a flat scfg block for a server plugin.
func ReadPluginOptions(r io.Reader) (map[string][]string, error) {
	block, err := scfg.Read(r)
	if err != nil {
		return nil, err
	}
	return pluginOptions(block)
}

func pluginOptions(block scfg.Block) (map[string][]string, error) {
	if len(block) == 0 {
		return nil, nil
	}
	cfg := make(map[string][]string, len(block))
	for _, directive := range block {
		if directive.Children != nil {
			return nil, fmt.Errorf("key %q does not accept nested blocks", directive.Name)
		}
		if len(directive.Params) == 0 {
			if _, exists := cfg[directive.Name]; !exists {
				cfg[directive.Name] = []string{}
			}
			continue
		}
		cfg[directive.Name] = append(cfg[directive.Name], directive.Params...)
	}
	return cfg, nil
}

// ParseDriverSource parses a "driver:source" specification (as used by CLI
// migration tools) and returns non-empty driver and source parts.
func ParseDriverSource(spec string) (driver, source string, err error) {
	driver, source, ok := strings.Cut(spec, ":")
	if !ok || driver == "" || source == "" {
		return "", "", fmt.Errorf("invalid driver:source %q", spec)
	}
	return driver, source, nil
}

func parseDriverSource(name string, params []string) (driver, source string, err error) {
	switch len(params) {
	case 2:
		source = params[1]
		fallthrough
	case 1:
		driver = params[0]
	default:
		err = fmt.Errorf("directive %v requires exactly 1 or 2 parameters", name)
	}
	return driver, source, err
}

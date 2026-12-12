package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
)

var ErrDuplicateDeviceCertificate = fmt.Errorf("duplicate device certificate")

type MessageTargetLast struct {
	Name          string
	LatestMessage time.Time
}

type MessageOptions struct {
	AfterID    int64
	AfterTime  time.Time
	BeforeTime time.Time
	Limit      int
	Events     bool
	Sender     string
	Text       string
	TakeLast   bool
	// MsgID restricts the results to messages with this exact msgid tag.
	MsgID string
}

type Database interface {
	Close() error
	AppendAudit(ctx context.Context, entry adminapi.AuditEntry) error
	ListAudit(ctx context.Context, limit int, cutoff time.Time) ([]adminapi.AuditEntry, error)
	PruneAudit(ctx context.Context, cutoff time.Time) error
	BrowserTOTP() BrowserTOTPStore
	AppPasswords() AppPasswordStore
	ImportAccountConfig(context.Context, int64, *AccountConfigImport) error
	HistoryUsage(ctx context.Context, username string, cutoff time.Time) ([]HistoryUsage, error)
	Stats(ctx context.Context) (*DatabaseStats, error)

	ListUsers(ctx context.Context) ([]User, error)
	GetUser(ctx context.Context, username string) (*User, error)
	StoreUser(ctx context.Context, user *User) error
	UpdateUser(ctx context.Context, id int64, update UserUpdate) error
	UpdateUserInteraction(ctx context.Context, id int64, at time.Time) error
	CompareAndSwapUserPassword(ctx context.Context, id int64, oldHash, newHash string) (bool, error)
	DeleteUser(ctx context.Context, id int64) error
	GetUsernameByID(ctx context.Context, id int64) (string, error)
	ListInactiveUsernames(ctx context.Context, limit time.Time) ([]string, error)

	ListNetworks(ctx context.Context, userID int64) ([]Network, error)
	StoreNetwork(ctx context.Context, userID int64, network *Network) error
	DeleteNetwork(ctx context.Context, id int64) error
	// GetPendingNetworkCert returns the staged SASL EXTERNAL certificate and
	// key of a network, nil when none is staged.
	GetPendingNetworkCert(ctx context.Context, networkID int64) (cert, key []byte, err error)
	// StorePendingNetworkCert stages a certificate and key; nil clears them.
	StorePendingNetworkCert(ctx context.Context, networkID int64, cert, key []byte) error
	// GetNetworkSTS returns the network's stored IRCv3 STS policy, or nil.
	GetNetworkSTS(ctx context.Context, networkID int64) (*STSPolicy, error)
	// StoreNetworkSTS stores the network's STS policy; nil clears it.
	StoreNetworkSTS(ctx context.Context, networkID int64, policy *STSPolicy) error
	ListChannels(ctx context.Context, networkID int64) ([]Channel, error)
	StoreChannel(ctx context.Context, networKID int64, ch *Channel) error
	DeleteChannel(ctx context.Context, id int64) error

	GetDeviceCertificate(ctx context.Context, fingerprint []byte) (int64, *DeviceCertificate, error)
	ListDeviceCertificates(ctx context.Context, userID int64) ([]DeviceCertificate, error)
	StoreDeviceCertificate(ctx context.Context, userID int64, cert *DeviceCertificate) error
	DeleteDeviceCertificate(ctx context.Context, userID int64, fingerprint []byte) error

	ListDebugTargets(ctx context.Context) ([]DebugTarget, error)
	StoreDebugTarget(ctx context.Context, userID int64, network string) error
	DeleteDebugTarget(ctx context.Context, userID int64, network string) error

	ListServerPlugins(context.Context) ([]ServerPlugin, error)
	StoreServerPlugin(context.Context, ServerPlugin) error
	DeleteServerPlugin(context.Context, string) error
	ListServerSettings(context.Context) (map[string]string, error)
	StoreServerSetting(context.Context, string, string) error
	DeleteServerSetting(context.Context, string) error
	ListServerPluginData(ctx context.Context, plugin string) (map[string]string, error)
	StoreServerPluginData(ctx context.Context, plugin, key, value string) error
	DeleteServerPluginData(ctx context.Context, plugin, key string) error

	ListPluginData(ctx context.Context, userID int64) ([]PluginData, error)
	StorePluginData(ctx context.Context, userID int64, d *PluginData) error
	DeletePluginData(ctx context.Context, userID int64, d *PluginData) error

	ListDeliveryReceipts(ctx context.Context, networkID int64) ([]DeliveryReceipt, error)
	StoreClientDeliveryReceipts(ctx context.Context, networkID int64, client string, receipts []DeliveryReceipt) error

	GetReadReceipt(ctx context.Context, networkID int64, name string) (*ReadReceipt, error)
	ListReadReceipts(ctx context.Context, networkID int64) ([]ReadReceipt, error)
	StoreReadReceipt(ctx context.Context, networkID int64, receipt *ReadReceipt) error

	ListWebPushConfigs(ctx context.Context) ([]WebPushConfig, error)
	StoreWebPushConfig(ctx context.Context, config *WebPushConfig) error

	ListWebPushSubscriptions(ctx context.Context, userID, networkID int64) ([]WebPushSubscription, error)
	StoreWebPushSubscription(ctx context.Context, userID, networkID int64, sub *WebPushSubscription) error
	DeleteWebPushSubscription(ctx context.Context, id int64) error

	GetMessageLastID(ctx context.Context, networkID int64, name string) (int64, error)
	GetMessageTarget(ctx context.Context, networkID int64, target string) (*MessageTarget, error)
	ListMessageTargets(ctx context.Context, networkID int64) ([]MessageTarget, error)
	StoreMessageTarget(ctx context.Context, networkID int64, mt *MessageTarget) error
	// RenameMessageTarget moves a target's messages and receipts to a new
	// name, merging them into the new name's when it already has some.
	RenameMessageTarget(ctx context.Context, networkID int64, oldName, newName string) error
	// ListMessagePage returns the newest PRIVMSG/NOTICE rows of a target
	// before a (time, id) cursor, oldest first, ordered by time then id.
	ListMessagePage(ctx context.Context, networkID int64, target string, options *MessagePageOptions) ([]MessageRow, error)
	StoreMessages(ctx context.Context, networkID int64, name string, msgs []*irc.Message) ([]int64, error)
	ListMessageLastPerTarget(ctx context.Context, networkID int64, options *MessageOptions) ([]MessageTargetLast, error)
	ListMessages(ctx context.Context, networkID int64, name string, options *MessageOptions) ([]*irc.Message, error)
	DeleteMessagesBefore(ctx context.Context, before time.Time) error
}

type MetricsCollectorDatabase interface {
	Database
	RegisterMetrics(r prometheus.Registerer) error
}

type Driver string

const (
	DriverSQLite3  = Driver("sqlite3")
	DriverPostgres = Driver("postgres")
)

func Open(driver Driver, source string) (Database, error) {
	switch driver {
	case DriverSQLite3:
		return OpenSqliteDB(source)
	case DriverPostgres:
		return OpenPostgresDB(source)
	default:
		return nil, fmt.Errorf("unsupported database driver: %q", driver)
	}
}

type DatabaseStats struct {
	Users    int64
	Networks int64
	Channels int64
}

func newHistoryID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

type User struct {
	HistoryID              string // immutable filesystem identity
	ID                     int64
	Username               string
	Password               string // hashed
	Nick                   string
	Realname               string
	Admin                  bool
	Enabled                bool
	DownstreamInteractedAt time.Time
	MaxNetworks            int
	AwayMessage            string
	AwayDelay              int // seconds; 0 means immediate
	AwayNick               string
	Buffextras             bool
	CreatedAt              time.Time // set by the database, read-only
}

func NewUser(username string) *User {
	return &User{
		Username:    username,
		Enabled:     true,
		MaxNetworks: -1,
	}
}

func (u *User) CheckPassword(password string) (upgraded bool, err error) {
	if u.Password == "" {
		return false, fmt.Errorf("password auth disabled")
	}

	err = bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(password))
	if err != nil {
		return false, fmt.Errorf("wrong password: %v", err)
	}

	passCost, err := bcrypt.Cost([]byte(u.Password))
	if err != nil {
		return false, fmt.Errorf("invalid password cost: %v", err)
	}

	if passCost < bcrypt.DefaultCost {
		return true, u.SetPassword(password)
	}
	return false, nil
}

func (u *User) SetPassword(password string) error {
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("failed to hash password: %v", err)
	}
	u.Password = string(hashed)
	return nil
}

type SASL struct {
	Mechanism string

	Plain struct {
		Username string
		Password string
	}

	// TLS client certificate authentication.
	External struct {
		// X.509 certificate in DER form.
		CertBlob []byte
		// PKCS#8 private key in DER form.
		PrivKeyBlob []byte
	}
}

type Network struct {
	HistoryID       string // immutable filesystem identity
	ID              int64
	Name            string
	Addr            string
	Nick            string
	Username        string
	Realname        string
	Pass            string
	ConnectCommands []string
	CertFP          string
	SASL            SASL
	// TLSInsecureSkipVerify disables upstream TLS certificate verification.
	// Ignored when CertFP is set (pinning takes precedence).
	TLSInsecureSkipVerify bool
	// Proxy is an optional SOCKS5 proxy URL for the upstream connection
	// ("socks5://[user:pass@]host:port"). Empty means a direct connection.
	Proxy       string
	AutoAway    bool
	AwayMessage string
	AwayDelay   int // seconds; -1 inherits from user, 0 means immediate
	AwayNick    string
	Buffextras  *bool // nil inherits from user
	Enabled     bool
}

func NewNetwork(addr string) *Network {
	return &Network{
		Addr:      addr,
		AutoAway:  true,
		AwayDelay: -1,
		Enabled:   true,
	}
}

func (net *Network) GetName() string {
	if net.Name != "" {
		return net.Name
	}
	return net.Addr
}

func (net *Network) URL() (*url.URL, error) {
	s := net.Addr
	if !strings.Contains(s, "://") {
		// This is a raw domain name, make it a URL with the default scheme
		s = "ircs://" + s
	}

	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("failed to parse upstream server URL: %v", err)
	}
	switch u.Scheme {
	case "irc+unix", "unix":
		u.Path = u.Host + u.Path
		u.Host = ""
	}

	return u, nil
}

func GetNick(user *User, net *Network) string {
	if net != nil && net.Nick != "" {
		return net.Nick
	}
	if user.Nick != "" {
		return user.Nick
	}
	return user.Username
}

func GetUsername(user *User, net *Network) string {
	if net != nil && net.Username != "" {
		return net.Username
	}
	return GetNick(user, net)
}

func GetRealname(user *User, net *Network) string {
	if net != nil && net.Realname != "" {
		return net.Realname
	}
	if user.Realname != "" {
		return user.Realname
	}
	return GetNick(user, net)
}

func GetAwayMessage(user *User, net *Network) string {
	if net != nil && net.AwayMessage != "" {
		return net.AwayMessage
	}
	if user != nil {
		return user.AwayMessage
	}
	return ""
}

func GetAwayDelay(user *User, net *Network) int {
	if net != nil && net.AwayDelay >= 0 {
		return net.AwayDelay
	}
	if user != nil && user.AwayDelay > 0 {
		return user.AwayDelay
	}
	return 0
}

func GetAwayNick(user *User, net *Network) string {
	if net != nil && net.AwayNick != "" {
		return net.AwayNick
	}
	if user != nil {
		return user.AwayNick
	}
	return ""
}

func GetBuffextras(user *User, net *Network) bool {
	if net != nil && net.Buffextras != nil {
		return *net.Buffextras
	}
	if user != nil {
		return user.Buffextras
	}
	return false
}

type MessageFilter int

const (
	// TODO: use customizable user defaults for FilterDefault
	FilterDefault MessageFilter = iota
	FilterNone
	FilterHighlight
	FilterMessage
)

type Channel struct {
	ID   int64
	Name string
	Key  string

	Detached              bool
	DetachedInternalMsgID string

	RelayDetached MessageFilter
	ReattachOn    MessageFilter
	DetachAfter   time.Duration
	DetachOn      MessageFilter
}

// PluginData kinds (must match plugin.KindData and plugin.KindSetting).
const (
	PluginDataKindData    = "data"
	PluginDataKindSetting = "setting"
)

// PluginData is a key-value pair owned by a plugin for a user, optionally
// scoped to one of the user's networks (NetworkID 0 means user-wide).
type PluginData struct {
	Plugin    string
	NetworkID int64
	Kind      string // PluginDataKindData or PluginDataKindSetting
	Key       string
	Value     string
}

type DeviceCertificate struct {
	ID          int64
	Label       string
	Fingerprint []byte // SHA-512 hash
	LastUsed    time.Time
	LastIP      string
}

func (cert *DeviceCertificate) MarkUsed(addr net.Addr) {
	cert.LastUsed = time.Now()
	switch a := addr.(type) {
	case *net.TCPAddr:
		cert.LastIP = a.IP.String()
	case *net.UDPAddr:
		cert.LastIP = a.IP.String()
	default:
		cert.LastIP = ""
	}
}

type DeliveryReceipt struct {
	ID            int64
	Target        string // channel or nick
	Client        string
	InternalMsgID string
}

type ReadReceipt struct {
	ID        int64
	Target    string // channel or nick
	Timestamp time.Time
}

type WebPushConfig struct {
	ID        int64
	VAPIDKeys struct {
		Public, Private string
	}
}

type WebPushSubscription struct {
	ID                   int64
	Endpoint             string
	CreatedAt, UpdatedAt time.Time // read-only

	Keys struct {
		Auth   string
		P256DH string
		VAPID  string
	}
}

type MessageTarget struct {
	ID      int64
	Target  string
	Pinned  bool
	Muted   bool
	Blocked bool
}

func toNullString(s string) sql.NullString {
	return sql.NullString{
		String: s,
		Valid:  s != "",
	}
}

func toNullTime(t time.Time) sql.NullTime {
	return sql.NullTime{
		Time:  t,
		Valid: !t.IsZero(),
	}
}

// DebugTarget is a persisted per-user (and optionally per-network) debug
// logging target. An empty Network means all of the user's networks.
type DebugTarget struct {
	Username string
	Network  string
}

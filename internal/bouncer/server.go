package bouncer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/SherClockHolmes/webpush-go"
	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/auth"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/fileupload"
	"github.com/klppl/nubbe/identd"
	"github.com/klppl/nubbe/logging"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/plugin"
)

var (
	retryConnectMinDelay = time.Minute
	retryConnectMaxDelay = 10 * time.Minute
	retryConnectJitter   = time.Minute
	// engineRetryDelay is how often a network retries while nubbe-engine
	// isn't running, typically because it is restarting. Clients hear about
	// it only once that has lasted engineUnavailableGrace.
	engineRetryDelay               = 2 * time.Second
	engineUnavailableGrace         = 30 * time.Second
	connectTimeout                 = 15 * time.Second
	engineCloseTimeout             = 10 * time.Second
	engineGapNoticeWindow          = 15 * time.Minute
	writeTimeout                   = 10 * time.Second
	backlogTimeout                 = 10 * time.Second
	handleDownstreamMessageTimeout = 10 * time.Second
	downstreamRegisterTimeout      = 30 * time.Second
	webpushCheckSubscriptionDelay  = 24 * time.Hour
	webpushPruneSubscriptionDelay  = 30 * 24 * time.Hour
	chatHistoryLimit               = 1000
	backlogLimit                   = 4000
)

// Defaults of the upstream liveness check: a PING after two minutes without
// a line from the server, and a reconnect if nothing arrives for one more
// minute.
const (
	upstreamPingInterval = 2 * time.Minute
	upstreamPingTimeout  = time.Minute
)

// upstreamQueueSize is the number of lines queued for an IRC server before
// the user goroutine waits: a paste of this many lines is paced out by the
// upstream-flood token bucket without blocking other networks or clients.
const upstreamQueueSize = 512

// engineQuitMessage is the QUIT message nubbe-engine sends when nubbed ends
// a session (network stopped, deleted or reconnected).
const engineQuitMessage = "Connection closed"

var errWebPushSubscriptionExpired = errors.New("web push subscription expired")

var errWebPushToInternalIP = errors.New("cannot connect to internal IP address")

var webPushHTTPClient webpush.HTTPClient = buildWebPushHTTPClient()

type int64Gauge struct {
	v int64 // atomic
}

func (g *int64Gauge) Add(delta int64) {
	atomic.AddInt64(&g.v, delta)
}

func (g *int64Gauge) Value() int64 {
	return atomic.LoadInt64(&g.v)
}

func (g *int64Gauge) Float64() float64 {
	return float64(g.Value())
}

type retryListener struct {
	net.Listener
	Logger *slog.Logger

	delay time.Duration
}

func NewRetryListener(ln net.Listener) net.Listener {
	return &retryListener{Listener: ln}
}

func (ln *retryListener) Accept() (net.Conn, error) {
	for {
		conn, err := ln.Listener.Accept()
		if ne, ok := err.(net.Error); ok && ne.Temporary() {
			if ln.delay == 0 {
				ln.delay = 5 * time.Millisecond
			} else {
				ln.delay *= 2
			}
			if max := 1 * time.Second; ln.delay > max {
				ln.delay = max
			}
			if ln.Logger != nil {
				ln.Logger.Warn("accept error, retrying", "delay", ln.delay, "err", err)
			}
			time.Sleep(ln.delay)
		} else {
			ln.delay = 0
			return conn, err
		}
	}
}

type Config struct {
	config.BasicServer

	IconPath     string
	IconURL      string
	MOTD         string
	Auth         *auth.Authenticator
	FileUploader fileupload.Uploader
}

type Server struct {
	// Logger is the root daemon logger. Logging, if set, is the pipeline
	// backing it, used for runtime level and debug target changes.
	Logger          *slog.Logger
	Logging         *logging.Logging      // can be nil
	Identd          *identd.Identd        // can be nil
	MetricsRegistry prometheus.Registerer // can be nil

	engineVersionOnce sync.Once

	config atomic.Value // *Config
	db     database.Database

	// upstreamPingInterval and upstreamPingTimeout configure the upstream
	// liveness check, see upstreamConn.watchLiveness. Tests shorten them
	// before Start.
	upstreamPingInterval, upstreamPingTimeout time.Duration
	stopWG                                    sync.WaitGroup
	stopCh                                    chan struct{}

	lock          sync.Mutex
	listeners     map[net.Listener]struct{}
	listenAddrs   []string
	tlsConfigured bool
	users         map[string]*user
	// creatingUsers reserves the names of users being written to the DB by
	// createUser.
	creatingUsers map[string]struct{}
	// shutdown is set (under lock) by Shutdown. It is atomic so that user
	// goroutines can read it without taking lock.
	shutdown atomic.Bool
	// crashedUsers holds the names of users whose goroutine panicked. They
	// are loaded again on their next login.
	crashedUsers map[string]struct{}

	// sessionMu serializes session revocation and enabled-admin removal.
	sessionMu         sync.Mutex
	deletingUsers     map[int64]struct{}
	sessionGeneration uint64
	browserSessions   adminapi.BrowserSessionRegistry
	inspector         trafficInspector
	sessionAccounts   map[int64]uint64

	metrics struct {
		downstreams int64Gauge
		upstreams   int64Gauge

		upstreamOutMessagesTotal   prometheus.Counter
		upstreamInMessagesTotal    prometheus.Counter
		downstreamOutMessagesTotal prometheus.Counter
		downstreamInMessagesTotal  prometheus.Counter

		upstreamConnectErrorsTotal prometheus.Counter
		workerPanicsTotal          prometheus.Counter
	}

	webPush           *database.WebPushConfig
	plugins           atomic.Pointer[plugin.Manager]
	pluginMu          sync.Mutex
	debugTargetMu     sync.Mutex
	pluginStarted     bool
	filePlugins       []plugin.PluginConfig
	settingsMu        sync.Mutex
	fileConfig        *Config
	settingsOverrides map[string]string
	pluginData        *pluginDataCache
	pluginMetrics     pluginMetrics
	connLimiter       *connLimiter
	// pluginCtx is cancelled on shutdown, see plugin.Initializer.
	pluginCtx    context.Context
	pluginCancel context.CancelFunc

	startedAt time.Time // immutable
}

// SetLogging makes the server log through l. It must be called before Start.
func (s *Server) SetLogging(l *logging.Logging) {
	s.Logging = l
	s.Logger = l.Logger()
}

func NewServer(db database.Database) *Server {
	srv := &Server{
		Logger:    slog.New(slog.NewTextHandler(log.Writer(), &slog.HandlerOptions{Level: slog.LevelDebug})),
		db:        db,
		listeners: make(map[net.Listener]struct{}),
		users:     make(map[string]*user),
		stopCh:    make(chan struct{}),
		startedAt: time.Now(),

		upstreamPingInterval: upstreamPingInterval,
		upstreamPingTimeout:  upstreamPingTimeout,
	}
	srv.pluginData = newPluginDataCache(db)
	srv.connLimiter = newConnLimiter()
	srv.pluginCtx, srv.pluginCancel = context.WithCancel(context.Background())
	srv.config.Store(&Config{
		BasicServer: config.BasicServer{
			Hostname:            "localhost",
			MaxUserNetworks:     -1,
			UpstreamInsecure:    config.UpstreamInsecureAllow,
			MaxUnauthConnsPerIP: config.DefaultMaxUnauthConnsPerIP,
			MaxConnRatePerIP:    config.DefaultMaxConnRatePerIP,
			UpstreamFloodDelay:  config.DefaultUpstreamFloodDelay,
			UpstreamFloodBurst:  config.DefaultUpstreamFloodBurst,
		},
		Auth: auth.NewInternal(),
	})
	return srv
}

func (s *Server) prefix() *irc.Prefix {
	return &irc.Prefix{Name: s.Config().Hostname}
}

func (s *Server) Config() *Config {
	return s.config.Load().(*Config)
}

func (s *Server) SetConfig(cfg *Config) {
	s.config.Store(cfg)
}

// SetListeners records the configured listener URIs for read-only reporting via
// the administration API.
func (s *Server) SetListeners(addrs []string) {
	s.lock.Lock()
	s.listenAddrs = append([]string(nil), addrs...)
	s.lock.Unlock()
}

// SetTLSConfigured records whether a certificate is configured, without exposing its paths.
func (s *Server) SetTLSConfigured(configured bool) {
	s.lock.Lock()
	s.tlsConfigured = configured
	s.lock.Unlock()
}

func (s *Server) Start() error {
	s.registerMetrics()

	if err := s.loadWebPushConfig(context.TODO()); err != nil {
		return err
	}

	users, err := s.db.ListUsers(context.TODO())
	if err != nil {
		return err
	}

	if cfg := s.Config().MsgStore; cfg.Driver == msgstore.DriverFS {
		if err := msgstore.MigrateFSHistory(context.TODO(), cfg.Source, s.db, users, s.Logger); err != nil {
			return fmt.Errorf("migrate filesystem history: %w", err)
		}
	}

	s.warnInsecureNetworks(context.TODO(), users)

	if err := s.loadDebugTargets(context.TODO()); err != nil {
		return err
	}

	if err := s.startPlugins(); err != nil {
		return err
	}

	s.lock.Lock()
	for i := range users {
		s.addUserLocked(&users[i])
	}
	s.lock.Unlock()

	s.stopWG.Add(1)
	go func() {
		defer s.stopWG.Done()
		s.disableInactiveUsersLoop()
	}()

	s.stopWG.Add(1)
	go func() {
		defer s.stopWG.Done()
		s.messageExpiryLoop()
	}()

	s.stopWG.Go(s.uploadExpiryLoop)

	return nil
}

func (s *Server) registerMetrics() {
	factory := promauto.With(s.MetricsRegistry)

	factory.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "nubbe_users_active",
		Help: "Current number of active users",
	}, func() float64 {
		s.lock.Lock()
		n := len(s.users)
		s.lock.Unlock()
		return float64(n)
	})

	factory.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "nubbe_downstreams_active",
		Help: "Current number of downstream connections",
	}, s.metrics.downstreams.Float64)

	factory.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "nubbe_upstreams_active",
		Help: "Current number of upstream connections",
	}, s.metrics.upstreams.Float64)

	s.metrics.upstreamOutMessagesTotal = factory.NewCounter(prometheus.CounterOpts{
		Name: "nubbe_upstream_out_messages_total",
		Help: "Total number of outgoing messages sent to upstream servers",
	})

	s.metrics.upstreamInMessagesTotal = factory.NewCounter(prometheus.CounterOpts{
		Name: "nubbe_upstream_in_messages_total",
		Help: "Total number of incoming messages received from upstream servers",
	})

	s.metrics.downstreamOutMessagesTotal = factory.NewCounter(prometheus.CounterOpts{
		Name: "nubbe_downstream_out_messages_total",
		Help: "Total number of outgoing messages sent to downstream clients",
	})

	s.metrics.downstreamInMessagesTotal = factory.NewCounter(prometheus.CounterOpts{
		Name: "nubbe_downstream_in_messages_total",
		Help: "Total number of incoming messages received from downstream clients",
	})

	s.metrics.upstreamConnectErrorsTotal = factory.NewCounter(prometheus.CounterOpts{
		Name: "nubbe_upstream_connect_errors_total",
		Help: "Total number of upstream connection errors",
	})

	s.metrics.workerPanicsTotal = factory.NewCounter(prometheus.CounterOpts{
		Name: "nubbe_worker_panics_total",
		Help: "Total number of panics in worker goroutines",
	})
}

func (s *Server) loadWebPushConfig(ctx context.Context) error {
	configs, err := s.db.ListWebPushConfigs(ctx)
	if err != nil {
		return fmt.Errorf("failed to list Web push configs: %v", err)
	}

	if len(configs) > 1 {
		return fmt.Errorf("expected zero or one Web push config, got %v", len(configs))
	} else if len(configs) == 1 {
		s.webPush = &configs[0]
		return nil
	}

	s.Logger.Info("generating Web push VAPID key pair")
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return fmt.Errorf("failed to generate Web push VAPID key pair: %v", err)
	}

	config := new(database.WebPushConfig)
	config.VAPIDKeys.Public = pub
	config.VAPIDKeys.Private = priv
	if err := s.db.StoreWebPushConfig(ctx, config); err != nil {
		return fmt.Errorf("failed to store Web push config: %v", err)
	}

	s.webPush = config
	return nil
}

func (s *Server) sendWebPush(ctx context.Context, sub *webpush.Subscription, vapidPubKey string, msg *irc.Message) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var urgency webpush.Urgency
	switch msg.Command {
	case "PRIVMSG", "NOTICE", "INVITE":
		urgency = webpush.UrgencyHigh
	default:
		urgency = webpush.UrgencyNormal
	}

	options := webpush.Options{
		HTTPClient:      webPushHTTPClient,
		VAPIDPublicKey:  s.webPush.VAPIDKeys.Public,
		VAPIDPrivateKey: s.webPush.VAPIDKeys.Private,
		Subscriber:      "https://soju.im",
		TTL:             7 * 24 * 60 * 60, // seconds
		Urgency:         urgency,
		RecordSize:      2048,
	}

	if vapidPubKey != options.VAPIDPublicKey {
		return fmt.Errorf("unknown VAPID public key %q", vapidPubKey)
	}

	payload := []byte(msg.String())
	resp, err := webpush.SendNotificationWithContext(ctx, payload, sub, &options)
	if err != nil {
		return err
	}
	resp.Body.Close()

	// 404 means the subscription has expired as per RFC 8030 section 7.3
	if resp.StatusCode == http.StatusNotFound {
		return errWebPushSubscriptionExpired
	} else if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP error: %v", resp.Status)
	}

	return nil
}

// isShuttingDown reports whether Shutdown has been called.
func (s *Server) isShuttingDown() bool {
	return s.shutdown.Load()
}

func (s *Server) Shutdown() {
	s.Logger.Info("shutting down server")

	close(s.stopCh)
	s.pluginMu.Lock()
	s.pluginCancel()
	s.pluginMu.Unlock()

	s.lock.Lock()
	s.shutdown.Store(true)
	for ln := range s.listeners {
		if err := ln.Close(); err != nil {
			s.Logger.Error("failed to stop listener", "err", err)
		}
	}
	users := make([]*user, 0, len(s.users))
	for _, u := range s.users {
		users = append(users, u)
	}
	s.lock.Unlock()

	// Send outside the lock: a user goroutine may need it to drain its
	// queue (e.g. getUser from a plugin host call).
	for _, u := range users {
		// Leave nubbe-engine sessions running for the next nubbed process
		u.sendEvent(eventStop{detach: true})
	}

	s.Logger.Info("waiting for users to finish")
	s.stopWG.Wait()

	if err := s.db.Close(); err != nil {
		s.Logger.Error("failed to close DB", "err", err)
	}
}

// createUser stores a new user and starts it. The name is reserved while
// the user is written to the database, so that s.lock isn't held across the
// write and two concurrent calls can't both create the same user.
func (s *Server) createUser(ctx context.Context, user *database.User) (*user, error) {
	s.lock.Lock()
	_, exists := s.users[user.Username]
	_, creating := s.creatingUsers[user.Username]
	if exists || creating {
		s.lock.Unlock()
		return nil, fmt.Errorf("user %q already exists", user.Username)
	}
	if s.creatingUsers == nil {
		s.creatingUsers = make(map[string]struct{})
	}
	s.creatingUsers[user.Username] = struct{}{}
	s.lock.Unlock()

	err := s.db.StoreUser(ctx, user)

	s.lock.Lock()
	defer s.lock.Unlock()
	delete(s.creatingUsers, user.Username)
	if err != nil {
		return nil, fmt.Errorf("could not create user in db: %v", err)
	}
	if s.shutdown.Load() {
		// Shutdown has already stopped the running users: don't start one
		// it would not wait for. The user is loaded on the next start.
		return nil, fmt.Errorf("could not start user %q: the server is shutting down", user.Username)
	}
	return s.addUserLocked(user), nil
}

// forEachUser calls f for each loaded user. f runs without s.lock held, so
// it may block on a user goroutine (which may itself need s.lock).
func (s *Server) forEachUser(f func(*user)) {
	s.lock.Lock()
	users := make([]*user, 0, len(s.users))
	for _, u := range s.users {
		users = append(users, u)
	}
	s.lock.Unlock()

	for _, u := range users {
		f(u)
	}
}

func (s *Server) getUser(name string) *user {
	s.lock.Lock()
	u := s.users[name]
	s.lock.Unlock()
	return u
}

func (s *Server) addUserLocked(user *database.User) *user {
	s.Logger.Info("starting bouncer for user", "user", user.Username)
	u := newUser(s, user)
	s.users[u.Username] = u

	s.stopWG.Add(1)

	go func() {
		defer func() {
			crashed := false
			if err := recover(); err != nil {
				s.Logger.Error("panic serving user", "user", user.Username, "err", err, "stack", string(debug.Stack()))
				s.metrics.workerPanicsTotal.Inc()
				// Nobody handles this user's events any more: drop its
				// clients and upstream connections instead of leaking
				// them. nubbe-engine sessions stay detached, so the
				// reloaded user resumes them.
				u.abort()
				crashed = true
			}

			s.lock.Lock()
			if s.users[u.Username] == u {
				delete(s.users, u.Username)
			}
			if crashed {
				if s.crashedUsers == nil {
					s.crashedUsers = make(map[string]struct{})
				}
				s.crashedUsers[u.Username] = struct{}{}
			}
			s.lock.Unlock()

			s.stopWG.Done()
		}()

		u.run()
	}()

	return u
}

var lastDownstreamID uint64

func (s *Server) serveConn(ic ircConn) {
	defer func() {
		if err := recover(); err != nil {
			s.Logger.Error("panic serving downstream", "remote", ic.RemoteAddr().String(), "err", err, "stack", string(debug.Stack()))
		}
	}()

	shutdown := s.shutdown.Load()

	s.metrics.downstreams.Add(1)
	defer s.metrics.downstreams.Add(-1)

	id := atomic.AddUint64(&lastDownstreamID, 1)
	dc := newDownstreamConn(s, ic, id)
	defer dc.Shutdown(context.TODO())

	if shutdown {
		dc.SendMessage(context.TODO(), &irc.Message{
			Command: "ERROR",
			Params:  []string{"Server is shutting down"},
		})
		return
	}

	cfg := s.Config()
	releaseConnLimit, ok := s.connLimiter.acquire(ic.RemoteAddr(), cfg.MaxUnauthConnsPerIP, cfg.MaxConnRatePerIP)
	if !ok {
		dc.logger.Debug("connection refused: too many connections from this address")
		dc.SendMessage(context.TODO(), &irc.Message{
			Command: "ERROR",
			Params:  []string{"Too many connections from your address, try again later"},
		})
		return
	}
	// Released early once registered, see below
	defer releaseConnLimit()

	if !s.dispatchConnectionAttempt(context.TODO(), ic.RemoteAddr()) {
		dc.logger.Info("connection refused by plugin")
		dc.SendMessage(context.TODO(), &irc.Message{
			Command: "ERROR",
			Params:  []string{"Connection refused"},
		})
		return
	}

	err := dc.runUntilRegistered()
	releaseConnLimit()
	if err != nil {
		if !errors.Is(err, io.EOF) {
			dc.logger.Info("connection error", "err", err)
		}
		return
	}

	user, err := s.getOrCreateUser(context.TODO(), dc.registration.authUsername)
	if err != nil {
		dc.logger.Error("failed to get/create user", "err", err)
		dc.SendMessage(context.TODO(), &irc.Message{
			Command: "ERROR",
			Params:  []string{"Internal server error"},
		})
		return
	}

	admitted := make(chan bool, 1)
	if !user.sendEvent(eventDownstreamConnected{dc: dc, admitted: admitted}) {
		dc.SendMessage(context.TODO(), &irc.Message{
			Command: "ERROR",
			Params:  []string{"Internal server error"},
		})
		return
	}
	select {
	case ok := <-admitted:
		if !ok {
			return // Deferred shutdown flushes the rejection.
		}
	case <-user.done:
		return
	}
	if err := dc.readMessages(user); err != nil {
		dc.logger.Info("connection error", "err", err)
	}
	user.sendEvent(eventDownstreamDisconnected{dc})
}

func (s *Server) getOrCreateUser(ctx context.Context, username string) (*user, error) {
	user := s.getUser(username)
	if user != nil {
		return user, nil
	}

	if record, err := s.db.GetUser(ctx, username); err == nil {
		if u := s.reloadCrashedUser(ctx, record); u != nil {
			return u, nil
		}
		return nil, fmt.Errorf("user %q exists in the DB but hasn't been loaded by the bouncer -- a restart may help", username)
	}

	if !s.Config().EnableUsersOnAuth {
		return nil, fmt.Errorf("cannot find user %q in the DB", username)
	}

	// Can't find the user in the DB -- try to create it
	record := database.NewUser(username)
	user, err := s.createUser(ctx, record)
	if err != nil {
		return nil, fmt.Errorf("failed to automatically create user %q after successful authentication: %v", username, err)
	}
	return user, nil
}

// reloadCrashedUser starts the user goroutine again for a user whose
// previous goroutine panicked. It returns nil if the user did not crash or
// the server is shutting down.
func (s *Server) reloadCrashedUser(ctx context.Context, record *database.User) *user {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if _, deleting := s.deletingUsers[record.ID]; deleting {
		return nil
	}
	current, err := s.db.GetUser(ctx, record.Username)
	if err != nil || current.ID != record.ID || !current.CreatedAt.Equal(record.CreatedAt) {
		return nil
	}
	record = current
	s.lock.Lock()
	defer s.lock.Unlock()

	if u := s.users[record.Username]; u != nil {
		return u
	}
	if _, ok := s.crashedUsers[record.Username]; !ok || s.shutdown.Load() {
		return nil
	}
	delete(s.crashedUsers, record.Username)
	s.Logger.Info("reloading user after a crash", "user", record.Username)
	return s.addUserLocked(record)
}

func (s *Server) serveConnAdmin(ic ircConn) {
	defer func() {
		if err := recover(); err != nil {
			s.Logger.Error("panic serving admin client", "remote", ic.RemoteAddr().String(), "err", err, "stack", string(debug.Stack()))
		}
	}()

	shutdown := s.shutdown.Load()

	ctx := context.TODO()
	remoteAddr := ic.RemoteAddr().String()
	logger := s.Logger.With("component", "admin", "remote", remoteAddr)
	c := newConn(s, ic, &connOptions{Logger: logger})
	defer c.Close()

	if shutdown {
		c.SendMessage(ctx, &irc.Message{
			Command: "ERROR",
			Params:  []string{"Server is shutting down"},
		})
		return
	}
	for {
		msg, err := c.ReadMessage()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			logger.Warn("failed to read IRC command", "err", err)
			break
		}
		switch msg.Command {
		case "CAP", "NICK", "USER", "PASS":
			// Ensure regular IRC clients cannot connect. This is important to
			// e.g. prevent unprivileged nubbe users from connecting to the
			// admin socket.
			c.SendMessage(ctx, &irc.Message{
				Command: "ERROR",
				Params:  []string{"This is not a regular IRC server"},
			})
			return
		case "BOUNCERSERV":
			if len(msg.Params) < 1 {
				c.SendMessage(ctx, &irc.Message{
					Command: irc.ERR_NEEDMOREPARAMS,
					Params: []string{
						"*",
						msg.Command,
						"Not enough parameters",
					},
				})
				break
			}
			err := handleServicePRIVMSG(&serviceContext{
				Context: adminapi.WithAuditActor(ctx, adminapi.AuditActor{Surface: "unix", Name: "operator"}),
				srv:     s,
				admin:   true,
				print: func(text string) {
					c.SendMessage(ctx, &irc.Message{
						Prefix:  s.prefix(),
						Command: "PRIVMSG",
						Params:  []string{"*", text},
					})
				},
			}, msg.Params[0])
			if err != nil {
				c.SendMessage(ctx, &irc.Message{
					Prefix:  s.prefix(),
					Command: "FAIL",
					Params:  []string{msg.Command, err.Error()},
				})
			} else {
				c.SendMessage(ctx, &irc.Message{
					Prefix:  s.prefix(),
					Command: msg.Command,
					Params:  []string{"OK"},
				})
			}
		default:
			c.SendMessage(ctx, &irc.Message{
				Prefix:  s.prefix(),
				Command: irc.ERR_UNKNOWNCOMMAND,
				Params: []string{
					"*",
					msg.Command,
					"Unknown command",
				},
			})
		}
	}
}

func (s *Server) serve(ln net.Listener, serveConn func(ircConn)) error {
	ln = &retryListener{
		Listener: ln,
		Logger:   s.Logger.With("component", "listener", "addr", ln.Addr().String()),
	}

	s.lock.Lock()
	s.listeners[ln] = struct{}{}
	s.lock.Unlock()

	s.stopWG.Add(1)

	defer func() {
		s.lock.Lock()
		delete(s.listeners, ln)
		s.lock.Unlock()

		s.stopWG.Done()
	}()

	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		} else if err != nil {
			return fmt.Errorf("failed to accept connection: %v", err)
		}

		go serveConn(newNetIRCConn(conn))
	}
}

func (s *Server) Serve(ln net.Listener) error {
	return s.serve(ln, s.serveConn)
}

func (s *Server) ServeAdmin(ln net.Listener) error {
	return s.serve(ln, s.serveConnAdmin)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{
		Subprotocols:   []string{"text.ircv3.net"}, // non-compliant, fight me
		OriginPatterns: s.Config().HTTPOrigins,
	})
	if err != nil {
		s.Logger.Warn("failed to serve HTTP connection", "err", err)
		return
	}

	// TODO: accept proxy depending on AcceptProxyUnix
	acceptProxy := false
	if host, _, err := net.SplitHostPort(req.RemoteAddr); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			acceptProxy = s.Config().AcceptProxyIPs.Contains(ip)
		}
	}

	s.serveConn(newWebsocketIRCConn(conn, req, acceptProxy))
}

type ServerStats struct {
	Users       int
	Downstreams int64
	Upstreams   int64
}

func (s *Server) Stats() *ServerStats {
	var stats ServerStats
	s.lock.Lock()
	stats.Users = len(s.users)
	s.lock.Unlock()
	stats.Downstreams = s.metrics.downstreams.Value()
	stats.Upstreams = s.metrics.upstreams.Value()
	return &stats
}

func (s *Server) disableInactiveUsersLoop() {
	ticker := time.NewTicker(4 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
		}

		if err := s.disableInactiveUsers(context.TODO()); err != nil {
			s.Logger.Error("failed to disable inactive users", "err", err)
		}
	}
}

// messageExpiryLoop deletes expired messages if called, and then runs a loop
// that deletes expired messages every 24 hours.
func (s *Server) messageExpiryLoop() {
	s.pruneAudit()
	if err := s.deleteExpiredMessages(context.TODO()); err != nil {
		s.Logger.Error("failed to delete expired messages", "err", err)
	}

	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
		}

		s.pruneAudit()
		if err := s.deleteExpiredMessages(context.TODO()); err != nil {
			s.Logger.Error("failed to delete expired messages", "err", err)
		}
	}
}

func (s *Server) disableInactiveUsers(ctx context.Context) error {
	delay := s.Config().DisableInactiveUsersDelay
	if delay == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	usernames, err := s.db.ListInactiveUsernames(ctx, time.Now().Add(-delay))
	if err != nil {
		return fmt.Errorf("failed to list inactive users: %v", err)
	} else if len(usernames) == 0 {
		return nil
	}

	// Filter out users with active downstream connections
	var users []*user
	s.lock.Lock()
	for _, username := range usernames {
		u := s.users[username]
		if u == nil {
			// Deleted since the query ran
			continue
		}

		if n := u.numDownstreamConns.Load(); n > 0 {
			continue
		}

		users = append(users, u)
	}
	s.lock.Unlock()

	if len(users) == 0 {
		return nil
	}

	s.Logger.Info("found inactive users", "count", len(users))
	// Go through the admin service so the same rules apply as for manual
	// changes; in particular the last enabled admin is never disabled.
	svc := s.AdminService()
	disabled := false
	for _, u := range users {
		err := svc.UpdateUser(ctx, u.Username, adminapi.UserParams{Enabled: &disabled})
		if errors.Is(err, adminapi.ErrInvalid) {
			s.Logger.Warn("not disabling inactive user", "user", u.Username, "err", err)
			continue
		} else if err != nil {
			return fmt.Errorf("failed to disable inactive user %q: %w", u.Username, err)
		}
		s.Logger.Info("disabled inactive user", "user", u.Username)
	}

	return nil
}

func (s *Server) deleteExpiredMessages(ctx context.Context) error {
	messageExpiry := s.Config().MessageExpiry
	if messageExpiry == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	before := time.Now().Add(-messageExpiry)

	switch s.Config().MsgStore.Driver {
	case msgstore.DriverDB:
		if err := s.db.DeleteMessagesBefore(ctx, before); err != nil {
			return fmt.Errorf("failed to delete expired messages from db: %w", err)
		}
	case msgstore.DriverFS:
		if err := msgstore.DeleteMessagesBefore(msgstore.FSHistoryRoot(s.Config().MsgStore.Source), before); err != nil {
			if errors.Is(err, msgstore.ErrCleanup) {
				s.Logger.Error("failed to cleanup empty message store directories", "err", err)
				break
			}
			return fmt.Errorf("failed to delete expired messages from disk: %w", err)
		}
	}

	return nil
}

func buildWebPushHTTPClient() *http.Client {
	// this is a dialer that can only connect to external IP addresses
	dialer := &net.Dialer{
		Control: func(network, address string, c syscall.RawConn) error {
			ip, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			parsedIP, err := netip.ParseAddr(ip)
			if err != nil {
				return err
			}
			if isInternalIP(parsedIP) {
				return errWebPushToInternalIP
			}
			return nil
		},
	}

	return &http.Client{
		Transport: &userAgentHTTPTransport{
			userAgent: "nubbe",
			transport: http.Transport{
				DialContext: dialer.DialContext,
			},
		},
	}
}

func isInternalIP(ip netip.Addr) bool {
	return ip.IsLoopback() || // localhost, e.g. 127.0.0.1 and ::1
		ip.IsUnspecified() || // 0.0.0.0 and ::0 redirect to localhost on Linux
		ip.IsMulticast() ||
		ip.IsPrivate() || // e.g. 192.168.0.1
		ip.IsLinkLocalUnicast() // e.g. 169.254.169.254
}

type userAgentHTTPTransport struct {
	userAgent string
	transport http.Transport
}

func (ua *userAgentHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req.Header.Set("User-Agent", ua.userAgent)
	return ua.transport.RoundTrip(req)
}

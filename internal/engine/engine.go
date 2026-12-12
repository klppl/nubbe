// Package engine holds IRC upstream connections across bouncer restarts.
package engine

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/internal/upstreamproxy"
)

const (
	DefaultBufferLines = 20000
	DefaultBufferBytes = 8 << 20
	// DefaultBufferTotalBytes is the engine-wide budget for the buffers of
	// all detached sessions.
	DefaultBufferTotalBytes = 64 << 20
	DefaultMaxDetach        = 24 * time.Hour
	// DefaultPingInterval and DefaultPingTimeout configure the liveness
	// check: a PING after this long without a line from the server, and
	// the connection is closed if nothing arrives within the timeout.
	DefaultPingInterval = 2 * time.Minute
	DefaultPingTimeout  = time.Minute
	// dialTimeout is shorter than engineproto.Client's default 30s reply
	// timeout, so a slow dial fails here before nubbed gives up on the
	// request and leaves a fresh session to be detached unregistered.
	dialTimeout   = 20 * time.Second
	closeTimeout  = 5 * time.Second
	streamTimeout = 60 * time.Second
)

// Options configure an Engine. Zero buffer limits mean the defaults.
type Options struct {
	Version     string // engine build version reported to clients
	BufferLines int
	BufferBytes int
	// BufferTotalBytes caps the buffers of all detached sessions together:
	// past it, the largest buffer overflows. Negative means no cap.
	BufferTotalBytes int
	MaxDetach        time.Duration
	// PingInterval and PingTimeout configure the upstream liveness check.
	// Zero means the defaults; a negative PingInterval disables it.
	PingInterval time.Duration
	PingTimeout  time.Duration
	// AllowedUIDs are user IDs, besides the engine's own, allowed to
	// connect to the socket.
	AllowedUIDs []int
	// BufferDir enables buffer persistence: detached sessions write their
	// buffer to a file there, see persist.go. BufferSync is how often
	// written files are synced to disk; zero syncs after every line.
	BufferDir  string
	BufferSync time.Duration
	Logger     *slog.Logger
	Now        func() time.Time
}

// Listen creates a private Unix socket, replacing a stale socket if present.
// Call it during startup, before other goroutines may create files, because
// the umask used to secure the socket at bind time is process-wide.
func Listen(path string) (*net.UnixListener, error) {
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is not a Unix socket", path)
		}
		probe, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			probe.Close()
			return nil, fmt.Errorf("engine socket %s is already in use", path)
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}

	mask := setUmask(0o177)
	defer setUmask(mask)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	return listener, nil
}

type Engine struct {
	// config holds the current Options, replaced as a whole by Reconfigure.
	config atomic.Pointer[config]
	// reconfigMu serializes Reconfigure, and guards persist against it
	// while Serve sets it.
	reconfigMu sync.Mutex
	// uid is the engine's user ID, always allowed to connect.
	uid        int
	mu         sync.Mutex
	sessions   map[string]*session
	operations map[string]*operation
	counters   counters
	// buffered is the sum of the detached sessions' bufferBytes.
	buffered atomic.Int64
	// trimMu serializes enforceBufferTotal.
	trimMu sync.Mutex
	// persist is set by Serve when Options.BufferDir is set.
	persist *persister
}

// operation serializes dial, attach, expiry and close for a single ID.
type operation struct {
	mu    sync.Mutex
	users int
}

// config is an immutable snapshot of the engine's Options.
type config struct {
	Options
	// changed is closed when Reconfigure replaces this snapshot.
	changed chan struct{}
}

func New(options Options) *Engine {
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	e := &Engine{
		uid:        os.Getuid(),
		sessions:   make(map[string]*session),
		operations: make(map[string]*operation),
	}
	e.config.Store(newConfig(options))
	return e
}

// opts returns the current options. Callers must not modify them.
func (e *Engine) opts() *config {
	return e.config.Load()
}

func newConfig(options Options) *config {
	options.AllowedUIDs = slices.Clone(options.AllowedUIDs)
	if options.BufferLines <= 0 {
		options.BufferLines = DefaultBufferLines
	}
	if options.BufferBytes <= 0 {
		options.BufferBytes = DefaultBufferBytes
	}
	if options.BufferTotalBytes == 0 {
		options.BufferTotalBytes = DefaultBufferTotalBytes
	}
	if options.PingInterval == 0 {
		options.PingInterval = DefaultPingInterval
	}
	if options.PingTimeout <= 0 {
		options.PingTimeout = DefaultPingTimeout
	}
	return &config{Options: options, changed: make(chan struct{})}
}

// Reconfigure replaces the engine's tunable options while it runs: buffer
// limits, MaxDetach, the liveness check, AllowedUIDs and BufferSync. BufferDir,
// Logger and Now cannot change and are kept. New limits apply from the next
// line buffered; a detached session that already holds more than the new
// limits overflows to a gap, as if the line that crossed them had arrived.
func (e *Engine) Reconfigure(options Options) {
	e.reconfigMu.Lock()
	defer e.reconfigMu.Unlock()
	old := e.opts()
	options.BufferDir = old.BufferDir
	options.Logger = old.Logger
	options.Now = old.Now
	next := newConfig(options)
	e.config.Store(next)
	close(old.changed)
	if e.persist != nil {
		e.persist.setSync(next.BufferSync)
	}
	for _, s := range e.allSessions() {
		s.trimBuffer()
	}
	e.enforceBufferTotal()
	next.Logger.Info("engine reconfigured",
		"buffer_lines", next.BufferLines, "buffer_bytes", next.BufferBytes, "buffer_total_bytes", next.BufferTotalBytes,
		"max_detach", next.MaxDetach, "ping_interval", next.PingInterval, "ping_timeout", next.PingTimeout,
		"buffer_sync", next.BufferSync, "allow_uids", next.AllowedUIDs)
}

// Serve accepts engine requests until the context ends or the listener fails.
// In either case it closes the listener and sends QUIT to its upstreams.
func (e *Engine) Serve(ctx context.Context, listener net.Listener) error {
	if dir := e.opts().BufferDir; dir != "" {
		e.reconfigMu.Lock()
		p, err := newPersister(dir, e.opts().BufferSync)
		if err != nil {
			e.reconfigMu.Unlock()
			listener.Close()
			return err
		}
		e.persist = p
		e.reconfigMu.Unlock()
		syncDone := make(chan struct{})
		defer close(syncDone)
		go p.syncLoop(syncDone)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	go e.expire(ctx)
	if _, err := peerUIDFD(-1); errors.Is(err, errPeerCredUnsupported) {
		e.opts().Logger.Warn("peer credentials are not supported on this platform, relying on the socket's 0600 mode")
	}

	var serveErr error
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() == nil {
				serveErr = err
			}
			break
		}
		go e.handle(ctx, conn)
	}
	cancel()
	var closing sync.WaitGroup
	deadline := time.Now().Add(closeTimeout)
	for _, s := range e.allSessions() {
		closing.Go(func() {
			s.quit("nubbe-engine shutting down", deadline)
		})
	}
	closing.Wait()
	return serveErr
}

func (e *Engine) lockOperation(id string) func() {
	e.mu.Lock()
	op := e.operations[id]
	if op == nil {
		op = &operation{}
		e.operations[id] = op
	}
	op.users++
	e.mu.Unlock()
	op.mu.Lock()
	return func() {
		op.mu.Unlock()
		e.mu.Lock()
		op.users--
		if op.users == 0 {
			delete(e.operations, id)
		}
		e.mu.Unlock()
	}
}

func (e *Engine) lookup(id string) *session {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessions[id]
}

func (e *Engine) forget(s *session) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions[s.id] == s {
		delete(e.sessions, s.id)
	}
}

func (e *Engine) allSessions() []*session {
	e.mu.Lock()
	defer e.mu.Unlock()
	all := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		all = append(all, s)
	}
	return all
}

func (e *Engine) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	defer func() {
		if err := recover(); err != nil {
			e.opts().Logger.Error("panic handling engine request", "err", err, "stack", string(debug.Stack()))
		}
	}()
	if err := e.checkPeer(conn); err != nil {
		// No reply: the peer learns nothing about the engine.
		e.opts().Logger.Warn("rejected engine connection", "err", err)
		return
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	// A stalled request gets its own deadline, independent of upstream I/O.
	conn.SetReadDeadline(time.Now().Add(dialTimeout))
	conn.SetWriteDeadline(time.Now().Add(streamTimeout))
	r := bufio.NewReader(conn)
	req, err := engineproto.ReadRequest(r)
	stop()
	if errors.Is(err, io.EOF) {
		return
	}
	if err != nil {
		replyError(conn, engineproto.Version, engineproto.CodeBadRequest, err)
		return
	}
	if !engineproto.SupportedVersion(req.Version) {
		replyError(conn, engineproto.Version, engineproto.CodeVersion, fmt.Errorf("protocol version %d, want %d to %d", req.Version, engineproto.MinVersion, engineproto.Version))
		return
	}
	// Replies echo the request's version, so an older nubbed understands
	// them.
	version := req.Version
	if version < req.MinVersion() {
		replyError(conn, version, engineproto.CodeBadRequest, fmt.Errorf("request needs protocol version %d", req.MinVersion()))
		return
	}
	switch req.Op {
	case engineproto.OpConnect:
		if req.Session == "" || req.Dial == nil || req.Dial.Addr == "" {
			replyError(conn, version, engineproto.CodeBadRequest, errors.New("connect requires a session ID and dial address"))
			return
		}
		conn.SetReadDeadline(time.Time{})
		s, st, err := e.connect(ctx, req, conn)
		if err != nil {
			code := engineproto.CodeDialFailed
			if errors.Is(err, errShuttingDown) {
				code = engineproto.CodeInternal
			}
			replyError(conn, version, code, err)
			return
		}
		s.readClient(st, r)
	case engineproto.OpClose:
		if req.Session == "" || strings.ContainsAny(req.Quit, "\r\n\x00") {
			replyError(conn, version, engineproto.CodeBadRequest, errors.New("close requires a session ID and a valid QUIT message"))
			return
		}
		unlock := e.lockOperation(req.Session)
		defer unlock()
		// A buffer saved by an earlier session or engine is not wanted any
		// more either. It is removed before the reply, so a client sees it
		// gone.
		removeFile := func() {
			if e.persist != nil {
				e.persist.remove(req.Session)
			}
		}
		s := e.lookup(req.Session)
		if s == nil {
			removeFile()
			replyError(conn, version, engineproto.CodeNotFound, errors.New("session not found"))
			return
		}
		quit := req.Quit
		if quit == "" {
			quit = "Leaving"
		}
		s.quit(quit, time.Now().Add(closeTimeout))
		removeFile()
		engineproto.WriteReply(conn, &engineproto.Reply{Version: version, OK: true})
	case engineproto.OpList:
		var infos []engineproto.SessionInfo
		for _, s := range e.allSessions() {
			if info, ok := s.info(); ok {
				infos = append(infos, info)
			}
		}
		slices.SortFunc(infos, func(a, b engineproto.SessionInfo) int {
			return strings.Compare(a.Session, b.Session)
		})
		engineproto.WriteReply(conn, &engineproto.Reply{Version: version, EngineVersion: e.opts().Version, OK: true, Sessions: infos})
	default:
		replyError(conn, version, engineproto.CodeBadRequest, fmt.Errorf("unknown operation %q", req.Op))
	}
}

func replyError(conn net.Conn, version int, code string, err error) {
	engineproto.WriteReply(conn, &engineproto.Reply{Version: version, Code: code, Error: err.Error()})
}

func (e *Engine) connect(ctx context.Context, req *engineproto.Request, conn net.Conn) (*session, *stream, error) {
	unlock := e.lockOperation(req.Session)
	defer unlock()
	fingerprint := req.Dial.Fingerprint()
	if s := e.lookup(req.Session); s != nil {
		if s.fingerprint == fingerprint {
			if st := s.attach(conn, req.Version); st != nil {
				return s, st, nil
			}
			// Not resumable: the session never registered, or it is
			// already closing. Replace it with a fresh connection.
			s.quit("Registration did not complete", time.Now().Add(closeTimeout))
		} else {
			s.quit("Connection settings changed", time.Now().Add(closeTimeout))
		}
	}

	upstream, err := dial(ctx, req.Dial)
	if err != nil {
		e.counters.dialErrors.Add(1)
		return nil, nil, err
	}
	e.counters.connects.Add(1)
	rec := e.takeRecovered(req)
	s := &session{
		engine:      e,
		id:          req.Session,
		addr:        req.Dial.Addr,
		fingerprint: fingerprint,
		upstream:    upstream,
		connectedAt: e.opts().Now(),
		state:       newTracker(),
		done:        make(chan struct{}),
		recovered:   rec,
	}
	e.mu.Lock()
	if ctx.Err() != nil {
		e.mu.Unlock()
		upstream.Close()
		return nil, nil, ctx.Err()
	}
	e.sessions[s.id] = s
	e.mu.Unlock()
	if testHookSessionAdded != nil {
		testHookSessionAdded(s)
	}
	s.lastRead.Store(time.Now().UnixNano())
	st := s.attach(conn, req.Version)
	go s.readServer()
	go s.watchLiveness()
	if st == nil {
		// Shutdown quit the session between dialing and attaching.
		return nil, nil, errShuttingDown
	}
	return s, st, nil
}

var errShuttingDown = errors.New("engine is shutting down")

// takeRecovered takes the persisted buffer of a session about to be replaced by a
// new connection: for the new connection if the request asks for it,
// otherwise it is dropped.
func (e *Engine) takeRecovered(req *engineproto.Request) *recovered {
	if e.persist == nil {
		return nil
	}
	if !req.Recover {
		e.persist.remove(req.Session)
		return nil
	}
	cfg := e.opts()
	rec, err := e.persist.take(req.Session, cfg.BufferLines, cfg.BufferBytes)
	if err != nil {
		e.opts().Logger.Warn("failed to recover persisted buffer", "session", req.Session, "err", err)
	}
	if rec != nil && len(rec.frames) == 0 && !rec.gap {
		return nil
	}
	if rec != nil {
		e.opts().Logger.Info("recovered persisted buffer", "session", req.Session, "lines", len(rec.frames), "gap", rec.gap)
	}
	return rec
}

// testHookSessionAdded runs after connect registers a new session and before
// it attaches the client.
var testHookSessionAdded func(*session)

func dial(ctx context.Context, opts *engineproto.DialOptions) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var d net.Dialer
	if opts.LocalAddr != "" {
		ip := net.ParseIP(opts.LocalAddr)
		if ip == nil {
			return nil, fmt.Errorf("invalid local IP %q", opts.LocalAddr)
		}
		d.LocalAddr = &net.TCPAddr{IP: ip}
	}
	if opts.Proxy != "" {
		return dialProxy(ctx, opts, &d)
	}
	if opts.TLS == nil {
		return d.DialContext(ctx, "tcp", opts.Addr)
	}
	cfg, err := opts.TLS.Config()
	if err != nil {
		return nil, fmt.Errorf("configure TLS: %w", err)
	}
	td := tls.Dialer{NetDialer: &d, Config: cfg}
	return td.DialContext(ctx, "tcp", opts.Addr)
}

// dialProxy connects through a SOCKS5 proxy, which resolves the server's
// host name, then does the TLS handshake if needed.
func dialProxy(ctx context.Context, opts *engineproto.DialOptions, d *net.Dialer) (net.Conn, error) {
	var cfg *tls.Config
	if opts.TLS != nil {
		var err error
		if cfg, err = opts.TLS.Config(); err != nil {
			return nil, fmt.Errorf("configure TLS: %w", err)
		}
	}
	conn, err := upstreamproxy.Dial(ctx, opts.Proxy, d, opts.Addr)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return conn, nil
	}
	tlsConn := tls.Client(conn, cfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// expire closes detached sessions after MaxDetach. With MaxDetach zero it
// waits for Reconfigure to set one.
func (e *Engine) expire(ctx context.Context) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	var scanned time.Time
	for {
		cfg := e.opts()
		var tick <-chan time.Time
		if maxDetach := cfg.MaxDetach; maxDetach > 0 {
			timer.Reset(min(time.Second, maxDetach))
			tick = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-cfg.changed:
			timer.Stop()
		case <-tick:
			e.expireDetached(cfg.MaxDetach)
			if e.persist != nil && time.Since(scanned) >= min(time.Minute, cfg.MaxDetach) {
				scanned = time.Now()
				e.expireBufferFiles(cfg.MaxDetach)
			}
		}
	}
}

// expireBufferFiles removes persisted buffers of sessions that are gone and
// were not written for MaxDetach.
func (e *Engine) expireBufferFiles(maxDetach time.Duration) {
	live := make(map[string]bool)
	for _, s := range e.allSessions() {
		live[s.id] = true
	}
	e.persist.expire(maxDetach, live)
}

func (e *Engine) expireDetached(maxDetach time.Duration) {
	cutoff := e.opts().Now().Add(-maxDetach)
	deadline := time.Now().Add(closeTimeout)
	var expiring sync.WaitGroup
	for _, s := range e.allSessions() {
		if !s.expired(cutoff) {
			continue
		}
		expiring.Go(func() {
			unlock := e.lockOperation(s.id)
			defer unlock()
			if s.expired(cutoff) {
				s.quit("Detached session expired", deadline)
				if e.persist != nil {
					e.persist.remove(s.id)
				}
			}
		})
	}
	expiring.Wait()
}

// enforceBufferTotal keeps the detached buffers within BufferTotalBytes: while
// they hold more, the session with the largest buffer overflows to a gap.
// Call it without a session lock held.
func (e *Engine) enforceBufferTotal() {
	over := func() bool {
		limit := e.opts().BufferTotalBytes
		return limit > 0 && e.buffered.Load() > int64(limit)
	}
	if !over() {
		return
	}
	e.trimMu.Lock()
	defer e.trimMu.Unlock()
	for over() {
		var largest *session
		var size int
		for _, s := range e.allSessions() {
			s.mu.Lock()
			if s.bufferBytes > size {
				largest, size = s, s.bufferBytes
			}
			s.mu.Unlock()
		}
		if largest == nil {
			return
		}
		largest.mu.Lock()
		if largest.bufferBytes > 0 {
			e.opts().Logger.Info("engine buffers exceed the total limit, dropping the largest", "session", largest.id, "bytes", largest.bufferBytes)
			largest.overflow()
		}
		largest.mu.Unlock()
	}
}

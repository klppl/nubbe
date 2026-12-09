package bouncer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"github.com/klppl/nubbe/xirc"
	"github.com/pires/go-proxyproto"
	"github.com/pires/go-proxyproto/tlvparse"
	"golang.org/x/time/rate"
	"gopkg.in/irc.v4"
)

// ircConn is a generic IRC connection. It's similar to net.Conn but focuses on
// reading and writing IRC messages.
type ircConn interface {
	ReadMessage() (*irc.Message, error)
	WriteMessage(*irc.Message) error
	Close() error
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
	RemoteAddr() net.Addr
	LocalAddr() net.Addr
	GetPeerCertificate() *x509.Certificate
}

type netConn net.Conn

// netIRCConn reads with a bounded, panic-free reader and writes with
// irc.Writer.
type netIRCConn struct {
	reader *xirc.Reader
	writer *irc.Writer
	netConn
}

func (nc netIRCConn) ReadMessage() (*irc.Message, error) {
	return nc.reader.ReadMessage()
}

func (nc netIRCConn) WriteMessage(msg *irc.Message) error {
	return nc.writer.WriteMessage(msg)
}

func (nc netIRCConn) GetPeerCertificate() *x509.Certificate {
	var c net.Conn = nc.netConn
	if pc, ok := c.(*proxyproto.Conn); ok {
		header := pc.ProxyHeader()
		if header != nil {
			cert, _ := certFromProxyprotoHeader(header)
			return cert
		}
		c = pc.Raw()
	}
	tc, ok := c.(*tls.Conn)
	if !ok {
		return nil
	}
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil
	}
	return certs[0]
}

// newNetIRCConn wraps a client connection. Lines are bounded to the IRCv3
// client limit, so an unauthenticated peer cannot make nubbed buffer an
// unbounded line.
func newNetIRCConn(c net.Conn) ircConn {
	return newBoundedNetIRCConn(c, c, xirc.MaxClientLineLength)
}

func newBoundedNetIRCConn(c net.Conn, rw io.ReadWriter, maxLine int) ircConn {
	return netIRCConn{xirc.NewReader(rw, maxLine), irc.NewWriter(rw), c}
}

// trafficCounters holds atomic per-connection byte and message counters.
type trafficCounters struct {
	bytesIn     atomic.Uint64
	bytesOut    atomic.Uint64
	messagesIn  atomic.Uint64
	messagesOut atomic.Uint64
	since       time.Time
}

type countingReadWriter struct {
	rw      io.ReadWriter
	traffic *trafficCounters
}

func (c *countingReadWriter) Read(p []byte) (int, error) {
	n, err := c.rw.Read(p)
	if n > 0 {
		c.traffic.bytesIn.Add(uint64(n))
	}
	return n, err
}

func (c *countingReadWriter) Write(p []byte) (int, error) {
	n, err := c.rw.Write(p)
	if n > 0 {
		c.traffic.bytesOut.Add(uint64(n))
	}
	return n, err
}

// newCountingNetIRCConn wraps an upstream server connection, which gets the
// larger server line limit.
func newCountingNetIRCConn(c net.Conn, tc *trafficCounters) ircConn {
	var rw io.ReadWriter = c
	if tc != nil {
		rw = &countingReadWriter{rw: c, traffic: tc}
	}
	return newBoundedNetIRCConn(c, rw, xirc.MaxServerLineLength)
}

func certFromProxyprotoHeader(header *proxyproto.Header) (*x509.Certificate, error) {
	tlvs, err := header.TLVs()
	if err != nil {
		return nil, err
	}

	pp2ssl, ok := tlvparse.FindSSL(tlvs)
	if !ok {
		return nil, nil
	}

	raw, ok := pp2ssl.ClientCert()
	if !ok {
		return nil, nil
	}

	return x509.ParseCertificate(raw)
}

type websocketIRCConn struct {
	conn        *websocket.Conn
	req         *http.Request
	acceptProxy bool

	readDeadline, writeDeadline time.Time
}

func newWebsocketIRCConn(c *websocket.Conn, req *http.Request, acceptProxy bool) ircConn {
	return &websocketIRCConn{conn: c, req: req, acceptProxy: acceptProxy}
}

func (wic *websocketIRCConn) ReadMessage() (*irc.Message, error) {
	ctx := context.Background()
	if !wic.readDeadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, wic.readDeadline)
		defer cancel()
	}
	_, b, err := wic.conn.Read(ctx)
	if err != nil {
		switch websocket.CloseStatus(err) {
		case websocket.StatusNormalClosure, websocket.StatusGoingAway:
			return nil, io.EOF
		default:
			return nil, err
		}
	}
	return xirc.ParseMessage(string(b))
}

func (wic *websocketIRCConn) WriteMessage(msg *irc.Message) error {
	b := []byte(strings.ToValidUTF8(msg.String(), string(unicode.ReplacementChar)))
	ctx := context.Background()
	if !wic.writeDeadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, wic.writeDeadline)
		defer cancel()
	}
	return wic.conn.Write(ctx, websocket.MessageText, b)
}

func (wic *websocketIRCConn) Close() error {
	return wic.conn.Close(websocket.StatusNormalClosure, "")
}

func (wic *websocketIRCConn) SetReadDeadline(t time.Time) error {
	wic.readDeadline = t
	return nil
}

func (wic *websocketIRCConn) SetWriteDeadline(t time.Time) error {
	wic.writeDeadline = t
	return nil
}

func (wic *websocketIRCConn) RemoteAddr() net.Addr {
	// Only trust the Forwarded header field if this is a trusted proxy IP
	// to prevent users from spoofing the remote address
	remoteAddr := wic.req.RemoteAddr
	if wic.acceptProxy {
		forwarded := parseForwarded(wic.req.Header)
		if forwarded["for"] != "" {
			remoteAddr = forwarded["for"]
		}
	}
	return websocketAddr(remoteAddr)
}

func parseForwarded(h http.Header) map[string]string {
	forwarded := h.Get("Forwarded")
	if forwarded == "" {
		return map[string]string{
			"for":   h.Get("X-Forwarded-For"),
			"proto": h.Get("X-Forwarded-Proto"),
			"host":  h.Get("X-Forwarded-Host"),
		}
	}
	// Hack to easily parse header parameters
	_, params, _ := mime.ParseMediaType("hack; " + forwarded)
	return params
}

func (wic *websocketIRCConn) LocalAddr() net.Addr {
	// Behind a reverse HTTP proxy, we don't have access to the real listening
	// address
	return websocketAddr("")
}

func (wic *websocketIRCConn) GetPeerCertificate() *x509.Certificate {
	clientCert := wic.req.Header.Get("Client-Cert")
	if clientCert != "" && wic.acceptProxy {
		cert, _ := parseClientCert(clientCert)
		return cert
	}

	tlsState := wic.req.TLS
	if tlsState == nil {
		return nil
	}

	certs := tlsState.PeerCertificates
	if len(certs) == 0 {
		return nil
	}
	return certs[0]
}

func parseClientCert(s string) (*x509.Certificate, error) {
	s, prefixOK := strings.CutPrefix(s, ":")
	s, suffixOK := strings.CutSuffix(s, ":")
	if !prefixOK || !suffixOK {
		return nil, errors.New("missing ':' delimiters around byte sequence")
	}

	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}

	return x509.ParseCertificate(b)
}

type websocketAddr string

func (websocketAddr) Network() string {
	return "ws"
}

func (wa websocketAddr) String() string {
	return string(wa)
}

type connOptions struct {
	Logger *slog.Logger
	// RateLimitDelay and RateLimitBurst configure the token bucket pacing
	// outgoing messages. A zero delay disables it.
	RateLimitDelay time.Duration
	RateLimitBurst int
	// QueueSize is the number of outgoing messages queued before
	// SendMessage blocks. Zero means defaultQueueSize.
	QueueSize int
	Traffic   *trafficCounters
}

// defaultQueueSize is the default outgoing queue length.
const defaultQueueSize = 64

// priorityQueueSize bounds the messages sent ahead of the rate-limited
// queue, see SendPriority.
const priorityQueueSize = 16

type conn struct {
	conn   ircConn
	srv    *Server
	logger *slog.Logger

	closed     atomic.Bool
	outgoingCh chan<- *irc.Message
	priorityCh chan<- *irc.Message
	closedCh   chan struct{}
	// rateLimit is cleared from the user goroutine when the server
	// advertises soju.im/SAFERATE, and read by the writer goroutine.
	rateLimit atomic.Bool
	traffic   *trafficCounters
	// inspectSource is set once the owner is known, see inspector.go.
	inspectSource atomic.Pointer[inspectSource]
}

func newConn(srv *Server, ic ircConn, options *connOptions) *conn {
	queueSize := options.QueueSize
	if queueSize <= 0 {
		queueSize = defaultQueueSize
	}
	outgoingCh := make(chan *irc.Message, queueSize)
	priorityCh := make(chan *irc.Message, priorityQueueSize)
	c := &conn{
		conn:       ic,
		srv:        srv,
		logger:     options.Logger,
		outgoingCh: outgoingCh,
		priorityCh: priorityCh,
		closedCh:   make(chan struct{}),
		traffic:    options.Traffic,
	}
	c.rateLimit.Store(options.RateLimitDelay > 0)

	go func() {
		ctx, cancel := c.NewContext(context.Background())
		defer cancel()

		var rl *rate.Limiter
		if options.RateLimitDelay > 0 {
			rl = rate.NewLimiter(rate.Every(options.RateLimitDelay), max(options.RateLimitBurst, 1))
		}
		write := func(msg *irc.Message) bool {
			if c.logger.Enabled(ctx, slog.LevelDebug) {
				c.logger.Debug("irc traffic", "dir", "out", "line", redactIRCLine(msg))
			}
			c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := c.conn.WriteMessage(msg); err != nil {
				c.logger.Warn("failed to write message", "err", err)
				return false
			}
			if c.traffic != nil {
				c.traffic.messagesOut.Add(1)
			}
			c.inspect("out", msg)
			return true
		}
		// wait waits for the rate limiter, writing priority messages
		// meanwhile.
		wait := func() bool {
			if rl == nil || !c.rateLimit.Load() {
				return true
			}
			r := rl.Reserve()
			timer := time.NewTimer(r.Delay())
			defer timer.Stop()
			for {
				select {
				case <-timer.C:
					return true
				case msg := <-priorityCh:
					if !write(msg) {
						return false
					}
					if !c.rateLimit.Load() {
						// soju.im/SAFERATE arrived meanwhile
						r.Cancel()
						return true
					}
				case <-c.closedCh:
					return false
				}
			}
		}

		for {
			var msg *irc.Message
			priority := false
			select {
			case msg = <-priorityCh:
				priority = true
			default:
				select {
				case msg = <-priorityCh:
					priority = true
				case msg = <-outgoingCh:
				case <-c.closedCh:
				}
			}
			if msg == nil {
				break
			}
			if !priority && !wait() {
				break
			}
			if !write(msg) {
				break
			}
		}

		if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.logger.Warn("failed to close connection", "err", err)
		} else {
			c.logger.Debug("connection closed")
		}
	}()

	c.logger.Debug("new connection")
	return c
}

func (c *conn) isClosed() bool {
	return c.closed.Load()
}

// Close closes the connection. It is safe to call from any goroutine.
func (c *conn) Close() error {
	if c.closed.Swap(true) {
		return net.ErrClosed
	}

	err := c.conn.Close()
	close(c.closedCh)
	return err
}

// Read reads an incoming message. It must be called from a single goroutine
// at a time.
//
// io.EOF is returned when there are no more messages to read.
func (c *conn) ReadMessage() (*irc.Message, error) {
	msg, err := c.conn.ReadMessage()
	if errors.Is(err, net.ErrClosed) {
		return nil, io.EOF
	} else if err != nil {
		return nil, err
	}

	if c.traffic != nil {
		c.traffic.messagesIn.Add(1)
	}
	if c.logger.Enabled(context.Background(), slog.LevelDebug) {
		c.logger.Debug("irc traffic", "dir", "in", "line", redactIRCLine(msg))
	}
	c.inspect("in", msg)
	return msg, nil
}

// SendMessage queues a new outgoing message. It is safe to call from any
// goroutine.
//
// If the connection is closed before the message is sent, SendMessage silently
// drops the message.
func (c *conn) SendMessage(ctx context.Context, msg *irc.Message) {
	if c.closed.Load() {
		return
	}

	select {
	case c.outgoingCh <- msg:
		// Success
	case <-c.closedCh:
		// Ignore
	case <-ctx.Done():
		c.logger.Warn("failed to send message", "err", ctx.Err())
	}
}

// queueRoom returns how many messages SendMessage can queue without blocking.
func (c *conn) queueRoom() int {
	return cap(c.outgoingCh) - len(c.outgoingCh)
}

// SendPriority queues a message ahead of the rate-limited queue, for replies
// that must not wait behind a burst (PONG). It never blocks: if the priority
// queue is full, the message goes to the normal queue.
func (c *conn) SendPriority(ctx context.Context, msg *irc.Message) {
	if c.closed.Load() {
		return
	}
	select {
	case c.priorityCh <- msg:
	case <-c.closedCh:
	default:
		c.SendMessage(ctx, msg)
	}
}

// Shutdown gracefully closes the connection, flushing any pending message.
func (c *conn) Shutdown(ctx context.Context) {
	if c.closed.Load() {
		return
	}

	select {
	case c.outgoingCh <- nil:
		// Success
	case <-c.closedCh:
		// Ignore
	case <-ctx.Done():
		c.logger.Warn("failed to shutdown connection", "err", ctx.Err())
		// Forcibly close the connection
		if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.logger.Warn("failed to close connection", "err", err)
		}
	}
}

func (c *conn) RemoteAddr() net.Addr {
	return c.conn.RemoteAddr()
}

func (c *conn) LocalAddr() net.Addr {
	return c.conn.LocalAddr()
}

// NewContext returns a copy of the parent context with a new Done channel. The
// returned context's Done channel is closed when the connection is closed,
// when the returned cancel function is called, or when the parent context's
// Done channel is closed, whichever happens first.
//
// Canceling this context releases resources associated with it, so code should
// call cancel as soon as the operations running in this Context complete.
func (c *conn) NewContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)

	go func() {
		defer cancel()

		select {
		case <-ctx.Done():
			// The parent context has been cancelled, or the caller has called
			// cancel()
		case <-c.closedCh:
			// The connection has been closed
		}
	}()

	return ctx, cancel
}

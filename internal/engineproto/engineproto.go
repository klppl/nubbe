// Package engineproto is the protocol between nubbed and nubbe-engine.
//
// nubbe-engine holds the connections to IRC servers so that nubbed can be
// restarted (for example to upgrade it) without dropping them. nubbed
// connects to the engine's Unix socket once per upstream connection.
//
// Framing: nubbed writes one Request as a JSON object followed by "\n"; the
// engine answers with one Reply the same way. For OpConnect with a
// successful reply, the socket then carries raw IRC lines ("\r\n"
// terminated) in both directions, exactly as a direct connection to the IRC
// server would. If the reply has Resumed set, the first State.Buffered
// lines from the engine are lines the server sent while nubbed was away.
//
// Session lifecycle:
//
//   - OpConnect attaches to the session with the given ID if one exists and
//     was dialed with the same DialOptions; otherwise it closes any old
//     session with that ID and dials a new one. If another nubbed is still
//     attached to the session, that stream is closed first. Only a session
//     that has completed registration (seen 001) is resumed; a session
//     detached before that is closed with QUIT and replaced by a new one.
//   - When the stream closes without OpClose (nubbed exits or crashes), the
//     session is detached: the engine keeps the IRC connection, answers
//     PINGs, keeps tracking state and buffers what the server sends.
//   - OpClose ends a session; the engine sends QUIT first.
//   - With buffer persistence, a detached session's buffer is also saved to
//     disk. OpConnect with Recover set, for a session the engine no longer
//     holds, dials a new connection and sends the saved lines first (see
//     Reply.Recovered).
//   - When the IRC server closes the connection, the engine closes the
//     attached stream (nubbed sees EOF and reconnects as usual) or, if
//     detached, forgets the session.
package engineproto

import (
	"bufio"
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"time"
)

// Version is the latest protocol version, and MinVersion the oldest one
// still spoken. A request carries the lowest version that can express it
// (see Request.MinVersion), and the reply echoes it, so that nubbed and
// nubbe-engine of different releases work together unless a request needs
// a newer engine.
//
// Version 2 adds DialOptions.Proxy: an engine that only speaks version 1
// refuses the request rather than silently dialing directly.
const (
	Version    = 2
	MinVersion = 1
)

// Operations.
const (
	OpConnect = "connect"
	OpClose   = "close"
	OpList    = "list"
)

// Error codes in Reply.Code.
const (
	CodeBadRequest = "bad_request"
	CodeVersion    = "version"
	CodeDialFailed = "dial_failed"
	CodeNotFound   = "not_found"
	CodeInternal   = "internal"
)

// MaxLineLength bounds a request or reply line.
const MaxLineLength = 1 << 20

// Request is sent by nubbed.
type Request struct {
	Version int    `json:"v"`
	Op      string `json:"op"`
	// Session identifies the upstream connection. nubbed uses
	// SessionID(userID, networkID). The engine treats it as opaque.
	Session string `json:"session,omitempty"`
	// Dial says where to connect, for OpConnect.
	Dial *DialOptions `json:"dial,omitempty"`
	// Quit is the QUIT message sent by OpClose.
	Quit string `json:"quit,omitempty"`
	// Recover asks OpConnect to send the lines an engine with buffer
	// persistence saved for the session when it cannot be resumed (for
	// example after an engine restart), see Reply.Recovered. An engine
	// that does not know the field ignores it.
	Recover bool `json:"recover,omitempty"`
}

// DialOptions says how to reach the IRC server.
type DialOptions struct {
	// Addr is host:port.
	Addr string `json:"addr"`
	// TLS is nil for a plain-text connection.
	TLS *TLSOptions `json:"tls,omitempty"`
	// LocalAddr is an optional local IP to dial from (upstream-user-ip).
	LocalAddr string `json:"local_addr,omitempty"`
	// Proxy is an optional SOCKS5 proxy URL
	// ("socks5://[user:pass@]host:port"). Addr is then resolved by the
	// proxy. Requires protocol version 2.
	Proxy string `json:"proxy,omitempty"`
}

// Fingerprint identifies the dial options. A detached session is only
// resumed when the fingerprint matches, so changing a network's address or
// TLS settings opens a new connection.
func (o *DialOptions) Fingerprint() string {
	b, _ := json.Marshal(o)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TLSOptions are the TLS settings of an upstream connection.
type TLSOptions struct {
	ServerName         string `json:"server_name"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify,omitempty"`
	// CertFP pins the server certificate: "sha-256:<hex>" or
	// "sha-512:<hex>". It replaces chain verification.
	CertFP string `json:"certfp,omitempty"`
	// ClientCert (DER) and ClientKey (PKCS#8 DER) are presented to the
	// server, for SASL EXTERNAL.
	ClientCert []byte `json:"client_cert,omitempty"`
	ClientKey  []byte `json:"client_key,omitempty"`
}

// Config builds the tls.Config for the options.
func (o *TLSOptions) Config() (*tls.Config, error) {
	tlsConfig := &tls.Config{ServerName: o.ServerName, NextProtos: []string{"irc"}}

	if o.ClientCert != nil || o.ClientKey != nil {
		if o.ClientCert == nil {
			return nil, fmt.Errorf("missing certificate for authentication")
		}
		if o.ClientKey == nil {
			return nil, fmt.Errorf("missing private key for authentication")
		}
		key, err := x509.ParsePKCS8PrivateKey(o.ClientKey)
		if err != nil {
			return nil, fmt.Errorf("failed to parse private key: %v", err)
		}
		tlsConfig.Certificates = []tls.Certificate{{
			Certificate: [][]byte{o.ClientCert},
			PrivateKey:  key.(crypto.PrivateKey),
		}}
	}

	if o.CertFP != "" {
		algo, localCertFP, ok := strings.Cut(o.CertFP, ":")
		if !ok {
			return nil, fmt.Errorf("invalid certificate fingerprint %q", o.CertFP)
		}
		switch algo {
		case "sha-256", "sha-512":
		default:
			return nil, fmt.Errorf("unsupported certificate fingerprint algorithm %q", algo)
		}

		// Chain verification is replaced by the fingerprint check below
		tlsConfig.InsecureSkipVerify = true
		tlsConfig.VerifyPeerCertificate = func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("the server didn't present any TLS certificate")
			}
			for _, rawCert := range rawCerts {
				var remoteCertFP string
				switch algo {
				case "sha-512":
					sum := sha512.Sum512(rawCert)
					remoteCertFP = hex.EncodeToString(sum[:])
				case "sha-256":
					sum := sha256.Sum256(rawCert)
					remoteCertFP = hex.EncodeToString(sum[:])
				}
				if remoteCertFP == localCertFP {
					return nil // fingerprints match
				}
			}

			// Fingerprints don't match, let's give the user a fingerprint
			// they can use to connect
			sum := sha512.Sum512(rawCerts[0])
			remoteCertFP := hex.EncodeToString(sum[:])
			return fmt.Errorf("the configured TLS certificate fingerprint doesn't match the server's - %s", remoteCertFP)
		}
	} else if o.InsecureSkipVerify {
		tlsConfig.InsecureSkipVerify = true
	}

	return tlsConfig, nil
}

// Reply is sent by the engine.
type Reply struct {
	// EngineVersion is the engine build version. Older engines omit it.
	EngineVersion string `json:"engine_version,omitempty"`
	Version       int    `json:"v"`
	OK            bool   `json:"ok"`
	Code          string `json:"code,omitempty"`
	Error         string `json:"error,omitempty"`

	// For OpConnect.
	Resumed bool          `json:"resumed,omitempty"`
	State   *SessionState `json:"state,omitempty"`
	// LocalAddr and RemoteAddr are the engine's TCP addresses for the IRC
	// connection, for identd.
	LocalAddr  string `json:"local_addr,omitempty"`
	RemoteAddr string `json:"remote_addr,omitempty"`

	// For OpConnect of a new (not resumed) session with Request.Recover:
	// Recovered lines saved by buffer persistence follow the reply on the
	// stream, before live traffic. They were received by an earlier
	// connection, and carry a "time" tag. RecoveredGap is set if lines
	// were dropped before they were saved (the buffer overflowed);
	// RecoveredDetachedAt is when the earlier connection was detached.
	// Lines received after the engine lost the earlier connection are
	// missing either way.
	Recovered           int        `json:"recovered,omitempty"`
	RecoveredGap        bool       `json:"recovered_gap,omitempty"`
	RecoveredDetachedAt *time.Time `json:"recovered_detached_at,omitempty"`
	// RecoveredLines holds the Recovered lines, read by Client.Connect.
	RecoveredLines []string `json:"-"`

	// For OpList.
	Sessions []SessionInfo `json:"sessions,omitempty"`
}

// SessionState is what nubbed needs to pick up a session it didn't register.
//
// It is a snapshot taken when nubbed detached; the State.Buffered lines that
// follow the reply bring it up to date. If the buffer overflowed, Gap is set,
// the state is current instead and nothing is buffered.
type SessionState struct {
	// Nick is the current nick.
	Nick string `json:"nick"`
	// Account is the logged-in account ("" if none known).
	Account string `json:"account,omitempty"`
	// Registration holds the raw registration lines the server sent
	// (RPL_WELCOME through RPL_ISUPPORT, plus RPL_HOSTHIDDEN and RPL_UMODEIS
	// when seen), in order, with the nick in them as the server sent it.
	Registration []string `json:"registration"`
	// CapsAvailable is the server's CAP LS list (name to value).
	CapsAvailable map[string]string `json:"caps_available"`
	// CapsEnabled lists the capabilities acknowledged by the server.
	CapsEnabled []string `json:"caps_enabled"`
	// UserModes is the current user mode string, such as "+iwx".
	UserModes string `json:"user_modes,omitempty"`
	// Channels are the channels the session is in.
	Channels []string `json:"channels"`
	// Away is whether the server last confirmed the user as away
	// (RPL_NOWAWAY) or back (RPL_UNAWAY). It is nil if the engine does not
	// track away state.
	Away *bool `json:"away,omitempty"`
	// Gap is set when lines were dropped while detached.
	Gap bool `json:"gap,omitempty"`
	// Buffered is the number of lines that follow the reply before live
	// traffic. The engine adds a "time" tag to buffered lines that lack one.
	Buffered int `json:"buffered"`
	// DetachedAt is when nubbed went away.
	DetachedAt time.Time `json:"detached_at"`
}

// SessionInfo describes a session, for OpList.
type SessionInfo struct {
	Session     string     `json:"session"`
	Addr        string     `json:"addr"`
	Nick        string     `json:"nick"`
	Attached    bool       `json:"attached"`
	ConnectedAt time.Time  `json:"connected_at"`
	DetachedAt  *time.Time `json:"detached_at,omitempty"`
	Channels    int        `json:"channels"`
	Buffered    int        `json:"buffered"`
	// BufferedBytes is the size of the Buffered lines.
	BufferedBytes int  `json:"buffered_bytes,omitempty"`
	Gap           bool `json:"gap,omitempty"`
}

// SessionID is the session ID nubbed uses for a network.
func SessionID(userID, networkID int64) string {
	return fmt.Sprintf("u%d/n%d", userID, networkID)
}

// Error is a failed Reply.
// UnavailableError reports that nothing accepts connections on the engine
// socket: nubbe-engine isn't running, or is restarting.
type UnavailableError struct {
	Path string
	Err  error
}

func (err *UnavailableError) Error() string {
	return fmt.Sprintf("nubbe-engine isn't running at %s (or is restarting)", err.Path)
}

func (err *UnavailableError) Unwrap() error {
	return err.Err
}

type Error struct {
	Code    string
	Message string
}

func (err *Error) Error() string {
	return fmt.Sprintf("nubbe-engine: %v", err.Message)
}

// IsCode reports whether err is an engine Error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// ReadRequest reads a request line.
func ReadRequest(r *bufio.Reader) (*Request, error) {
	var req Request
	if err := readJSONLine(r, &req); err != nil {
		return nil, err
	}
	return &req, nil
}

// WriteRequest writes a request line.
func WriteRequest(w io.Writer, req *Request) error {
	req.Version = req.MinVersion()
	return writeJSONLine(w, req)
}

// MinVersion returns the lowest protocol version that can express the
// request.
func (req *Request) MinVersion() int {
	if req.Dial != nil && req.Dial.Proxy != "" {
		return 2
	}
	return MinVersion
}

// SupportedVersion reports whether v is a protocol version this package
// speaks.
func SupportedVersion(v int) bool {
	return v >= MinVersion && v <= Version
}

// ReadReply reads a reply line.
func ReadReply(r *bufio.Reader) (*Reply, error) {
	var rep Reply
	if err := readJSONLine(r, &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

// WriteReply writes a reply line.
//
// The reply should echo the request's version: if rep.Version is zero,
// MinVersion is used.
func WriteReply(w io.Writer, rep *Reply) error {
	if rep.Version == 0 {
		rep.Version = MinVersion
	}
	return writeJSONLine(w, rep)
}

func readJSONLine(r *bufio.Reader, v any) error {
	var line []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return err
		}
		line = append(line, chunk...)
		if len(line) > MaxLineLength {
			return fmt.Errorf("line too long")
		}
		if !isPrefix {
			break
		}
	}
	return json.Unmarshal(line, v)
}

func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// Conn is a connected session stream: the Unix socket, with any bytes read
// past the reply line still available to Read.
type Conn struct {
	net.Conn
	r *bufio.Reader
}

func (c *Conn) Read(b []byte) (int, error) {
	return c.r.Read(b)
}

// Client talks to a nubbe-engine.
type Client struct {
	// Path is the engine's Unix socket.
	Path string
	// Timeout bounds dialing and waiting for a reply. Zero means 30s.
	Timeout time.Duration
}

func (c *Client) roundTrip(ctx context.Context, req *Request) (net.Conn, *bufio.Reader, *Reply, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var dialer net.Dialer
	netConn, err := dialer.DialContext(ctx, "unix", c.Path)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, nil, nil, &UnavailableError{Path: c.Path, Err: err}
		}
		return nil, nil, nil, fmt.Errorf("failed to connect to nubbe-engine at %q: %v", c.Path, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		netConn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { netConn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	if err := WriteRequest(netConn, req); err != nil {
		netConn.Close()
		return nil, nil, nil, fmt.Errorf("failed to send request to nubbe-engine: %v", err)
	}
	r := bufio.NewReader(netConn)
	rep, err := ReadReply(r)
	if err != nil {
		netConn.Close()
		return nil, nil, nil, fmt.Errorf("failed to read reply from nubbe-engine: %v", err)
	}
	// An engine too old for the request answers with its own version
	// (and an error).
	if rep.Version < req.MinVersion() || rep.Version > req.Version {
		netConn.Close()
		return nil, nil, nil, &Error{Code: CodeVersion, Message: fmt.Sprintf("protocol version %d, want %d: upgrade nubbe-engine and nubbed together", rep.Version, req.Version)}
	}
	if !rep.OK {
		netConn.Close()
		return nil, nil, nil, &Error{Code: rep.Code, Message: rep.Error}
	}
	// Stop the cancellation hook before clearing the deadline: once the
	// connection is returned, a late cancel must not break the stream.
	if !stop() {
		netConn.Close()
		return nil, nil, nil, fmt.Errorf("failed to read reply from nubbe-engine: %w", ctx.Err())
	}
	netConn.SetDeadline(time.Time{})
	if testHookRoundTripDone != nil {
		testHookRoundTripDone()
	}
	return netConn, r, rep, nil
}

// testHookRoundTripDone runs just before roundTrip returns a connection.
var testHookRoundTripDone func()

// Connect opens or resumes a session. On success the returned Conn carries
// IRC lines.
func (c *Client) Connect(ctx context.Context, session string, dial *DialOptions) (*Conn, *Reply, error) {
	return c.connect(ctx, &Request{Op: OpConnect, Session: session, Dial: dial})
}

// ConnectRecover is Connect with Request.Recover set: it reads the
// recovered lines into Reply.RecoveredLines before returning.
func (c *Client) ConnectRecover(ctx context.Context, session string, dial *DialOptions) (*Conn, *Reply, error) {
	return c.connect(ctx, &Request{Op: OpConnect, Session: session, Dial: dial, Recover: true})
}

func (c *Client) connect(ctx context.Context, req *Request) (*Conn, *Reply, error) {
	netConn, r, rep, err := c.roundTrip(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if rep.Recovered > 0 {
		timeout := c.Timeout
		if timeout == 0 {
			timeout = 30 * time.Second
		}
		netConn.SetReadDeadline(time.Now().Add(timeout))
		for range rep.Recovered {
			line, err := readStreamLine(r)
			if err != nil {
				netConn.Close()
				return nil, nil, fmt.Errorf("failed to read recovered lines from nubbe-engine: %v", err)
			}
			rep.RecoveredLines = append(rep.RecoveredLines, line)
		}
		netConn.SetReadDeadline(time.Time{})
	}
	return &Conn{Conn: netConn, r: r}, rep, nil
}

// readStreamLine reads an IRC line ("\r\n" stripped) of at most
// MaxLineLength bytes.
func readStreamLine(r *bufio.Reader) (string, error) {
	var line []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return "", err
		}
		line = append(line, chunk...)
		if len(line) > MaxLineLength {
			return "", fmt.Errorf("line too long")
		}
		if !isPrefix {
			return strings.TrimSuffix(string(line), "\r"), nil
		}
	}
}

// Close ends a session, sending QUIT with the given message.
func (c *Client) Close(ctx context.Context, session, quit string) error {
	netConn, _, _, err := c.roundTrip(ctx, &Request{Op: OpClose, Session: session, Quit: quit})
	if err != nil {
		return err
	}
	return netConn.Close()
}

// List returns the engine's sessions.
func (c *Client) List(ctx context.Context) ([]SessionInfo, error) {
	rep, err := c.ListWithVersion(ctx)
	if err != nil {
		return nil, err
	}
	return rep.Sessions, nil
}

// ListWithVersion returns the engine's sessions and build version in its reply.
func (c *Client) ListWithVersion(ctx context.Context) (*Reply, error) {
	netConn, _, rep, err := c.roundTrip(ctx, &Request{Op: OpList})
	if err != nil {
		return nil, err
	}
	netConn.Close()
	return rep, nil
}

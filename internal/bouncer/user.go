package bouncer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SherClockHolmes/webpush-go"
	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

type event interface{}

type eventUpstreamMessage struct {
	msg *irc.Message
	uc  *upstreamConn
}

type eventUpstreamConnectionError struct {
	net *network
	err error
}

type eventUpstreamConnected struct {
	uc *upstreamConn
	// resumed is set when nubbe-engine resumed a detached session, see
	// upstreamConn.resumeState.
	resumed bool
	// delayJoin asks to wait a little before joining saved channels, so
	// that asynchronous authentication can complete.
	delayJoin bool
}

// eventJoinRelease releases one hold on rejoining saved channels, see
// joinGate.
type eventJoinRelease struct {
	uc    *upstreamConn
	gate  *joinGate
	force bool // timeout: join regardless of remaining holds
}

type eventUpstreamDisconnected struct {
	uc *upstreamConn
}

type eventUpstreamError struct {
	uc  *upstreamConn
	err error
}

type eventDownstreamMessage struct {
	msg *irc.Message
	dc  *downstreamConn
}

type eventDownstreamConnected struct {
	dc       *downstreamConn
	admitted chan bool
}

type eventDownstreamDisconnected struct {
	dc *downstreamConn
}

type eventChannelDetach struct {
	uc   *upstreamConn
	name string
}

type eventBroadcast struct {
	msg *irc.Message
}

type eventStop struct {
	// detach leaves nubbe-engine sessions running, for a server shutdown.
	detach bool
}

type eventTryRegainNick struct {
	uc   *upstreamConn
	nick string
}

type eventAwayTimer struct {
	uc  *upstreamConn
	gen uint64
}

type eventUserRun struct {
	auditActor adminapi.AuditActor
	params     []string
	ch         chan userRunMsg
	busy       []*user // users blocked waiting for the command to complete
}

type deliveredClientMap map[string]string // client name -> msg ID

type deliveredStore struct {
	m xirc.CaseMappingMap[deliveredClientMap]
}

func newDeliveredStore(cm xirc.CaseMapping) deliveredStore {
	return deliveredStore{xirc.NewCaseMappingMap[deliveredClientMap](cm)}
}

func (ds deliveredStore) Empty() bool {
	return ds.m.Len() == 0
}

func (ds deliveredStore) HasTarget(target string) bool {
	return ds.m.Get(target) != nil
}

func (ds deliveredStore) LoadID(target, clientName string) string {
	clients := ds.m.Get(target)
	if clients == nil {
		return ""
	}
	return clients[clientName]
}

func (ds deliveredStore) StoreID(target, clientName, msgID string) {
	clients := ds.m.Get(target)
	if clients == nil {
		clients = make(deliveredClientMap)
		ds.m.Set(target, clients)
	}
	clients[clientName] = msgID
}

func (ds deliveredStore) ForEachTarget(f func(target string)) {
	ds.m.ForEach(func(name string, _ deliveredClientMap) {
		f(name)
	})
}

func (ds deliveredStore) ForEachClient(f func(clientName string)) {
	clients := make(map[string]struct{})
	ds.m.ForEach(func(name string, delivered deliveredClientMap) {
		for clientName := range delivered {
			clients[clientName] = struct{}{}
		}
	})

	for clientName := range clients {
		f(clientName)
	}
}

type network struct {
	database.Network
	user    *user
	logger  *slog.Logger
	stopped chan struct{}

	conn      *upstreamConn
	channels  xirc.CaseMappingMap[*database.Channel]
	delivered deliveredStore
	lastError error
	casemap   xirc.CaseMapping
	// connectedAt is the time conn was set, only meaningful if conn != nil
	connectedAt time.Time
	// lastConnect describes how the last connection was set up (nil
	// before the first one), for network status.
	lastConnect *adminapi.ConnectInfo

	// engineClosed is closed once stop has ended the network's nubbe-engine
	// session (or left it detached). prevEngineClosed is the engine-closed
	// channel of the network this one replaced: the new connection waits
	// for it so that it never resumes the old session.
	engineClosed     chan struct{}
	prevEngineClosed <-chan struct{}
	// enginePath is the nubbe-engine socket the network last dialed through
	// (nil if it has not dialed yet). stop closes the session there, even
	// if the upstream-engine directive changed since (SIGHUP).
	enginePath atomic.Pointer[string]
	// stsUpgrade is an STS upgrade received over plain text: kept in
	// memory only, as the STS spec requires (see sts.go).
	stsUpgrade atomic.Pointer[database.STSPolicy]

	// gapNoticeUntil is set when a resumed session lost messages: clients
	// connecting before then are told about it.
	gapNoticeUntil time.Time

	pushTargetsMutex sync.Mutex
	pushTargets      xirc.CaseMappingMap[time.Time]

	targetFlagsCache targetFlagsCache
}

func newNetwork(user *user, record *database.Network, channels []database.Channel) *network {
	logger := user.logger.With("network", record.GetName())

	// Initialize maps with the most strict case-mapping to avoid collisions:
	// we don't know which case-mapping will be used by the upstream server yet
	cm := xirc.CaseMappingASCII

	m := xirc.NewCaseMappingMap[*database.Channel](cm)
	for _, ch := range channels {
		ch := ch
		m.Set(ch.Name, &ch)
	}

	return &network{
		Network:      *record,
		user:         user,
		logger:       logger,
		stopped:      make(chan struct{}),
		engineClosed: make(chan struct{}),
		channels:     m,
		delivered:    newDeliveredStore(cm),
		pushTargets:  xirc.NewCaseMappingMap[time.Time](cm),
		casemap:      stdCaseMapping,
	}
}

func (n *network) forEachDownstream(f func(*downstreamConn)) {
	for _, dc := range n.user.downstreamConns {
		if dc.network != n {
			continue
		}
		f(dc)
	}
}

func (n *network) isStopped() bool {
	select {
	case <-n.stopped:
		return true
	default:
		return false
	}
}

func (n *network) equalCasemap(a, b string) bool {
	return n.casemap(a) == n.casemap(b)
}

func userIdent(u *database.User) string {
	// The ident is a string we will send to upstream servers in clear-text.
	// For privacy reasons, make sure it doesn't expose any meaningful user
	// metadata. We just use the base64-encoded hashed ID, so that people don't
	// start relying on the string being an integer or following a pattern.
	var b [64]byte
	binary.LittleEndian.PutUint64(b[:], uint64(u.ID))
	h := sha256.Sum256(b[:])
	return hex.EncodeToString(h[:16])
}

func (n *network) runConn(ctx context.Context) error {
	n.user.srv.metrics.upstreams.Add(1)
	defer n.user.srv.metrics.upstreams.Add(-1)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := ctx.Done() // This must not be subject to timeout
	ctx, cancelTimeout := context.WithTimeout(ctx, time.Minute)
	defer cancelTimeout()

	record, err := callUser(ctx, n.user, func(ctx context.Context, u *user) (database.Network, error) {
		if n.isStopped() {
			return database.Network{}, context.Canceled
		}
		return n.Network, nil
	})
	if err != nil {
		return err
	}
	uc, err := connectToUpstreamRecord(ctx, n, &record)
	if err != nil {
		return fmt.Errorf("failed to connect: %w", err)
	}
	defer uc.Close()

	// The context is cancelled by the caller when the network is stopped.
	go func() {
		<-done
		uc.Close()
	}()

	if n.user.srv.Identd != nil {
		remoteAddr, localAddr := uc.RemoteAddr().String(), uc.LocalAddr().String()
		if uc.engineSession != "" {
			remoteAddr, localAddr = uc.engineRemoteAddr, uc.engineLocalAddr
		}
		if remoteAddr != "" && localAddr != "" {
			n.user.srv.Identd.Store(remoteAddr, localAddr, userIdent(&n.user.User))
			defer n.user.srv.Identd.Delete(remoteAddr, localAddr)
		}
	}

	if uc.resumeState != nil {
		// The session is already registered: the user goroutine applies
		// its state, then handles the buffered lines and live traffic.
		uc.logger.Info("resumed nubbe-engine session", "nick", uc.resumeState.Nick, "channels", len(uc.resumeState.Channels), "buffered", uc.resumeState.Buffered, "gap", uc.resumeState.Gap)
		n.user.sendEvent(eventUpstreamConnected{uc: uc, resumed: true})
		defer func() {
			n.user.sendEvent(eventUpstreamDisconnected{uc})
		}()
		if err := uc.readMessages(n.user); err != nil {
			n.closeDeadEngineSession(uc, err)
			return fmt.Errorf("failed to handle messages: %w", err)
		}
		return nil
	}

	// TODO: this is racy, we're not running in the user goroutine yet
	// uc.register accesses user/network DB records
	uc.register(ctx)
	if err := uc.runUntilRegistered(ctx); err != nil {
		n.closeDeadEngineSession(uc, err)
		return fmt.Errorf("failed to register: %w", err)
	}

	// Some channels require the user to be logged in to be joined, which may
	// happen asynchronously for CertFP without SASL EXTERNAL on older networks.
	// Work around these networks by waiting joinDelay before running perform
	// commands and joining channels.
	var delay bool
	if uc.sasl.Mechanism == "EXTERNAL" && !uc.supportsSASL("EXTERNAL") {
		uc.logger.Debug("client certificate configured but the upstream doesn't advertise SASL EXTERNAL, delaying joining channels")
		delay = true
	}

	n.user.sendEvent(eventUpstreamConnected{uc: uc, delayJoin: delay})
	defer func() {
		n.user.sendEvent(eventUpstreamDisconnected{uc})
	}()

	if err := uc.readMessages(n.user); err != nil {
		n.closeDeadEngineSession(uc, err)
		return fmt.Errorf("failed to handle messages: %w", err)
	}

	return nil
}

func (n *network) run() {
	if !n.user.isEnabled.Load() || !n.Enabled {
		return
	}

	// A panic here must not take down the whole process: fail only this
	// network. runConn's deferred cleanup has already closed the upstream
	// connection and reported the disconnection.
	defer func() {
		if err := recover(); err != nil {
			n.logger.Error("panic running network", "addr", n.Addr, "err", err, "stack", string(debug.Stack()))
			n.user.srv.metrics.workerPanicsTotal.Inc()
			n.user.sendEvent(eventUpstreamConnectionError{n, fmt.Errorf("internal error: %v", err)})
		}
	}()

	ctx, cancel := context.WithCancel(context.TODO())
	go func() {
		<-n.stopped
		cancel()
	}()

	var lastTry time.Time
	// engineDownSince is set while nubbe-engine isn't running: the network
	// retries every engineRetryDelay instead of backing off, so it is back
	// within seconds of an engine restart.
	var engineDownSince time.Time
	var engineDownReported bool
	backoff := newBackoffer(retryConnectMinDelay, retryConnectMaxDelay, retryConnectJitter)
	for {
		if n.isStopped() {
			return
		}

		if !engineDownSince.IsZero() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(engineRetryDelay):
			}
		} else if delay := backoff.Next() - time.Now().Sub(lastTry); delay > 0 {
			n.logger.Info("waiting before trying to reconnect", "delay", delay.Truncate(time.Second), "addr", n.Addr)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		lastTry = time.Now()

		if err := n.runConn(ctx); err != nil {
			if n.isStopped() {
				return
			}
			var stsErr stsUpgradeError
			if errors.As(err, &stsErr) {
				// Reconnect over TLS now: no error, no backoff.
				backoff.Reset()
				lastTry = time.Time{}
				continue
			}
			var unavailable *engineproto.UnavailableError
			if errors.As(err, &unavailable) {
				if engineDownSince.IsZero() {
					engineDownSince = time.Now()
					engineDownReported = false
					n.logger.Info("nubbe-engine isn't running, retrying", "addr", n.Addr, "socket", unavailable.Path, "every", engineRetryDelay)
				}
				if !engineDownReported && time.Since(engineDownSince) >= engineUnavailableGrace {
					// Once per outage: a restart shorter than the grace
					// period is not worth a notice.
					engineDownReported = true
					n.logger.Warn("connection error", "addr", n.Addr, "err", unavailable)
					n.user.sendEvent(eventUpstreamConnectionError{n, fmt.Errorf("%v; retrying every %v", unavailable, engineRetryDelay)})
					n.user.srv.metrics.upstreamConnectErrorsTotal.Inc()
				}
				continue
			}
			engineDownSince = time.Time{}
			text := err.Error()
			temp := true
			var regErr registrationError
			if errors.As(err, &regErr) {
				text = "failed to register: " + regErr.Reason()
				temp = regErr.Temporary()
			}

			n.logger.Warn("connection error", "addr", n.Addr, "err", text)
			n.user.sendEvent(eventUpstreamConnectionError{n, fmt.Errorf("connection error: %v", err)})
			n.user.srv.metrics.upstreamConnectErrorsTotal.Inc()

			if !temp {
				return
			}
		} else {
			engineDownSince = time.Time{}
			backoff.Reset()
		}
	}
}

// stop stops the network. With nubbe-engine, its session is closed too (the
// engine sends QUIT), so that the next connection is a fresh one.
func (n *network) stop() {
	n.stopWith(false)
}

// stopWith stops the network. If detach is set, the nubbe-engine session (if
// any) is left running so that the next nubbed process can resume it.
func (n *network) stopWith(detach bool) {
	if n.isStopped() {
		return
	}
	close(n.stopped)

	// Not dialed yet in this process: a session left by the previous
	// process may still be on the configured engine.
	path := n.user.srv.Config().UpstreamEngine
	if p := n.enginePath.Load(); p != nil {
		path = *p
	}
	if path == "" || detach {
		close(n.engineClosed)
		return
	}
	session := engineproto.SessionID(n.user.ID, n.ID)
	logger := n.logger
	go func() {
		defer close(n.engineClosed)
		ctx, cancel := context.WithTimeout(context.Background(), engineCloseTimeout)
		defer cancel()
		client := &engineproto.Client{Path: path, Timeout: engineCloseTimeout}
		err := client.Close(ctx, session, engineQuitMessage)
		if err != nil && !engineproto.IsCode(err, engineproto.CodeNotFound) {
			logger.Warn("failed to close nubbe-engine session", "session", session, "err", engineError(path, err))
		}
	}()
}

// closeDeadEngineSession closes the nubbe-engine session of a connection
// that failed the liveness check, so that the next connection dials the
// server again instead of resuming the dead session.
func (n *network) closeDeadEngineSession(uc *upstreamConn, err error) {
	if uc.engineSession == "" || !errors.Is(err, errPingTimeout) {
		return
	}
	p := n.enginePath.Load()
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), engineCloseTimeout)
	defer cancel()
	client := &engineproto.Client{Path: *p, Timeout: engineCloseTimeout}
	if err := client.Close(ctx, uc.engineSession, "Ping timeout"); err != nil && !engineproto.IsCode(err, engineproto.CodeNotFound) {
		n.logger.Warn("failed to close unresponsive nubbe-engine session", "session", uc.engineSession, "err", engineError(*p, err))
	}
}

// waitEngineSessionClosed waits until the session of the network this one
// replaced has been closed by nubbe-engine.
func (n *network) waitEngineSessionClosed(ctx context.Context) error {
	if n.prevEngineClosed == nil {
		return nil
	}
	select {
	case <-n.prevEngineClosed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (n *network) detach(ctx context.Context, ch *database.Channel) {
	if ch.Detached {
		return
	}

	n.logger.Info("detaching channel", "channel", ch.Name)

	ch.Detached = true

	if n.user.msgStore != nil {
		nameCM := n.casemap(ch.Name)
		lastID, err := n.user.msgStore.LastMsgID(ctx, &n.Network, nameCM, time.Now())
		if err != nil {
			n.logger.Error("failed to get last message ID", "channel", ch.Name, "err", err)
		}
		ch.DetachedInternalMsgID = lastID
	}

	if n.conn != nil {
		uch := n.conn.channels.Get(ch.Name)
		if uch != nil {
			uch.updateAutoDetach(0)
		}
	}

	n.forEachDownstream(func(dc *downstreamConn) {
		dc.SendMessage(ctx, &irc.Message{
			Prefix:  dc.prefix(),
			Command: "PART",
			Params:  []string{ch.Name, "Detach"},
		})
	})
}

func (n *network) attach(ctx context.Context, ch *database.Channel) {
	if !ch.Detached {
		return
	}

	n.logger.Info("attaching channel", "channel", ch.Name)

	detachedMsgID := ch.DetachedInternalMsgID
	ch.Detached = false
	ch.DetachedInternalMsgID = ""

	var uch *upstreamChannel
	if n.conn != nil {
		uch = n.conn.channels.Get(ch.Name)

		n.conn.updateChannelAutoDetach(ch.Name)
	}

	n.forEachDownstream(func(dc *downstreamConn) {
		dc.SendMessage(ctx, &irc.Message{
			Prefix:  dc.prefix(),
			Command: "JOIN",
			Params:  []string{ch.Name},
		})

		if uch != nil {
			forwardChannel(ctx, dc, uch)
		}

		if detachedMsgID != "" {
			dc.sendTargetBacklog(ctx, n, ch.Name, detachedMsgID)
		}
	})
}

func (n *network) deleteChannel(ctx context.Context, name string) error {
	ch := n.channels.Get(name)
	if ch == nil {
		return fmt.Errorf("unknown channel %q", name)
	}
	if n.conn != nil {
		uch := n.conn.channels.Get(ch.Name)
		if uch != nil {
			uch.updateAutoDetach(0)
		}
	}

	if err := n.user.srv.db.DeleteChannel(ctx, ch.ID); err != nil {
		return err
	}
	n.channels.Del(name)
	return nil
}

func (n *network) updateCasemapping(newCasemap xirc.CaseMapping) {
	n.casemap = newCasemap
	n.channels.SetCaseMapping(newCasemap)
	n.delivered.m.SetCaseMapping(newCasemap)
	n.pushTargetsMutex.Lock()
	n.pushTargets.SetCaseMapping(newCasemap)
	n.pushTargetsMutex.Unlock()
	if uc := n.conn; uc != nil {
		uc.channels.SetCaseMapping(newCasemap)
		uc.channels.ForEach(func(_ string, uch *upstreamChannel) {
			uch.Members.SetCaseMapping(newCasemap)
		})
		uc.users.SetCaseMapping(newCasemap)
		uc.monitored.SetCaseMapping(newCasemap)
	}
	n.forEachDownstream(func(dc *downstreamConn) {
		dc.updateCasemapping()
	})
}

func (n *network) storeClientDeliveryReceipts(ctx context.Context, clientName string) {
	if !n.user.hasPersistentMsgStore() {
		return
	}

	var receipts []database.DeliveryReceipt
	n.delivered.ForEachTarget(func(target string) {
		msgID := n.delivered.LoadID(target, clientName)
		if msgID == "" {
			return
		}
		receipts = append(receipts, database.DeliveryReceipt{
			Target:        target,
			InternalMsgID: msgID,
		})
	})

	if err := n.user.srv.db.StoreClientDeliveryReceipts(ctx, n.ID, clientName, receipts); err != nil {
		n.logger.Error("failed to store delivery receipts", "client", clientName, "err", err)
	}
}

func (n *network) isHighlight(msg *irc.Message) bool {
	if msg.Command != "PRIVMSG" && msg.Command != "NOTICE" {
		return false
	}

	text := msg.Params[1]

	nick := database.GetNick(&n.user.User, &n.Network)
	if n.conn != nil {
		nick = n.conn.nick
	}

	// TODO: use case-mapping aware comparison here
	return msg.Prefix.Name != nick && isHighlight(text, nick)
}

func (n *network) detachedMessageNeedsRelay(ch *database.Channel, msg *irc.Message) bool {
	highlight := n.isHighlight(msg)
	return ch.RelayDetached == database.FilterMessage || ((ch.RelayDetached == database.FilterHighlight || ch.RelayDetached == database.FilterDefault) && highlight)
}

func (n *network) autoSaveSASLPlain(ctx context.Context, username, password string) {
	// User may have e.g. EXTERNAL mechanism configured. We do not want to
	// automatically erase the key pair or any other credentials.
	if n.SASL.Mechanism != "" && n.SASL.Mechanism != "PLAIN" && !xirc.IsSCRAMMechanism(n.SASL.Mechanism) {
		return
	}

	// A SCRAM mechanism takes the same credentials: keep it.
	if !xirc.IsSCRAMMechanism(n.SASL.Mechanism) {
		n.SASL.Mechanism = "PLAIN"
	}
	n.logger.Info("auto-saving SASL credentials", "mechanism", n.SASL.Mechanism, "username", username)
	n.SASL.Plain.Username = username
	n.SASL.Plain.Password = password
	if err := n.user.srv.db.StoreNetwork(ctx, n.user.ID, &n.Network); err != nil {
		n.logger.Error("failed to save SASL PLAIN credentials", "err", err)
	}
}

// broadcastWebPush broadcasts a Web Push message for the given IRC message.
//
// Broadcasting the message to all Web Push endpoints might take a while, so
// callers should call this function in a new goroutine.
func (n *network) broadcastWebPush(msg *irc.Message) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	subs, err := n.user.srv.db.ListWebPushSubscriptions(ctx, n.user.ID, n.ID)
	if err != nil {
		n.logger.Error("failed to list Web push subscriptions", "err", err)
		return
	}

	for _, sub := range subs {
		err := n.user.srv.sendWebPush(ctx, &webpush.Subscription{
			Endpoint: sub.Endpoint,
			Keys: webpush.Keys{
				Auth:   sub.Keys.Auth,
				P256dh: sub.Keys.P256DH,
			},
		}, sub.Keys.VAPID, msg)
		if errors.Is(err, errWebPushSubscriptionExpired) {
			if err := n.user.srv.db.DeleteWebPushSubscription(ctx, sub.ID); err != nil {
				n.logger.Error("failed to delete expired Web Push subscription", "endpoint", sub.Endpoint, "err", err)
			} else {
				n.logger.Debug("deleted expired Web Push subscription", "endpoint", sub.Endpoint)
			}
		} else if err != nil {
			n.logger.Warn("failed to send Web push notification", "endpoint", sub.Endpoint, "err", err)
			// If it failed for any reason and is old, delete it
			if time.Since(sub.UpdatedAt) > webpushPruneSubscriptionDelay {
				if err := n.user.srv.db.DeleteWebPushSubscription(ctx, sub.ID); err != nil {
					n.logger.Error("failed to delete pruned Web Push subscription", "endpoint", sub.Endpoint, "err", err)
				} else {
					n.logger.Info("deleted pruned Web Push subscription", "endpoint", sub.Endpoint)
				}
			}
		}
	}
}

type user struct {
	database.User
	srv    *Server
	logger *slog.Logger

	events chan event
	done   chan struct{}

	numDownstreamConns atomic.Int64
	// statusSnapshot is the user's live status for the admin service, set
	// by the user goroutine while it runs (see user_status.go).
	statusSnapshot atomic.Pointer[userStatusSnapshot]
	// channelCounts holds the per-network channel counts of the last
	// snapshot. Only used on the user goroutine.
	channelCounts []int
	// pluginClientCounts maps network names ("" for all) to client counts.
	pluginClientCounts atomic.Pointer[map[string]int]
	// pluginUpstreamNicks maps connected, registered network names to their current nick.
	pluginUpstreamNicks atomic.Pointer[map[string]string]
	// isAdmin mirrors User.Admin for goroutines other than the user
	// goroutine (e.g. network connection goroutines).
	isAdmin atomic.Bool
	// isEnabled mirrors User.Enabled, likewise
	isEnabled atomic.Bool

	networks        []*network
	downstreamConns []*downstreamConn
	msgStore        msgstore.Store
}

func newUser(srv *Server, record *database.User) *user {
	logger := srv.Logger.With("user", record.Username)

	var msgStore msgstore.Store
	switch srv.Config().MsgStore.Driver {
	case msgstore.DriverFS:
		msgStore = msgstore.NewFSStore(srv.Config().MsgStore.Source, record)
	case msgstore.DriverDB:
		msgStore = msgstore.NewDBStore(srv.db)
	case msgstore.DriverMemory:
		msgStore = msgstore.NewMemoryStore()
	}

	u := &user{
		User:     *record,
		srv:      srv,
		logger:   logger,
		events:   make(chan event, 64),
		done:     make(chan struct{}),
		msgStore: msgStore,
	}
	u.isAdmin.Store(record.Admin)
	u.isEnabled.Store(record.Enabled)
	return u
}

func (u *user) forEachUpstream(f func(uc *upstreamConn)) {
	for _, network := range u.networks {
		if network.conn == nil {
			continue
		}
		f(network.conn)
	}
}

func (u *user) getNetwork(name string) *network {
	for _, network := range u.networks {
		if network.Addr == name {
			return network
		}
		if network.Name != "" && network.Name == name {
			return network
		}
	}
	return nil
}

func (u *user) getNetworkByID(id int64) *network {
	for _, network := range u.networks {
		if network.ID == id {
			return network
		}
	}
	return nil
}

func (u *user) run() {
	defer func() {
		if u.msgStore != nil {
			if err := u.msgStore.Close(); err != nil {
				u.logger.Error("failed to close message store", "err", err)
			}
		}
		u.statusSnapshot.Store(nil)
		close(u.done)
	}()

	ctx, cancel := context.WithCancel(context.TODO())
	go func() {
		<-u.done
		cancel()
	}()

	networks, err := u.srv.db.ListNetworks(ctx, u.ID)
	if err != nil {
		u.logger.Error("failed to list networks", "err", err)
		return
	}

	sort.Slice(networks, func(i, j int) bool {
		return networks[i].ID < networks[j].ID
	})

	for _, record := range networks {
		record := record
		channels, err := u.srv.db.ListChannels(ctx, record.ID)
		if err != nil {
			u.logger.Error("failed to list channels", "network", record.GetName(), "err", err)
			continue
		}

		network := newNetwork(u, &record, channels)
		u.networks = append(u.networks, network)

		if u.hasPersistentMsgStore() {
			receipts, err := u.srv.db.ListDeliveryReceipts(ctx, record.ID)
			if err != nil {
				u.logger.Error("failed to load delivery receipts", "network", network.GetName(), "err", err)
				return
			}

			for _, rcpt := range receipts {
				network.delivered.StoreID(rcpt.Target, rcpt.Client, rcpt.InternalMsgID)
			}
		}

		go network.run()
	}

	u.publishStatus(false)
	for e := range u.events {
		// TODO: set a timeout for event handling

		_, upstreamMessage := e.(eventUpstreamMessage)
		switch e := e.(type) {
		case eventUpstreamConnected:
			uc := e.uc
			if uc.network.isStopped() {
				break
			}

			if e.resumed {
				uc.applyResumeState(ctx)
				uc.startAwayGrace()
			}

			uc.network.conn = uc
			uc.network.connectedAt = time.Now()
			uc.network.lastConnect = uc.connectInfo(uc.network.connectedAt)
			u.updatePluginUpstreamNicks()

			uc.updateAway(ctx)
			uc.updateMonitor(ctx)

			uc.forEachDownstream(func(dc *downstreamConn) {
				dc.updateSupportedCaps(ctx)

				if !dc.caps.IsEnabled(capSojuBouncerNetworks) {
					sendServiceNOTICE(ctx, dc, fmt.Sprintf("connected to %s", uc.network.GetName()))
				}

				dc.updateNick(ctx)
				dc.updateHost(ctx)
				dc.updateRealname(ctx)
				dc.updateAccount(ctx)
				dc.updateCasemapping()
				if e.resumed {
					dc.updateIsupport(ctx)
				}
			})
			u.notifyBouncerNetworkState(ctx, uc.network.ID, irc.Tags{
				"state": "connected",
				"error": "",
			})
			uc.network.lastError = nil
			if e.resumed {
				u.startResumed(ctx, uc)
			} else {
				u.startJoin(ctx, uc, e.delayJoin)
				uc.deliverRecovered(ctx)
			}
		case eventJoinRelease:
			u.handleJoinRelease(ctx, e)
		case eventUpstreamDisconnected:
			if e.uc.network.conn == e.uc {
				u.handleUpstreamDisconnected(ctx, e.uc)
			}
		case eventUpstreamConnectionError:
			network := e.net
			if network.isStopped() {
				break
			}

			if network.lastError == nil || network.lastError.Error() != e.err.Error() {
				network.forEachDownstream(func(dc *downstreamConn) {
					sendServiceNOTICE(ctx, dc, fmt.Sprintf("failed connecting/registering to %s: %v", network.GetName(), e.err))
				})
			}
			network.lastError = e.err
			u.notifyBouncerNetworkState(ctx, network.ID, irc.Tags{
				"error": network.lastError.Error(),
			})
		case eventUpstreamError:
			uc := e.uc
			if uc.network.isStopped() {
				break
			}

			uc.forEachDownstream(func(dc *downstreamConn) {
				sendServiceNOTICE(ctx, dc, fmt.Sprintf("disconnected from %s: %v", uc.network.GetName(), e.err))
			})
			uc.network.lastError = e.err
			u.notifyBouncerNetworkState(ctx, uc.network.ID, irc.Tags{
				"error": uc.network.lastError.Error(),
			})
		case eventUpstreamMessage:
			msg, uc := e.msg, e.uc
			if uc.isClosed() {
				uc.logger.Debug("ignoring message on closed connection", "line", redactIRCLine(msg))
				break
			}
			if err := uc.handleMessage(ctx, msg); err != nil {
				uc.logger.Warn("failed to handle message", "line", redactIRCLine(msg), "err", err)
			}
			uc.handledResumeLine(ctx)
		case eventChannelDetach:
			uc, name := e.uc, e.name
			c := uc.network.channels.Get(name)
			if c == nil || c.Detached {
				break
			}
			uc.network.detach(ctx, c)
			if err := uc.srv.db.StoreChannel(ctx, uc.network.ID, c); err != nil {
				u.logger.Error("failed to store updated detached channel", "channel", c.Name, "err", err)
			}
		case eventDownstreamConnected:
			dc := e.dc

			if dc.network != nil {
				dc.monitored.SetCaseMapping(dc.network.casemap)
			}

			if !u.Enabled && dc.appPassword.ID == "" && u.srv.Config().EnableUsersOnAuth {
				enabled := true
				err := u.updateUser(ctx, database.UserUpdate{Enabled: &enabled})
				if err != nil {
					dc.logger.Error("failed to enable user after successful authentication", "err", err)
				}
			}

			if !u.Enabled {
				dc.SendMessage(ctx, &irc.Message{
					Command: "ERROR",
					Params:  []string{"This bouncer account is disabled"},
				})
				e.admitted <- false
				break
			}

			if id := dc.appPassword.ID; id != "" {
				valid, err := u.srv.db.AppPasswords().Exists(ctx, u.ID, id)
				if err != nil || !valid {
					dc.SendMessage(ctx, &irc.Message{Command: "ERROR", Params: []string{"App password unavailable"}})
					e.admitted <- false
					break
				}
			}

			if err := dc.welcome(ctx, u); err != nil {
				if ircErr, ok := err.(ircError); ok {
					msg := ircErr.Message.Copy()
					msg.Prefix = dc.srv.prefix()
					dc.SendMessage(ctx, msg)
				} else {
					dc.SendMessage(ctx, &irc.Message{
						Command: "ERROR",
						Params:  []string{"Internal server error"},
					})
				}
				dc.logger.Warn("failed to handle new registered connection", "err", err)
				e.admitted <- false
				break
			}

			u.downstreamConns = append(u.downstreamConns, dc)
			u.numDownstreamConns.Add(1)
			u.updatePluginClientCounts()

			if network := dc.network; network != nil && network.lastError != nil {
				sendServiceNOTICE(ctx, dc, fmt.Sprintf("disconnected from %s: %v", network.GetName(), network.lastError))
			}
			for _, network := range u.networks {
				if (dc.network == nil || dc.network == network) && time.Now().Before(network.gapNoticeUntil) {
					sendServiceNOTICE(ctx, dc, gapNotice(network))
				}
			}

			u.forEachUpstream(func(uc *upstreamConn) {
				uc.updateAway(ctx)
			})

			if !dc.impersonating {
				u.bumpDownstreamInteractionTime(ctx)
			}
			if u.srv.pluginManager() != nil {
				u.srv.dispatchDownstreamConnected(ctx, u.Username, dc.networkName(), dc.remoteIP(), dc.id, dc.enabledCaps())
			}
			e.admitted <- true
		case eventDownstreamDisconnected:
			dc := e.dc

			removed := false
			for i := range u.downstreamConns {
				if u.downstreamConns[i] == dc {
					u.downstreamConns = append(u.downstreamConns[:i], u.downstreamConns[i+1:]...)
					u.numDownstreamConns.Add(-1)
					u.updatePluginClientCounts()
					removed = true
					break
				}
			}

			if dc.network != nil {
				dc.network.storeClientDeliveryReceipts(ctx, dc.clientName)
			}

			u.forEachUpstream(func(uc *upstreamConn) {
				uc.cancelPendingCommandsByDownstreamID(dc.id)
				uc.updateAway(ctx)
				uc.updateMonitor(ctx)
			})

			if !dc.impersonating {
				u.bumpDownstreamInteractionTime(ctx)
			}
			if removed && u.srv.pluginManager() != nil {
				u.srv.dispatchDownstreamDisconnected(ctx, u.Username, dc.networkName(), dc.remoteIP(), dc.id, dc.enabledCaps())
			}
		case eventDownstreamMessage:
			msg, dc := e.msg, e.dc
			if dc.isClosed() {
				dc.logger.Debug("ignoring message on closed connection", "line", redactIRCLine(msg))
				break
			}
			if err := dc.handleMessage(ctx, msg); err != nil {
				dc.logger.Warn("failed to handle message", "line", redactIRCLine(msg), "err", err)
				dc.Close()
			}
		case eventBroadcast:
			msg := e.msg
			for _, dc := range u.downstreamConns {
				dc.SendMessage(ctx, msg)
			}
		case eventTryRegainNick:
			e.uc.tryRegainNick(ctx, e.nick)
		case eventAwayTimer:
			e.uc.handleAwayTimer(ctx, e.gen)
		case eventUserRun:
			err := handleServiceCommand(&serviceContext{
				Context: adminapi.WithAuditActor(ctx, e.auditActor),
				user:    u,
				srv:     u.srv,
				busy:    e.busy,
				// Here we are setting an admin context on any user run command
				// that is run.
				// As a reminder, user run can only be run by an admin.
				// This enables admins to run actions on a user with admin rights,
				// for example to add a network past the user limit.
				// Non-admin users cannot run user run, not even on themselves,
				// so this cannot be used to escalate privileges.
				admin: true,
				print: func(text string) {
					// Avoid blocking on e.print in case our context is canceled.
					select {
					case <-ctx.Done():
					case e.ch <- userRunMsg{message: text}:
					}
				},
			}, e.params)
			// Publish before reporting the result, so that a status read
			// afterwards sees the change.
			u.publishStatus(false)
			select {
			case <-ctx.Done():
			case e.ch <- userRunMsg{err: err}:
			}
		case eventUserCall:
			e.fn(ctx, u)
		case eventPluginSend:
			u.handlePluginSend(ctx, e)
		case eventStop:
			for _, dc := range u.downstreamConns {
				dc.Close()
			}
			for _, n := range u.networks {
				n.stopWith(e.detach)

				n.delivered.ForEachClient(func(clientName string) {
					n.storeClientDeliveryReceipts(ctx, clientName)
				})
			}
			return
		default:
			panic(fmt.Sprintf("received unknown event type: %T", e))
		}
		u.publishStatus(upstreamMessage)
	}
}

func (u *user) handleUpstreamDisconnected(ctx context.Context, uc *upstreamConn) {
	defer func() {
		if u.srv.pluginManager() != nil {
			u.srv.dispatchUpstreamDisconnected(ctx, u.Username, uc.network.GetName(), uc.nick, uc.network.lastError)
		}
	}()

	uc.network.conn = nil
	u.updatePluginUpstreamNicks()

	uc.stopRegainNickTimer()
	uc.stopAwayTimer()
	uc.abortPendingCommands()

	uc.channels.ForEach(func(_ string, uch *upstreamChannel) {
		uch.updateAutoDetach(0)
	})

	uc.forEachDownstream(func(dc *downstreamConn) {
		dc.updateSupportedCaps(ctx)
	})

	// If the network has been removed, don't send a state change notification
	found := false
	for _, n := range u.networks {
		if n == uc.network {
			found = true
			break
		}
	}
	if !found {
		return
	}

	u.notifyBouncerNetworkState(ctx, uc.network.ID, irc.Tags{"state": "disconnected"})

	if uc.network.lastError == nil {
		uc.forEachDownstream(func(dc *downstreamConn) {
			if !dc.caps.IsEnabled(capSojuBouncerNetworks) {
				sendServiceNOTICE(ctx, dc, fmt.Sprintf("disconnected from %s", uc.network.GetName()))
			}
		})
	}
}

func (u *user) notifyBouncerNetworkState(ctx context.Context, networkID int64, attrs irc.Tags) {
	// Don't send state updates for removed networks
	found := false
	for _, network := range u.networks {
		if network.ID == networkID {
			found = true
			break
		}
	}
	if !found {
		return
	}

	netIDStr := fmt.Sprintf("%v", networkID)
	for _, dc := range u.downstreamConns {
		if dc.caps.IsEnabled(capSojuBouncerNetworksNotify) {
			dc.SendMessage(ctx, &irc.Message{
				Command: "BOUNCER",
				Params:  []string{"NETWORK", netIDStr, attrs.String()},
			})
		}
	}
}

func (u *user) addNetwork(network *network) {
	u.networks = append(u.networks, network)
	u.srv.pluginData.invalidate(u.Username)

	sort.Slice(u.networks, func(i, j int) bool {
		return u.networks[i].ID < u.networks[j].ID
	})

	go network.run()
}

func (u *user) removeNetwork(network *network) {
	network.stop()
	u.srv.pluginData.invalidate(u.Username)

	for _, dc := range u.downstreamConns {
		if dc.network != nil && dc.network == network {
			dc.Close()
		}
	}

	for i, n := range u.networks {
		if n == network {
			u.networks = append(u.networks[:i], u.networks[i+1:]...)
			u.updatePluginUpstreamNicks()
			return
		}
	}

	panic("tried to remove a non-existing network")
}

func (u *user) canEnableNewNetwork() error {
	max := u.MaxNetworks
	if max < 0 {
		max = u.srv.Config().MaxUserNetworks
	}
	if max < 0 {
		return nil
	}
	n := 0
	for _, network := range u.networks {
		if network.Enabled {
			n++
		}
	}
	if n >= max {
		return fmt.Errorf("maximum number of enabled networks reached")
	}
	return nil
}

func (u *user) checkNetwork(record *database.Network) error {
	url, err := record.URL()
	if err != nil {
		return err
	}
	if url.User != nil {
		return fmt.Errorf("%v:// URL must not have username and password information", url.Scheme)
	}
	if url.RawQuery != "" {
		return fmt.Errorf("%v:// URL must not have query values", url.Scheme)
	}
	if url.Fragment != "" {
		return fmt.Errorf("%v:// URL must not have a fragment", url.Scheme)
	}
	switch url.Scheme {
	case "ircs", "irc+insecure":
		if url.Host == "" {
			return fmt.Errorf("%v:// URL must have a host", url.Scheme)
		}
		if url.Path != "" {
			return fmt.Errorf("%v:// URL must not have a path", url.Scheme)
		}
	case "irc+unix", "unix":
		if !u.Admin {
			return fmt.Errorf("non-admin users cannot add networks with a unix address")
		}
		if url.Host != "" {
			return fmt.Errorf("%v:// URL must not have a host", url.Scheme)
		}
		if url.Path == "" {
			return fmt.Errorf("%v:// URL must have a path", url.Scheme)
		}
	default:
		return fmt.Errorf("unknown URL scheme %q", url.Scheme)
	}

	if record.GetName() == "" {
		return fmt.Errorf("network name cannot be empty")
	}
	if strings.HasPrefix(record.GetName(), "-") {
		// Can be mixed up with flags when sending commands to the service
		return fmt.Errorf("network name cannot start with a dash character")
	}

	for _, network := range u.networks {
		if network.GetName() == record.GetName() && network.ID != record.ID {
			return fmt.Errorf("a network with the name %q already exists", record.GetName())
		}
	}

	return nil
}

func (u *user) createNetwork(ctx context.Context, record *database.Network, enforceLimit bool) (*network, error) {
	if record.ID != 0 {
		panic("tried creating an already-existing network")
	}

	if enforceLimit && record.Enabled {
		if err := u.canEnableNewNetwork(); err != nil {
			return nil, err
		}
	}

	if err := u.checkNetwork(record); err != nil {
		return nil, err
	}
	if err := checkUpstreamInsecurePolicy(u.srv.Config().UpstreamInsecure, u.Admin, record); err != nil {
		return nil, err
	}

	network := newNetwork(u, record, nil)
	err := u.srv.db.StoreNetwork(ctx, u.ID, &network.Network)
	if err != nil {
		return nil, err
	}

	u.addNetwork(network)

	attrs := getNetworkAttrs(network)
	u.notifyBouncerNetworkState(ctx, network.ID, attrs)

	return network, nil
}

func (u *user) updateNetwork(ctx context.Context, record *database.Network, enforceLimit bool) (*network, error) {
	if record.ID == 0 {
		panic("tried updating a new network")
	}

	if enforceLimit && record.Enabled {
		if err := u.canEnableNewNetwork(); err != nil {
			return nil, err
		}
	}

	// If the nickname/realname is reset to the default, just wipe the
	// per-network setting
	if record.Nick == u.Nick {
		record.Nick = ""
	}
	if record.Realname == u.Realname {
		record.Realname = ""
	}

	if err := u.checkNetwork(record); err != nil {
		return nil, err
	}

	network := u.getNetworkByID(record.ID)
	if network == nil {
		panic("tried updating a non-existing network")
	}

	if err := checkUpstreamInsecurePolicyChange(u.srv.Config().UpstreamInsecure, u.Admin, &network.Network, record); err != nil {
		return nil, err
	}

	if err := u.srv.db.StoreNetwork(ctx, u.ID, record); err != nil {
		return nil, err
	}

	if oldName, newName := network.GetName(), record.GetName(); oldName != newName {
		u.srv.renameDebugTarget(ctx, u, oldName, newName)
	}

	return u.replaceNetwork(ctx, network, record), nil
}

// replaceNetwork starts a fresh upstream connection while retaining network state.
func (u *user) replaceNetwork(ctx context.Context, network *network, record *database.Network) *network {
	// Most network changes require us to re-connect to the upstream server

	channels := make([]database.Channel, 0, network.channels.Len())
	network.channels.ForEach(func(_ string, ch *database.Channel) {
		channels = append(channels, *ch)
	})

	updatedNetwork := newNetwork(u, record, channels)
	updatedNetwork.prevEngineClosed = network.engineClosed

	// If we're currently connected, disconnect and perform the necessary
	// bookkeeping
	network.stop()
	if network.conn != nil {
		// Note: this will set network.conn to nil
		u.handleUpstreamDisconnected(ctx, network.conn)
	}

	// Patch downstream connections to use our fresh updated network
	for _, dc := range u.downstreamConns {
		if dc.network != nil && dc.network == network {
			dc.network = updatedNetwork
		}
	}

	// We need to remove the network after patching downstream connections,
	// otherwise they'll get closed
	u.removeNetwork(network)

	// Transfer network attributes that aren't in the record
	updatedNetwork.delivered = network.delivered
	updatedNetwork.pushTargets = network.pushTargets
	if updatedNetwork.Enabled {
		updatedNetwork.lastError = network.lastError
	}
	updatedNetwork.updateCasemapping(network.casemap)

	// This will re-connect to the upstream server
	u.addNetwork(updatedNetwork)

	// TODO: only broadcast attributes that have changed
	attrs := getNetworkAttrs(updatedNetwork)
	u.notifyBouncerNetworkState(ctx, updatedNetwork.ID, attrs)

	return updatedNetwork
}

func (u *user) deleteNetwork(ctx context.Context, id int64) error {
	network := u.getNetworkByID(id)
	if network == nil {
		panic("tried deleting a non-existing network")
	}

	if err := u.srv.deleteNetworkWithDebugTarget(ctx, u, network); err != nil {
		return err
	}

	u.removeNetwork(network)

	idStr := fmt.Sprintf("%v", network.ID)
	for _, dc := range u.downstreamConns {
		if dc.caps.IsEnabled(capSojuBouncerNetworksNotify) {
			dc.SendMessage(ctx, &irc.Message{
				Command: "BOUNCER",
				Params:  []string{"NETWORK", idStr, "*"},
			})
		}
	}

	return nil
}

func (u *user) updateUser(ctx context.Context, update database.UserUpdate) error {
	record := u.User // copy
	update.Apply(&record)

	nickUpdated := u.Nick != record.Nick
	realnameUpdated := u.Realname != record.Realname
	enabledUpdated := u.Enabled != record.Enabled
	if err := u.srv.persistUserUpdate(ctx, u.ID, update); err != nil {
		return fmt.Errorf("failed to update user %q: %w", u.Username, err)
	}
	u.User = record
	u.isAdmin.Store(record.Admin)
	u.isEnabled.Store(record.Enabled)

	if nickUpdated {
		for _, network := range u.networks {
			if network.Nick != "" {
				continue
			}

			if uc := network.conn; uc != nil {
				uc.SendMessage(ctx, &irc.Message{
					Command: "NICK",
					Params:  []string{database.GetNick(&u.User, &network.Network)},
				})
			}
		}
	}

	if realnameUpdated || enabledUpdated {
		// Re-connect to networks which use the default realname
		var needUpdate []database.Network
		for _, network := range u.networks {
			// If only the realname was updated, maybe we can skip the
			// re-connect
			if realnameUpdated && !enabledUpdated {
				// If this network has a custom realname set, no need to
				// re-connect: the user-wide realname remains unused
				if network.Realname != "" {
					continue
				}

				// We only need to call updateNetwork for upstreams that don't
				// support setname
				if uc := network.conn; uc != nil && uc.caps.IsEnabled(capSetname) {
					uc.SendMessage(ctx, &irc.Message{
						Command: "SETNAME",
						Params:  []string{database.GetRealname(&u.User, &network.Network)},
					})
					continue
				}
			}

			needUpdate = append(needUpdate, network.Network)
		}

		var netErr error
		for _, net := range needUpdate {
			if _, err := u.updateNetwork(ctx, &net, false); err != nil {
				netErr = err
			}
		}
		if netErr != nil {
			return netErr
		}
	}

	if !u.Enabled {
		// TODO: send an error message before disconnecting
		for _, dc := range u.downstreamConns {
			dc.Close()
		}
	}

	return nil
}

// abort closes the user's client connections and stops its networks,
// leaving nubbe-engine sessions detached. It is called on the user goroutine
// after a panic, once nothing reads u.events any more.
func (u *user) abort() {
	for _, dc := range u.downstreamConns {
		dc.Close()
	}
	for _, n := range u.networks {
		n.stopWith(true)
	}
}

// sendEvent queues e for the user goroutine. It returns false, without
// blocking, once the user goroutine has exited (nobody reads u.events then).
func (u *user) sendEvent(e event) bool {
	select {
	case u.events <- e:
		return true
	case <-u.done:
		return false
	}
}

func (u *user) stop(ctx context.Context) error {
	select {
	case <-u.done:
		return nil // already stopped
	case u.events <- eventStop{}:
		// we've requested to stop, let's wait for the user goroutine to exit
	case <-ctx.Done():
		return ctx.Err()
	}

	select {
	case <-u.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (u *user) hasPersistentMsgStore() bool {
	if u.msgStore == nil {
		return false
	}
	return !msgstore.IsMemoryStore(u.msgStore)
}

func (u *user) FormatServerTime(t time.Time) string {
	if u.msgStore != nil && msgstore.IsFSStore(u.msgStore) {
		// The FS message store truncates message timestamps to the second,
		// so truncate them here to get consistent timestamps.
		t = t.Truncate(time.Second)
	}
	return xirc.FormatServerTime(t)
}

// localTCPAddr returns the local address to use when connecting to a host.
// A nil address is returned when the OS should automatically pick one.
func (u *user) localTCPAddr(remoteIP net.IP) (*net.TCPAddr, error) {
	upstreamUserIPs := u.srv.Config().UpstreamUserIPs
	if len(upstreamUserIPs) == 0 {
		return nil, nil
	}

	wantIPv6 := remoteIP.To4() == nil
	var ipNet *net.IPNet
	for _, in := range upstreamUserIPs {
		if wantIPv6 == (in.IP.To4() == nil) {
			ipNet = in
			break
		}
	}
	if ipNet == nil {
		return nil, nil
	}

	var ipInt big.Int
	ipInt.SetBytes(ipNet.IP)
	ipInt.Add(&ipInt, big.NewInt(u.ID+1))
	ip := net.IP(ipInt.Bytes())
	if !ipNet.Contains(ip) {
		return nil, fmt.Errorf("IP network %v too small", ipNet)
	}

	return &net.TCPAddr{IP: ip}, nil
}

func (u *user) bumpDownstreamInteractionTime(ctx context.Context) {
	at := time.Now()
	if err := u.srv.db.UpdateUserInteraction(ctx, u.ID, at); err != nil {
		u.logger.Error("failed to bump downstream interaction time", "err", err)
		return
	}
	u.DownstreamInteractedAt = at
}

// joinHoldTimeout bounds how long plugins may hold back channel joins.
const joinHoldTimeout = 30 * time.Second

// joinDelay is how long we wait before joining channels when asynchronous
// authentication (perform/connect commands, CertFP without SASL) may be in
// progress.
var joinDelay = 3 * time.Second

// joinGate tracks holds on rejoining saved channels after an upstream
// connection is registered. It is only accessed on the user goroutine.
type joinGate struct {
	pending     int
	performDone bool
	done        bool
	timer       *time.Timer
	release     func(force bool) func()
}

// expandPerformCommand substitutes placeholders in a perform command using the
// current upstream session state. Unknown %tokens% are left untouched.
func expandPerformCommand(raw string, uc *upstreamConn) string {
	if !strings.ContainsRune(raw, '%') {
		return raw
	}
	username := uc.network.Username
	if username == "" {
		username = uc.user.Username
	}
	realname := database.GetRealname(&uc.user.User, &uc.network.Network)
	networkName := uc.network.GetName()

	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		if raw[i] != '%' {
			b.WriteByte(raw[i])
			i++
			continue
		}
		if i+1 < len(raw) && raw[i+1] == '%' {
			b.WriteByte('%')
			i += 2
			continue
		}
		rest := raw[i+1:]
		end := strings.IndexByte(rest, '%')
		if end < 0 {
			b.WriteString(raw[i:])
			break
		}
		token := rest[:end]
		switch token {
		case "nick":
			b.WriteString(uc.nick)
			i += end + 2
		case "username":
			b.WriteString(username)
			i += end + 2
		case "realname":
			b.WriteString(realname)
			i += end + 2
		case "network":
			b.WriteString(networkName)
			i += end + 2
		default:
			b.WriteByte('%')
			i++
		}
	}
	return b.String()
}

// runPerformCommands executes the network's ordered perform (connect) commands
// after registration and authentication, expanding %nick% placeholders.
func (uc *upstreamConn) runPerformCommands(ctx context.Context) int {
	sent := 0
	for _, raw := range uc.network.ConnectCommands {
		expanded := expandPerformCommand(raw, uc)
		m, err := xirc.ParseMessage(expanded)
		if err != nil {
			uc.logger.Warn("failed to parse connect command", "command", xirc.RedactLine(raw), "err", err)
			continue
		}
		uc.SendMessage(ctx, m)
		sent++
	}
	if sent > 0 {
		uc.logger.Debug("sent connect commands", "count", sent)
	}
	return sent
}

// finishAuthJoinGate runs once all registration/auth holds have released. If
// the network has perform commands, it runs them in order and holds channel
// joins for joinDelay; otherwise it joins saved channels immediately.
func (u *user) finishAuthJoinGate(ctx context.Context, uc *upstreamConn, gate *joinGate) {
	if !gate.performDone && len(uc.network.ConnectCommands) > 0 {
		gate.performDone = true
		if sent := uc.runPerformCommands(ctx); sent > 0 {
			gate.pending = 1
			uc.logger.Debug("holding channel joins after perform commands", "count", sent)
			time.AfterFunc(joinDelay, gate.release(false))
			return
		}
	}
	gate.done = true
	uc.joinSavedChannels(ctx)
}

// startJoin dispatches the upstream-connected plugin hook, letting plugins
// hold back channel joins, runs ordered perform commands once auth holds
// release, and joins saved channels after perform finishes.
func (u *user) startJoin(ctx context.Context, uc *upstreamConn, delay bool) {
	gate := &joinGate{}

	release := func(force bool) func() {
		var once sync.Once
		return func() {
			once.Do(func() {
				go func() {
					select {
					case u.events <- eventJoinRelease{uc: uc, gate: gate, force: force}:
					case <-u.done:
					}
				}()
			})
		}
	}
	gate.release = release

	if delay {
		gate.pending++
		time.AfterFunc(joinDelay, release(false))
	}

	if u.srv.pluginManager() != nil {
		var mu sync.Mutex
		open := true
		hold := func() func() {
			mu.Lock()
			defer mu.Unlock()
			if !open {
				return func() {}
			}
			gate.pending++
			return release(false)
		}
		u.srv.dispatchUpstreamConnected(ctx, u.Username, uc.network.GetName(), uc.nick, false, hold)
		mu.Lock()
		open = false
		mu.Unlock()
	}

	if gate.pending == 0 {
		u.finishAuthJoinGate(ctx, uc, gate)
		return
	}
	uc.logger.Debug("holding channel joins", "holds", gate.pending)
	gate.timer = time.AfterFunc(joinHoldTimeout, release(true))
}

func (u *user) handleJoinRelease(ctx context.Context, e eventJoinRelease) {
	gate := e.gate
	if gate.done || e.uc.network.conn != e.uc || e.uc.isClosed() {
		return
	}
	if e.force {
		e.uc.logger.Warn("timed out waiting for plugins, joining channels anyway", "holds", gate.pending)
		gate.pending = 0
	} else {
		gate.pending--
	}
	if gate.pending > 0 {
		return
	}
	if gate.timer != nil {
		gate.timer.Stop()
		gate.timer = nil
	}
	if !gate.performDone {
		u.finishAuthJoinGate(ctx, e.uc, gate)
		return
	}
	gate.done = true
	e.uc.joinSavedChannels(ctx)
}

// joinSavedChannels joins the network's saved channels.
func (uc *upstreamConn) joinSavedChannels(ctx context.Context) {
	if uc.network.channels.Len() == 0 {
		return
	}
	var channels, keys []string
	uc.network.channels.ForEach(func(_ string, ch *database.Channel) {
		channels = append(channels, ch.Name)
		keys = append(keys, ch.Key)
	})
	for _, msg := range xirc.GenerateJoin(channels, keys) {
		uc.SendMessage(ctx, msg)
	}
}

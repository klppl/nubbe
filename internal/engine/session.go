package engine

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/xirc"
	"gopkg.in/irc.v4"
)

// frame is a server line. A live frame has raw and msg. A buffered frame
// keeps only replay, the line with a time tag, to save memory: line and
// message derive the rest from it when needed.
type frame struct {
	raw    string
	replay string
	at     time.Time
	// msg is raw parsed once by readServer, outside the session lock.
	msg *irc.Message
	// tagged is set when replay is raw with a time tag added by the engine.
	tagged bool
	// recovered is set for a line recovered from buffer persistence: it
	// belongs to an earlier connection, so it is not tracked, and it is
	// not buffered again.
	recovered bool
}

// frameOverhead estimates the memory a buffered frame keeps besides its
// line: the frame in the buffer slice, with the slice's spare capacity, and
// the rounding of the line's allocation. BenchmarkBufferedLineMemory
// measures it.
const frameOverhead = 72

func (f frame) wire() string {
	if f.replay != "" {
		return f.replay
	}
	return f.raw
}

// cost is what a frame counts against the buffer limits.
func (f frame) cost() int {
	return len(f.wire()) + frameOverhead
}

// line returns the line as the server sent it.
func (f frame) line() string {
	switch {
	case f.raw != "":
		return f.raw
	case !f.tagged:
		return f.replay
	}
	// Strip the "@time=…" tag that withTimeTag added
	i := strings.IndexAny(f.replay, "; ")
	if f.replay[i] == ';' {
		return "@" + f.replay[i+1:]
	}
	return f.replay[i+1:]
}

// message returns the parsed line, parsing a buffered frame again.
func (f frame) message() *irc.Message {
	if f.msg != nil {
		return f.msg
	}
	return parseMessage(f.line())
}

type stream struct {
	conn          net.Conn
	wake          chan struct{}
	done          chan struct{}
	stopping      bool
	gapUntilReply bool
	ending        bool
	queue         []frame
	bytes         int
}

type session struct {
	engine                *Engine
	id, addr, fingerprint string
	upstream              net.Conn
	connectedAt           time.Time
	done                  chan struct{}
	writeMu               sync.Mutex
	// lastRead is when a line was last read from the server (Unix
	// nanoseconds), for the liveness check.
	lastRead atomic.Int64

	// mu protects the attachment, state and queues. Socket I/O runs outside it.
	mu          sync.Mutex
	attached    *stream
	closing     bool
	dead        bool
	state       tracker
	snapshot    tracker
	detachedAt  time.Time
	buffer      []frame
	bufferBytes int
	gap         bool
	// file is the buffer file while detached, with buffer persistence.
	file *os.File
	// recovered holds lines recovered from buffer persistence, for the
	// first attach of a new session.
	recovered *recovered
}

func (s *session) info() (engineproto.SessionInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := engineproto.SessionInfo{
		Session:     s.id,
		Addr:        s.addr,
		Nick:        s.state.Nick,
		Attached:    s.attached != nil,
		ConnectedAt: s.connectedAt,
		Channels:    len(s.state.Channels),
		Buffered:    len(s.buffer),
		Gap:         s.gap,

		BufferedBytes: s.bufferBytes,
	}
	if !s.detachedAt.IsZero() {
		at := s.detachedAt
		info.DetachedAt = &at
	}
	return info, !s.dead && !s.closing
}

func (s *session) expired(cutoff time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.dead && !s.closing && s.attached == nil && !s.detachedAt.IsZero() && !s.detachedAt.After(cutoff)
}

func (s *session) attach(conn net.Conn, version int) *stream {
	s.mu.Lock()
	if old := s.attached; old != nil {
		old.stop()
		s.mu.Unlock()
		<-old.done
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	if s.dead || s.closing {
		return nil
	}
	if !s.detachedAt.IsZero() && s.resumeState().Nick == "" {
		// Only a session that has seen 001 can be resumed: nubbed would
		// otherwise take an unregistered connection for a registered one.
		return nil
	}

	st := &stream{
		conn:          conn,
		wake:          make(chan struct{}, 1),
		done:          make(chan struct{}),
		queue:         s.buffer,
		bytes:         s.bufferBytes,
		gapUntilReply: s.gap,
	}
	reply := &engineproto.Reply{
		Version:       version,
		EngineVersion: s.engine.opts().Version,
		OK:            true,
		LocalAddr:     s.upstream.LocalAddr().String(),
		RemoteAddr:    s.upstream.RemoteAddr().String(),
	}
	if rec := s.recovered; rec != nil {
		s.recovered = nil
		st.queue = append(rec.frames, st.queue...)
		for _, f := range rec.frames {
			st.bytes += f.cost()
		}
		reply.Recovered = len(rec.frames)
		reply.RecoveredGap = rec.gap
		if !rec.detachedAt.IsZero() {
			at := rec.detachedAt
			reply.RecoveredDetachedAt = &at
		}
	}
	if !s.detachedAt.IsZero() {
		s.persistRemove()
		s.state = s.resumeState()
		state := s.state.clone().SessionState
		state.DetachedAt = s.detachedAt
		state.Buffered = len(st.queue)
		state.Gap = s.gap
		reply.Resumed = true
		reply.State = &state
		s.engine.counters.resumes.Add(1)
	}
	s.snapshot = tracker{}
	s.dropBuffer()
	s.gap = false
	s.detachedAt = time.Time{}
	s.attached = st
	s.engine.opts().Logger.Debug("engine stream attached", "session", s.id, "resumed", reply.Resumed)
	go s.writeClient(st, reply)
	return st
}

// resumeState returns the state a resume reports, with the session lock
// held. Without a gap, it is the snapshot taken at detach, and it advances as
// replay reaches the stream: a second detach during replay can then save the
// unsent tail.
func (s *session) resumeState() tracker {
	if s.gap {
		return s.state
	}
	return s.snapshot
}

// stop is called with the session lock held. Closing the socket interrupts
// even a blocked writer so it can recover the undelivered queue.
func (st *stream) stop() {
	st.stopping = true
	st.conn.Close()
	st.signal()
}

func (st *stream) signal() {
	select {
	case st.wake <- struct{}{}:
	default:
	}
}

func (s *session) readClient(st *stream, r *bufio.Reader) {
	defer func() {
		s.mu.Lock()
		st.stop()
		s.mu.Unlock()
		<-st.done
	}()
	for {
		line, err := readLine(r)
		if err != nil {
			return
		}
		s.writeMu.Lock()
		s.mu.Lock()
		active := s.attached == st && !st.stopping && !s.closing && !s.dead
		s.mu.Unlock()
		if active {
			err = s.writeUpstream(line, time.Now().Add(closeTimeout))
		}
		s.writeMu.Unlock()
		if err != nil {
			s.abortUpstream()
		}
		if !active || err != nil {
			return
		}
	}
}

func (s *session) writeClient(st *stream, reply *engineproto.Reply) {
	defer close(st.done)
	defer s.recoverPanic("writing to nubbed")
	defer func() {
		s.sendPongs(s.endStream(st))
		s.engine.enforceBufferTotal()
	}()

	st.conn.SetWriteDeadline(time.Now().Add(streamTimeout))
	if err := engineproto.WriteReply(st.conn, reply); err != nil {
		return
	}
	s.mu.Lock()
	st.gapUntilReply = false
	s.mu.Unlock()
	var frames []frame
	var batch []byte
	for {
		s.mu.Lock()
		if st.stopping {
			s.mu.Unlock()
			return
		}
		if len(st.queue) == 0 {
			st.queue = nil
			ending := st.ending
			s.mu.Unlock()
			if ending {
				return
			}
			<-st.wake
			continue
		}
		// Take what is queued, up to writeBatchSize, for one write
		size := 0
		frames = frames[:0]
		for _, f := range st.queue {
			if size > 0 && size+len(f.wire()) > writeBatchSize {
				break
			}
			size += len(f.wire())
			frames = append(frames, f)
		}
		s.mu.Unlock()

		batch = batch[:0]
		for _, f := range frames {
			batch = append(batch, f.wire()...)
		}
		st.conn.SetWriteDeadline(time.Now().Add(streamTimeout))
		n, err := st.conn.Write(batch)
		s.delivered(st, frames, n)
		clear(frames)
		if err != nil {
			return
		}
	}
}

// writeBatchSize bounds a write to the stream. Replaying a large buffer
// takes one write per batch instead of one per line.
const writeBatchSize = 64 << 10

// endStream detaches the stream and returns PONGs for PINGs that were queued
// for it.
func (s *session) endStream(st *stream) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.stop()
	if s.attached != st {
		return nil
	}
	s.attached = nil
	if s.closing || s.dead {
		return nil
	}
	return s.detach(st.queue, st.gapUntilReply)
}

// delivered removes the frames whose bytes reached the stream from the front
// of its queue: those of frames that were written whole in the n bytes
// written. A frame cut short by a failed write is not delivered: it stays
// queued, and is buffered again when the stream ends.
func (s *session) delivered(st *stream, frames []frame, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attached != st {
		return
	}
	end := 0
	for _, f := range frames {
		end += len(f.wire())
		if end > n {
			return
		}
		if !f.recovered {
			s.state.track(rawMessage(f.line()), f.message())
		}
		st.bytes -= f.cost()
		st.queue[0] = frame{}
		st.queue = st.queue[1:]
	}
}

// recoverPanic must be deferred directly. A panic fails only this session:
// closing the upstream connection makes readServer tear it down. Locked
// sections release the lock with defer, so the teardown cannot deadlock.
func (s *session) recoverPanic(where string) {
	if err := recover(); err != nil {
		s.engine.opts().Logger.Error("panic in engine session", "session", s.id, "where", where, "err", err, "stack", string(debug.Stack()))
		s.abortUpstream()
	}
}

// detach snapshots the state at the last successful stream write. An
// undelivered line can be replayed, since the wire has no acknowledgement
// beyond a successful write to the Unix socket.
func (s *session) detach(pending []frame, overflow bool) []string {
	s.detachedAt = s.engine.opts().Now()
	s.gap = overflow
	s.engine.opts().Logger.Debug("engine stream detached", "session", s.id)
	if !overflow {
		s.snapshot = s.state.clone()
	}
	s.persistOpen()
	var pongs []string
	for _, f := range pending {
		if pong := s.bufferFrame(f); pong != "" {
			pongs = append(pongs, pong)
		}
	}
	return pongs
}

func (s *session) bufferFrame(f frame) string {
	if f.recovered {
		return "" // not delivered to the stream that ended: dropped
	}
	msg := f.message()
	if msg != nil && msg.Command == "PING" {
		pong := irc.Message{Command: "PONG", Params: msg.Params}
		return pong.String() + "\r\n"
	}
	s.state.track(rawMessage(f.line()), msg)
	if s.gap {
		return ""
	}
	if f.replay == "" {
		f.replay = withTimeTag(f, msg)
		f.tagged = f.replay != f.raw
	}
	// Keep only the replay line: line and message derive the rest
	f.raw = ""
	f.msg = nil
	opts := s.engine.opts()
	if len(s.buffer) >= opts.BufferLines || s.bufferBytes+f.cost() > opts.BufferBytes {
		s.overflow()
		return ""
	}
	s.buffer = append(s.buffer, f)
	s.addBufferBytes(f.cost())
	s.persistWrite(f.replay)
	return ""
}

// addBufferBytes counts bytes added to the detached buffer, for the session
// and the engine-wide total.
func (s *session) addBufferBytes(n int) {
	s.bufferBytes += n
	s.engine.buffered.Add(int64(n))
}

// dropBuffer empties the detached buffer.
func (s *session) dropBuffer() {
	s.engine.buffered.Add(-int64(s.bufferBytes))
	s.buffer = nil
	s.bufferBytes = 0
}

// overflow drops the buffer of a detached session and marks a gap, with
// the session lock held. State tracking continues.
func (s *session) overflow() {
	s.dropBuffer()
	s.snapshot = tracker{}
	s.gap = true
	s.engine.counters.bufferGaps.Add(1)
	s.persistOpen() // the header records the gap
}

// trimBuffer overflows a detached session that holds more than the
// current buffer limits, after Reconfigure lowered them.
func (s *session) trimBuffer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead || s.closing || s.attached != nil || s.gap || s.detachedAt.IsZero() {
		return
	}
	opts := s.engine.opts()
	if len(s.buffer) > opts.BufferLines || s.bufferBytes > opts.BufferBytes {
		s.overflow()
	}
}

func withTimeTag(f frame, msg *irc.Message) string {
	if msg != nil {
		if _, ok := msg.Tags["time"]; ok {
			return f.raw
		}
	}
	tag := "@time=" + f.at.UTC().Format(xirc.ServerTimeLayout)
	if tags, ok := strings.CutPrefix(f.raw, "@"); ok {
		return tag + ";" + tags
	}
	return tag + " " + f.raw
}

func (s *session) readServer() {
	defer close(s.done)
	err := s.readUpstream()
	s.abortUpstream()
	s.mu.Lock()
	s.dead = true
	s.dropBuffer()
	s.persistClose() // kept for a later connect to recover
	st := s.attached
	if st != nil {
		st.ending = true
		st.signal()
	}
	s.mu.Unlock()
	s.engine.forget(s)
	s.engine.opts().Logger.Info("IRC upstream closed", "session", s.id, "addr", s.addr, "error", err)
	if st != nil {
		// Give queued final lines a chance to reach nubbed while
		// ensuring a stalled stream still gets closed promptly.
		timer := time.AfterFunc(time.Second, func() { st.conn.Close() })
		<-st.done
		timer.Stop()
	}
}

// readUpstream reads server lines until an error. A panic ends only this
// session.
func (s *session) readUpstream() (err error) {
	defer func() {
		if r := recover(); r != nil {
			s.engine.opts().Logger.Error("panic in engine session", "session", s.id, "where", "reading from server", "err", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	r := bufio.NewReader(s.upstream)
	for {
		line, err := readLine(r)
		if err != nil {
			return err
		}
		s.lastRead.Store(time.Now().UnixNano())
		msg := parseMessage(line)
		if msg == nil {
			// Blank, whitespace-only and command-less lines carry nothing
			// to track or deliver. Buffered while detached, they would be
			// replayed as a tag-only "@time=… " line that nubbed rejects.
			if strings.TrimSpace(line) != "" {
				s.engine.opts().Logger.Debug("dropping malformed IRC line", "session", s.id)
			}
			continue
		}
		if isLivenessPong(msg) {
			continue
		}
		s.receive(frame{raw: line, at: s.engine.opts().Now(), msg: msg})
	}
}

// livenessToken is the PING token of the engine's liveness check. The
// matching PONG is neither relayed to nubbed nor buffered.
const livenessToken = "nubbe-engine-liveness"

func isLivenessPong(msg *irc.Message) bool {
	return msg.Command == "PONG" && len(msg.Params) > 0 && msg.Params[len(msg.Params)-1] == livenessToken
}

// watchLiveness detects a server that keeps the connection open but stopped
// sending, whether nubbed is attached or not: after PingInterval without a
// line it sends a PING, and if nothing arrives within PingTimeout it closes
// the connection. An attached nubbed then sees EOF and reconnects; a
// detached session is forgotten. A non-positive interval disables the
// check. Reconfigure changes the settings of running sessions too.
func (s *session) watchLiveness() {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	var pingedAt int64 // lastRead value when the PING was sent
	for {
		cfg := s.engine.opts()
		interval, timeout := cfg.PingInterval, cfg.PingTimeout
		var tick <-chan time.Time
		if interval > 0 && timeout > 0 {
			last := s.lastRead.Load()
			idle := time.Since(time.Unix(0, last))
			var wait time.Duration
			switch {
			case idle < interval:
				pingedAt = 0
				wait = interval - idle
			case idle >= interval+timeout && pingedAt == last:
				s.engine.opts().Logger.Warn("IRC upstream ping timeout, closing connection", "session", s.id, "addr", s.addr)
				s.engine.counters.pingTimeouts.Add(1)
				s.abortUpstream()
				return
			case pingedAt != last:
				pingedAt = last
				if !s.sendPing() {
					return
				}
				wait = timeout
			default:
				wait = interval + timeout - idle
			}
			timer.Reset(wait)
			tick = timer.C
		}
		select {
		case <-s.done:
			return
		case <-cfg.changed:
			timer.Stop()
		case <-tick:
		}
	}
}

// sendPing sends a liveness PING. It returns false if the session is closing
// or the write failed.
func (s *session) sendPing() bool {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	closing := s.closing || s.dead
	s.mu.Unlock()
	if closing {
		return false
	}
	if err := s.writeUpstream("PING :"+livenessToken+"\r\n", time.Now().Add(closeTimeout)); err != nil {
		s.abortUpstream()
		return false
	}
	return true
}

func (s *session) receive(f frame) {
	s.sendPongs(s.queueFrame(f))
	s.engine.enforceBufferTotal()
}

// queueFrame queues a server line for the attached stream, or buffers it
// while detached, and returns PONGs to send for buffered PINGs.
func (s *session) queueFrame(f frame) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil
	}
	var pongs []string
	if st := s.attached; st != nil {
		// Bound the live queue independently of small detach-buffer settings.
		// If the consumer falls this far behind, detach with a gap.
		if len(st.queue) >= max(DefaultBufferLines, s.engine.opts().BufferLines) ||
			st.bytes+f.cost() > max(DefaultBufferBytes, s.engine.opts().BufferBytes) {
			st.stop()
			s.attached = nil
			s.engine.counters.bufferGaps.Add(1)
			pongs = s.detach(st.queue, true)
			if pong := s.bufferFrame(f); pong != "" {
				pongs = append(pongs, pong)
			}
		} else {
			st.queue = append(st.queue, f)
			st.bytes += f.cost()
			st.signal()
		}
	} else if pong := s.bufferFrame(f); pong != "" {
		pongs = append(pongs, pong)
	}
	return pongs
}

func (s *session) sendPongs(pongs []string) {
	if len(pongs) == 0 {
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	closing := s.closing || s.dead
	s.mu.Unlock()
	if closing {
		return
	}
	deadline := time.Now().Add(closeTimeout)
	for _, pong := range pongs {
		if err := s.writeUpstream(pong, deadline); err != nil {
			s.abortUpstream()
			return
		}
	}
}

func (s *session) writeUpstream(line string, deadline time.Time) error {
	if err := s.upstream.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err := io.WriteString(s.upstream, line)
	return err
}

func (s *session) abortUpstream() {
	conn := s.upstream
	if secure, ok := conn.(*tls.Conn); ok {
		conn = secure.NetConn()
	}
	conn.Close()
}

func (s *session) quit(message string, deadline time.Time) {
	s.mu.Lock()
	if s.dead {
		s.mu.Unlock()
		return
	}
	first := !s.closing
	s.closing = true
	if s.attached != nil {
		s.attached.stop()
	}
	s.mu.Unlock()

	timer := time.AfterFunc(time.Until(deadline), s.abortUpstream)
	defer timer.Stop()
	if first {
		s.writeMu.Lock()
		err := s.writeUpstream("QUIT :"+message+"\r\n", deadline)
		s.writeMu.Unlock()
		if err != nil {
			s.abortUpstream()
		}
	}
	<-s.done
}

func rawMessage(line string) string {
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
}

func parseMessage(line string) *irc.Message {
	msg, _ := xirc.ParseMessage(rawMessage(line))
	return msg
}

func readLine(r *bufio.Reader) (string, error) {
	var line strings.Builder
	for {
		part, err := r.ReadSlice('\n')
		if line.Len()+len(part) > engineproto.MaxLineLength {
			return "", errors.New("IRC line too long")
		}
		if line.Len() == 0 && err == nil {
			return string(part), nil
		}
		line.Write(part)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line.String(), err
		}
	}
}

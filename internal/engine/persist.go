package engine

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Buffer persistence: with Options.BufferDir set, a detached session also
// appends what it buffers to a file, so that the lines survive an engine
// crash or restart. The file starts with a JSON header line, followed by
// the buffered lines exactly as they would be replayed.
//
// The file is written while detached and removed on resume, OpClose and
// expiry. It is kept when the engine stops or loses the IRC connection: a
// later OpConnect for the session with Request.Recover sends its lines
// ahead of the new connection's traffic (Reply.Recovered).

const persistExt = ".buf"

// persistHeader is the first line of a buffer file.
type persistHeader struct {
	Version    int       `json:"v"`
	Session    string    `json:"session"`
	DetachedAt time.Time `json:"detached_at"`
	// Gap is set when the buffer overflowed: no lines follow.
	Gap bool `json:"gap,omitempty"`
}

// persister owns the buffer directory and the periodic fsync.
type persister struct {
	dir string
	// sync is the sync interval, changed by setSync. wake tells syncLoop.
	sync atomic.Int64
	wake chan struct{}

	mu    sync.Mutex
	dirty map[*os.File]struct{}
}

func newPersister(dir string, sync time.Duration) (*persister, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("buffer directory: %v", err)
	}
	p := &persister{dir: dir, wake: make(chan struct{}, 1), dirty: make(map[*os.File]struct{})}
	p.sync.Store(int64(sync))
	return p, nil
}

// setSync changes the sync interval.
func (p *persister) setSync(d time.Duration) {
	p.sync.Store(int64(d))
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *persister) path(session string) string {
	return filepath.Join(p.dir, hex.EncodeToString([]byte(session))+persistExt)
}

// written records a write to f: it is synced now or by the next syncDirty.
func (p *persister) written(f *os.File) error {
	if p.sync.Load() <= 0 {
		return f.Sync()
	}
	p.mu.Lock()
	p.dirty[f] = struct{}{}
	p.mu.Unlock()
	return nil
}

// forget drops f from the dirty set before it is closed.
func (p *persister) forget(f *os.File) {
	p.mu.Lock()
	delete(p.dirty, f)
	p.mu.Unlock()
}

func (p *persister) syncDirty() {
	p.mu.Lock()
	files := make([]*os.File, 0, len(p.dirty))
	for f := range p.dirty {
		files = append(files, f)
	}
	clear(p.dirty)
	p.mu.Unlock()
	for _, f := range files {
		f.Sync() // a file closed meanwhile was synced by close
	}
}

// syncLoop syncs dirty files every sync interval until done is closed.
func (p *persister) syncLoop(done <-chan struct{}) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		var tick <-chan time.Time
		if d := time.Duration(p.sync.Load()); d > 0 {
			timer.Reset(d)
			tick = timer.C
		}
		select {
		case <-done:
			p.syncDirty()
			return
		case <-p.wake:
			timer.Stop()
			// Files written under the old interval may not be synced yet
			p.syncDirty()
		case <-tick:
			p.syncDirty()
		}
	}
}

// recovered is what a buffer file held.
type recovered struct {
	frames     []frame
	gap        bool
	detachedAt time.Time
}

// take reads and removes the buffer file of a session. It returns nil if
// there is none. A file that cannot be read whole is reported as a gap,
// with the lines read so far.
func (p *persister) take(session string, maxLines, maxBytes int) (*recovered, error) {
	path := p.path(session)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer os.Remove(path)
	defer f.Close()

	r := bufio.NewReader(f)
	line, err := readLine(r)
	var header persistHeader
	if err != nil || json.Unmarshal([]byte(line), &header) != nil || header.Session != session {
		return &recovered{gap: true}, fmt.Errorf("invalid buffer file %s", path)
	}
	rec := &recovered{gap: header.Gap, detachedAt: header.DetachedAt}
	var bytes int
	for {
		line, err := readLine(r)
		if errors.Is(err, io.EOF) && line == "" {
			break
		}
		if err != nil || !strings.HasSuffix(line, "\n") {
			// A line cut short by a crash, or a read error
			rec.gap = true
			break
		}
		msg := parseMessage(line)
		if msg == nil {
			continue
		}
		if len(rec.frames) >= maxLines || bytes+len(line) > maxBytes {
			rec.gap = true
			break
		}
		bytes += len(line)
		rec.frames = append(rec.frames, frame{raw: line, msg: msg, recovered: true})
	}
	return rec, nil
}

// remove deletes the buffer file of a session, if any.
func (p *persister) remove(session string) {
	os.Remove(p.path(session))
}

// expire removes buffer files not written for maxAge, except those of the
// sessions in live.
func (p *persister) expire(maxAge time.Duration, live map[string]bool) {
	entries, err := os.ReadDir(p.dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), persistExt)
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		session, err := hex.DecodeString(name)
		if err != nil || live[string(session)] {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(p.dir, entry.Name()))
		}
	}
}

// persistOpen starts the session's buffer file, with the session lock
// held. It replaces an existing file.
func (s *session) persistOpen() {
	p := s.engine.persist
	if p == nil {
		return
	}
	s.persistClose()
	f, err := os.OpenFile(p.path(s.id), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		s.persistFailed(err)
		return
	}
	s.file = f
	header, _ := json.Marshal(persistHeader{Version: 1, Session: s.id, DetachedAt: s.detachedAt, Gap: s.gap})
	s.persistWrite(string(header) + "\n")
}

// persistWrite appends to the buffer file, with the session lock held. A
// failed write removes the file: a partial buffer is not recovered.
func (s *session) persistWrite(line string) {
	if s.file == nil {
		return
	}
	if _, err := io.WriteString(s.file, line); err != nil {
		s.persistFailed(err)
		return
	}
	if err := s.engine.persist.written(s.file); err != nil {
		s.persistFailed(err)
	}
}

func (s *session) persistFailed(err error) {
	s.engine.opts().Logger.Warn("failed to persist buffer, the session's buffer only lives in memory", "session", s.id, "err", err)
	s.persistClose()
	s.engine.persist.remove(s.id)
}

// persistClose closes the buffer file, keeping it on disk.
func (s *session) persistClose() {
	if s.file == nil {
		return
	}
	s.engine.persist.forget(s.file)
	s.file.Close()
	s.file = nil
}

// persistRemove closes and deletes the buffer file.
func (s *session) persistRemove() {
	if s.engine.persist == nil {
		return
	}
	s.persistClose()
	s.engine.persist.remove(s.id)
}

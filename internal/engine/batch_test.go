package engine

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

// recordConn records what is written to it. After limit bytes, a write
// writes what fits and fails, like a stream that dies mid-batch.
type recordConn struct {
	net.Conn // nil: only the methods below are used
	mu       sync.Mutex
	buf      bytes.Buffer
	limit    int
	writes   int
	closed   bool
}

func (c *recordConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, net.ErrClosed
	}
	c.writes++
	if c.limit > 0 && c.buf.Len()+len(b) > c.limit {
		n := c.limit - c.buf.Len()
		c.buf.Write(b[:n])
		return n, errors.New("stream died")
	}
	return c.buf.Write(b)
}

func (c *recordConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}

func (c *recordConn) SetWriteDeadline(time.Time) error { return nil }

// lines returns the complete lines written after the reply line.
func (c *recordConn) lines(t *testing.T) []string {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	_, rest, ok := strings.Cut(c.buf.String(), "\n")
	if !ok {
		t.Fatal("no reply line")
	}
	lines := strings.SplitAfter(rest, "\r\n")
	if last := lines[len(lines)-1]; !strings.HasSuffix(last, "\r\n") {
		lines = lines[:len(lines)-1] // cut short: not delivered
	}
	return lines
}

// TestReplayBatchStreamDies resumes a large buffer on a stream that dies in
// the middle of a batch: the lines written whole count as delivered, the
// rest, including the line cut short, are replayed on the next attach.
func TestReplayBatchStreamDies(t *testing.T) {
	const count = 5000
	e := New(Options{BufferLines: count, BufferBytes: 1 << 30, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return epoch }})
	upstream, other := net.Pipe()
	t.Cleanup(func() { upstream.Close(); other.Close() })
	s := &session{engine: e, id: "s", upstream: upstream, state: newTracker()}
	s.state.Nick = "me"
	var want []string
	s.mu.Lock()
	s.detach(nil, false)
	for i := range count {
		line := fmt.Sprintf(":bob PRIVMSG #a :line %d\r\n", i)
		f := frame{raw: line, at: epoch, msg: parseMessage(line)}
		s.bufferFrame(f)
		want = append(want, withTimeTag(f, f.msg))
	}
	s.mu.Unlock()

	attach := func(conn *recordConn) {
		t.Helper()
		st := s.attach(conn, engineproto.Version)
		if st == nil {
			t.Fatal("attach failed")
		}
		if conn.limit > 0 {
			<-st.done
			return
		}
		// Wait for the queue to drain, then end the stream
		deadline := time.Now().Add(testTimeout)
		for {
			s.mu.Lock()
			drained := len(st.queue) == 0
			s.mu.Unlock()
			if drained || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		s.mu.Lock()
		st.stop()
		s.mu.Unlock()
		<-st.done
	}

	// Die in the middle of a line, past the first batch
	first := &recordConn{limit: 3*writeBatchSize/2 + 7}
	attach(first)
	got := first.lines(t)
	if len(got) == 0 || len(got) >= count {
		t.Fatalf("first stream got %d lines", len(got))
	}
	s.mu.Lock()
	buffered := len(s.buffer)
	s.mu.Unlock()
	if buffered != count-len(got) {
		t.Fatalf("%d lines delivered, %d buffered again, want %d in all", len(got), buffered, count)
	}

	second := &recordConn{}
	attach(second)
	got = append(got, second.lines(t)...)
	if len(got) != count {
		t.Fatalf("got %d lines in all, want %d", len(got), count)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
	// One write for the reply, then one per batch
	size := 0
	for _, line := range want {
		size += len(line)
	}
	if max := 2 + size/writeBatchSize + 2; second.writes > max {
		t.Errorf("%d writes to replay %d bytes, want at most %d", second.writes, size, max)
	}
	t.Logf("replayed %d lines (%d bytes) in %d writes", count, size, first.writes+second.writes)
}

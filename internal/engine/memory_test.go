package engine

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

// bufferedLineCost buffers n lines in a detached session and returns the
// heap it keeps per line and the bytes the session counts per line.
func bufferedLineCost(n int, format string) (heap, counted float64) {
	e := New(Options{BufferLines: n + 1, BufferBytes: 1 << 40, Logger: slog.New(slog.DiscardHandler)})
	s := &session{engine: e, state: newTracker(), detachedAt: epoch}
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf(format, i)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i, line := range lines {
		lines[i] = ""
		s.bufferFrame(frame{raw: line, at: epoch, msg: parseMessage(line)})
	}
	lines = nil
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(s)
	// The input lines were already allocated: buffering keeps them, so
	// count them as kept.
	inputBytes := 0
	for i := range n {
		inputBytes += len(fmt.Sprintf(format, i))
	}
	heap = float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)+int64(inputBytes)) / float64(n)
	counted = float64(s.bufferBytes) / float64(n)
	return heap, counted
}

var memoryLines = []struct{ name, format string }{
	{"untagged", ":nick%d!user@host.example.org PRIVMSG #channel :a typical chat line of moderate length here\r\n"},
	{"tagged", "@time=2026-12-07T21:00:00.123Z;account=nick;msgid=abcdef%d :nick!user@host.example.org PRIVMSG #channel :a typical chat line of moderate length here\r\n"},
}

// BenchmarkBufferedLineMemory reports the heap a buffered line keeps
// (heap-B/line) and what -buffer-bytes counts for it (counted-B/line).
func BenchmarkBufferedLineMemory(b *testing.B) {
	for _, tt := range memoryLines {
		b.Run(tt.name, func(b *testing.B) {
			var heap, counted float64
			for b.Loop() {
				heap, counted = bufferedLineCost(20000, tt.format)
			}
			b.ReportMetric(heap, "heap-B/line")
			b.ReportMetric(counted, "counted-B/line")
		})
	}
}

// TestBufferedLineMemory checks that -buffer-bytes counts roughly what a
// buffered line keeps in memory.
func TestBufferedLineMemory(t *testing.T) {
	for _, tt := range memoryLines {
		heap, counted := bufferedLineCost(5000, tt.format)
		t.Logf("%s: heap %.0f B/line, counted %.0f B/line", tt.name, heap, counted)
		if counted < heap/2 || counted > heap*2 {
			t.Errorf("%s: counted %.0f B/line, heap %.0f B/line", tt.name, counted, heap)
		}
	}
}

func TestFrameLine(t *testing.T) {
	for _, raw := range []string{
		":bob PRIVMSG #a :hi\r\n",
		"@msgid=1;account=bob :bob PRIVMSG #a :hi; there\r\n",
		"@time=2026-01-01T00:00:00.000Z :bob PRIVMSG #a :hi\r\n",
	} {
		f := frame{raw: raw, at: epoch, msg: parseMessage(raw)}
		f.replay = withTimeTag(f, f.msg)
		f.tagged = f.replay != f.raw
		f.raw, f.msg = "", nil
		if got := f.line(); got != raw {
			t.Errorf("line() = %q, want %q", got, raw)
		}
		if msg := f.message(); msg == nil || msg.Command != "PRIVMSG" {
			t.Errorf("message() = %v", msg)
		}
	}
}

func TestBufferTotal(t *testing.T) {
	line := ":bob PRIVMSG #a :0123456789"
	cost := len(withTimeTag(frame{raw: line + "\r\n", at: epoch}, parseMessage(line))) + frameOverhead
	e, client, _ := testEngine(t, Options{BufferTotalBytes: 5 * cost, Now: func() time.Time { return epoch }})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}
	var servers []*ircPeer
	for _, id := range []string{"big", "small"} {
		conn, _, err := client.Connect(context.Background(), id, dial)
		if err != nil {
			t.Fatal(err)
		}
		stream := peer(t, conn)
		server := accept()
		server.send(":irc 001 Alex :Welcome")
		stream.expect(":irc 001 Alex :Welcome")
		conn.Close()
		servers = append(servers, server)
	}
	big, small := servers[0], servers[1]
	barrier := func(p *ircPeer) {
		p.send("PING :barrier")
		p.expect("PONG barrier")
	}
	buffered := func() map[string]engineproto.SessionInfo {
		infos, err := client.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]engineproto.SessionInfo{}
		for _, info := range infos {
			m[info.Session] = info
		}
		return m
	}
	waitSessions(t, client, func(s []engineproto.SessionInfo) bool {
		return len(s) == 2 && !s[0].Attached && !s[1].Attached
	})
	big.send(line, line, line, line)
	barrier(big)
	small.send(line)
	barrier(small)
	if st := e.Stats(); st.BufferedLines != 5 || st.BufferedBytes != 5*cost || st.SessionsWithGap != 0 {
		t.Fatalf("stats at the limit = %+v", st)
	}

	// The line that crosses the total drops the largest buffer, not the
	// receiving one
	small.send(line)
	barrier(small)
	m := buffered()
	if m["big"].Buffered != 0 || !m["big"].Gap || m["small"].Buffered != 2 || m["small"].Gap {
		t.Fatalf("sessions after crossing the total = %+v", m)
	}
	if st := e.Stats(); st.BufferedBytes != 2*cost || e.buffered.Load() != int64(2*cost) {
		t.Fatalf("stats after crossing the total = %+v, total %d", st, e.buffered.Load())
	}

	// Lowering the total trims as well
	e.Reconfigure(Options{BufferTotalBytes: cost})
	if m := buffered(); m["small"].Buffered != 0 || !m["small"].Gap {
		t.Fatalf("sessions after lowering the total = %+v", m)
	}
	if e.buffered.Load() != 0 {
		t.Fatalf("total after trimming = %d", e.buffered.Load())
	}

	// Resuming releases the buffer from the total
	e.Reconfigure(Options{BufferTotalBytes: -1})
	small.send(line)
	barrier(small)
	conn, rep, err := client.Connect(context.Background(), "small", dial)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if !rep.Resumed || e.buffered.Load() != 0 {
		t.Fatalf("after resume: %+v, total %d", rep, e.buffered.Load())
	}
}

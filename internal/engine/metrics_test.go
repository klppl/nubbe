package engine

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/klppl/nubbe/internal/engineproto"
)

func waitStats(t *testing.T, e *Engine, ready func(Stats) bool) Stats {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for {
		st := e.Stats()
		if ready(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("unexpected stats: %+v", st)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestStats(t *testing.T) {
	e, client, _ := testEngine(t, Options{BufferLines: 2, BufferBytes: 4096})
	addr, accept := fakeIRC(t, nil)
	dial := &engineproto.DialOptions{Addr: addr}

	// A failed dial
	if _, _, err := client.Connect(context.Background(), "bad", &engineproto.DialOptions{Addr: "127.0.0.1:1"}); err == nil {
		t.Fatal("expected dial error")
	}

	first, _ := connect(t, client, dial)
	server := accept()
	server.send(":irc 001 Alex :Welcome")
	first.expect(":irc 001 Alex :Welcome")
	waitStats(t, e, func(st Stats) bool {
		return st.Sessions == 1 && st.Attached == 1 && st.Connects == 1 && st.DialErrors == 1
	})

	first.Close()
	waitDetached(t, client, 0, false)
	server.send(":bob PRIVMSG Alex :one")
	waitDetached(t, client, 1, false)
	st := e.Stats()
	if st.Detached != 1 || st.Attached != 0 || st.BufferedLines != 1 || st.BufferedBytes == 0 || st.SessionsWithGap != 0 {
		t.Fatalf("detached stats: %+v", st)
	}
	infos, err := client.List(context.Background())
	if err != nil || len(infos) != 1 || infos[0].BufferedBytes != st.BufferedBytes {
		t.Fatalf("List = %+v, %v; want %d buffered bytes", infos, err, st.BufferedBytes)
	}

	// Overflow the two-line buffer
	server.send(":bob PRIVMSG Alex :two", ":bob PRIVMSG Alex :three")
	waitDetached(t, client, 0, true)
	st = e.Stats()
	if st.BufferGaps != 1 || st.SessionsWithGap != 1 || st.BufferedLines != 0 {
		t.Fatalf("gap stats: %+v", st)
	}

	second, rep := connect(t, client, dial)
	if !rep.Resumed {
		t.Fatal("expected a resume")
	}
	server.send(":bob PRIVMSG Alex :live")
	second.expect(":bob PRIVMSG Alex :live")
	st = waitStats(t, e, func(st Stats) bool { return st.Attached == 1 })
	if st.Resumes != 1 || st.Detached != 0 || st.SessionsWithGap != 0 {
		t.Fatalf("resumed stats: %+v", st)
	}

	got := gather(t, e)
	for name, want := range map[string]float64{
		`nubbe_engine_resumes_total`:              1,
		`nubbe_engine_sessions{state="attached"}`: 1,
		`nubbe_engine_sessions{state="detached"}`: 0,
		`nubbe_engine_dial_errors_total`:          1,
		`nubbe_engine_connects_total`:             1,
		`nubbe_engine_buffer_gaps_total`:          1,
		`nubbe_engine_ping_timeouts_total`:        0,
		`nubbe_engine_buffered_lines`:             0,
		`nubbe_engine_buffered_bytes`:             0,
		`nubbe_engine_sessions_with_gap`:          0,
	} {
		if v, ok := got[name]; !ok || v != want {
			t.Errorf("%s = %v (present %v), want %v", name, v, ok, want)
		}
	}
	if len(got) != 10 {
		t.Errorf("collector has %d metrics, want 10: %v", len(got), got)
	}
}

func TestStatsPingTimeout(t *testing.T) {
	e, client, _ := testEngine(t, livenessOptions())
	addr, accept := fakeIRC(t, nil)
	stream, _ := connect(t, client, &engineproto.DialOptions{Addr: addr})
	server := accept()
	server.expectPing()
	server.expectClosed()
	stream.expectClosed()
	waitStats(t, e, func(st Stats) bool { return st.PingTimeouts == 1 && st.Sessions == 0 })
}

// gather collects the engine's metrics as name{labels} to value.
func gather(t *testing.T, e *Engine) map[string]float64 {
	t.Helper()
	registry := prometheus.NewPedanticRegistry()
	registry.MustRegister(e.Collector())
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]float64)
	for _, f := range families {
		for _, m := range f.GetMetric() {
			name := f.GetName()
			for _, l := range m.GetLabel() {
				name += `{` + l.GetName() + `="` + l.GetValue() + `"}`
			}
			v := m.GetGauge().GetValue()
			if m.Counter != nil {
				v = m.GetCounter().GetValue()
			}
			got[name] = v
		}
	}
	return got
}

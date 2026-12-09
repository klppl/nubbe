package engine

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// counters are the engine's event counters, for Stats and the Prometheus
// collector. They only grow.
type counters struct {
	connects     atomic.Uint64
	dialErrors   atomic.Uint64
	resumes      atomic.Uint64
	pingTimeouts atomic.Uint64
	bufferGaps   atomic.Uint64
}

// Stats is a snapshot of the engine's sessions and event counters.
type Stats struct {
	// Sessions, Attached and Detached count live sessions. A session is
	// either attached or detached.
	Sessions, Attached, Detached int
	// BufferedLines and BufferedBytes are what detached sessions hold to
	// replay on resume.
	BufferedLines, BufferedBytes int
	// SessionsWithGap counts detached sessions that dropped lines.
	SessionsWithGap int

	// Counters since the engine started.
	Connects     uint64 // new IRC connections dialed
	DialErrors   uint64 // failed dials
	Resumes      uint64 // detached sessions resumed by nubbed
	PingTimeouts uint64 // connections closed by the liveness check
	BufferGaps   uint64 // times a session started dropping lines
}

// Stats returns a snapshot of the engine's sessions and counters.
func (e *Engine) Stats() Stats {
	st := Stats{
		Connects:     e.counters.connects.Load(),
		DialErrors:   e.counters.dialErrors.Load(),
		Resumes:      e.counters.resumes.Load(),
		PingTimeouts: e.counters.pingTimeouts.Load(),
		BufferGaps:   e.counters.bufferGaps.Load(),
	}
	for _, s := range e.allSessions() {
		s.mu.Lock()
		if !s.dead && !s.closing {
			st.Sessions++
			if s.attached != nil {
				st.Attached++
			} else {
				st.Detached++
				st.BufferedLines += len(s.buffer)
				st.BufferedBytes += s.bufferBytes
				if s.gap {
					st.SessionsWithGap++
				}
			}
		}
		s.mu.Unlock()
	}
	return st
}

// Collector returns a Prometheus collector for the engine's Stats.
func (e *Engine) Collector() prometheus.Collector {
	return &collector{engine: e}
}

type collector struct {
	engine *Engine
}

var (
	descSessions = prometheus.NewDesc("nubbe_engine_sessions",
		"Current number of IRC sessions held by the engine, by state", []string{"state"}, nil)
	descBufferedLines = prometheus.NewDesc("nubbe_engine_buffered_lines",
		"Lines buffered by detached sessions for replay", nil, nil)
	descBufferedBytes = prometheus.NewDesc("nubbe_engine_buffered_bytes",
		"Bytes buffered by detached sessions for replay", nil, nil)
	descSessionsWithGap = prometheus.NewDesc("nubbe_engine_sessions_with_gap",
		"Detached sessions that dropped lines because their buffer was full", nil, nil)
	descConnects = prometheus.NewDesc("nubbe_engine_connects_total",
		"Total number of IRC connections dialed", nil, nil)
	descDialErrors = prometheus.NewDesc("nubbe_engine_dial_errors_total",
		"Total number of failed IRC dials", nil, nil)
	descResumes = prometheus.NewDesc("nubbe_engine_resumes_total",
		"Total number of detached sessions resumed", nil, nil)
	descPingTimeouts = prometheus.NewDesc("nubbe_engine_ping_timeouts_total",
		"Total number of IRC connections closed by the liveness check", nil, nil)
	descBufferGaps = prometheus.NewDesc("nubbe_engine_buffer_gaps_total",
		"Total number of times a session dropped lines because its buffer was full", nil, nil)
)

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{descSessions, descBufferedLines, descBufferedBytes,
		descSessionsWithGap, descConnects, descDialErrors, descResumes, descPingTimeouts, descBufferGaps} {
		ch <- d
	}
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	st := c.engine.Stats()
	gauge := func(d *prometheus.Desc, v int, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, float64(v), labels...)
	}
	counter := func(d *prometheus.Desc, v uint64) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.CounterValue, float64(v))
	}
	gauge(descSessions, st.Attached, "attached")
	gauge(descSessions, st.Detached, "detached")
	gauge(descBufferedLines, st.BufferedLines)
	gauge(descBufferedBytes, st.BufferedBytes)
	gauge(descSessionsWithGap, st.SessionsWithGap)
	counter(descConnects, st.Connects)
	counter(descDialErrors, st.DialErrors)
	counter(descResumes, st.Resumes)
	counter(descPingTimeouts, st.PingTimeouts)
	counter(descBufferGaps, st.BufferGaps)
}

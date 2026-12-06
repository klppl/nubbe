package logging

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// DefaultRingSize is the default number of records retained by a Ring.
const DefaultRingSize = 1000

// Record is a log record retained in a Ring. Attributes are flattened: keys
// inside groups are joined with dots.
type Record struct {
	Time    time.Time
	Level   slog.Level
	Message string
	Attrs   map[string]string
}

// Ring is a fixed-size in-memory buffer of the most recent log records. It
// is safe for concurrent use.
type Ring struct {
	mu   sync.Mutex
	buf  []Record
	next int
	full bool
}

// NewRing creates a ring retaining up to size records. size <= 0 selects
// DefaultRingSize.
func NewRing(size int) *Ring {
	if size <= 0 {
		size = DefaultRingSize
	}
	return &Ring{buf: make([]Record, size)}
}

func (r *Ring) add(rec Record) {
	r.mu.Lock()
	r.buf[r.next] = rec
	r.next++
	if r.next == len(r.buf) {
		r.next = 0
		r.full = true
	}
	r.mu.Unlock()
}

// Recent returns up to limit of the most recent records whose level is at
// least minLevel, oldest first. limit <= 0 means no limit.
func (r *Ring) Recent(limit int, minLevel slog.Level) []Record {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := r.next
	if r.full {
		n = len(r.buf)
	}
	var out []Record
	for i := 0; i < n; i++ {
		if limit > 0 && len(out) >= limit {
			break
		}
		// Walk backwards from the newest record
		idx := (r.next - 1 - i + len(r.buf)) % len(r.buf)
		if rec := r.buf[idx]; rec.Level >= minLevel {
			out = append(out, rec)
		}
	}
	slices.Reverse(out)
	return out
}

// Handler returns a slog.Handler storing every record it handles in r.
func (r *Ring) Handler() slog.Handler {
	return &ringHandler{ring: r}
}

type ringAttr struct {
	key, value string
}

type ringHandler struct {
	ring   *Ring
	prefix string // group prefix, e.g. "a.b."
	attrs  []ringAttr
}

func (h *ringHandler) Enabled(context.Context, slog.Level) bool {
	return true
}

func (h *ringHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]string, len(h.attrs)+r.NumAttrs())
	for _, a := range h.attrs {
		attrs[a.key] = a.value
	}
	r.Attrs(func(a slog.Attr) bool {
		flattenAttr(h.prefix, a, func(k, v string) {
			attrs[k] = v
		})
		return true
	})
	h.ring.add(Record{
		Time:    r.Time,
		Level:   r.Level,
		Message: r.Message,
		Attrs:   attrs,
	})
	return nil
}

func (h *ringHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	c.attrs = slices.Clip(c.attrs)
	for _, a := range attrs {
		flattenAttr(h.prefix, a, func(k, v string) {
			c.attrs = append(c.attrs, ringAttr{k, v})
		})
	}
	return &c
}

func (h *ringHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.prefix = h.prefix + name + "."
	return &c
}

func flattenAttr(prefix string, a slog.Attr, f func(k, v string)) {
	v := a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	if v.Kind() == slog.KindGroup {
		p := prefix
		if a.Key != "" {
			p += a.Key + "."
		}
		for _, ga := range v.Group() {
			flattenAttr(p, ga, f)
		}
		return
	}
	f(prefix+a.Key, v.String())
}

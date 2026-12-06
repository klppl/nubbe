package logging

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
)

// DebugTarget selects records to log at debug level regardless of the
// global level. An empty Network matches all networks of the user.
type DebugTarget struct {
	User    string
	Network string
}

// debugTargets is a concurrency-safe set of DebugTarget.
type debugTargets struct {
	mu    sync.RWMutex
	set   map[DebugTarget]struct{}
	users map[string]int // number of targets per user
	n     atomic.Int32
}

func newDebugTargets() *debugTargets {
	return &debugTargets{
		set:   make(map[DebugTarget]struct{}),
		users: make(map[string]int),
	}
}

func (t *debugTargets) add(target DebugTarget) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.set[target]; ok {
		return false
	}
	t.set[target] = struct{}{}
	t.users[target.User]++
	t.n.Add(1)
	return true
}

func (t *debugTargets) remove(target DebugTarget) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.set[target]; !ok {
		return false
	}
	delete(t.set, target)
	if t.users[target.User]--; t.users[target.User] == 0 {
		delete(t.users, target.User)
	}
	t.n.Add(-1)
	return true
}

func (t *debugTargets) list() []DebugTarget {
	t.mu.RLock()
	l := make([]DebugTarget, 0, len(t.set))
	for target := range t.set {
		l = append(l, target)
	}
	t.mu.RUnlock()
	sort.Slice(l, func(i, j int) bool {
		if l[i].User != l[j].User {
			return l[i].User < l[j].User
		}
		return l[i].Network < l[j].Network
	})
	return l
}

func (t *debugTargets) empty() bool {
	return t.n.Load() == 0
}

func (t *debugTargets) hasUser(user string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.users[user] > 0
}

func (t *debugTargets) match(user, network string) bool {
	if user == "" || t.empty() {
		return false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if _, ok := t.set[DebugTarget{User: user}]; ok {
		return true
	}
	if network == "" {
		return false
	}
	_, ok := t.set[DebugTarget{User: user, Network: network}]
	return ok
}

// filterHandler passes records at or above the global level, plus records
// below it whose "user" (and "network") attributes match a debug target.
// Attributes added via WithAttrs are tracked so that loggers created with
// Logger.With are matched too. Only top-level attributes (outside groups)
// are considered.
type filterHandler struct {
	level   slog.Leveler
	targets *debugTargets
	next    slog.Handler

	user, network string
	inGroup       bool
}

func (h *filterHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if level >= h.level.Level() {
		return h.next.Enabled(ctx, level)
	}
	if h.targets.empty() {
		return false
	}
	if h.user != "" && !h.targets.hasUser(h.user) {
		return false
	}
	return h.next.Enabled(ctx, level)
}

func (h *filterHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level >= h.level.Level() {
		return h.next.Handle(ctx, r)
	}
	user, network := h.user, h.network
	if !h.inGroup {
		r.Attrs(func(a slog.Attr) bool {
			matchAttr(a, &user, &network)
			return true
		})
	}
	if !h.targets.match(user, network) {
		return nil
	}
	return h.next.Handle(ctx, r)
}

func matchAttr(a slog.Attr, user, network *string) {
	switch a.Key {
	case "user":
		*user = a.Value.Resolve().String()
	case "network":
		*network = a.Value.Resolve().String()
	}
}

func (h *filterHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	if !h.inGroup {
		for _, a := range attrs {
			matchAttr(a, &c.user, &c.network)
		}
	}
	c.next = h.next.WithAttrs(attrs)
	return &c
}

func (h *filterHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	c := *h
	c.inGroup = true
	c.next = h.next.WithGroup(name)
	return &c
}

// fanoutHandler dispatches records to several handlers.
type fanoutHandler []slog.Handler

func (h fanoutHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, hh := range h {
		if hh.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (h fanoutHandler) Handle(ctx context.Context, r slog.Record) error {
	var errs []error
	for _, hh := range h {
		if hh.Enabled(ctx, r.Level) {
			errs = append(errs, hh.Handle(ctx, r.Clone()))
		}
	}
	return errors.Join(errs...)
}

func (h fanoutHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	out := make(fanoutHandler, len(h))
	for i, hh := range h {
		out[i] = hh.WithAttrs(attrs)
	}
	return out
}

func (h fanoutHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	out := make(fanoutHandler, len(h))
	for i, hh := range h {
		out[i] = hh.WithGroup(name)
	}
	return out
}

// sink is the current output handler. It is replaced as a whole when the
// output format or destination changes.
type sink struct {
	handler slog.Handler
}

type handlerOp struct {
	attrs []slog.Attr
	group string
}

type cachedSink struct {
	sink    *sink
	handler slog.Handler
}

// outputHandler forwards records to the current sink. Since sinks can be
// swapped at runtime, WithAttrs/WithGroup calls are recorded and replayed
// lazily on top of the current sink.
type outputHandler struct {
	cur   *atomic.Pointer[sink]
	ops   []handlerOp
	cache *atomic.Pointer[cachedSink]
}

func newOutputHandler(cur *atomic.Pointer[sink]) *outputHandler {
	return &outputHandler{cur: cur, cache: new(atomic.Pointer[cachedSink])}
}

func (h *outputHandler) resolve() slog.Handler {
	s := h.cur.Load()
	if c := h.cache.Load(); c != nil && c.sink == s {
		return c.handler
	}
	hh := s.handler
	for _, op := range h.ops {
		if op.group != "" {
			hh = hh.WithGroup(op.group)
		} else {
			hh = hh.WithAttrs(op.attrs)
		}
	}
	h.cache.Store(&cachedSink{sink: s, handler: hh})
	return hh
}

func (h *outputHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.resolve().Enabled(ctx, level)
}

func (h *outputHandler) Handle(ctx context.Context, r slog.Record) error {
	return h.resolve().Handle(ctx, r)
}

func (h *outputHandler) with(op handlerOp) *outputHandler {
	return &outputHandler{
		cur:   h.cur,
		ops:   append(slices.Clip(h.ops), op),
		cache: new(atomic.Pointer[cachedSink]),
	}
}

func (h *outputHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	return h.with(handlerOp{attrs: slices.Clone(attrs)})
}

func (h *outputHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return h.with(handlerOp{group: name})
}

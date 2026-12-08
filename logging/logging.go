// Package logging sets up Nubbe's daemon logging on top of log/slog.
//
// It provides a runtime-adjustable level, text or JSON output to stderr or
// to a size-rotated file, an in-memory ring buffer of recent records, and
// per-user/per-network debug targets.
//
// This is unrelated to chat history, which is handled by package msgstore.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

// Format is a log output format.
type Format string

const (
	FormatText Format = "text"
	FormatJSON Format = "json"
)

const (
	DefaultMaxSizeMiB  = 100
	MaxRotationSizeMiB = (1<<63 - 1) >> 20
	DefaultMaxBackups  = 5
)

// ParseLevel parses one of "debug", "info", "warn" or "error".
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q (expected debug, info, warn or error)", s)
	}
}

// ParseFormat parses "text" or "json".
func ParseFormat(s string) (Format, error) {
	switch f := Format(strings.ToLower(s)); f {
	case FormatText, FormatJSON:
		return f, nil
	default:
		return "", fmt.Errorf("unknown log format %q (expected text or json)", s)
	}
}

// Options configures logging. The zero value logs at info level, in text
// format, to stderr.
type Options struct {
	Level  slog.Level
	Format Format // defaults to FormatText

	// File is the path of the log file. Empty means Writer, or stderr if
	// Writer is nil.
	File       string
	MaxSizeMiB int // defaults to DefaultMaxSizeMiB; negative disables rotation
	MaxBackups int // defaults to DefaultMaxBackups; negative means none

	// Writer is used as output when File is empty.
	Writer io.Writer

	// RingSize is the number of records kept in memory, see Recent. It
	// cannot be changed by Apply.
	RingSize int
}

func (opts *Options) maxBytes() int64 {
	switch {
	case opts.MaxSizeMiB == 0:
		return DefaultMaxSizeMiB << 20
	case opts.MaxSizeMiB < 0:
		return 0
	default:
		return min(int64(opts.MaxSizeMiB), MaxRotationSizeMiB) << 20
	}
}

func (opts *Options) maxBackups() int {
	switch {
	case opts.MaxBackups == 0:
		return DefaultMaxBackups
	case opts.MaxBackups < 0:
		return 0
	default:
		return opts.MaxBackups
	}
}

// Logging owns the daemon's log pipeline:
//
//	filter (level, debug targets) -> fan-out -> output (text/json)
//	                                         -> ring buffer
type Logging struct {
	mu        sync.Mutex
	baseLevel slog.Level
	forced    bool // debug forced on
	format    Format
	file      *RotatingWriter
	writer    io.Writer

	level   slog.LevelVar
	targets *debugTargets
	ring    *Ring
	sink    atomic.Pointer[sink]
	logger  *slog.Logger
}

// New sets up logging according to opts.
func New(opts Options) (*Logging, error) {
	l := &Logging{
		targets: newDebugTargets(),
		ring:    NewRing(opts.RingSize),
	}
	if opts.File != "" {
		f, err := NewRotatingWriter(opts.File, opts.maxBytes(), opts.maxBackups())
		if err != nil {
			return nil, err
		}
		l.file = f
		l.writer = f
	} else if opts.Writer != nil {
		l.writer = opts.Writer
	} else {
		l.writer = os.Stderr
	}
	if err := l.setFormat(opts.Format); err != nil {
		return nil, err
	}
	l.baseLevel = opts.Level
	l.updateLevel()

	h := &filterHandler{
		level:   &l.level,
		targets: l.targets,
		next:    fanoutHandler{newOutputHandler(&l.sink), l.ring.Handler()},
	}
	l.logger = slog.New(h)
	return l, nil
}

func (l *Logging) setFormat(format Format) error {
	if format == "" {
		format = FormatText
	}
	hopts := &slog.HandlerOptions{Level: slog.Level(math.MinInt)}
	var h slog.Handler
	switch format {
	case FormatText:
		h = slog.NewTextHandler(l.writer, hopts)
	case FormatJSON:
		h = slog.NewJSONHandler(l.writer, hopts)
	default:
		return fmt.Errorf("unknown log format %q", format)
	}
	l.format = format
	l.sink.Store(&sink{handler: h})
	return nil
}

func (l *Logging) updateLevel() {
	if l.forced {
		l.level.Set(min(l.baseLevel, slog.LevelDebug))
	} else {
		l.level.Set(l.baseLevel)
	}
}

// Logger returns the root logger.
func (l *Logging) Logger() *slog.Logger {
	return l.logger
}

// Apply updates the level, format and rotation limits from opts. The output
// destination (File/Writer) and RingSize cannot be changed: if File differs
// from the current one, everything else is applied and an error is
// returned.
func (l *Logging) Apply(opts Options) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	format := opts.Format
	if format == "" {
		format = FormatText
	}
	if format != l.format {
		if err := l.setFormat(format); err != nil {
			return err
		}
	}
	l.baseLevel = opts.Level
	l.updateLevel()

	if l.file != nil {
		l.file.SetLimits(opts.maxBytes(), opts.maxBackups())
	}
	cur := ""
	if l.file != nil {
		cur = l.file.Path()
	}
	if opts.File != cur {
		return fmt.Errorf("changing the log file from %q to %q requires a restart", cur, opts.File)
	}
	return nil
}

// SetDebug forces the debug level on or off, independently of the
// configured level. It returns the previous value.
func (l *Logging) SetDebug(enabled bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	prev := l.forced
	l.forced = enabled
	l.updateLevel()
	return prev
}

// Level returns the current effective level.
func (l *Logging) Level() slog.Level {
	return l.level.Level()
}

// Reopen reopens the log file, if any. It is a no-op when logging to a
// stream.
func (l *Logging) Reopen() error {
	l.mu.Lock()
	f := l.file
	l.mu.Unlock()
	if f == nil {
		return nil
	}
	return f.Reopen()
}

// Close closes the log file, if any.
func (l *Logging) Close() error {
	l.mu.Lock()
	f := l.file
	l.mu.Unlock()
	if f == nil {
		return nil
	}
	return f.Close()
}

// EnableDebug enables debug logging for records tagged with the given user
// and, if non-empty, network. It returns false if the target was already
// enabled.
func (l *Logging) EnableDebug(user, network string) bool {
	return l.targets.add(DebugTarget{User: user, Network: network})
}

// DisableDebug removes a debug target. It returns false if the target was
// not enabled.
func (l *Logging) DisableDebug(user, network string) bool {
	return l.targets.remove(DebugTarget{User: user, Network: network})
}

// DebugTargets returns the enabled debug targets, sorted.
func (l *Logging) DebugTargets() []DebugTarget {
	return l.targets.list()
}

// Recent returns up to limit of the most recently logged records at or
// above minLevel, oldest first. limit <= 0 means all retained records.
func (l *Logging) Recent(limit int, minLevel slog.Level) []Record {
	return l.ring.Recent(limit, minLevel)
}

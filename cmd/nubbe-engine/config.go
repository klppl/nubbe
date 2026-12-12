package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/internal/engine"
)

// settings are the flags that a -config file can set as well.
type settings struct {
	listen          string
	metricsListen   string
	metricsInsecure bool
	debug           bool
	options         engine.Options
}

func defaultSettings() settings {
	return settings{
		listen: "/run/nubbe-engine/engine.sock",
		options: engine.Options{
			BufferLines:      engine.DefaultBufferLines,
			BufferBytes:      engine.DefaultBufferBytes,
			BufferTotalBytes: engine.DefaultBufferTotalBytes,
			BufferSync:       time.Second,
			MaxDetach:        engine.DefaultMaxDetach,
			PingInterval:     engine.DefaultPingInterval,
			PingTimeout:      engine.DefaultPingTimeout,
		},
	}
}

// defineFlags defines the flags of s on fs, with the current values of s
// as their defaults.
func defineFlags(fs *flag.FlagSet, s *settings) {
	o := &s.options
	fs.StringVar(&s.listen, "listen", s.listen, "Unix socket path")
	fs.BoolVar(&s.debug, "debug", s.debug, "log debug messages")
	fs.StringVar(&s.metricsListen, "metrics-listen", s.metricsListen, "serve Prometheus metrics over HTTP on this host:port (loopback only unless -metrics-insecure)")
	fs.BoolVar(&s.metricsInsecure, "metrics-insecure", s.metricsInsecure, "allow a non-loopback -metrics-listen address")
	fs.IntVar(&o.BufferLines, "buffer-lines", o.BufferLines, "maximum buffered lines per detached session")
	fs.IntVar(&o.BufferBytes, "buffer-bytes", o.BufferBytes, "maximum buffered bytes per detached session")
	fs.IntVar(&o.BufferTotalBytes, "buffer-total-bytes", o.BufferTotalBytes, "maximum buffered bytes of all detached sessions together; past it the largest buffer is dropped (0 for no limit)")
	fs.StringVar(&o.BufferDir, "buffer-dir", o.BufferDir, "save detached-session buffers in this directory so they survive an engine restart (off if empty)")
	fs.DurationVar(&o.BufferSync, "buffer-sync", o.BufferSync, "with -buffer-dir, sync buffer files to disk this often (0 syncs every line)")
	fs.DurationVar(&o.MaxDetach, "max-detach", o.MaxDetach, "maximum detach duration (0 keeps sessions indefinitely)")
	fs.DurationVar(&o.PingInterval, "ping-interval", o.PingInterval, "send a PING after this long without a line from the server (0 disables the liveness check)")
	fs.DurationVar(&o.PingTimeout, "ping-timeout", o.PingTimeout, "close the server connection if nothing arrives this long after a PING")
	fs.Func("allow-uid", "also accept socket connections from this user ID (repeatable)", func(v string) error {
		uid, err := strconv.Atoi(v)
		if err != nil || uid < 0 {
			return fmt.Errorf("invalid user ID %q", v)
		}
		o.AllowedUIDs = append(o.AllowedUIDs, uid)
		return nil
	})
}

func (s *settings) validate() error {
	o := s.options
	if o.BufferLines < 0 || o.BufferBytes < 0 || o.BufferTotalBytes < 0 || o.MaxDetach < 0 || o.PingInterval < 0 || o.PingTimeout < 0 || o.BufferSync < 0 {
		return errors.New("buffer limits and durations must be non-negative")
	}
	if s.metricsListen != "" {
		if err := checkMetricsAddr(s.metricsListen, s.metricsInsecure); err != nil {
			return err
		}
	}
	return nil
}

// engineOptions returns the options to pass to the engine.
func (s *settings) engineOptions(logger *slog.Logger) engine.Options {
	o := s.options
	if o.PingInterval == 0 {
		o.PingInterval = -1 // disabled
	}
	if o.BufferTotalBytes == 0 {
		o.BufferTotalBytes = -1 // no limit
	}
	o.Logger = logger
	o.Version = Version
	return o
}

// loadSettings returns base overridden by the config file at path, if
// path is set. The file has one "flag value" pair per line, with the flag
// names of the command line, and "#" comments at the start of a line. An
// allow-uid line in the file replaces those of the command line.
func loadSettings(base settings, path string) (settings, error) {
	s := base
	s.options.AllowedUIDs = slices.Clone(base.options.AllowedUIDs)
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return s, err
		}
		defer f.Close()
		if err := parseConfig(&s, f, path); err != nil {
			return s, err
		}
	}
	return s, s.validate()
}

func parseConfig(s *settings, r io.Reader, name string) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	defineFlags(fs, s)
	allowUIDs := false
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, _ := strings.Cut(line, " ")
		key = strings.TrimLeft(key, "-")
		value = strings.TrimSpace(value)
		f := fs.Lookup(key)
		if f == nil {
			return fmt.Errorf("%s:%d: unknown setting %q", name, n, key)
		}
		if value == "" {
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				value = "true"
			} else {
				return fmt.Errorf("%s:%d: %s needs a value", name, n, key)
			}
		}
		if key == "allow-uid" && !allowUIDs {
			allowUIDs = true
			s.options.AllowedUIDs = nil
		}
		if err := fs.Set(key, value); err != nil {
			return fmt.Errorf("%s:%d: %s: %v", name, n, key, err)
		}
	}
	return sc.Err()
}

// restartOnly lists the settings that differ between a and b and only take
// effect on restart.
func restartOnly(a, b settings) []string {
	var changed []string
	if a.listen != b.listen {
		changed = append(changed, "listen")
	}
	if a.options.BufferDir != b.options.BufferDir {
		changed = append(changed, "buffer-dir")
	}
	if a.metricsListen != b.metricsListen {
		changed = append(changed, "metrics-listen")
	}
	if a.metricsInsecure != b.metricsInsecure {
		changed = append(changed, "metrics-insecure")
	}
	return changed
}

// reload re-reads the config file and applies what can change live. It
// returns the settings now in effect.
func reload(e *engine.Engine, base, current settings, path string, level *slog.LevelVar, logger *slog.Logger) settings {
	if path == "" {
		logger.Info("SIGHUP received without -config, nothing to reload")
		return current
	}
	next, err := loadSettings(base, path)
	if err != nil {
		logger.Error("failed to reload config, keeping the current settings", "config", path, "err", err)
		return current
	}
	if changed := restartOnly(current, next); len(changed) > 0 {
		logger.Warn("changed settings need a restart, keeping the current values", "config", path, "settings", changed)
		// Keep the running values: the next reload reports them again
		next.listen = current.listen
		next.options.BufferDir = current.options.BufferDir
		next.metricsListen = current.metricsListen
		next.metricsInsecure = current.metricsInsecure
	}
	level.Set(logLevel(next.debug))
	e.Reconfigure(next.engineOptions(logger))
	return next
}

func logLevel(debug bool) slog.Level {
	if debug {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engine"
)

func TestLoadSettings(t *testing.T) {
	base := defaultSettings()
	base.options.AllowedUIDs = []int{5}
	base.options.BufferBytes = 1000
	path := filepath.Join(t.TempDir(), "engine.conf")
	content := `# engine settings
buffer-lines 50
-max-detach 1h
debug
allow-uid 7
allow-uid 8

ping-interval 0
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := loadSettings(base, path)
	if err != nil {
		t.Fatal(err)
	}
	o := s.options
	if o.BufferLines != 50 || o.BufferBytes != 1000 || o.MaxDetach != time.Hour || !s.debug ||
		!reflect.DeepEqual(o.AllowedUIDs, []int{7, 8}) || o.PingInterval != 0 {
		t.Fatalf("settings = %+v", s)
	}
	if !reflect.DeepEqual(base.options.AllowedUIDs, []int{5}) {
		t.Fatalf("base changed: %v", base.options.AllowedUIDs)
	}
	if got := s.engineOptions(nil).PingInterval; got != -1 {
		t.Fatalf("ping-interval 0 = %v, want disabled", got)
	}
	if got := s.options.BufferTotalBytes; got != engine.DefaultBufferTotalBytes {
		t.Fatalf("buffer-total-bytes = %d, want the default", got)
	}
	s.options.BufferTotalBytes = 0
	if got := s.engineOptions(nil).BufferTotalBytes; got != -1 {
		t.Fatalf("buffer-total-bytes 0 = %v, want no limit", got)
	}

	// Without a file, the command line applies
	if s, err := loadSettings(base, ""); err != nil || !reflect.DeepEqual(s.options, base.options) {
		t.Fatalf("no file = %+v, %v", s, err)
	}
}

func TestLoadSettings_errors(t *testing.T) {
	for _, content := range []string{
		"bogus 1",
		"buffer-lines",
		"buffer-lines many",
		"buffer-lines -1",
		"buffer-total-bytes -1",
		"allow-uid x",
		"metrics-listen 0.0.0.0:9101",
		"version true",
		"config other",
	} {
		path := filepath.Join(t.TempDir(), "engine.conf")
		os.WriteFile(path, []byte(content+"\n"), 0o600)
		if _, err := loadSettings(defaultSettings(), path); err == nil {
			t.Errorf("%q: no error", content)
		}
	}
	if _, err := loadSettings(defaultSettings(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("missing file: no error")
	}
}

func TestReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.conf")
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var log strings.Builder
	logger := slog.New(slog.NewTextHandler(&log, nil))
	e := engine.New(engine.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	level := new(slog.LevelVar)
	base := defaultSettings()

	write("debug\nbuffer-lines 5\nlisten /elsewhere.sock\n")
	current := reload(e, base, base, path, level, logger)
	if level.Level() != slog.LevelDebug || current.options.BufferLines != 5 || current.listen != base.listen {
		t.Fatalf("after reload: level %v, settings %+v", level.Level(), current)
	}
	if !strings.Contains(log.String(), "need a restart") || !strings.Contains(log.String(), "listen") {
		t.Fatalf("log = %q", log.String())
	}

	// A broken file keeps the current settings
	write("buffer-lines nope\n")
	if next := reload(e, base, current, path, level, logger); !reflect.DeepEqual(next, current) {
		t.Fatalf("broken file applied: %+v", next)
	}
	if !strings.Contains(log.String(), "failed to reload") {
		t.Fatalf("log = %q", log.String())
	}
}

// TestEngineOptionsVersion checks that every options snapshot, including
// those applied by a SIGHUP reload, carries the build version, so replies
// keep reporting it after a reload.
func TestEngineOptionsVersion(t *testing.T) {
	old := Version
	Version = "0.7.0"
	defer func() { Version = old }()
	s := defaultSettings()
	if got := s.engineOptions(slog.New(slog.NewTextHandler(io.Discard, nil))).Version; got != "0.7.0" {
		t.Fatalf("Version = %q, want 0.7.0", got)
	}
}

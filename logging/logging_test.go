package logging

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRotatingWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "n.log")
	w, err := NewRotatingWriter(path, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	for _, s := range []string{"aaaaaa\n", "bbbbbb\n", "cccccc\n", "dddddd\n"} {
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	if got := readFile(t, path); got != "dddddd\n" {
		t.Errorf("current file = %q", got)
	}
	if got := readFile(t, path+".1"); got != "cccccc\n" {
		t.Errorf(".1 = %q", got)
	}
	if got := readFile(t, path+".2"); got != "bbbbbb\n" {
		t.Errorf(".2 = %q", got)
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Errorf(".3 should not exist: %v", err)
	}
}

func TestRotatingWriterNoBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.log")
	w, err := NewRotatingWriter(path, 4, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("abc\n"))
	w.Write([]byte("def\n"))
	if got := readFile(t, path); got != "def\n" {
		t.Errorf("current file = %q", got)
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Errorf(".1 should not exist: %v", err)
	}
}

func TestRotatingWriterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.log")
	w, err := NewRotatingWriter(path, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("one\n"))
	// Simulate logrotate moving the file away
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := w.Reopen(); err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("two\n"))
	if got := readFile(t, path); got != "two\n" {
		t.Errorf("current file = %q", got)
	}
	if got := readFile(t, path+".old"); got != "one\n" {
		t.Errorf("old file = %q", got)
	}
}

func TestRotatingWriterConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.log")
	w, err := NewRotatingWriter(path, 100, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				w.Write([]byte("0123456789\n"))
			}
		}()
	}
	wg.Wait()
	for _, p := range []string{path, path + ".1", path + ".2", path + ".3"} {
		if fi, err := os.Stat(p); err != nil {
			t.Errorf("%v: %v", p, err)
		} else if fi.Size() > 100 {
			t.Errorf("%v: size %v exceeds limit", p, fi.Size())
		}
	}
}

func TestRing(t *testing.T) {
	r := NewRing(3)
	logger := slog.New(r.Handler())
	logger.Info("one")
	logger.Warn("two")
	logger.Info("three")
	logger.Error("four", "k", "v")

	got := r.Recent(0, slog.LevelDebug)
	var msgs []string
	for _, rec := range got {
		msgs = append(msgs, rec.Message)
	}
	if s := strings.Join(msgs, ","); s != "two,three,four" {
		t.Errorf("Recent(0) = %v", s)
	}
	if got := r.Recent(1, slog.LevelDebug); len(got) != 1 || got[0].Message != "four" {
		t.Errorf("Recent(1) = %v", got)
	}
	if got := r.Recent(0, slog.LevelWarn); len(got) != 2 || got[0].Message != "two" {
		t.Errorf("Recent(warn) = %v", got)
	}
	if got := r.Recent(0, slog.LevelError); got[0].Attrs["k"] != "v" {
		t.Errorf("attrs = %v", got[0].Attrs)
	}
}

func TestRingFlattensAttrs(t *testing.T) {
	r := NewRing(10)
	logger := slog.New(r.Handler()).With("user", "alice").WithGroup("g").With("a", 1)
	logger.Info("msg", "b", true, slog.Group("sub", "c", "x"))
	got := r.Recent(0, slog.LevelDebug)[0].Attrs
	want := map[string]string{"user": "alice", "g.a": "1", "g.b": "true", "g.sub.c": "x"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("attrs = %v, want %v", got, want)
	}
}

func newTestLogging(t *testing.T, opts Options) (*Logging, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	opts.Writer = &syncWriter{w: &buf}
	l, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return l, &buf
}

type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

func messages(l *Logging) []string {
	var out []string
	for _, rec := range l.Recent(0, slog.LevelDebug) {
		out = append(out, rec.Message)
	}
	return out
}

func TestLevelFilter(t *testing.T) {
	l, buf := newTestLogging(t, Options{Level: slog.LevelInfo})
	l.Logger().Debug("hidden")
	l.Logger().Info("shown")
	if s := buf.String(); strings.Contains(s, "hidden") || !strings.Contains(s, "shown") {
		t.Errorf("output = %q", s)
	}
	if got := messages(l); len(got) != 1 || got[0] != "shown" {
		t.Errorf("ring = %v", got)
	}

	l.SetDebug(true)
	l.Logger().Debug("now shown")
	if !strings.Contains(buf.String(), "now shown") {
		t.Errorf("debug record missing after SetDebug")
	}
	l.SetDebug(false)
	l.Logger().Debug("hidden again")
	if strings.Contains(buf.String(), "hidden again") {
		t.Errorf("debug record logged after SetDebug(false)")
	}
}

func TestDebugTargets(t *testing.T) {
	l, buf := newTestLogging(t, Options{Level: slog.LevelInfo})
	root := l.Logger()
	alice := root.With("user", "alice")
	aliceLibera := alice.With("network", "libera")
	aliceOftc := alice.With("network", "oftc")
	bob := root.With("user", "bob")

	l.EnableDebug("alice", "libera")
	aliceLibera.Debug("m1")
	aliceOftc.Debug("m2")
	alice.Debug("m3")
	bob.Debug("m4")
	root.Debug("m5", "user", "alice", "network", "libera") // record attrs
	root.Debug("m6", "user", "alice", "network", "oftc")
	aliceLibera.With("component", "upstream").Debug("m7")
	aliceLibera.WithGroup("g").Debug("m8") // attrs before group still match

	if got := strings.Join(messages(l), ","); got != "m1,m5,m7,m8" {
		t.Errorf("network target: got %v", got)
	}

	l.EnableDebug("bob", "")
	bob.Debug("m9")
	bob.With("network", "x").Debug("m10")
	if got := strings.Join(messages(l), ","); got != "m1,m5,m7,m8,m9,m10" {
		t.Errorf("user target: got %v", got)
	}

	if got := fmt.Sprint(l.DebugTargets()); got != "[{alice libera} {bob }]" {
		t.Errorf("DebugTargets = %v", got)
	}
	if !l.DisableDebug("bob", "") || l.DisableDebug("bob", "") {
		t.Errorf("DisableDebug return value")
	}
	bob.Debug("m11")
	if strings.Contains(buf.String(), "m11") {
		t.Errorf("m11 logged after DisableDebug")
	}
	// Attrs inside a group must not be mistaken for the user
	root.WithGroup("g").Debug("m12", "user", "alice", "network", "libera")
	if strings.Contains(buf.String(), "m12") {
		t.Errorf("grouped attrs matched a target")
	}
}

func TestEnabledFastPath(t *testing.T) {
	l, _ := newTestLogging(t, Options{Level: slog.LevelInfo})
	ctx := t.Context()
	bob := l.Logger().With("user", "bob")
	if bob.Enabled(ctx, slog.LevelDebug) {
		t.Errorf("debug enabled without targets")
	}
	l.EnableDebug("alice", "")
	if bob.Enabled(ctx, slog.LevelDebug) {
		t.Errorf("debug enabled for non-target user")
	}
	if !l.Logger().With("user", "alice").Enabled(ctx, slog.LevelDebug) {
		t.Errorf("debug disabled for target user")
	}
}

func TestApplyFormat(t *testing.T) {
	l, buf := newTestLogging(t, Options{})
	child := l.Logger().With("user", "alice")
	child.Info("text line")
	if err := l.Apply(Options{Format: FormatJSON, Level: slog.LevelWarn}); err != nil {
		t.Fatal(err)
	}
	child.Info("hidden")
	child.Warn("json line", "k", 1)
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %q", lines)
	}
	if !strings.Contains(lines[0], `msg="text line" user=alice`) {
		t.Errorf("text line = %q", lines[0])
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &m); err != nil {
		t.Fatalf("not JSON: %q: %v", lines[1], err)
	}
	if m["msg"] != "json line" || m["user"] != "alice" || m["level"] != "WARN" {
		t.Errorf("JSON record = %v", m)
	}
	if err := l.Apply(Options{File: "/x"}); err == nil {
		t.Errorf("Apply with a new file should fail")
	}
}

func TestFileOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.log")
	l, err := New(Options{File: path, Format: FormatJSON})
	if err != nil {
		t.Fatal(err)
	}
	l.Logger().Info("hello", "user", "alice")
	if err := l.Reopen(); err != nil {
		t.Fatal(err)
	}
	l.Logger().Info("again")
	l.Close()
	if got := strings.Count(readFile(t, path), "\n"); got != 2 {
		t.Errorf("got %v lines", got)
	}
}

func TestParse(t *testing.T) {
	if lvl, err := ParseLevel("WARN"); err != nil || lvl != slog.LevelWarn {
		t.Errorf("ParseLevel(WARN) = %v, %v", lvl, err)
	}
	if _, err := ParseLevel("loud"); err == nil {
		t.Errorf("ParseLevel(loud) should fail")
	}
	if _, err := ParseFormat("xml"); err == nil {
		t.Errorf("ParseFormat(xml) should fail")
	}
}
